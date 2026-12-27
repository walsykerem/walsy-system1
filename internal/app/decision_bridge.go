package app

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// soConfigMu serialises SO config rotation against the decision goroutines.
// Every reader of soEndpoint/soClient/soAPIKey snapshots under RLock; no
// snapshot helper takes it again while held, so a waiting writer cannot
// deadlock a nested reader.
var soConfigMu sync.RWMutex

// Decision wiring: the stdio/unix relays call the real engine on the JSON-RPC
// stream. Advisory mode is forward-first and never delays a frame. Enforcing
// mode gates initialize/tools/call before forwarding: write/diff guards and a
// spent session budget block, and an enforcing-mode steer on a non-admitted
// decision blocks too. Every SO absence/error/degradation fails open; only a
// terminal admit is cached, so a transient failure is retried rather than
// poisoning the cache. Never log raw payload, secret, conf, token or cost.

// sessionIdentity is the oracle identity pinned at one session's start.
// valid=false means the session could not be pinned and must fail closed.
type sessionIdentity struct {
	keySet       bool
	pin          []byte
	endpoint     string
	valid        bool
	transportKey string
	scope        string
}

// pinnedSession adds a lease to the identity so an idle/completed session can
// release its slot without letting an active session re-pin a rotated oracle.
type pinnedSession struct {
	identity sessionIdentity
	lastSeen time.Time
}

type decisionBridge struct {
	mu               sync.RWMutex
	cache            *shardedCache
	pin              *pin
	keySet           bool
	sessionID        string // last Streamable HTTP session that refreshed the shared identity
	sessionPins      map[string]pinnedSession
	marker           sync.Once
	guard            *writeGuard
	preflight        *preflightCalibration
	chainMu          sync.Mutex // guards chain
	chain            *receiptChain
	flight           *soFlightGroup
	oraclePin        []byte // RAM-only sha256(endpoint||x00||key), set at session start
	endpointSnapshot string // async receipts never read the mutable soEndpoint global

	holdMu     sync.Mutex
	holdGen    uint64
	holdUntil  time.Time
	holdStrong bool // only >0.8 arms hysteresis; a 0.80 boundary admit does not
	holdKey    [32]byte

	pendingMu    sync.Mutex
	pending      map[string]pendingRoute
	pendingOrder []string
}

func newDecisionBridge() *decisionBridge {
	// The mutable SO globals are read under the config lock: a rotation, or a
	// test writing them, must not race a bridge construction on a server
	// goroutine that outlives the test that started it.
	cfg := snapshotSOConfig()
	keySet := cfg.key != "" // presence only, never logged or forwarded to client
	oraclePin := cfg.oracleIdentity()
	endpointSnapshot := cfg.endpoint
	list, err := loadRegistry()
	if err != nil {
		list = bakedRegistry()
	}
	return &decisionBridge{cache: newShardedCache(), pin: newPin(list), keySet: keySet,
		sessionPins: make(map[string]pinnedSession),
		guard:       newWriteGuard(), preflight: newPreflightCalibration(), chain: loadReceiptChain(),
		flight: newSOFlightGroup(), oraclePin: oraclePin, endpointSnapshot: endpointSnapshot,
		pending: make(map[string]pendingRoute)}
}

// maxSessionPins bounds the client-controlled session-id pin map. A new
// session past the cap is refused in enforcing mode rather than re-pinning.
const maxSessionPins = 4096

// maxSessionIDLen bounds a client-supplied header before it can claim a pin.
const maxSessionIDLen = 128

// sessionPinIdleTTL is the session-end signal available to this relay: a pin
// with no request for this long is released so its slot can be reused. Tests
// shorten it; active sessions refresh the lease on every validated request.
// shortcut: no MCP DELETE hook reaches these files, so idle is the lifecycle end.
var sessionPinIdleTTL = 5 * time.Minute

func validSessionID(sid string) bool {
	if sid == "" || len(sid) > maxSessionIDLen || !utf8.ValidString(sid) {
		return false
	}
	for _, r := range sid {
		if r <= ' ' || r == 0x7f || r == '"' || r == ',' || r == '\\' {
			return false
		}
	}
	return true
}

func (d *decisionBridge) pruneSessionPins(now time.Time) {
	for sid, p := range d.sessionPins {
		if now.Sub(p.lastSeen) >= sessionPinIdleTTL {
			delete(d.sessionPins, sid)
		}
	}
}

// releaseSessionPin frees a completed session's slot. The returned identity is
// never reused: a fresh request after release pins the then-current oracle.
func (d *decisionBridge) releaseSessionPin(sid string) {
	if sid == "" {
		return
	}
	d.mu.Lock()
	delete(d.sessionPins, sid)
	d.mu.Unlock()
}

// refreshIdentityForSession captures the live oracle identity once per session.
// A request with no session id is its own session and re-reads every time.
// Interleaved sessions keep their own pins, so a rotation inside one session
// still fails closed. The shared fields remain for legacy callers and advisory
// receipts; the returned snapshot is what the enforcing gate compares.
// sessionIdentityForRequest resolves the identity for sid without storing a
// fresh session pin. Callers that refuse the request must not consume a slot.
func (d *decisionBridge) sessionIdentityForRequest(sid, scope string) (sessionIdentity, bool, bool) {
	if sid != "" && !validSessionID(sid) {
		return sessionIdentity{}, false, false
	}
	now := time.Now()
	d.mu.Lock()
	if sid != "" {
		d.pruneSessionPins(now)
		if p, ok := d.sessionPins[sid]; ok {
			p.lastSeen = now
			d.sessionPins[sid] = p
			d.mu.Unlock()
			return p.identity, true, false
		}
		if len(d.sessionPins) >= maxSessionPins {
			d.mu.Unlock()
			return sessionIdentity{}, false, false
		}
	}
	d.mu.Unlock()
	// Snapshot config without holding d.mu: rotation takes soConfigMu, and a
	// nested d.mu -> soConfigMu order would invert enforcingGate's order.
	cfg := snapshotSOConfig()
	ident := sessionIdentity{keySet: cfg.key != "", pin: cfg.oracleIdentity(),
		endpoint: cfg.endpoint, valid: true, transportKey: sid, scope: scope}
	d.mu.Lock()
	defer d.mu.Unlock()
	if sid != "" {
		d.pruneSessionPins(now)
		if p, ok := d.sessionPins[sid]; ok {
			p.lastSeen = time.Now()
			d.sessionPins[sid] = p
			return p.identity, true, false
		}
		if len(d.sessionPins) >= maxSessionPins {
			return sessionIdentity{}, false, false
		}
	}
	return ident, true, sid != ""
}

// commitSessionIdentity stores the pin for a fresh session after the request
// passed the gate. An existing pin is never overwritten.
func (d *decisionBridge) commitSessionIdentity(sid string, ident sessionIdentity) bool {
	if sid == "" {
		return true
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneSessionPins(now)
	if _, ok := d.sessionPins[sid]; ok {
		return true
	}
	if len(d.sessionPins) >= maxSessionPins {
		return false
	}
	d.sessionPins[sid] = pinnedSession{identity: ident, lastSeen: now}
	return true
}

func (d *decisionBridge) refreshIdentityForSession(sid string) (sessionIdentity, bool) {
	ident, pinned, fresh := d.sessionIdentityForRequest(sid, "public")
	if !pinned {
		return sessionIdentity{}, false
	}
	if fresh && !d.commitSessionIdentity(sid, ident) {
		return sessionIdentity{}, false
	}
	return ident, true
}

// identityPin reads the pinned oracle identity under the same lock
// refreshIdentityForSession writes it with: an in-flight advisory request
// must never read a half-rotated pin.
func (d *decisionBridge) identityPin() []byte {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.oraclePin
}

// pinIdentity returns the endpoint/key identity pinned at session start under
// the same lock refreshIdentityForSession writes it, so a receipt emitted from
// an advisory goroutine never reads a pin mid-rotation.
func (d *decisionBridge) pinIdentity() (pin []byte, endpoint string) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.oraclePin, d.endpointSnapshot
}

// receiptChainWriteMu serialises the reload-and-append check so two bridges in
// one process cannot both start from the same on-disk head.
var receiptChainWriteMu sync.Mutex

// appendChainReceipt reloads the persisted tail before appending: the ledger is
// shared on disk across bridges, and a broken/unreadable chain fails closed.
func (d *decisionBridge) appendChainReceipt(rec receipt) (string, error) {
	receiptChainWriteMu.Lock()
	defer receiptChainWriteMu.Unlock()
	d.chainMu.Lock()
	defer d.chainMu.Unlock()
	// Re-probe instead of latching: the ledger is a file an operator can fix,
	// and a process-lifetime "bad" flag turned one unreadable read into an
	// audit trail that never resumed. The reload happens inside appendReceipt
	// under the same flock that guards the write, so the tail is verified once
	// per append instead of twice (the second parse was pure O(n) waste on a
	// chain that only grows).
	if d.chain == nil {
		d.chain = &receiptChain{}
	}
	return d.chain.appendReceipt(rec)
}

const (
	keyRubricVersion = "1"
	keyPolicyVersion = "1"
	keyModel         = "clef"
	keyConfRule      = "conf>=0.8+margin>=0.10"
)

// registryVersion pins the embedded decision registry. A registry change
// deterministically misses the old process-local cache; no explicit flush.
var registryVersion = func() string {
	s := sha256.Sum256(decisionItemsJSON)
	return hex.EncodeToString(s[:])[:8]
}()

// promptSetHash binds the key to the active prompt set without putting prompt
// bodies into SO state. Names are sorted; only digests cross the boundary.
// gateKeyBytes runs on every decision, including cache hits, so the digest is
// memoised by the prompts file stamp: rereading and re-hashing it there costs
// hundreds of allocations per frame.
var promptHashMu sync.Mutex
var promptHashStamp os.FileInfo
var promptHashValue string
var promptSetReads atomic.Int64 // test seam: counts prompt-file rereads

func promptSetHash() string {
	// Use the strict 0600 stamp so an unsafe shape (e.g. 0644) is never cached:
	// loadPrompts reads it as empty, and caching that digest would outlive the
	// mode restore because inode/size/mtime do not change.
	before, have := promptStamp()
	if have {
		promptHashMu.Lock()
		if promptHashStamp != nil && samePromptStamp(promptHashStamp, before) {
			v := promptHashValue
			promptHashMu.Unlock()
			return v
		}
		promptHashMu.Unlock()
	}
	promptSetReads.Add(1)
	v := computePromptSetHash()
	// Cache only when the file was stable across the read; a change in flight
	// must reach the next caller, not stay pinned to the old bytes.
	if after, ok := promptStamp(); have && ok && samePromptStamp(before, after) {
		promptHashMu.Lock()
		promptHashStamp, promptHashValue = after, v
		promptHashMu.Unlock()
	}
	return v
}

func promptFileStamp() (os.FileInfo, bool) {
	path, err := promptsPath()
	if err != nil {
		return nil, false
	}
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return nil, false
	}
	return st, true
}

