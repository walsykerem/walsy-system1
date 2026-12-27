package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	routerDir           = ".walsy-system1"
	routerAuditName     = "audit.jsonl"
	routerAuditMaxBytes = 8 << 20
	// A stopped daemon can hold the audit flock indefinitely; O_NONBLOCK on
	// open does not bound flock(2). Bound the decision path instead.
	routerAuditLockTimeout = 500 * time.Millisecond
	routerDefaultBudget    = 3
	routerDefaultFailures  = 3
	routerDefaultCooldown  = 30 * time.Second
	routerMaxConfigBytes   = 64 << 10
	routerMaxFieldLen      = 64
	// routerMaxBreakers bounds the per-tool breaker table; the key is a
	// caller-supplied tool name, so the table needs a ceiling.
	routerMaxBreakers = 512
)

// routerBreaker tracks recent failures for one tool or provider.
const (
	routerDefaultLatencyRing = 16
	// Above soTimeout=150ms so a healthy advisory answer is never "slow";
	// a genuine timeout still opens the breaker through routerRecord's failure.
	routerDefaultLatencyMS = 200
)

type routerBreaker struct {
	failures     int
	last         time.Time
	halfOpen     bool
	latencies    [routerDefaultLatencyRing]time.Duration
	latencyIdx   int
	latencyCount int
	slowStreak   int
}

type routerPolicy struct {
	init              bool
	budgetMax         int
	budgetLeft        int
	budgetRefillTimes []time.Time
	latencyRing       int
	latencyThreshold  time.Duration
	deny              map[string]bool
	mirror            string
	threshold         int
	cooldown          time.Duration
	breakers          map[string]routerBreaker
}

var (
	routerMu    sync.Mutex
	routerState routerPolicy
)

// routerAuditKeys is the only key set accepted by routerAudit. Unknown keys
// and their values are dropped before anything reaches disk.
var routerAuditKeys = map[string]bool{
	"tool": true, "status": true, "bucket": true, "decision": true,
	"phase": true, "mode": true, "provider": true, "outcome": true,
	"reason": true, "budget": true, "count": true, "latency_ms": true,
	"method": true, "allow": true, "credits": true,
	"source": true, "id": true, "nonce": true,
	"prev": true, "head": true, "response_id": true,
	"approver": true, "hash": true, "label": true, "trace_id": true,
	"router_v2_status": true, "router_v2_selected": true, "router_v2_reason": true,
	"router_v2_stage": true, "router_v2_policy_hash_prefix": true,
	"policy": true, "policy_version": true, "span_id": true,
	"shadow": true, "experiment": true, "tenant": true, "region": true,
}

// routerReset clears per-process counters. Tests call it between cases.
func routerReset() {
	// Advisory SO work outlives the HTTP reply by design (transport_http.go),
	// so drain it before clearing policy state: a late routerRecord would
	// otherwise close a breaker the next test just opened.
	advisoryWG.Wait()
	routerMu.Lock()
	defer routerMu.Unlock()
	routerState = routerPolicy{}
}

func routerInitLocked() {
	if routerState.init {
		return
	}
	routerState.init = true
	routerState.deny = make(map[string]bool)
	routerState.breakers = make(map[string]routerBreaker)
	routerState.budgetMax = routerIntConfig("retry_budget", routerDefaultBudget, 0, 64)
	routerState.budgetLeft = routerState.budgetMax
	routerState.threshold = routerIntConfig("breaker_threshold", routerDefaultFailures, 1, 32)
	routerState.cooldown = routerDurationConfig("breaker_cooldown", routerDefaultCooldown)
	routerState.latencyRing = routerIntConfig("latency_ring_size", routerDefaultLatencyRing, 2, routerDefaultLatencyRing)
	rawLatency := strings.TrimSpace(routerConfigValue("latency_threshold_ms"))
	routerState.latencyThreshold = time.Duration(routerIntConfig("latency_threshold_ms", routerDefaultLatencyMS, 1, 10000)) * time.Millisecond
	if rawLatency == "" && soMode() == soModeEnforcing && routerState.latencyThreshold < soEnforcingTimeout {
		// Enforcing waits up to the full SO budget, so a successful answer slower
		// than the advisory 200ms default must not open the latency breaker.
		routerState.latencyThreshold = soEnforcingTimeout
	}
	routerState.mirror = routerMirrorConfig()
	var rawDeny []string
	for _, n := range strings.Split(routerConfigValue("deny"), ",") {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if name, ok := routerSafeField(n); ok {
			routerState.deny[name] = true
			continue
		}
		// Keep unsafe deny names raw so routerAllow still matches them.
		routerState.deny[n] = true
		rawDeny = append(rawDeny, n)
	}
	if len(rawDeny) > 0 {
		fmt.Fprintln(os.Stderr, "walsy-system1: router deny entries kept raw (unsafe name): "+strings.Join(rawDeny, ","))
	}
}