func samePromptStamp(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func computePromptSetHash() string {
	ps := loadPrompts()
	names := make([]string, 0, len(ps))
	for _, p := range ps {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	h := sha256.New()
	idx := make(map[string]Prompt, len(ps))
	for _, p := range ps {
		idx[p.Name] = p
	}
	for _, name := range names {
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		s := sha256.Sum256([]byte(idx[name].Text))
		_, _ = h.Write(s[:])
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// writeField writes a fixed-order length-prefixed byte string so no two field
// sequences can collide by concatenation.
func writeField(h io.Writer, s string) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	_, _ = h.Write(n[:])
	_, _ = h.Write([]byte(s))
}

// gateKeyBytes binds a decision to a request's canonical form, capability
// config, rubric/policy versions, model, conf-rule, registry digest and prompt
// set. Volatile envelope identifiers are stripped before canonicalState.
// shortcut: polite/filler words in the state text are folded, no embedding or
// paraphrase tier; upgrade only with a measured accuracy-vs-hit sweep.
func gateKeyBytes(request []byte, cap capabilityConfig) [32]byte {
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(request))
	dec.UseNumber()
	if dec.Decode(&obj) != nil {
		obj = nil
	}
	if obj != nil {
		for _, k := range []string{"id", "jsonrpc"} {
			delete(obj, k)
		}
		foldKeyState(obj)
	}
	b, _ := json.Marshal(obj)
	h := sha256.New()
	_, _ = h.Write([]byte(canonicalGateState(string(b))))
	// B4: bind the surviving question set into the namespace. Requires stays
	// local-only (json:"-"); only its applicability-derived names are hashed.
	for _, name := range activeQuestionNames(string(b)) {
		writeField(h, name)
	}
	c, _ := json.Marshal(cap)
	writeField(h, string(c))
	writeField(h, keyRubricVersion)
	writeField(h, keyPolicyVersion)
	writeField(h, keyModel)
	writeField(h, keyConfRule)
	writeField(h, registryVersion)
	writeField(h, promptSetHash())
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// gateKey is the string wrapper kept for tests and callers that compare hex.
func gateKey(request []byte, cap capabilityConfig) string {
	k := gateKeyBytes(request, cap)
	return hex.EncodeToString(k[:])
}

// activeQuestionNames returns the ids (plus Requires names) of the questions
// that still apply to this raw request state, in stable order.
func activeQuestionNames(state string) []string {
	var names []string
	for id, it := range loadDecisionItems() {
		q := it.question()
		if !questionApplicable(q, state) {
			continue
		}
		names = append(names, id+":"+strings.Join(q.Requires, ","))
	}
	sort.Strings(names)
	return names
}

// buildSOState prepares the envelope for SO. Consent is never invented: missing
// opt-ins stay absent so buildState reads them false. User prompts are untrusted
// data and stay out of the SO state entirely; they remain in the local UI.
// A null return means the SO-bound skeleton could not be built safely; the
// caller must fail open without a POST (a rune-capped state is never truncated).
// buildSOStateDetailed keeps the typed ErrStateTruncated from capSOState so the
// decide hub can reject an over-cap envelope before any SO POST.
func buildSOStateDetailed(request string) (string, error) {
	var obj map[string]any
	if json.Unmarshal([]byte(request), &obj) != nil || obj == nil {
		obj = map[string]any{}
	}
	// Make the state gate-shaped so SO is reachable; never invent content.
	// A bare static word (ping, status, ...) is left untouched so Layer 0
	// answers it for free instead of paying for a model call. When "state" is
	// absent the prompt lives under "request" (buildState's fallback,
	// route.go:357); read it here too, or the synthesized prefix shadows it and
	// the decision is made on empty text.
	s := ""
	if v, ok := obj["state"]; ok && v != nil {
		if str, ok := v.(string); ok {
			s = str
		} else if raw, err := json.Marshal(v); err == nil {
			s = string(raw)
		}
	}
	if s == "" {
		s, _ = obj["request"].(string)
	}
	s = minimizePII(s)
	if s != "" && !isLabelShaped(s) && !staticShortCircuit(s) {
		obj["state"] = "decide: " + s
	}
	b, _ := json.Marshal(obj)
	var e stateEnvelope
	if json.Unmarshal([]byte(buildState(string(b))), &e) != nil {
		return "", nil
	}
	if s == "" && e.State != "" && e.State != "{}" && !isLabelShaped(e.State) && !staticShortCircuit(e.State) {
		obj["state"] = "decide: " + e.State
		b, _ = json.Marshal(obj)
		if json.Unmarshal([]byte(buildState(string(b))), &e) != nil {
			return "", nil
		}
	}
	// Prompt bodies never enter this state: only their ids and SHA-256 go on
	// the wire, and the whole payload is rune-capped before any POST.
	return soStateFromEnvelope(e)
}

func buildSOState(request string) string {
	state, _ := buildSOStateDetailed(request)
	return state
}

// terminalNegative are the reason-coded abstains safe to cache briefly. All
// transient/degraded/no-key/timeout states are deliberately absent so they are
// retried, not frozen into a fail-open cell.
var terminalNegative = map[string]bool{
	"so-low-conf": true, "so-no": true, "so-other": true, "registry-nonproceed": true,
}

// layer0SkipReason mirrors route's deterministic layer-0 exits so the bridge
// can return them before route's ambiguous shadow probe reaches SO. Keeping the
// probe for real decisions preserves FA5 calibration.
func layer0SkipReason(state string) string {
	var e stateEnvelope
	if json.Unmarshal([]byte(state), &e) != nil {
		return "no-state"
	}
	if !inScope(e) {
		// The frame lacks the decision capability (opt_in): name the missing
		// capability, not the JSON-RPC error code it used to be reported as.
		if !e.OptIn {
			return "layer0-opt-in"
		}
		return "layer0-scope"
	}
	f := layer0{NeedLabel: e.NeedLabel, NoScratch: e.NoScratch, Safe: e.Safe,
		Reversible: e.Reversible, CleanRename: !staleRename(e.State)}
	if !gate(f) {
		return "layer0-gate"
	}
	if staticShortCircuit(e.State) {
		return "layer0-static"
	}
	return ""
}

func skipResult(reason string) routeResult {
	r := passResult(reason, false)
	if r.Steer == "" {
		r.Steer = SteerText(reason, r.Label)
	}
	return r
}

// cacheResult projects a terminal route result into the cell the bridge stores.
func cacheResult(r routeResult) cachedDecision {
	if r.Abstained {
		label := r.Label
		if label == "" {
			label = r.LastDecision.Choice
		}
		// A terminal abstain's typed answer still crosses the cell boundary as
		// a coarse bucket, so a hit can rebuild it for toolsDecide like an admit.
		return cachedDecision{Abstain: true, Reason: r.Reason, ConfBucket: confBucket(r.LastDecision.Conf), Label: label, Steer: r.Steer}
	}
	// A hysteresis admit has no confidence bucket to rebuild its typed answer.
	// Keep the served shape so a cache hit repeats the live decision exactly.
	if r.Reason == "so-admit-hysteresis" {
		return cachedDecision{Choice: "yes", ConfBucket: r.ConfBucket, Reason: r.Reason,
			Label: r.Label, Steer: r.Steer, StrictPass: false,
			LastDecision: soDecision{Choice: r.LastDecision.Choice, Conf: r.LastDecision.Conf}}
	}
	// Label is stored verbatim, never synthesized: a hit must expose exactly
	// the label the live admit exposed. The typed choice stays in Choice.
	// Reason keeps the live admit reason; cachedResult still serves "cache-hit"
	// as the hit's route reason, but the cell no longer invents a margin.
	reason := r.Reason
	if reason == "" {
		reason = "so-admit"
	}
	return cachedDecision{Choice: "yes", ConfBucket: r.ConfBucket, Reason: reason, Label: r.Label, Steer: r.Steer,
		StrictPass: r.StrictPass}
}

// bucketConf maps the stored allowlisted bucket back to its lower bound, so a
// cache hit can return a typed answer without keeping a raw confidence in RAM.
func bucketConf(bucket string) float64 {
	switch bucket {
	case "1.0":
		return 1
	case "0.9":
		return 0.9
	case "0.8":
		return 0.8
	}
	return 0
}

// cachedResult serves a stored LLM-backed label and steer without a second SO
// POST. Only the coarse bucket crosses the cell boundary; the typed decision is
// rebuilt from it so tools on a cache hit see the same shape as on a live call.
func cachedResult(c cachedDecision) routeResult {
	if c.Abstain {
		label := c.Label
		if label == "" {
			label = c.Choice
		}
		return routeResult{Decision: decPass, Reason: c.Reason, Abstained: true, ConfBucket: c.ConfBucket, Label: label, Steer: c.Steer,
			LastDecision: soDecision{Choice: label, Conf: bucketConf(c.ConfBucket), CacheHit: true}}
	}
	last := c.Label
	if last == "" {
		last = c.Choice
	}
	reason, conf := "cache-hit", bucketConf(c.ConfBucket)
	if c.Reason == "so-admit-hysteresis" {
		reason, conf = c.Reason, c.LastDecision.Conf
	}
	return routeResult{Decision: decPin, Reason: reason, Covered: true,
		ConfBucket: c.ConfBucket, Label: c.Label, Steer: c.Steer, StrictPass: c.StrictPass,
		LastDecision: soDecision{Choice: last, Conf: conf, CacheHit: true, StrictPass: c.StrictPass}}
}

// passesKeyConfRule enforces the rule already embedded in the cache key:
// conf >= 0.8 and, when the endpoint supplies probabilities, margin >= 0.10.
func passesKeyConfRule(d soDecision) bool {
	// Written as a positive test so a NaN confidence fails closed: NaN<0.8 is
	// false, which used to let an unparseable answer into the key store.
	if !(d.Conf >= 0.8) {
		return false
	}
	return !d.MarginKnown || d.Margin >= 0.10
}

// reaskLowConfidence gives one bounded second look to a below-cut general
// decision over the same route/SO wire path, label set and cut. A different
// label or another weak answer keeps the original abstain.
// shortcut: at most one extra POST; skipped without a weak probability margin
// or when the breaker, budget or a missing Requires already suppresses SO.
// Upgrade only with a measured sweep.
func (d *decisionBridge) reaskLowConfidence(state string, first routeResult, scope ...string) routeResult {
	return d.reaskLowConfidenceWithBudget(state, first, newSOBudget(), scope...)
}

func (d *decisionBridge) reaskLowConfidenceWithBudget(state string, first routeResult, budget soBudget, scope ...string) routeResult {
	return d.reaskLowConfidenceWithBudgetSkipV2(state, first, budget, false, scope...)
}

func (d *decisionBridge) reaskLowConfidenceWithBudgetSkipV2(state string, first routeResult, budget soBudget, skipV2 bool, scope ...string) routeResult {
	if first.Reason != "so-low-conf" || first.LastDecision.Choice == "" ||
		!first.LastDecision.MarginKnown || first.LastDecision.Margin >= 0.10 {
		return first
	}
	var env stateEnvelope
	if json.Unmarshal([]byte(state), &env) != nil {
		return first
	}
	if strings.HasPrefix(strings.TrimSpace(state), "{") {
		if it, ok := decisionItemFor(env.Item); ok && !questionApplicable(it.question(), state) {
			return first
		}
	}
	var obj map[string]any
	if json.Unmarshal([]byte(state), &obj) != nil {
		return first
	}
	text, _ := obj["state"].(string)
	if text == "" {
		return first
	}
	obj["state"] = text + " recheck: same decision, exact labels, no new facts"
	tightened, err := json.Marshal(obj)
	if err != nil {
		return first
	}
	second := routeWithSessionBudgetSkipV2(string(tightened), d.pin, d.routerSessionKey(), budget, skipV2, scope...)
	if second.Decision == decPin && second.LastDecision.Choice == first.LastDecision.Choice &&
		passesKeyConfRule(second.LastDecision) {
		return second
	}
	return first
}

// checkedIdentity returns the request-scoped snapshot when a caller supplied
// one. An explicitly supplied invalid identity stays invalid and fails closed;
// only legacy callers that pass none fall back to shared fields.
func checkedIdentity(identities []sessionIdentity) (sessionIdentity, bool) {
	if len(identities) == 0 {
		return sessionIdentity{}, false
	}
	return identities[0], true
}

func (d *decisionBridge) sharedIdentity() sessionIdentity {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return sessionIdentity{keySet: d.keySet, pin: d.oraclePin,
		endpoint: d.endpointSnapshot, valid: true}
}

// cacheKey binds the request key to the engine generation and pinned oracle
// identity. A rotated or swapped-out engine never reads another engine's cell;
// generation is identity, not a TTL.
func (d *decisionBridge) cacheKey(request []byte, cap capabilityConfig, gen uint64, identities ...sessionIdentity) [32]byte {
	return d.cacheKeyFromBase(gateKeyBytes(request, cap), gen, identities...)
}

// cacheKeyFromBase binds an already-computed gate key to engine identity.
func (d *decisionBridge) cacheKeyFromBase(base [32]byte, gen uint64, identities ...sessionIdentity) [32]byte {
	if ident, ok := checkedIdentity(identities); ok {
		return cacheKeyForIdentity(base, gen, ident.pin, ident.endpoint, ident.scope)
	}
	d.mu.Lock()
	pin, endpoint := d.oraclePin, d.endpointSnapshot
	d.mu.Unlock()
	return cacheKeyForIdentity(base, gen, pin, endpoint, "")
}

func cacheKeyForIdentity(base [32]byte, gen uint64, pin []byte, endpoint, scope string) [32]byte {
	h := sha256.New()
	_, _ = h.Write(base[:])
	_ = binary.Write(h, binary.BigEndian, gen)
	_, _ = h.Write(pin)
	_, _ = h.Write([]byte(endpoint)) // a shared cache must not mix endpoints
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(scope)) // per-scope guards must not be skipped by another scope's cache hit
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// decide runs buildState + route per request, keyed by request+capability.
// No one-shot latch: a second distinct frame gets a fresh decision.
func (d *decisionBridge) decide(req []byte) routeResult {
	return d.decideWithKey(req, nil)
}

// decideItemV1 answers a local registry item without V2 candidate routing.
func (d *decisionBridge) decideItemV1(req []byte) soDecision {
	return d.decideWithKeySkipV2(req, nil, true).LastDecision
}

// decideWithKey reuses a gate key the caller already computed for this exact
// request; gateKeyBytes reads prompts from disk, so a frame-level caller must
// not pay for it twice.
func (d *decisionBridge) decideWithKey(request []byte, base *[32]byte, identities ...sessionIdentity) routeResult {
	return d.decideWithKeySkipV2(request, base, false, identities...)
}

func (d *decisionBridge) decideWithKeySkipV2(request []byte, base *[32]byte, skipV2 bool, identities ...sessionIdentity) routeResult {
	ident := d.decisionCall(request, identities).ident
	keySet := ident.keySet
	if keySet {
		d.marker.Do(func() {
			emitMetric(metric{Seq: 1, PID: os.Getpid(), Route: markerKey, Reason: "key_set"})
		})
	}
	if !keySet {
		// No credential means nothing to judge with: even enforcing relays the frame, so the route result and audit row say pass/no-key.
		if soMode() == soModeEnforcing {
			recordDecisionReason("no-key")
			return routeResult{Decision: decPass, Reason: "no-key", Covered: true, Abstained: true,
				Steer: withSteer("advisory", "configure the relay's model key, or decide locally.")}
		}
		return passResult("no-key", false)
	}
	cap := soCapability()
	state, stateErr := buildSOStateDetailed(string(request))
	if errors.Is(stateErr, ErrStateTruncated) {
		if soMode() == soModeEnforcing {
			reason := "input_truncated"
			routerAudit("gate", "reason", reason)
			return routeResult{Decision: decDeny, Reason: reason, Covered: true, Abstained: true,
				Steer: withSteer("blocked", SteerText(reason, ""))}
		}
		return passResult("input_truncated", false)
	}
	budget := newSOBudget()
	p := preflightFromState(state)
	if reason := layer0SkipReason(state); reason != "" {
		r := skipResult(reason)
		if reason == "layer0-gate" && p.Ambiguous && soMode() != soModeEnforcing {
			_ = askSOWithBudget(state, budget)
		}
		recordPreflight(p, r, d.preflight)
		routerAudit("gate", "reason", reason)
		// skip-audit is an allowlisted corpus token for a policy skip. A frame
		// that only lacks the decision capability is a pass-through, so it gets
		// the descriptive reason row alone: no corpus token, no skip receipt.
		policySkip := reason != "layer0-opt-in"
		if policySkip {
			routerAudit("gate", "reason", "skip-audit")
		}
		if strings.HasPrefix(reason, "layer0-") && policySkip {
			d.emitReceiptDetailed(r, "", "", receiptDetails{Event: "skip", Force: true, Identity: &ident})
		}
		return r
	}
	gen := d.pin.generation()
	d.syncHold(gen)
	var key [32]byte
	if base != nil {
		key = d.cacheKeyFromBase(*base, gen, identities...)
	} else {
		key = d.cacheKey(request, cap, gen, identities...)
	}
	if cached, hit := d.cache.lookupForDecision(key); hit {
		r := cachedResult(cached)
		recordPreflight(p, r, d.preflight)
		admitStats.record(r.Decision == decPin)
		return r
	}
	r := d.flight.do(key, func() routeResult {
		first := routeWithSessionBudgetSkipV2(state, d.pin, d.routerSessionKey(), budget, skipV2, ident.scope)
		result := d.reaskLowConfidenceWithBudgetSkipV2(state, first, budget, skipV2, ident.scope)
		// Store before flight removal so a late caller cannot start a second POST,
		// but never inherit an answer from a swapped-out engine generation.
		finalGen := d.pin.generation()
		if finalGen == gen {
			storeOK := result.Decision == decPin && passesKeyConfRule(result.LastDecision)
			if storeOK || (result.Abstained && terminalNegative[result.Reason]) {
				d.cache.store(key, cacheResult(result))
				if storeOK {
					d.setHold(finalGen, result.LastDecision.Conf, key)
				}
			}
		}
		return result
	})
	// Shadow only: preflight NEVER changes r. Recorded after r is final.
	recordPreflight(p, r, d.preflight)
	// FA5: an ambiguous shadow verdict is still probed in advisory mode, but
	// the probe stays in the calibration ring and never changes admission.
	if p.Ambiguous && r.LastDecision.Choice == "" && soMode() != soModeEnforcing && state != "" {
		adv := askSOWithBudget(state, budget)
		if d.preflight != nil {
			d.preflight.add("ambiguous", "so-"+adv.Choice)
		}
	}
	admitStats.record(r.Decision == decPin)
	// FA8: once this bridge has admitted, a later below-cut re-vote on the same
	// generation keeps the admit. Rotation clears the hold via syncHold.
	// shortcut: only a >0.8 admit arms the hold; a 0.80 boundary admit stays
	// reversible so conf 0.79 on a new state abstains (FA4). Upgrade: per-item
	// hysteresis thresholds from the registry.
	if r.Reason == "so-low-conf" && r.LastDecision.Conf >= 0.75 && d.pin.generation() == gen && d.holdStrongFor(gen, key) {
		// Carry the label and steer route() just derived: an admitted decision
		// that cannot say what it admitted is downstream noise. The bucket stays
		// honest too: confBucket(0.79) is "" because a sub-cut answer carries no
		// verdict, and fabricating "0.8" here made the receipt claim a
		// confidence the model never gave (metric.go:35-37).
		r = routeResult{Decision: decPin, Reason: "so-admit-hysteresis", Covered: true,
			ConfBucket: r.ConfBucket, Label: r.Label, Steer: r.Steer, LastDecision: r.LastDecision}
		// The flight stored the pre-promotion abstain. Replace it with the
		// decision this caller actually received.
		d.cache.store(key, cacheResult(r))
	}
	// FA11: reason-coded ranking trace only; no raw confidence or probabilities.
	if r.LastDecision.Choice != "" {
		t := r.LastDecision.Trace
		slog.Info("ranking_trace", "strategy", t.Strategy, "tier", t.Tier,
			"comparable", t.Comparable, "score_kind", t.ScoreKind,
			"decided_by", t.DecidedBy, "winner", t.Winner,
			"runner_up", t.RunnerUp, "reason", t.Reason)
	}
	return r
}

func (d *decisionBridge) syncHold(gen uint64) {
	d.holdMu.Lock()
	defer d.holdMu.Unlock()
	if d.holdGen != gen {
		d.holdGen, d.holdUntil, d.holdStrong = gen, time.Time{}, false
		d.holdKey = [32]byte{}
	}
}

func (d *decisionBridge) holdActive() bool {
	d.holdMu.Lock()
	defer d.holdMu.Unlock()
	return time.Now().Before(d.holdUntil)
}

// holdStrongFor reads the hold flag under holdMu and binds it to gen, so a
// syncHold that cleared the flag on a generation change cannot leak a stale
// strong hold into this generation.
func holdKeyArg(keys [][32]byte) [32]byte {
	if len(keys) > 0 {
		return keys[0]
	}
	return [32]byte{}
}

func (d *decisionBridge) holdStrongFor(gen uint64, keys ...[32]byte) bool {
	d.holdMu.Lock()
	defer d.holdMu.Unlock()
	return d.holdGen == gen && d.holdStrong && d.holdKey == holdKeyArg(keys) && time.Now().Before(d.holdUntil)
}

func (d *decisionBridge) setHold(gen uint64, conf float64, keys ...[32]byte) {
	d.holdMu.Lock()
	defer d.holdMu.Unlock()
	d.holdGen, d.holdUntil = gen, time.Now().Add(cacheTTLPositive)
	d.holdStrong = conf > 0.8
	d.holdKey = holdKeyArg(keys)
}

func permissionsFromRequest(raw []byte) []string {
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return stringListField(obj, "permissions")
}

// unwrapParams returns the params object of a JSON-RPC envelope so buildState
// sees the opt-in fields instead of the envelope's method/id keys. The method
// is injected from the decoded frame, never from client-controlled params.
func unwrapParams(raw []byte, f frame) []byte {
	if len(f.Params) > 0 {
		var env map[string]json.RawMessage
		if json.Unmarshal(raw, &env) == nil && len(env["params"]) > 0 {
			var p map[string]any
			params := []byte(env["params"])
			// UseNumber keeps integers exact: float64 collapses anything past 2^53,
			// so two different ids would re-marshal to the same gate key and
			// report a false cache hit.
			dec := json.NewDecoder(bytes.NewReader(params))
			dec.UseNumber()
			if dec.Decode(&p) == nil {
				if p == nil {
					p = map[string]any{}
				}
				p["method"] = f.Method
				if b, err := json.Marshal(p); err == nil {
					return b
				}
			}
			return params
		}
	}
	return raw
}

// decideFrame is the single decision hook: decode once, inject the trusted
// method, route in-scope frames through decide, pass everything else through
// without an SO call. Out-of-scope frames are reported, never gated.
// The one-value form is kept for existing callers; decideFrameDetailed exposes
// the typed SO answer so no second SO POST is needed for latency accounting.
func (d *decisionBridge) decideFrame(raw []byte) routeResult {
	r, _ := d.decideFrameDetailed(raw)
	return r
}

// decisionCall is the one typed input every decision wrapper normalizes to:
// the raw frame and a single resolved request-scoped identity.
type decisionCall struct {
	raw   []byte
	ident sessionIdentity
}

// decisionCall resolves the optional identity once at the trust boundary.
// An explicitly supplied invalid identity stays invalid and fails closed.
func (d *decisionBridge) decisionCall(raw []byte, identities []sessionIdentity) decisionCall {
	if ident, ok := checkedIdentity(identities); ok {
		return decisionCall{raw: raw, ident: ident}
	}
	return decisionCall{raw: raw, ident: d.sharedIdentity()}
}

// decideFrameDetailedFn is kept as any so an existing two-argument test hook
// still compiles; the production path uses the checked three-argument form.
var decideFrameDetailedFn any = (*decisionBridge).decideFrameDetailedInner

// callDecideFrameDetailed is the single typed dispatch: every wrapper funnels
// through it after resolving its identity, so legacy and checked hooks cannot
// drift into separate decision paths.
func (d *decisionBridge) callDecideFrameDetailed(raw []byte, identities []sessionIdentity) (routeResult, soDecision) {
	c := d.decisionCall(raw, identities)
	switch fn := decideFrameDetailedFn.(type) {
	case func(*decisionBridge, []byte, ...sessionIdentity) (routeResult, soDecision):
		return fn(d, c.raw, c.ident)
	case func(*decisionBridge, []byte) (routeResult, soDecision):
		return fn(d, c.raw)
	default:
		return d.decideFrameDetailedInner(c.raw, c.ident)
	}
}

func (d *decisionBridge) decideFrameDetailed(raw []byte) (routeResult, soDecision) {
	return d.callDecideFrameDetailed(raw, nil)
}

func (d *decisionBridge) decideFrameDetailedSkipV2(raw []byte) (routeResult, soDecision) {
	return d.decideFrameDetailedInnerSkipV2(raw, true)
}

func (d *decisionBridge) decideFrameDetailedChecked(raw []byte, ident sessionIdentity) (routeResult, soDecision) {
	return d.callDecideFrameDetailed(raw, []sessionIdentity{ident})
}

func safeDecideFrameDetailedChecked(d *decisionBridge, raw []byte, ident sessionIdentity) (routeResult, soDecision, bool) {
	return safeDecideFrameDetailedIdentities(d, raw, []sessionIdentity{ident})
}

func safeDecideFrameDetailedIdentities(d *decisionBridge, raw []byte, identities []sessionIdentity) (r routeResult, dec soDecision, panicked bool) {
	defer func() {
		if recover() != nil {
			panicked = true
			if soMode() == soModeEnforcing {
				r = enforcingUnavailable()
			} else {
				r = passResult("so-flight-panic", true)
			}
			dec = soDecision{}
			// The status must name what actually happened: enforcing refuses,
			// every other mode passes through.
			if soMode() == soModeEnforcing {
				routerAudit("gate", "reason", "so-flight-panic", "status", "fail-closed")
			} else {
				routerAudit("gate", "reason", "so-flight-panic", "status", "fail-open")
			}
		}
	}()
	r, dec = d.callDecideFrameDetailed(raw, identities)
	return
}

func decisionReceiptIdentity(ident *sessionIdentity, r routeResult) *sessionIdentity {
	if r.LastDecision.Identity != nil {
		return r.LastDecision.Identity
	}
	return ident
}

func (d *decisionBridge) decideFrameDetailedInner(raw []byte, identities ...sessionIdentity) (routeResult, soDecision) {
	return d.decideFrameDetailedInnerSkipV2(raw, false, identities...)
}

func (d *decisionBridge) decideFrameDetailedInnerSkipV2(raw []byte, skipV2 bool, identities ...sessionIdentity) (routeResult, soDecision) {
	// YC8 trust boundary: refuse a frame above the transport budget before any parse or SO call.
	if len(raw) > maxHTTPFrame {
		return passResult("frame-too-large", false), soDecision{}
	}
	f, err := decodeFrame(raw)
	if err != nil {
		return passResult("no-state", false), soDecision{}
	}
	m := strings.ToLower(f.Method)
	if m != "initialize" && m != "tools/call" {
		routerAudit("gate", "reason", "layer0-scope", "method", f.Method)
		return passResult("layer0-scope", false), soDecision{}
	}
	ident := d.decisionCall(raw, identities).ident
	params := unwrapParams(raw, f)
	keyHash := gateKeyBytes(params, soCapability())
	r := d.decideWithKeySkipV2(params, &keyHash, skipV2, ident)
	tool := toolName(f.Params)
	trace, span := traceSpanFor(f, "decision")
	det := receiptDetails{
		Force:     true, // every in-scope frame is chained, including local passes
		GateKey:   hex.EncodeToString(keyHash[:]),
		Item:      safeReceiptField(tool),
		Phase:     safeReceiptField(jsonStringField(f.Params, "phase")),
		Choice:    safeReceiptField(r.LastDecision.Choice),
		LatencyMS: r.LastDecision.LatencyMS,
		FrameID:   safeReceiptField(receiptFrameID(f)),
		TraceID:   trace,
		SpanID:    span,
		TS:        time.Now().UTC().Format(time.RFC3339),
		Identity:  decisionReceiptIdentity(&ident, r),
	}
	// A degraded advisory exception must be on the ledger before the caller
	// reads it; every other receipt stays off the reply path.
	// A frame this enforcing gate will steer-block (enforcingGate:1080) must
	// chain its final enforcement action, not the upstream admit: use a deny
	// copy with a bounded outcome. The returned routeResult is unchanged.
	receiptR := r
	if soMode() == soModeEnforcing && steerBlocks(r) {
		receiptR.Decision = decDeny
		det.Outcome = "steer-block"
	}
	d.emitReceiptDetailed(receiptR, f.Method, tool, det)
	if r.Router != nil {
		var env stateEnvelope
		if r.v2Envelope != nil {
			env = *r.v2Envelope
		} else {
			_ = json.Unmarshal(params, &env)
		}
		tk := ident.transportKey
		if tk == "" {
			tk = "stdio"
		}
		d.observeRouterDecision(tk, f, *r.Router, env)
	}
	return r, r.LastDecision
}

type receiptDetails struct {
	Event, GateKey, Item, Phase, Choice, Outcome, FrameID, TS string
	TraceID, SpanID                                           string
	LatencyMS                                                 int64
	Force                                                     bool // outbound receipts are recorded even for local passes
	Identity                                                  *sessionIdentity
}

func safeReceiptField(s string) string {
	if v, ok := routerSafeField(s); ok {
		return v
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])[:16]
}

func jsonStringField(raw json.RawMessage, key string) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func receiptFrameID(f frame) string {
	if len(f.ID) > 0 {
		dec := json.NewDecoder(bytes.NewReader(f.ID))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) == nil {
			switch x := v.(type) {
			case json.Number:
				return x.String()
			case string:
				if isJSONNumberText(x) || strings.HasPrefix(x, "s:") {
					return "s:" + x
				}
				return x
			}
		}
	}
	h := sha256.Sum256(f.Raw)
	return hex.EncodeToString(h[:])[:16]
}

// policyVersion labels the gate-key policy a receipt or metric was produced
// under. It is the same version keyPolicyBytes folds into every gate key, so a
// stored decision and its key can be matched without the key itself.
func policyVersion() string { return keyPolicyVersion }

// traceIDFor correlates every record of one JSON-RPC exchange. The frame id is
// the only identifier the relay preserves on both the request and its response
// (no inbound traceparent reaches a stdio MCP frame), so it is hashed instead
// of minting a random id that the response could not inherit.
func traceIDFor(f frame) string {
	h := sha256.Sum256([]byte("trace\x00" + receiptFrameID(f)))
	return hex.EncodeToString(h[:])[:32]
}

// spanIDFor names one operation inside a trace. Raw frame bytes are part of the
// digest so a retransmitted id still gets a distinct span.
func spanIDFor(trace string, f frame, event string) string {
	h := sha256.Sum256([]byte("span\x00" + trace + "\x00" + event + "\x00" + string(f.Raw)))
	return hex.EncodeToString(h[:])[:16]
}

func traceSpanFor(f frame, event string) (string, string) {
	trace := traceIDFor(f)
	return trace, spanIDFor(trace, f, event)
}

func rpcIDKey(raw json.RawMessage) string {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return "s:" + x
	case json.Number:
		return "n:" + x.String()
	}
	return ""
}

func responseIDKey(frame []byte) string {
	var env struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(frame, &env) != nil {
		return ""
	}
	return rpcIDKey(env.ID)
}

// --- V2 decision observation ------------------------------------------------

// routerSessionKey hashes the transport session id before it reaches routing.
// An empty id means no affinity; the state hash remains the fallback.
func (d *decisionBridge) routerSessionKey() string {
	if d.sessionID == "" {
		return ""
	}
	return sha256Hex([]byte(d.sessionID))
}

const (
	maxPendingRoutes = 256
	routerPendingTTL = 10 * time.Minute
)

type pendingRoute struct {
	decision RouterDecision
	envelope stateEnvelope
	schema   string
	at       time.Time
}

func routerPendingKey(transport, direction, id string) string {
	return transport + "\x00" + direction + "\x00" + id
}

// rememberToolSchema keeps the declared response schema until the matching
// response arrives, so the stdio/unix bridge enforces the same structured
// output guardrail as HTTP.
func (d *decisionBridge) rememberToolSchema(id, schema string) {
	if id == "" || schema == "" {
		return
	}
	d.pendingMu.Lock()
	defer d.pendingMu.Unlock()
	if d.pending == nil {
		d.pending = make(map[string]pendingRoute)
	}
	now := time.Now()
	d.prunePendingLocked(now)
	key := routerPendingKey("", "tool-schema", id)
	if _, ok := d.pending[key]; !ok {
		for len(d.pendingOrder) >= maxPendingRoutes {
			delete(d.pending, d.pendingOrder[0])
			d.pendingOrder = d.pendingOrder[1:]
		}
		d.pendingOrder = append(d.pendingOrder, key)
	}
	d.pending[key] = pendingRoute{schema: schema, at: now}
}