// routerAllow denies only tools on an explicit env/config deny list. Payload,
// tool arguments and model output never influence this decision.
func routerAllow(tool string) bool {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	name, ok := routerSafeField(tool)
	if !ok {
		// Names too unsafe to normalize are still matched raw against the
		// operator deny list, so an unsafe deny entry is never silently allowed.
		return !routerState.deny[tool]
	}
	return !routerState.deny[name]
}

// routerBudgetSpend spends one tool-call token of the current session budget.
// spent=false means the budget is used up; max is the session budget so the
// refusal can name it. A missing or malformed retry_budget falls back to the
// default (3), so bad config never blocks; an explicit retry_budget=0 does.
func routerBudgetSpend() (left, max int, spent bool) {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	if routerState.budgetLeft <= 0 {
		return 0, routerState.budgetMax, false
	}
	routerState.budgetLeft--
	return routerState.budgetLeft, routerState.budgetMax, true
}

// Refills are bounded per sliding window so looping initialize cannot make the
// throttle unbounded, while a real burst of new sessions still gets budgets.
const (
	routerMaxRefills   = 8
	routerRefillWindow = time.Minute
)

// routerBudgetReset refills the budget at its documented boundary: a new MCP
// session (initialize) or process start. Only the last routerRefillWindow of
// refills counts; past routerMaxRefills in that window the budget stays spent.
func routerBudgetReset() {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	now := time.Now()
	cutoff := now.Add(-routerRefillWindow)
	recent := routerState.budgetRefillTimes[:0]
	for _, at := range routerState.budgetRefillTimes {
		if at.After(cutoff) {
			recent = append(recent, at)
		}
	}
	if len(recent) >= routerMaxRefills {
		routerState.budgetRefillTimes = recent
		return
	}
	routerState.budgetRefillTimes = append(recent, now)
	routerState.budgetLeft = routerState.budgetMax
}

// routerBudgetOK spends one retry token. Default budget is 3; advisory mode
// never calls this automatically, so no retry loop exists in the default path.
func routerBudgetOK() bool {
	_, _, spent := routerBudgetSpend()
	return spent
}