// observeRouterDecision emits the short V2 metric and remembers the request id
// so the response can be post-checked. It never changes the decision.
func (d *decisionBridge) observeRouterDecision(transportKey string, f frame, dec RouterDecision, env stateEnvelope) {
	m := routerV2MetricFields(&dec)
	m.Seq, m.PID, m.Route, m.Decision = 1, os.Getpid(), "router_v2", m.RouterV2Status
	emitMetric(m)
	routerAudit("router_v2", "status", m.RouterV2Status, "selected", m.RouterV2Selected,
		"reason", m.RouterV2Reason, "stage", m.RouterV2Stage, "policy", m.RouterV2PolicyHashPrefix)
	d.rememberPending(routerPendingKey(transportKey, "client-request", rpcIDKey(f.ID)), dec, env)
}

func (d *decisionBridge) rememberPending(key string, dec RouterDecision, env stateEnvelope) {
	if key == "" {
		return
	}
	d.pendingMu.Lock()
	defer d.pendingMu.Unlock()
	if d.pending == nil {
		d.pending = make(map[string]pendingRoute)
	}
	now := time.Now()
	d.prunePendingLocked(now)
	if _, ok := d.pending[key]; !ok {
		for len(d.pendingOrder) >= maxPendingRoutes {
			delete(d.pending, d.pendingOrder[0])
			d.pendingOrder = d.pendingOrder[1:]
		}
		d.pendingOrder = append(d.pendingOrder, key)
	}
	d.pending[key] = pendingRoute{decision: dec, envelope: env, at: now}
}

// prunePendingLocked drops entries older than routerPendingTTL. A response
// that never arrives must not pin its envelope for the process lifetime, or a
// reused request id would later consume the stale decision.
func (d *decisionBridge) prunePendingLocked(now time.Time) {
	keep := d.pendingOrder[:0]
	for _, k := range d.pendingOrder {
		if p, ok := d.pending[k]; ok && now.Sub(p.at) <= routerPendingTTL {
			keep = append(keep, k)
			continue
		}
		delete(d.pending, k)
	}
	d.pendingOrder = keep
}

func (d *decisionBridge) takePending(key string) (pendingRoute, bool) {
	if key == "" {
		return pendingRoute{}, false
	}
	d.pendingMu.Lock()
	defer d.pendingMu.Unlock()
	p, ok := d.pending[key]
	if !ok {
		return pendingRoute{}, false
	}
	delete(d.pending, key)
	for i, k := range d.pendingOrder {
		if k == key {
			d.pendingOrder = append(d.pendingOrder[:i], d.pendingOrder[i+1:]...)
			break
		}
	}
	if time.Since(p.at) > routerPendingTTL {
		return pendingRoute{}, false
	}
	return p, true
}

// routerPostCheck observes a response for the request it answers. It records
// an outcome, runs the post-check policy and chains only the V2 sidecar: the
// response itself is never rewritten.
func (d *decisionBridge) routerPostCheck(transportKey string, response []byte, elapsed time.Duration) {
	// Sessionless HTTP shares the empty transport key with stdio; observeRouterDecision
	// stores both under the stdio fallback, so post-check must resolve the same key.
	if transportKey == "" {
		transportKey = "stdio"
	}
	f, err := decodeFrame(response)
	if err != nil || f.Method != "" {
		return
	}
	p, ok := d.takePending(routerPendingKey(transportKey, "client-request", rpcIDKey(f.ID)))
	if !ok {
		return
	}
	if elapsed <= 0 {
		elapsed = time.Since(p.at)
	}
	sig := routerResponseSignal(response)
	policy := LiveRouterPolicy()
	set := CandidateSet{}
	if sig.code(policy) != "" {
		set = setForEnvelope(p.envelope)
	}
	checked := PostCheckDecisionWithSignals(policy, set, p.decision, sig, p.envelope.Signals.Codes(), p.envelope.Permissions)

	success, feedback := routerPostCheckOutcome(sig)
	RecordOutcome(RouterOutcome{
		CandidateID: p.decision.Selected,
		Success:     success,
		LatencyMS:   elapsed.Milliseconds(),
		Feedback:    feedback,
	})
	emitMetric(metric{
		Seq: 1, PID: os.Getpid(), Route: "router_v2", Reason: "post_check",
		Outcome: routerOutcomeCode(feedback), LatencyMS: elapsed.Milliseconds(),
		LatencyBucket:    latencyBucket(elapsed.Milliseconds()),
		RouterV2Reason:   routerV2Field(checked.Reason),
		RouterV2Stage:    routerV2Field(checked.Stage),
		RouterV2Selected: routerV2Field(checked.NextCandidate),
	})
	if checked.Escalated {
		_ = AppendRouterReceipt(RouterReceiptPath(), checked)
	}
}

func routerPostCheckOutcome(sig RouterPostCheckSignal) (bool, string) {
	feedback := "success"
	switch {
	case sig.ToolError:
		feedback = "tool_error"
	case sig.HostFlag != "":
		feedback = "host_flag"
	case sig.LowQuality:
		feedback = "low_quality"
	}
	return feedback == "success", feedback
}

func isJSONNumberText(s string) bool {
	if s == "" || !json.Valid([]byte(s)) {
		return false
	}
	c := s[0]
	return c == '-' || (c >= '0' && c <= '9')
}

// receiptWorthy excludes named Layer 0/static outcomes: they are answered
// locally, so chaining them as SO decisions would misrepresent the source.
func receiptWorthy(r routeResult) bool {
	if r.Passthrough || strings.HasPrefix(r.Reason, "layer0-") {
		return false
	}
	return r.Reason != "registry-local" && r.Reason != "ledger-complete"
}

// emitReceipt appends a redacted, chained receipt for one in-scope request.
// Failure to persist never changes the decision (advisory observability only).
func (d *decisionBridge) emitReceipt(r routeResult, method, tool string) {
	d.emitReceiptDetailed(r, method, tool, receiptDetails{})
}

func (d *decisionBridge) emitReceiptDetailed(r routeResult, method, tool string, det receiptDetails) {
	if !det.Force && !receiptWorthy(r) {
		return
	}
	event := det.Event
	if event == "" {
		event = "decision"
	}
	// M4: admit/deny is derived from the decision, never from the caller, so a
	// relayed pass can never be chained as a refusal.
	admit := decPass
	outcome := det.Outcome
	if outcome == "" {
		outcome = safeReceiptField(r.Reason)
	}
	if r.Decision == decPin {
		admit = "admit"
	} else if r.Decision == decDeny {
		admit = decDeny
	}
	rec := receipt{
		Event: event, Decision: r.Decision, Reason: r.Reason,
		Method: method, Tool: tool, Bucket: r.ConfBucket,
		Source: "so", GateKey: det.GateKey, Item: det.Item, Phase: det.Phase,
		Choice: det.Choice, AdmitDeny: admit, Outcome: outcome,
		LatencyMS: det.LatencyMS, FrameID: det.FrameID, TS: det.TS,
		TraceID: det.TraceID, SpanID: det.SpanID, PolicyVersion: policyVersion(),
	}
	_, endpoint := d.pinIdentity()
	if det.Identity != nil {
		endpoint = det.Identity.endpoint
	} else if r.LastDecision.Identity != nil {
		endpoint = r.LastDecision.Identity.endpoint
	}
	// N8.2: advisory degraded exceptions are time-bounded; every row is signed
	// with the persisted ledger key inside appendReceipt.
	if r.Reason == "so-degraded" {
		rec.ExpiresAt = time.Now().Add(30 * time.Minute).Unix()
	}
	if fp := healthFingerprintWithEndpoint(endpoint); fp != nil {
		rec.ItemsSHA256, _ = fp["items_sha256"].(string)
		rec.ReceiptSHA256, _ = fp["receipt_sha256"].(string)
		rec.BuildSHA, _ = fp["build_sha"].(string)
	}
	// A dropped receipt is a silent hole in the audit trail, so it gets a row
	// of its own instead of vanishing.
	if _, err := d.appendChainReceipt(rec); err != nil {
		routerAudit("receipt", "status", "dropped", "reason", "chain-unreadable")
	}
	if r.Router != nil && event != "outbound_response" {
		if err := AppendRouterReceipt(RouterReceiptPath(), *r.Router); err != nil {
			routerAudit("router-receipt", "status", "dropped", "reason", "append-failed")
		}
	}
}

func (d *decisionBridge) receiptSignature(rec receipt) string {
	return receiptSignatureWithPin(rec, d.identityPin())
}

func receiptSignatureWithPin(rec receipt, pin []byte) string {
	m := hmac.New(sha256.New, pin)
	// Every stored field is length-prefixed so a field boundary can never shift
	// and make two different receipts hash the same.
	write := func(part string) {
		_, _ = m.Write([]byte(strconv.Itoa(len(part))))
		_, _ = m.Write([]byte{':'})
		_, _ = m.Write([]byte(part))
	}
	for _, part := range []string{
		strconv.Itoa(rec.Seq), rec.Nonce, rec.Prev, rec.Event, rec.Decision,
		rec.Reason, rec.Method, rec.Tool, rec.Bucket, rec.ResponseID, rec.Source,
		rec.GateKey, rec.Item, rec.Phase, rec.Choice, rec.AdmitDeny, rec.Outcome,
		strconv.FormatInt(rec.LatencyMS, 10), rec.FrameID, rec.TS,
		strconv.FormatInt(rec.ExpiresAt, 10), rec.ItemsSHA256, rec.ReceiptSHA256,
		rec.BuildSHA, rec.PolicyVersion, rec.TraceID, rec.SpanID,
	} {
		write(part)
	}
	return hex.EncodeToString(m.Sum(nil))
}

// receiptSignatureValid recomputes the HMAC over the accountability fields, so
// a receipt whose AdmitDeny, Outcome, Item, GateKey or LatencyMS was altered
// after signing is rejected rather than trusted.
func (d *decisionBridge) receiptSignatureValid(rec receipt) bool {
	return receiptSignatureValidWithPin(rec, d.identityPin())
}

func receiptSignatureValidAt(rec receipt, pin []byte, now time.Time) bool {
	if rec.Signature == "" || len(pin) == 0 {
		return false
	}
	want := receiptSignatureWithPin(rec, pin)
	if !hmac.Equal([]byte(rec.Signature), []byte(want)) {
		return false
	}
	if rec.Reason == "so-degraded" {
		return rec.ExpiresAt > 0 && now.Unix() <= rec.ExpiresAt
	}
	return true
}

func receiptSignatureValidWithPin(rec receipt, pin []byte) bool {
	return receiptSignatureValidAt(rec, pin, time.Now())
}