// latencyMedian is the median of the samples currently in the rolling ring.
func (b *routerBreaker) latencyMedian() time.Duration {
	if b.latencyCount <= 0 {
		return 0
	}
	samples := make([]time.Duration, 0, b.latencyCount)
	for _, d := range b.latencies {
		if d > 0 {
			samples = append(samples, d)
		}
	}
	if len(samples) == 0 {
		return 0
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	mid := len(samples) / 2
	if len(samples)%2 == 1 {
		return samples[mid]
	}
	return samples[mid-1] + (samples[mid]-samples[mid-1])/2
}

// routerEvictLocked drops the oldest breaker not holding a probe lease.
// shortcut: when every entry is halfOpen the table may hold cap+1 briefly,
// rather than dropping the new record; upgrade when a strict cap is required.
func routerEvictLocked() {
	if len(routerState.breakers) < routerMaxBreakers {
		return
	}
	oldest, oldestAt := "", time.Time{}
	for k, v := range routerState.breakers {
		if v.halfOpen {
			continue
		}
		if oldest == "" || v.last.Before(oldestAt) {
			oldest, oldestAt = k, v.last
		}
	}
	if oldest != "" {
		delete(routerState.breakers, oldest)
	}
}

// routerRecord feeds the circuit breaker. Success closes the breaker. An
// optional observed latency above the threshold opens it after a short run of
// slow samples, without spending retry budget.
func routerRecord(tool string, ok bool, observed ...time.Duration) {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	name, safe := routerBreakerKey(tool)
	if !safe {
		return
	}
	b, tracked := routerState.breakers[name]
	now := time.Now()
	ensureRoom := func() {
		if !tracked && len(routerState.breakers) >= routerMaxBreakers {
			routerEvictLocked()
		}
	}
	if len(observed) > 0 && observed[0] > 0 {
		// A fast answer supersedes stale slow samples before they can reopen
		// the circuit; otherwise a recovered candidate stays marked dead
		// until the whole ring rotates on its own.
		if observed[0] <= routerState.latencyThreshold {
			clear(b.latencies[:])
			b.latencyIdx, b.latencyCount, b.slowStreak = 0, 0, 0
		}
		b.latencies[b.latencyIdx] = observed[0]
		b.latencyIdx = (b.latencyIdx + 1) % routerState.latencyRing
		if b.latencyCount < routerState.latencyRing {
			b.latencyCount++
		}
		if b.latencyMedian() > routerState.latencyThreshold {
			if b.slowStreak == 0 {
				b.last = now // latency circuit opens here; its cooldown starts now
			}
			b.slowStreak++
		} else {
			b.slowStreak = 0
		}
		// A half-open probe must reach the ok/fail branches below so its result
		// closes or reopens the circuit; a slow probe is still evidence.
		if !b.halfOpen && b.slowStreak >= routerState.threshold {
			b.failures = routerState.threshold
			b.last, b.halfOpen = now, false
			ensureRoom()
			routerState.breakers[name] = b
			return
		}
	}
	if ok {
		// Success closes the breaker, including a successful half-open probe of
		// a latency-opened circuit whose stale slow samples still dominate.
		if b.halfOpen || b.failures == 0 && b.slowStreak == 0 {
			delete(routerState.breakers, name)
		} else {
			// Keep b.last: it is also the latency circuit's open time.
			b.failures, b.halfOpen = 0, false
			ensureRoom()
			routerState.breakers[name] = b
		}
		return
	}
	if b.halfOpen {
		// A failed probe re-opens the breaker for a fresh cooldown.
		b.failures = routerState.threshold
	} else {
		if b.failures == 0 || now.Sub(b.last) >= routerState.cooldown {
			b.failures = 0
		}
		b.failures++
	}
	b.last = now
	b.halfOpen = false
	ensureRoom()
	routerState.breakers[name] = b
}

// routerBreakerOpen reports whether a tool must be skipped. After cooldown a
// single half-open probe is allowed and leased for one cooldown; while it is
// outstanding further calls wait, and a failed probe resets the failure window.
func routerBreakerOpen(tool string) bool {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	name, ok := routerBreakerKey(tool)
	if !ok {
		return false
	}
	b := routerState.breakers[name]
	if b.failures < routerState.threshold {
		// Two slow median samples open the circuit: waiting for a full ring
		// admits a burst of slow calls before the breaker reacts.
		if b.latencyCount < 2 || b.latencyMedian() <= routerState.latencyThreshold {
			return false
		}
		// A latency-opened circuit obeys the same cooldown rule below.
	}
	if time.Since(b.last) < routerState.cooldown {
		return true
	}
	// Grant one probe and lease it for one cooldown: a status read also calls
	// this, and a probe consumed without a recorded result must expire.
	b.halfOpen = true
	b.last = time.Now()
	routerState.breakers[name] = b
	return false
}

// routerBreakerOpenState is the read-only view of one breaker: a tripped
// failure or latency circuit stays open through its cooldown, and an
// outstanding half-open lease reads as open without being renewed.
func routerBreakerOpenState(b routerBreaker, now time.Time) bool {
	if b.failures < routerState.threshold {
		if b.latencyCount < 2 || b.latencyMedian() <= routerState.latencyThreshold {
			return false
		}
	}
	if now.Sub(b.last) < routerState.cooldown {
		return true
	}
	return b.halfOpen
}

// routerBreakerOpenReadOnly reports breaker state without leasing a half-open
// probe, for health reads that must not consume the next real call's lease.
func routerBreakerOpenReadOnly(tool string) bool {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	name, ok := routerBreakerKey(tool)
	if !ok {
		return false
	}
	return routerBreakerOpenState(routerState.breakers[name], time.Now())
}

// routerRecentLatencyReadOnly returns the breaker's median latency in whole
// milliseconds, or zero when the provider has no samples. Read-only: it never
// probes or consumes a half-open lease.
func routerRecentLatencyReadOnly(tool string) int64 {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	name, ok := routerBreakerKey(tool)
	if !ok {
		return 0
	}
	b := routerState.breakers[name]
	if b.latencyCount == 0 {
		return 0
	}
	return b.latencyMedian().Milliseconds()
}

// breakerSnapshotReadOnly copies every breaker name and its open state without
// leasing a probe, so one health read covers SO, provider, combo and MCP
// upstream breakers without changing any of them.
func breakerSnapshotReadOnly() map[string]bool {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	now := time.Now()
	out := make(map[string]bool, len(routerState.breakers))
	for name, b := range routerState.breakers {
		out[name] = routerBreakerOpenState(b, now)
	}
	return out
}

// routerRouteOrder ranks candidate names without probing or consuming a
// half-open lease. Healthy candidates come first by descending score; ties keep
// caller order. A timed-out or slow candidate has an open breaker and is
// demoted, so failover reaches a live candidate first.
func routerRouteOrder(names []string, scores map[string]float64) []string {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	type ranked struct {
		name  string
		score float64
		index int
		dead  bool
	}
	items := make([]ranked, 0, len(names))
	seen := make(map[string]bool, len(names))
	for i, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		b := routerState.breakers[name]
		dead := b.failures >= routerState.threshold ||
			b.latencyCount >= 2 && b.latencyMedian() > routerState.latencyThreshold
		items = append(items, ranked{name: name, score: scores[name], index: i, dead: dead})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].dead != items[j].dead {
			return !items[i].dead
		}
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].index < items[j].index
	})
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.name)
	}
	return out
}