// decideFull routes one request through the hub and also returns the raw SO
// answer, for callers (system1_decide) that need the label and confidence.
func (d *decisionBridge) decideFull(request []byte) (routeResult, soDecision) {
	r := d.decide(request)
	return r, r.LastDecision
}

// explicitCapability is the trust boundary: every opt-in must be present and
// true with a model-before phase. Absent fields never count as consent.
func explicitCapability(params []byte) bool {
	var m map[string]any
	if json.Unmarshal(params, &m) != nil {
		return false
	}
	for _, k := range []string{"need_label", "no_scratch", "safe", "reversible", "authority", "calibrated", "opt_in"} {
		if b, ok := m[k].(bool); !ok || !b {
			return false
		}
	}
	// N24: phase is context, not a capability. A phase-less frame must not be
	// refused in enforcing mode solely because the MCP client omitted it.
	return true
}

func toolName(params json.RawMessage) string {
	var p struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(params, &p) != nil {
		return ""
	}
	return scrubText(p.Name)
}

type rpcErrorPayload struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// rpcError is a valid JSON-RPC error response - never an HTTP 503.
func rpcError(id json.RawMessage, code int, msg string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	p := rpcErrorPayload{JSONRPC: "2.0", ID: id}
	p.Error.Code, p.Error.Message = code, msg
	b, _ := json.Marshal(p)
	return append(b, '\n')
}

// enforcingGate inspects before forwarding. Write/diff guards and a spent
// session budget block; a missing router policy still fails open. An optional
// sessionIdentity pins the calling Streamable HTTP session instead of the
// bridge-wide shared fields.
func (d *decisionBridge) enforcingGate(request []byte, identities ...sessionIdentity) ([]byte, bool) {
	return d.enforcingGateScoped("", request, identities...)
}

// enforcingGateScoped keys pending read licenses by guardKey so concurrent
// HTTP requests with the same JSON-RPC id cannot resolve each other's reads.
func (d *decisionBridge) enforcingGateScoped(guardKey string, request []byte, identities ...sessionIdentity) ([]byte, bool) {
	return d.enforcingGateLocked(guardKey, request, identities...)
}

func (d *decisionBridge) enforcingGateLocked(guardKey string, request []byte, identities ...sessionIdentity) ([]byte, bool) {
	f, err := decodeFrame(request)
	if err != nil {
		// A frame the relay cannot decode cannot be gated. decodeFrame rejects
		// duplicate keys case-insensitively and trailing data, while upstream
		// JSON parsers keep the last value, so a crafted duplicate
		// "method":"tools/call" (or one hidden inside arguments) would have been
		// forwarded unjudged and bypassed every guard below. Advisory mode stays
		// byte-for-byte relay; the HTTP transport already answers this body 400.
		if soMode() == soModeEnforcing {
			routerAudit("gate", "reason", "frame-undecodable", "status", "denied")
			return rpcError(nil, -32700, "parse error: frame not gated in enforcing mode"), true
		}
		return nil, false
	}
	m := strings.ToLower(f.Method)
	tool := toolName(f.Params)
	if m == "" {
		return nil, false
	}
	if m == "notifications/cancelled" {
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(f.Params, &p) == nil {
			d.guard.cancel(rpcIDKey(p.RequestID))
		}
	}
	// JSON-RPC 2.0 forbids replying to a notification (no id): gate it silently.
	block := func(msg string) ([]byte, bool) {
		if len(f.ID) == 0 {
			return nil, true
		}
		return rpcError(f.ID, -32001, msg), true
	}
	// E1: enforcement needs the promotion preconditions (M1 owner + SO-go >= 0.8)
	// before it can turn a decision into a refusal. The one bounded SO probe
	// carries the missing preconditions as questions, so the refusal has an
	// auditable payload.
	if m == "tools/call" && !promotionOK() {
		routerAudit("gate", "reason", "promotion-missing", "status", "denied")
		return block("blocked: promotion preconditions missing")
	}
	requestKey := guardKey
	if len(f.ID) == 0 || bytes.Equal(bytes.TrimSpace(f.ID), []byte("null")) {
		requestKey = ""
	} else if requestKey == "" {
		requestKey = rpcIDKey(f.ID)
	}
	if m != "initialize" && m != "tools/call" {
		if !d.guard.noteForward(requestKey) {
			routerAudit("writeguard", "reason", "guard-table-full")
			return block("blocked: write guard request table full")
		}
		return nil, false
	}
	if soMode() == soModeEnforcing && !explicitCapability(unwrapParams(request, f)) {
		routerAudit("gate", "reason", "cap-missing", "method", f.Method, "tool", tool)
		return block("blocked: explicit decision capability required")
	}
	// Runtime input guardrail: instruction-override text is refused before any
	// tool, write or SO call sees it. Credentials are already covered by the
	// write-argument guard, and outbound credentials are redacted by
	// PostResponseDecision. Local and deterministic unless the policy opts into
	// moderation.
	if soMode() == soModeEnforcing {
		policy := LiveRouterPolicy()
		if v := policy.GuardrailCheck(guardrailText(request)); v.Refuse {
			routerAudit("guardrail", "source", "bridge", "reason", v.Code, "tool", tool)
			return block("blocked: " + v.Steer)
		}
		if v := policy.GuardrailModeration(guardrailText(request), askSOQ); v.Refuse {
			routerAudit("guardrail", "source", "bridge", "reason", v.Code, "tool", tool)
			return block("blocked: " + v.Steer)
		}
	}
	if m == "tools/call" {
		if server, name, ok := mcpCallTarget(f.Params); ok {
			if allowed, reason := LiveRouterPolicy().MCPAllowed(server, name); !allowed {
				routerAudit("gate", "reason", reason, "mcp_server", server, "tool", name)
				return block("blocked: " + reason)
			}
		}
	}
	// Endpoint/key identity pinned at session start; drift fails closed only
	// in enforcing mode. Advisory mode never consults the pin.
	ident := d.decisionCall(request, identities).ident
	if soMode() == soModeEnforcing {
		live := snapshotSOConfig()
		liveKeySet, livePin, liveEndpoint := live.key != "", live.oracleIdentity(), live.endpoint
		if !ident.valid || ident.keySet != liveKeySet || string(ident.pin) != string(livePin) || ident.endpoint != liveEndpoint {
			routerAudit("gate", "reason", "so-unpinned-oracle", "method", f.Method)
			return block("blocked: decision unavailable (so-unpinned-oracle)")
		}
	}
	// Only a session frame that passed both trust checks starts a new budget.
	if m == "initialize" {
		routerBudgetReset()
	}
	var writePath, writeBody string
	var writeCheck bool
	if m == "tools/call" {
		args := toolArgs(f.Params)
		// The raw-args scan always runs, so metadata alongside a file body
		// (e.g. api_key next to content) cannot escape the diff-only path, and a
		// destructive shell command with no body is refused here.
		if v := argsGuardCheck(tool, args); v.Refuse {
			routerAudit("diffguard", "tool", tool, "reason", v.Code)
			return block("blocked: " + v.Steer)
		}
		if ambiguousWriteArgsForTool(tool, args) {
			routerAudit("diffguard", "tool", tool, "reason", "diff-ambiguous-args")
			return block("blocked: ambiguous write arguments")
		}
		if body, ok := writeContentForTool(tool, args); ok {
			p := argumentPath(args)
			writePath, writeBody, writeCheck = p, body, true
			// Security precheck over the text this call would add, before it lands.
			if v := diffSecurityRecheck(p, body); v.Refuse {
				routerAudit("diffguard", "tool", tool, "reason", v.Code)
				return block("blocked: " + v.Steer)
			}
		}
	}
	allowed := routerAllow(tool)
	// The audit schema has no first-class trace columns yet; id/response_id are
	// its existing correlation slots, so a row can be joined to its receipt.
	trace, span := traceSpanFor(f, "gate")
	routerAudit("gate", "method", f.Method, "tool", tool,
		"allow", strconv.FormatBool(allowed), "id", trace, "response_id", span)
	if soMode() == "enforcing" && !allowed {
		return block("blocked: tool denied by router policy")
	}
	// The V2 policy sees the same tool before the decision call. It stays a
	// no-op under the default policy, so V1 behavior is unchanged.
	if soMode() == "enforcing" && routerV2Enabled() {
		actor := permissionsFromRequest(unwrapParams(request, f))
		if ok, reason := routerV2ToolGate(tool, actor...); !ok {
			routerAudit("gate", "method", f.Method, "tool", tool, "reason", reason)
			return block("blocked: " + reason)
		}
	}
	// No SO latency charge: askSOQ keeps its own attempt counter, and charging
	// the tool-call retry budget for oracle slowness refused the next call.
	r, _, _ := safeDecideFrameDetailedChecked(d, request, ident)
	trace, span = traceSpanFor(f, "decision")
	routerAudit("decision", "method", f.Method, "decision", r.Decision, "reason", r.Reason,
		"id", trace, "response_id", span)
	// GOV-1: enforcing mode relays nothing the gate refused. Any deny - an SO
	// outage, a local guard (open breaker / full POST cap) or a decision panic -
	// is a refusal, and guessing at it from the log ring let guard denials slip
	// through. A missing key never reaches here as a deny: route() reports that
	// as a pass with nothing to judge with, so the frame relays unjudged.
	// Bad JSON and timeouts never reach here as a deny either: route() keeps them
	// a typed abstain and a fail-open pass respectively.
	if soMode() == soModeEnforcing && r.Reason == "so-budget" {
		// The budget guard refused before any POST; report the budget, not a
		// generic guard label.
		routerAudit("budget", "tool", tool, "budget", "exhausted",
			"count", strconv.Itoa(routerBudgetCap()))
		return block(budgetSteer(routerBudgetCap()))
	}
	if soMode() == soModeEnforcing && r.Decision == decDeny {
		return block("blocked: " + r.Reason)
	}
	// Enforcing only, and only when the decision is not an admit: an admitted
	// item's Steer is its own "continue" action, not a refusal to relay.
	if soMode() == "enforcing" && steerBlocks(r) {
		return block(withSteer("blocked", r.Steer))
	}
	if m == "tools/call" && r.Decision == decDeny {
		// A refusal never touched its target. Advisory mode relays it, but it
		// must not license a later write to the same path.
		return nil, false
	}
	// Only a call that passed every refusal may license a later write. Checking
	// earlier let a refused call record a path as touched.
	if m == "tools/call" {
		if len(f.ID) == 0 || bytes.Equal(bytes.TrimSpace(f.ID), []byte("null")) {
			guardKey = ""
		} else if guardKey == "" {
			guardKey = rpcIDKey(f.ID)
		}
		guard := d.guard.inspectID(guardKey, tool, toolArgs(f.Params))
		if guard.blocked {
			if guard.commit != nil {
				guard.commit()
			}
			routerAudit("writeguard", "tool", tool, "reason", guard.reason)
			return block("blocked: " + guard.reason)
		}
		// Recheck immediately before relay: the precheck snapshot may have been
		// swapped for a victim during the SO wait.
		if writeCheck {
			if v := diffSecurityCheck(writePath, oldContentOnDisk(writePath), writeBody); v.Refuse {
				if guard.commit != nil {
					guard.commit()
				}
				routerAudit("diffguard", "tool", tool, "reason", "post-decision-"+v.Code)
				return block("blocked: " + v.Steer)
			}
		}
		if !d.guard.noteForward(guardKey) {
			if guard.undo != nil {
				guard.undo()
			}
			routerAudit("writeguard", "reason", "guard-table-full")
			return block("blocked: write guard request table full")
		}
		// Spend only after the decision, any enforcing refusal and the guard
		// reservation succeeded: a refused or table-full call never spends budget.
		if _, max, spent := routerBudgetSpend(); !spent {
			d.guard.cancel(guardKey)
			if guard.undo != nil {
				guard.undo()
			}
			routerAudit("budget", "tool", tool, "budget", "exhausted",
				"count", strconv.Itoa(max))
			return block(budgetSteer(max))
		}
		if guard.commit != nil {
			guard.commit()
		}
		if soMode() == soModeEnforcing && len(f.ID) > 0 &&
			!bytes.Equal(bytes.TrimSpace(f.ID), []byte("null")) {
			if schema, ok := guardrailSchemaForArgs(toolArgs(f.Params)); ok {
				d.rememberToolSchema(rpcIDKey(f.ID), schema)
			}
		}
	} else if !d.guard.noteForward(requestKey) {
		routerAudit("writeguard", "reason", "guard-table-full")
		return block("blocked: write guard request table full")
	}
	return nil, false
}