// routerMirrorURL returns the optional canary target, or empty when disabled.
func routerMirrorURL() string {
	routerMu.Lock()
	defer routerMu.Unlock()
	routerInitLocked()
	return routerState.mirror
}

var auditUnavailableOnce sync.Once

// warnAuditUnavailable says once, on stderr, that audit rows are being dropped:
// a receipt claiming completeness must not fail silently when the store dies.
func warnAuditUnavailable(err error) {
	auditUnavailableOnce.Do(func() {
		fmt.Fprintln(os.Stderr, "audit: rows dropped, store unavailable:", err)
	})
}

// routerTraceID derives trace_id from what routerAudit already receives: the
// request frame is not in scope here and callers are outside this file, so the
// strongest correlation field the caller passed wins, and a row with none gets
// a stable digest of its own allowlisted fields.
func routerTraceID(fields map[string]string) string {
	for _, k := range []string{"id", "response_id", "nonce", "hash", "prev", "head"} {
		if v := fields[k]; v != "" {
			return v
		}
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		if k != "ts" && k != "trace_id" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		_, _ = fmt.Fprintf(h, "%d:%s%d:%s", len(k), k, len(fields[k]), fields[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// routerAudit appends a redacted JSONL record to ~/.walsy-system1/audit.jsonl.
// Only allowlisted keys and sanitized name/bucket values reach disk.
func routerAudit(event string, kv ...string) {
	fields := map[string]string{"ts": strconv.FormatInt(time.Now().UnixMilli(), 10)}
	if name, ok := routerSafeField(event); ok {
		fields["event"] = name
	} else {
		fields["event"] = "event"
	}
	for i := 0; i+1 < len(kv); i += 2 {
		key, ok := routerSafeField(kv[i])
		if !ok || !routerAuditKeys[key] {
			continue
		}
		value, ok := routerSafeField(kv[i+1])
		if !ok {
			value = "redacted"
		}
		if routerV2Enabled() {
			value = minimizePII(value)
		}
		fields[key] = value
	}
	if len(kv)%2 != 0 {
		fields["bucket"] = "odd_kv"
	}
	if _, ok := fields["trace_id"]; !ok {
		fields["trace_id"] = routerTraceID(fields)
	}
	line, err := json.Marshal(fields)
	if err != nil {
		return
	}
	home, err := userHomeDir()
	if err != nil {
		return
	}
	if !auditDirReady(home) {
		return
	}
	path := filepath.Join(home, routerDir, routerAuditName)
	err = appendAuditLine(path, line)
	if os.IsNotExist(err) {
		// The cached directory vanished; recreate it once and retry.
		auditDirForget(home)
		if auditDirReady(home) {
			err = appendAuditLine(path, line)
		}
	}
	if err != nil {
		warnAuditUnavailable(err)
	}
}

var (
	auditDirMu   sync.Mutex
	auditFileMu  sync.Mutex
	auditDirPath string
)

// auditDirReady creates ~/.walsy-system1 and proves every time that the root
// is still the private real directory, so swapping it for a symlink after the
// first row cannot redirect later audit writes.
func auditDirReady(home string) bool {
	dir := filepath.Join(home, routerDir)
	auditDirMu.Lock()
	defer auditDirMu.Unlock()
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			warnAuditUnavailable(err)
			auditDirPath = ""
			return false
		}
	}
	if _, err := stateRootIfSafe(dir); err != nil {
		warnAuditUnavailable(err)
		auditDirPath = ""
		return false
	}
	auditDirPath = dir
	return true
}

func auditDirForget(home string) {
	dir := filepath.Join(home, routerDir)
	auditDirMu.Lock()
	if auditDirPath == dir {
		auditDirPath = ""
	}
	auditDirMu.Unlock()
}

// openAuditFile opens the audit path for append and proves the opened inode is
// a regular file. It is used by tests; the hot path uses appendAuditLine so the
// lock spans the write too.
func openAuditFile(path string) (*os.File, error) {
	// Standalone callers never ran auditDirReady, so the directory is prepared
	// here instead of on every locked row.
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	// Take the cross-process lock first so a foreign flock holder cannot pin
	// auditFileMu while this process waits.
	lf, err := lockAuditFile(path)
	if err != nil {
		return nil, err
	}
	defer unlockAuditFile(lf)
	auditFileMu.Lock()
	defer auditFileMu.Unlock()
	return openAuditFileLocked(path)
}

// appendAuditLine opens, rotates and appends under one cross-process lock. If
// the lock ended at open, a competing process could rotate the live inode to
// ".1" and this row would be written to the old inode, then lost when the next
// rotation replaces ".1".
func appendAuditLine(path string, line []byte) error {
	lf, err := lockAuditFile(path)
	if err != nil {
		return err
	}
	defer unlockAuditFile(lf)
	auditFileMu.Lock()
	defer auditFileMu.Unlock()
	f, err := openAuditFileLocked(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// lockAuditFile takes the cross-process lock: the in-process mutex does not stop
// two daemons from racing os.Rename/truncate on the shared audit file. The
// caller holds an exclusive flock for the whole open+rotation+append. Acquisition
// is bounded with LOCK_NB so a stopped lock holder cannot park the decision path.
// The directory is not created here: routerAudit caches auditDirReady and
// retries on ENOENT, and the standalone opener prepares its own.
func lockAuditFile(path string) (*os.File, error) {
	lockPath := path + ".lock"
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|noFollowFlag|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	if st, err := lf.Stat(); err != nil {
		lf.Close()
		return nil, err
	} else if !st.Mode().IsRegular() {
		lf.Close()
		return nil, fmt.Errorf("audit lock path is not a regular file")
	}
	deadline := time.Now().Add(routerAuditLockTimeout)
	for {
		err := tryLockFileExclusive(lf)
		if err == nil {
			return lf, nil
		}
		if !lockWouldBlock(err) {
			lf.Close()
			return nil, err
		}
		if !time.Now().Before(deadline) {
			lf.Close()
			return nil, fmt.Errorf("audit lock timeout after %s: %w", routerAuditLockTimeout, err)
		}
		time.Sleep(time.Millisecond)
	}
}

func unlockAuditFile(lf *os.File) {
	_ = unlockFile(lf)
	lf.Close()
}

// openAuditFileLocked opens and rotates the live audit file. O_NOFOLLOW rejects
// a symlink and O_NONBLOCK keeps a FIFO from stalling the relay hot path; the
// same fstat also drives rotation, so the hot path needs no pre-open Lstat. The
// caller holds the audit lock.
func openAuditFileLocked(path string) (*os.File, error) {
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND | noFollowFlag | syscall.O_NONBLOCK
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("audit path is not a regular file")
	}
	if st.Size() > routerAuditMaxBytes {
		if err := os.Rename(path, path+".1"); err != nil {
			// The rotation target is blocked (for example it is a directory).
			// Truncating here would erase every prior audit row, so fail the
			// write instead: the old log stays intact and the caller warns.
			f.Close()
			return nil, err
		}
		// The rename moved the open inode to ".1"; open a fresh live file.
		f.Close()
		if f, err = os.OpenFile(path, flags, 0600); err != nil {
			return nil, err
		}
		if st, err = f.Stat(); err != nil {
			f.Close()
			return nil, err
		}
		if !st.Mode().IsRegular() {
			f.Close()
			return nil, fmt.Errorf("audit path is not a regular file")
		}
	}
	if st.Mode().Perm() != 0600 {
		// Only repair a wrong mode; a file this call created is already 0600.
		_ = f.Chmod(0600)
	}
	return f, nil
}

// routerBreakerKey normalizes a breaker slot name. Breakers live only in
// memory, so unlike an audit field any provider or tool name is allowed;
// routerSafeField would silently drop a provider whose name has a space.
func routerBreakerKey(tool string) (string, bool) {
	tool = strings.TrimSpace(tool)
	if tool == "" || len(tool) > routerMaxFieldLen {
		return "", false
	}
	return tool, true
}

// providerBreakerKey is one breaker slot for a provider, or for one of its
// models. Combo probes record under "provider/model" and the health surface
// reads the same names, so V2 reads them through here too.
func providerBreakerKey(provider, model string) string {
	if model == "" {
		return provider
	}
	return provider + "/" + model
}

// routerSafeField accepts short names and bucket labels only, never free text.
func routerSafeField(s string) (string, bool) {
	if s == "" || len(s) > routerMaxFieldLen {
		return "", false
	}
	for _, c := range s {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		digit := c >= '0' && c <= '9'
		if !letter && !digit && c != '-' && c != '_' && c != '.' && c != '/' {
			return "", false
		}
	}
	return s, true
}

// routerConfigValue reads explicit env first, then the opt-in config file.
// The raw config is never logged, audited or returned wholesale.
func routerConfigValue(key string) string {
	// An empty env value is "unset", so it never shadows the config file.
	if value := os.Getenv("WALSY_ROUTER_" + strings.ToUpper(key)); value != "" {
		return value
	}
	home, err := userHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, routerDir, "config.txt")
	if _, err := stateRootIfSafe(filepath.Dir(path)); err != nil {
		return ""
	}
	data, err := readStateFile(path)
	if err != nil || len(data) > routerMaxConfigBytes {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		i := strings.IndexByte(line, '=')
		if i <= 0 || strings.TrimSpace(line[:i]) != "router_"+key {
			continue
		}
		return strings.TrimSpace(line[i+1:])
	}
	return ""
}

func routerIntConfig(key string, def, min, max int) int {
	value, err := strconv.Atoi(strings.TrimSpace(routerConfigValue(key)))
	if err != nil {
		return def
	}
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func routerDurationConfig(key string, def time.Duration) time.Duration {
	value, err := time.ParseDuration(strings.TrimSpace(routerConfigValue(key)))
	if err != nil || value <= 0 {
		return def
	}
	if value > time.Hour {
		return time.Hour
	}
	return value
}

func routerMirrorConfig() string {
	value := strings.TrimSpace(routerConfigValue("mirror_url"))
	if value == "" {
		return ""
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return value
}