func withSteer(base, steer string) string {
	if steer == "" {
		return base
	}
	return base + ": " + steer
}

// budgetSteer is the exhausted-budget refusal body: it names the budget, its
// refill boundary and the alternative, so the caller is never stalled blind.
func budgetSteer(max int) string {
	return withSteer("blocked", "router tool budget spent ("+strconv.Itoa(max)+
		" calls for this session); reset: send initialize for a new session or raise WALSY_ROUTER_RETRY_BUDGET; alternative: finish with what is in context")
}

// steerBlocks: an admitted decision's Steer is its own action ("continue"),
// so only a refusal that names a next step blocks the relay. Transport and
// scope failures stay fail-open: a Steer there is advice, not a verdict.
func steerBlocks(r routeResult) bool {
	return r.Decision != decPin && r.Steer != "" && !steerFailOpen[r.Reason]
}

// steerFailOpen reasons are advice, not verdicts: the decision model was
// unreachable or the request was out of scope, so the relay keeps forwarding.
var steerFailOpen = map[string]bool{
	// SO outage is advice, never an enforcing verdict: the relay continues.
	"so-degraded": true, "invalid-response": true,
	"transient": true, "permanent": true, "unknown": true,
	"no-key": true, "no-state": true, "layer0-opt-in": true, // advisory steer, never a block
	"layer0-scope": true, "layer0-gate": true, "layer0-static": true,
	"layer0-shape": true, "registry-local": true,
	"so-admit": true, "so-no": true, "so-other": true, "cache-hit": true,
	"so-low-conf": true, // low confidence is advice, never an enforcing block
	"low_margin":  true,
	"timeout":     true, // a bounded SO timeout stays fail-open, never a refusal
	"ok":          true, "ledger-complete": true,
}

// advisoryHooks record router canary decisions after forwarding and mirror a
// scrubbed copy when a mirror is configured. The mirror response is ignored.
func (d *decisionBridge) advisoryHooks(request []byte) {
	f, err := decodeFrame(request)
	if err != nil {
		return
	}
	if !explicitCapability(unwrapParams(request, f)) {
		routerAudit("gate", "mode", soMode(), "reason", "cap-missing-warning", "method", f.Method)
	}
	tool := toolName(f.Params)
	if tool == "" {
		return
	}
	// Advisory is fail-open: a guard hit is recorded only, so the default mode
	// still shows which writes enforcing mode would have refused.
	if strings.ToLower(f.Method) == "tools/call" {
		if reason, hit := d.guard.check(tool, toolArgs(f.Params)); hit {
			routerAudit("writeguard", "mode", "advisory",
				"tool", tool, "reason", guardReasonCode(reason))
		}
		// Advisory cannot block, but it must audit the same secret shapes
		// enforcing would refuse, so the default mode stays observable.
		if v := argsGuardCheck(tool, toolArgs(f.Params)); v.Refuse {
			routerAudit("diffguard", "mode", "advisory", "tool", tool, "reason", v.Code)
		}
		if ambiguousWriteArgsForTool(tool, toolArgs(f.Params)) {
			routerAudit("diffguard", "tool", tool, "reason", "diff-ambiguous-args")
		} else if body, ok := writeContentForTool(tool, toolArgs(f.Params)); ok {
			p := argumentPath(toolArgs(f.Params))
			if v := diffSecurityRecheck(p, body); v.Refuse {
				routerAudit("diffguard", "mode", "advisory", "tool", tool, "reason", v.Code)
			}
		}
	}
	allowed := routerAllow(tool)
	// Advisory is fail-open: no retry token is spent in the default path.
	routerRecord(tool, allowed)
	if mirror := routerMirrorURL(); mirror != "" && allowed {
		mirrorCanary(mirror, request)
	}
	routerAudit("canary", "method", f.Method, "tool", tool)
}

// scrubStrings applies scrubUntrustedField to every surviving string leaf.
// cleanUser removes secret-KEYed fields first; free-text values can still carry
// Bearer tokens, key=value or quoted JSON secrets, so scrub before mirroring.
func scrubStrings(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			x[k] = scrubStrings(val)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = scrubStrings(e)
		}
		return x
	case string:
		return scrubUntrustedField(x)
	default:
		return v
	}
}

// maskedRelayFrame is the observation copy of a relayed frame. The functional
// relay stays byte-for-byte; every mirrored, audited or replayed copy goes
// through this one projection so a secret cannot leak through a path that
// forgot cleanUser. Undecodable input projects to an empty object, never to the
// original bytes. The functional relay in transport_http.go and
// transport_stdio.go is deliberately not routed through here: masking request
// bytes would rewrite credentials the upstream must receive, so the transport
// lane owns whether an observation-only copy is sufficient at that boundary.
func maskedRelayFrame(frame []byte) []byte {
	var obj any
	if json.Unmarshal(frame, &obj) != nil {
		return []byte(`{}`)
	}
	b, err := json.Marshal(scrubStrings(cleanUser(obj)))
	if err != nil {
		return []byte(`{}`)
	}
	return b
}

func scrubbedMirror(request []byte) []byte { return maskedRelayFrame(request) }

const mirrorCanaryMaxInFlight = 8

var mirrorCanarySlots = make(chan struct{}, mirrorCanaryMaxInFlight)

func mirrorCanary(mirrorURL string, request []byte) {
	body := scrubbedMirror(request)
	select {
	case mirrorCanarySlots <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-mirrorCanarySlots }()
		req, err := http.NewRequest(http.MethodPost, mirrorURL, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 2 * time.Second, CheckRedirect: transportRefuseRedirect}).Do(req)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
}

// maxStdioFrame bounds one stdio frame so an unterminated or oversized frame
// cannot buffer without bound. It matches the HTTP body bound.
const maxStdioFrame = maxHTTPFrame

// errFrameTooLarge marks a frame that passed the byte cap. The frame is
// dropped; nothing is buffered and no reply is produced.
var errFrameTooLarge = errors.New("frame too large")

// readFrame reads one newline-terminated frame, capped at maxStdioFrame bytes.
// A frame past the cap is dropped with errFrameTooLarge rather than buffered.
func readFrame(br *bufio.Reader) ([]byte, error) {
	buf := make([]byte, 0, 4096)
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > maxStdioFrame {
			for err == bufio.ErrBufferFull {
				_, err = br.ReadSlice('\n')
			}
			return nil, errFrameTooLarge
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return buf, err
	}
}

// idleReadDeadline reports the per-frame read deadline for r. A stdio session
// passes *os.File, where minutes of idle are normal and EOF is the termination
// signal, so it gets no deadline: a timed-out read there leaves every later
// upstream frame unread. Sockets keep the deadline because the unix transport
// caps concurrent opens at 64 slots.
func idleReadDeadline(r io.Reader) (time.Time, bool) {
	if _, ok := r.(*os.File); ok {
		return time.Time{}, false
	}
	if !readDeadlineCapable(r) {
		return time.Time{}, false
	}
	return time.Now().Add(httpReadTimeout), true
}

// readDeadlineCapable accepts interval-capable reads: SetReadDeadline is enough
// on its own, SetDeadline remains the fallback for net.Conn-style readers.
func readDeadlineCapable(r io.Reader) bool {
	switch r.(type) {
	case interface{ SetReadDeadline(time.Time) error }, interface{ SetDeadline(time.Time) error }:
		return true
	}
	return false
}

// armReadDeadline prefers the read-only setter so arming a socket never trims
// the write side of the same connection.
func armReadDeadline(r io.Reader, d time.Time) {
	if c, ok := r.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = c.SetReadDeadline(d)
		return
	}
	if c, ok := r.(interface{ SetDeadline(time.Time) error }); ok {
		_ = c.SetDeadline(d)
	}
}

// writeDeadlineCapable is a pure capability probe: it must not arm a deadline
// where no write follows, or a queued write would inherit an enqueue-time mark.
func writeDeadlineCapable(w io.Writer) bool {
	if _, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return true
	}
	_, ok := w.(interface{ SetDeadline(time.Time) error })
	return ok
}

// armWriteDeadlineOK reports whether w can be bounded in place. Deadline-capable
// writers keep the direct-write path; unarmed writers use a bounded goroutine.
func armWriteDeadlineOK(w io.Writer, timeout time.Duration) bool {
	if !writeDeadlineCapable(w) {
		return false
	}
	if c, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok && c.SetWriteDeadline(time.Now().Add(timeout)) == nil {
		return true
	}
	if c, ok := w.(interface{ SetDeadline(time.Time) error }); ok && c.SetDeadline(time.Now().Add(timeout)) == nil {
		return true
	}
	return false
}

// interruptUpstreamReader unblocks a serverLoop that is waiting on a silent or
// half-closed child. Normal EOF still uses halfCloseWriter, so a child can flush
// its replies before the client side closes.
func interruptUpstreamReader(r io.Reader) {
	if c, ok := r.(io.Closer); ok {
		_ = c.Close()
		return
	}
	if readDeadlineCapable(r) {
		armReadDeadline(r, time.Now())
	}
}

// enqueueAdvisory blocks while the advisory queue is full instead of dropping
// the copy. A dropped copy leaves that request with no receipt and no router
// observation. The wait is bounded by the advisory SO timeout the worker runs
// under, and the worker keeps draining until the read loop closes the channel.
func enqueueAdvisory(advCh chan<- []byte, frame []byte) {
	advCh <- append([]byte(nil), frame...)
}

// bridgeStdio is the fail-safe stdio interceptor. Advisory client frames are
// forwarded byte-for-byte before any decision work; enforcing frames are
// gated first. Initialize results get the MCP marker added.
func bridgeStdio(clientIn io.Reader, clientOut io.Writer, upstreamIn io.Writer, upstreamOut io.Reader) {
	d := newDecisionBridge()
	// One goroutine owns clientOut: enforcing refusals and upstream replies
	// both go through clientReplies, so no writes interleave after an EOF
	// abandons a stdin-blocked reader.
	clientReplies := make(chan []byte, 64)
	stopWriting := make(chan struct{})
	writerDone := make(chan struct{})
	// A client that never reads blocks its first write; without a fresh write
	// deadline that frame, its slot and its fds stay pinned. writeFailed lets
	// both loops abandon the connection instead of queueing into the void.
	writeFailed := make(chan struct{})
	var writeFailedOnce sync.Once
	failWrite := func() {
		writeFailedOnce.Do(func() {
			close(writeFailed)
			interruptUpstreamReader(upstreamOut)
		})
	}
	go func() {
		defer close(writerDone)
		for {
			select {
			case resp := <-clientReplies:
				if writeBridgeReply(resp, clientOut, writeFailed, failWrite) {
					return
				}
			case <-stopWriting:
				for {
					// shortcut: no stopWriting arm here -- teardown must finish the
					// buffered refusal; the timeout bounds a writer that never returns.
					select {
					case resp := <-clientReplies:
						if writeBridgeReply(resp, clientOut, writeFailed, failWrite) {
							return
						}
					default:
						return
					}
				}
			}
		}
	}()
	abandon := make(chan struct{})
	// Advisory decision work runs on one worker off the read loop, so a slow
	// SO call never stalls the frames behind it. Enforcing gating stays inline
	// because a refusal must be answered before the frame is forwarded.
	advCh := make(chan []byte, 64)
	advDone := make(chan struct{})
	advStop := make(chan struct{})
	advHome, _ := userHomeDir()
	go func() {
		defer close(advDone)
		withGoroutineHome(advHome, func() {
			process := func(frame []byte) {
				if soMode() == "enforcing" {
					return
				}
				d.inspectClient(frame)
				d.advisoryHooks(frame)
			}
			for {
				select {
				case frame, ok := <-advCh:
					if !ok {
						return
					}
					process(frame)
				case <-advStop:
					// shortcut: drain queued advisory work before exit; caller-owned
					// stdin can keep readLoop alive, so advCh close cannot unblock us.
					for {
						select {
						case frame, ok := <-advCh:
							if !ok {
								return
							}
							process(frame)
						default:
							return
						}
					}
				}
			}
		})
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(advCh) // this goroutine is the only sender
		br := bufio.NewReader(clientIn)
	readLoop:
		for {
			select {
			case <-abandon:
				break readLoop
			case <-writeFailed:
				break readLoop
			default:
			}
			// Refresh per frame so a long-lived socket session with traffic is
			// never cut at t+30s; stdio gets no deadline at all (long idle).
			if deadline, arm := idleReadDeadline(clientIn); arm {
				armReadDeadline(clientIn, deadline)
			}
			frame, err := readFrame(br)
			if len(frame) > 0 && (err == nil || err == io.EOF) {
				relayLog("client", frame)
				enforcing := soMode() == "enforcing"
				if enforcing {
					resp, blocked := d.enforcingGate(frame)
					if blocked {
						select {
						case clientReplies <- resp:
						case <-writeFailed:
							break readLoop
						default: // queue first so an EOF abandon cannot drop it
							select {
							case clientReplies <- resp:
							case <-writeFailed:
								break readLoop
							case <-abandon:
								break readLoop
							}
						}
						if err != nil {
							break readLoop
						}
						continue
					}
				}
				// Forward first in advisory: never hold a client frame hostage.
				// A dead upstream must end this loop, not keep the slot alive.
				if err := writeUpstreamFrame(upstreamIn, frame); err != nil {
					failWrite()
					break readLoop
				}
				if !enforcing {
					enqueueAdvisory(advCh, frame)
				}
			}
			if err != nil {
				break readLoop
			}
		}
		halfCloseWriter(upstreamIn)
	}()
	br := bufio.NewReader(upstreamOut)
serverLoop:
	for {
		select {
		case <-writeFailed:
			break serverLoop
		default:
		}
		// Mirror the client read loop: a silent socket must not hold one of the
		// 64 unix-transport slots forever; a stdio session stays exempt.
		if deadline, arm := idleReadDeadline(upstreamOut); arm {
			armReadDeadline(upstreamOut, deadline)
		}
		frame, err := readFrame(br)
		if len(frame) > 0 && (err == nil || err == io.EOF) {
			relayLog("server", frame)
			enforcing := soMode() == "enforcing"
			out := d.inspectServer(frame)
			d.guard.resolveRead(responseIDKey(out), out)
			if enforcing {
				var v GuardrailVerdict
				out, v = PostResponseDecision(LiveRouterPolicy(), out)
				if v.Refuse {
					routerAudit("guardrail", "source", "bridge-response", "reason", v.Code)
				}
				if resp := d.structuredGuardrailResponse(out); resp != nil {
					out = resp
				}
			}
			// Deliver before chaining the receipt, matching the HTTP path's
			// post-flush receipt: a stalled ledger must not withhold a reply.
			// For clients without SetWriteDeadline the writer goroutine cannot
			// unblock serverLoop when it fills the queue; detect the full queue
			// and fail fast before serverLoop deadlocks.
			// Pure probe: the writer goroutine arms the deadline immediately
			// before its actual Write. Arming here would leave a stale mark.
			if writeDeadlineCapable(clientOut) {
				select {
				case clientReplies <- out:
				case <-writeFailed:
					break serverLoop
				}
			} else {
				select {
				case clientReplies <- out:
				case <-writeFailed:
					break serverLoop
				default:
					failWrite()
					break serverLoop
				}
			}
			d.inspectServerResponse(out, enforcing)
		}
		if err != nil {
			break
		}
	}
	// shortcut: a caller-owned stdin can stay open after its upstream dies.
	// Wait for a finite reader to drain; for a stream, give it one short quiet
	// window, then abandon so a chatty client cannot pin the bridge. The writer
	// goroutine owns clientOut, so an abandoned reader cannot race it.
	if _, finite := clientIn.(interface{ Len() int }); finite {
		<-done
	} else {
	waitClient:
		for {
			select {
			case <-done:
				break waitClient
			case <-writeFailed:
				break waitClient
			case <-time.After(100 * time.Millisecond):
				break waitClient
			}
		}
	}
	close(abandon)
	close(stopWriting)
	<-writerDone
	close(advStop)
	<-advDone
}

func (d *decisionBridge) inspectClient(frame []byte) {
	_ = d.decideFrame(frame)
}

// structuredGuardrailResponse validates one bridge reply against the response
// schema its request declared. A nil return means the frame is unchanged.
func (d *decisionBridge) structuredGuardrailResponse(frame []byte) []byte {
	p, ok := d.takePending(routerPendingKey("", "tool-schema", responseIDKey(frame)))
	if !ok || p.schema == "" {
		return nil
	}
	f, err := decodeFrame(frame)
	if err != nil || len(f.Result) == 0 {
		return nil
	}
	if sv := LiveRouterPolicy().GuardrailStructured(p.schema, guardrailResultText(f.Result)); sv.Refuse {
		routerAudit("guardrail", "source", "bridge-response", "reason", sv.Code)
		if len(f.ID) > 0 {
			return rpcError(f.ID, -32001, "blocked: "+sv.Steer)
		}
	}
	return nil
}

// inspectServerResponse is the outbound (server -> client) decision point.
// It never delays the reply: the gate result is chained synchronously and a
// failure to persist cannot rewrite the frame.
func (d *decisionBridge) inspectServerResponse(frame []byte, enforcing bool) {
	r := passResult("no-state", false)
	if enforcing {
		r, _ = d.decideFrameDetailed(frame)
	}
	f, _ := decodeFrame(frame)
	trace, span := traceSpanFor(f, "outbound_response")
	det := receiptDetails{Event: "outbound_response", Force: true,
		FrameID: safeReceiptField(receiptFrameID(f)),
		TraceID: trace,
		SpanID:  span,
		TS:      time.Now().UTC().Format(time.RFC3339)}
	d.emitReceiptDetailed(r, "response", "", det)
	d.routerPostCheck("stdio", frame, 0)
}

func (d *decisionBridge) inspectServer(frame []byte) []byte {
	f, err := decodeFrame(frame)
	if err != nil || !isInitializeResult(f) {
		return frame
	}
	// addRouteCapability rewrites the result payload. Round-trip the envelope
	// through encoding/json in the changed case: whitespace around the
	// "result" key must not defeat the splice. Other cases keep input bytes.
	newResult := addRouteCapability(f.Result)
	if bytes.Equal(newResult, f.Result) {
		return frame
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(frame, &env); err != nil {
		return frame
	}
	env["result"] = newResult
	out, err := json.Marshal(env)
	if err != nil {
		return frame
	}
	// readFrame keeps the trailing whitespace run; bridgeStdio writes replies
	// straight to clientOut, so dropping it would concatenate JSON-RPC frames.
	trimmed := bytes.TrimRight(frame, " \t\r\n")
	out = append(out, frame[len(trimmed):]...)
	return out
}

// halfCloseWriter signals EOF on the write side only; the upstream may still
// flush a reply on its stdout.
func halfCloseWriter(w io.Writer) {
	if c, ok := w.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
		return
	}
	if c, ok := w.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}

// writeBridgeReply writes one queued client reply. It reports whether the
// writer goroutine must stop: a failed write, a failed connection or a write
// that outlived its bound. Both the live and drain paths use this one shape.
func writeBridgeReply(resp []byte, w io.Writer, writeFailed <-chan struct{}, failWrite func()) bool {
	if armWriteDeadlineOK(w, httpReadTimeout) {
		if _, err := w.Write(resp); err != nil {
			failWrite()
			return true
		}
		return false
	}
	ch := make(chan error, 1)
	go func() {
		_, err := w.Write(resp)
		ch <- err
	}()
	select {
	case err := <-ch:
		if err != nil {
			failWrite()
			return true
		}
	case <-writeFailed:
		// shortcut: a writer without SetWriteDeadline can stay blocked
		// on caller-owned stdout; abandon it, do not join it at teardown.
		return true
	case <-time.After(httpReadTimeout):
		failWrite()
		return true
	}
	return false
}

// writeUpstreamFrame bounds a write to upstreamIn. Deadline-capable writers get
// a fresh per-write deadline; unarmed writers (e.g. io.Pipe) get a short
// goroutine-based fallback so a stalled upstream cannot pin the bridge forever.
func writeUpstreamFrame(w io.Writer, frame []byte) error {
	if armWriteDeadlineOK(w, httpReadTimeout) {
		_, err := w.Write(frame)
		return err
	}
	ch := make(chan error, 1)
	go func() {
		_, err := w.Write(frame)
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-time.After(100 * time.Millisecond):
		return errors.New("upstream write timeout")
	}
}
