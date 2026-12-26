package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// routerV2Enabled gates every additive V2 path. Only the exact strings "on"
// and "1" enable it, so a typo degrades to V1 instead of half-enabling V2.
var routerV2StartupLatch sync.Map

func routerV2Enabled() bool {
	path, _ := soConfigPath()
	if latched, ok := routerV2StartupLatch.Load(path); ok {
		v, _ := latched.(bool)
		return v
	}
	switch os.Getenv("WALSY_ROUTER_V2") {
	case "on", "1":
		return true
	}
	return false
}

// RouterCacheKey binds a decision to the inputs it was computed from, so a new
// snapshot or a new policy can never read a stale entry.
// RouterCacheKey keys on the state, the snapshot and the policy. The session
// signal window is excluded on purpose: it shapes the score input, not the
// identity of the decision.
func RouterCacheKey(state string, set CandidateSet, p RouterPolicy) string {
	return RouterCacheKeyVersioned(state, set, p, "", "", "")
}

// RouterCacheKeyVersioned also binds catalog, prompt and cache versions, so a
// model or prompt change cannot serve a decision computed against the old set.
func RouterCacheKeyVersioned(state string, set CandidateSet, p RouterPolicy, catalogVersion, promptVersion, generation string) string {
	return routerCacheKeyParts(state, set.SnapshotHash, p, catalogVersion, promptVersion, generation)
}

func routerCacheKeyParts(state, snapshotHash string, p RouterPolicy, catalogVersion, promptVersion, generation string, extra ...string) string {
	p.SessionSignalWindowSeconds = 0
	h := sha256.New()
	parts := []string{state, snapshotHash, p.Hash(), catalogVersion, promptVersion, generation}
	parts = append(parts, extra...)
	for _, part := range parts {
		fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// routerRequestCacheKey adds the request-scoped filters and live health state
// to the cache identity. Without them a cached decision can bypass permissions,
// content signals or an open breaker on the next request.
func routerRequestCacheKey(state string, e stateEnvelope, set CandidateSet, p RouterPolicy, catalogVersion, promptVersion, generation string) string {
	perms := append([]string(nil), e.Permissions...)
	sort.Strings(perms)
	complexity := ""
	if e.Signals != nil {
		complexity = e.Signals.Complexity
	}
	open := make([]string, 0)
	for _, c := range set.Items {
		if c.Kind == CandidateModel && c.Provider != "" && routerBreakerOpenReadOnly(providerBreakerKey(c.Provider, c.Model)) {
			open = append(open, c.ID)
		}
	}
	sort.Strings(open)
	return routerCacheKeyParts(state, set.SnapshotHash, p, catalogVersion, promptVersion, generation,
		"perms:"+strings.Join(perms, "\x1f"),
		"signals:"+strings.Join(e.Signals.Codes(), "\x1f"),
		"complexity:"+complexity,
		"open:"+strings.Join(open, "\x1f"))
}

var routerCacheGeneration atomic.Uint64

// InvalidateRouterCache retires every cached decision process-wide by moving the
// generation that cache keys are bound to.
func InvalidateRouterCache() { routerCacheGeneration.Add(1) }

func RouterCacheGeneration() string {
	return strconv.FormatUint(routerCacheGeneration.Load(), 10)
}

// RouterCache is a bounded FIFO cache of router decisions.
type RouterCache struct {
	mu       sync.Mutex
	capacity int
	ttl      time.Duration
	order    []string
	entries  map[string]routerCacheEntry
}

type routerCacheEntry struct {
	decision  RouterDecision
	expiresAt time.Time
}

func NewRouterCache(capacity int) *RouterCache {
	if capacity < 1 {
		capacity = 1
	}
	return &RouterCache{
		capacity: capacity,
		entries:  make(map[string]routerCacheEntry, capacity),
	}
}

// SetTTL sets the entry lifetime. Zero keeps entries until they are evicted.
func (c *RouterCache) SetTTL(ttl time.Duration) {
	c.mu.Lock()
	c.ttl = ttl
	c.mu.Unlock()
}

func (c *RouterCache) Get(key string) (RouterDecision, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return RouterDecision{}, false
	}
	if !e.expiresAt.IsZero() && !time.Now().Before(e.expiresAt) {
		delete(c.entries, key)
		c.dropOrder(key)
		return RouterDecision{}, false
	}
	return e.decision, true
}

func (c *RouterCache) Put(key string, d RouterDecision) {
	c.mu.Lock()
	defer c.mu.Unlock()
	expiresAt := time.Time{}
	if c.ttl > 0 {
		expiresAt = time.Now().Add(c.ttl)
	}
	if _, exists := c.entries[key]; exists {
		c.entries[key] = routerCacheEntry{decision: d, expiresAt: expiresAt}
		return
	}
	for len(c.order) >= c.capacity {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
	c.entries[key] = routerCacheEntry{decision: d, expiresAt: expiresAt}
	c.order = append(c.order, key)
}

func (c *RouterCache) dropOrder(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

// ResolveFilteredChoice keeps the decision engine's choice when policy allows
// it, otherwise downgrades to the most likely allowed candidate for manual
// review. Probabilities are read-only: renormalizing would fake a confidence
// the engine never produced.
func ResolveFilteredChoice(jevChoice string, probs map[string]float64, allowed map[string]bool) (string, string) {
	if len(allowed) == 0 {
		return "", "no_decision"
	}
	if allowed[jevChoice] {
		return jevChoice, ""
	}
	ids := make([]string, 0, len(allowed))
	for id := range allowed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	best := ""
	var bestScore float64
	for _, id := range ids {
		if best == "" || probs[id] > bestScore {
			best, bestScore = id, probs[id]
		}
	}
	return best, "manual_review"
}

// BuildRouterPlan produces a content-addressed plan. Same mode and steps give
// the same ID, so a receipt can prove which plan ran.
func BuildRouterPlan(mode PlanMode, items []Candidate) (RouterPlan, error) {
	if len(items) == 0 {
		return RouterPlan{}, errors.New("router plan: no items")
	}
	switch mode {
	case PlanSerial, PlanBatch, PlanBeam:
	default:
		return RouterPlan{}, fmt.Errorf("router plan: unknown mode %q", mode)
	}
	steps := make([]PlanStep, 0, len(items))
	ids := make([]string, 0, len(items))
	for _, c := range items {
		steps = append(steps, PlanStep{Candidate: c})
		ids = append(ids, c.ID)
	}
	b, err := json.Marshal(struct {
		Mode PlanMode `json:"mode"`
		IDs  []string `json:"ids"`
	}{Mode: mode, IDs: ids})
	if err != nil {
		return RouterPlan{}, err
	}
	sum := sha256.Sum256(b)
	return RouterPlan{ID: hex.EncodeToString(sum[:]), Mode: mode, Steps: steps}, nil
}

// RunRouterPlan executes steps through the caller's exec. The router never
// runs a step itself; it only decides order and stop conditions.
func RunRouterPlan(plan RouterPlan, policy RouterPolicy, exec func(PlanStep) (bool, error)) ([]PlanStep, error) {
	if exec == nil {
		return nil, errors.New("router plan: nil exec")
	}
	limit := len(plan.Steps)
	if plan.Mode == PlanBeam && policy.TopK < limit {
		limit = policy.TopK
		if limit < 0 {
			limit = 0
		}
	}
	steps := plan.Steps[:limit]
	done := make([]PlanStep, 0, len(steps))
	switch plan.Mode {
	case PlanBatch:
		for _, step := range steps {
			ok, err := exec(step)
			if err != nil {
				return done, err
			}
			if ok {
				done = append(done, step)
			}
		}
		return done, nil
	default: // serial and beam both stop at the first success
		for _, step := range steps {
			ok, err := exec(step)
			if err != nil {
				return done, err
			}
			done = append(done, step)
			if ok {
				break
			}
		}
		return done, nil
	}
}

// DiscoverCandidateManifest merges an offline manifest over the base snapshot.
// Discovery never mutates the base and never reaches the network, so a stale
// or hostile manifest can only add candidates, not certify them. A row is
// Verified only when its sha256 digest matches the row's own content.
func DiscoverCandidateManifest(path string, base CandidateSet) (CandidateSet, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return CandidateSet{}, err
	}
	var man struct {
		Items []Candidate `json:"items"`
	}
	if err := json.Unmarshal(b, &man); err != nil {
		return CandidateSet{}, fmt.Errorf("candidate manifest %s: %w", path, err)
	}
	merged := make([]Candidate, 0, len(man.Items)+len(base.Items))
	present := make(map[string]bool, len(man.Items))
	for _, c := range man.Items {
		if c.ID == "" {
			continue
		}
		// Available is what discovery observed. Verified needs a digest that
		// matches the row content; SignedBy alone is a label, not a key.
		c.Available = true
		c.Verified = c.Digest != "" && c.Digest == routerCandidateDigest(c)
		present[c.ID] = true
		merged = append(merged, c)
	}
	for _, c := range base.Items {
		if present[c.ID] {
			continue
		}
		merged = append(merged, c)
	}
	set := NewCandidateSet(base.ID, merged)
	set.ManifestHash = sha256Hex(b)
	return set, nil
}

// routerCandidateDigest is the digest a manifest row must carry. The trust
// flags and the claim fields are excluded, so a row cannot verify itself by
// changing Digest or SignedBy.
func routerCandidateDigest(c Candidate) string {
	c.Available = false
	c.Verified = false
	c.Digest = ""
	c.SignedBy = ""
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func bestCandidate(items []Candidate, scores map[string]float64, policies ...RouterPolicy) (Candidate, float64, bool) {
	policy := RouterPolicy{}
	if len(policies) > 0 {
		policy = policies[0]
	}
	var best Candidate
	var bestScore float64
	found := false
	for _, c := range items {
		s, ok := scores[c.ID]
		if !ok {
			continue
		}
		if !found || candidatePreferenceLess(c, s, best, bestScore, policy) {
			best, bestScore, found = c, s, true
		}
	}
	return best, bestScore, found
}

func topKByScore(items []Candidate, scores map[string]float64, k int, policies ...RouterPolicy) []Candidate {
	policy := RouterPolicy{}
	if len(policies) > 0 {
		policy = policies[0]
	}
	type scored struct {
		c Candidate
		s float64
	}
	ranked := make([]scored, 0, len(items))
	for _, c := range items {
		if s, ok := scores[c.ID]; ok {
			ranked = append(ranked, scored{c, s})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		return candidatePreferenceLess(ranked[i].c, ranked[i].s, ranked[j].c, ranked[j].s, policy)
	})
	if k <= 0 || k > len(ranked) {
		k = len(ranked)
	}
	out := make([]Candidate, 0, k)
	for _, r := range ranked[:k] {
		out = append(out, r.c)
	}
	return out
}

func candidateQualityTier(c Candidate) string {
	if c.QualityTier != "" {
		return c.QualityTier
	}
	return c.Tier
}

func routerTierRank(tier string) int {
	switch tier {
	case "strong":
		return 2
	case "cheap":
		return 1
	case "fallback":
		return 0
	}
	return -1
}

func candidateLatency(c Candidate) int64 {
	if c.RecentLatencyMS > 0 {
		return c.RecentLatencyMS
	}
	return c.LatencyMS
}

// candidatePreferenceLess owns all non-random tie-breaking. The SO score stays
// primary; objective, load balancing and finally ID only order candidates the
// decision engine rated equally, so a local preference cannot outvote it.
func candidatePreferenceLess(a Candidate, as float64, b Candidate, bs float64, policy RouterPolicy) bool {
	if as != bs {
		return as > bs
	}
	if policy.PreferredTier != "" {
		aPreferred := candidateQualityTier(a) == policy.PreferredTier
		bPreferred := candidateQualityTier(b) == policy.PreferredTier
		if aPreferred != bPreferred {
			return aPreferred
		}
	}
	switch policy.Objective {
	case "cost":
		if a.Cost != b.Cost {
			return a.Cost < b.Cost
		}
	case "latency":
		if candidateLatency(a) != candidateLatency(b) {
			return candidateLatency(a) < candidateLatency(b)
		}
	case "quality":
		if routerTierRank(candidateQualityTier(a)) != routerTierRank(candidateQualityTier(b)) {
			return routerTierRank(candidateQualityTier(a)) > routerTierRank(candidateQualityTier(b))
		}
	}
	switch policy.LoadBalance {
	case "weighted":
		if a.Weight != b.Weight {
			return a.Weight > b.Weight
		}
		if a.InFlight != b.InFlight {
			return a.InFlight < b.InFlight
		}
	case "least_busy":
		if a.InFlight != b.InFlight {
			return a.InFlight < b.InFlight
		}
	}
	// Session affinity is the last tie-break: it can only order candidates the
	// policy and the SO score already rated equally.
	if policy.Sticky != "" && a.ID != b.ID {
		if a.ID == policy.Sticky {
			return true
		}
		if b.ID == policy.Sticky {
			return false
		}
	}
	return a.ID < b.ID
}

// TwoStageSelect scores coarse-then-fine only when the snapshot is too wide for
// one stage. Below the policy cut it reports no_decision instead of guessing.
func TwoStageSelect(set CandidateSet, policy RouterPolicy, score func([]Candidate) map[string]float64) (RouterDecision, error) {
	if score == nil {
		return RouterDecision{}, errors.New("two-stage select: nil score")
	}
	decision := RouterDecision{
		Status:       RouterNoDecision,
		Candidates:   set.IDs(),
		SnapshotHash: set.SnapshotHash,
		ManifestHash: set.ManifestHash,
		PolicyHash:   policy.Hash(),
	}
	if len(set.Items) == 0 {
		decision.Reason = "no_candidates"
		return decision, nil
	}

	stage := "single"
	evaluated := set.Items
	if len(set.Items) > policy.SingleStageMaxCandidates {
		coarseScores := adjustRouterScores(score(set.Items), policy)
		if len(coarseScores) == 0 {
			decision.Reason = "empty_scores"
			return decision, nil
		}
		narrowed := topKByScore(set.Items, coarseScores, policy.TopK, policy)
		if len(narrowed) == 0 {
			decision.Reason = "empty_scores"
			return decision, nil
		}
		stage = "final"
		evaluated = narrowed
	}
	decision.Stage = stage
	decision.Candidates = candidateIDs(evaluated)

	scores := adjustRouterScores(score(evaluated), policy)
	if len(scores) == 0 {
		decision.Reason = "empty_scores"
		return decision, nil
	}
	best, conf, ok := bestCandidate(evaluated, scores, policy)
	if !ok {
		decision.Reason = "empty_scores"
		return decision, nil
	}
	decision.JEVChoice = best.ID
	decision.Confidence = conf
	if conf < policy.MinConfidence {
		decision.Reason = "below_min_confidence"
		return decision, nil
	}
	decision.Status = RouterSelected
	decision.Selected = best.ID
	return decision, nil
}

// ClassifyComplexity is the local, deterministic gate. It never selects a
// candidate: a simple request only narrows the set sent to System One.
func ClassifyComplexity(state string, e stateEnvelope) (simple, complex bool) {
	return classifyComplexity(state, e, routerDefaultComplexity)
}

func classifyComplexity(state string, e stateEnvelope, thresholds ComplexityThresholds) (simple, complex bool) {
	thresholds = normalizeComplexity(thresholds)
	text := strings.TrimSpace(e.State)
	if text == "" {
		text = strings.TrimSpace(e.Request)
	}
	if text == "" {
		text = strings.TrimSpace(state)
	}
	if text == "" {
		return false, false
	}
	lower := strings.ToLower(text)
	words := len(strings.Fields(lower))
	complex = words >= thresholds.ComplexMinWords ||
		len(e.Criteria) > 1 ||
		(len(e.State) > 0 && (!e.Safe || !e.Reversible))
	for _, marker := range []string{"then", "after that", "step by step", "multi-step", "and then",
		"sonra", "ard\u0131ndan", "ad\u0131m ad\u0131m", "son olarak"} {
		if strings.Contains(lower, marker) {
			complex = true
			break
		}
	}
	if complex {
		return false, true
	}
	simple = words > 0 && words <= thresholds.SimpleMaxWords &&
		len(e.Criteria) <= 1 && len(e.Evidence) <= 1 &&
		e.Safe && e.Reversible
	return simple, false
}

// LocalCandidateScore is the offline fallback signal set. Every input is local
// state plus the request text, so the same snapshot and state always produce
// the same map.
func LocalCandidateScore(set CandidateSet, state string, policy RouterPolicy) map[string]float64 {
	text := strings.ToLower(state)
	scores := make(map[string]float64, len(set.Items))
	for _, c := range set.Items {
		score := 0.40
		switch c.Risk {
		case "low":
			score += 0.10
		case "medium":
			score += 0.05
		}
		if c.Available {
			score += 0.05
		}
		switch c.Kind {
		case CandidateTool:
			score += 0.10
		case CandidateSkill, CandidateMCP:
			score += 0.08
		case CandidateCLI:
			score += 0.06
		case CandidateModel:
			score += 0.05
		default:
			score += 0.04
		}
		if policy.PreferredTier != "" && candidateQualityTier(c) == policy.PreferredTier {
			score += 0.15
		}
		if policy.Objective == "quality" {
			score += float64(routerTierRank(candidateQualityTier(c))) * 0.05
		}
		if strings.Contains(text, strings.ToLower(c.Kind.String())) {
			score += 0.05
		}
		matches := 0
		for _, token := range routerTokens(c.ID + " " + c.Name + " " + c.Provider + " " + c.Model) {
			if len(token) < 2 {
				continue
			}
			if strings.Contains(text, token) {
				matches++
			}
		}
		score += float64(matches) * 0.08
		if score > 0.99 {
			score = 0.99
		}
		scores[c.ID] = score
	}
	return scores
}

func routerTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// narrowSimpleCandidates keeps the set small for a simple request. It ranks
// with the local score but leaves the actual choice to System One.
func narrowSimpleCandidates(items []Candidate, state string, policy RouterPolicy) []Candidate {
	limit := normalizeComplexity(policy.Complexity).SimpleMaxCandidates
	if len(items) <= limit {
		return items
	}
	scores := LocalCandidateScore(NewCandidateSet("simple", items), state, policy)
	ranked := topKByScore(items, scores, limit, policy)
	return NewCandidateSet("simple", ranked).Items
}

// SelectWithFallback preserves System One as the quality gate. It falls back to
// the local scorer only when the remote answer is missing or empty, and marks
// that reason on the decision.
func SelectWithFallback(set CandidateSet, policy RouterPolicy, state string, score func([]Candidate) map[string]float64) (RouterDecision, error) {
	dec, err := TwoStageSelect(set, policy, score)
	if err == nil && dec.Reason != "empty_scores" {
		return dec, nil
	}
	// Keep the cause that sent us here (empty_scores, or the error) instead of
	// masking it, so the receipt can say what actually happened.
	cause := dec.Reason
	if err != nil {
		cause = err.Error()
	}
	scores := LocalCandidateScore(set, state, policy)
	best, conf, ok := bestCandidate(set.Items, scores, policy)
	dec = RouterDecision{
		Status:       RouterNoDecision,
		Reason:       "local_fallback",
		SnapshotHash: set.SnapshotHash,
		ManifestHash: set.ManifestHash,
		PolicyHash:   policy.Hash(),
		Candidates:   set.IDs(),
		Stage:        "local",
	}
	if cause != "" {
		dec.Reason += ":" + cause
	}
	if !ok {
		return dec, nil
	}
	dec.JEVChoice = best.ID
	dec.Confidence = conf
	if conf >= policy.MinConfidence {
		dec.Status = RouterSelected
		dec.Selected = best.ID
	}
	return dec, nil
}

func candidateIDs(items []Candidate) []string {
	out := make([]string, len(items))
	for i, c := range items {
		out[i] = c.ID
	}
	return out
}

// --- outcome window ---------------------------------------------------------

const routerOutcomeCapacity = 256

var routerOutcomeCodes = []string{"success", "tool_error", "low_quality", "timeout", "host_flag"}

// RouterOutcome is one host-reported result for a selected candidate.
type RouterOutcome struct {
	CandidateID string
	Success     bool
	LatencyMS   int64
	Cost        int
	Feedback    string
	At          time.Time
}

type routerOutcomeStat struct {
	attempts  int
	successes int
	latencyMS int64
}

// OutcomeTable keeps a bounded FIFO of recent outcomes and their per-candidate
// totals. Old samples fall out, so the correction follows recent behaviour.
type OutcomeTable struct {
	mu       sync.Mutex
	capacity int
	entries  []RouterOutcome
	stats    map[string]routerOutcomeStat
}

func NewOutcomeTable(capacity int) *OutcomeTable {
	if capacity <= 0 {
		capacity = routerOutcomeCapacity
	}
	return &OutcomeTable{capacity: capacity, stats: make(map[string]routerOutcomeStat)}
}

func (t *OutcomeTable) Record(o RouterOutcome) {
	if t == nil || o.CandidateID == "" {
		return
	}
	if o.At.IsZero() {
		o.At = time.Now()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stats == nil {
		t.stats = make(map[string]routerOutcomeStat)
	}
	for len(t.entries) >= t.capacity {
		old := t.entries[0]
		t.entries = t.entries[1:]
		st := t.stats[old.CandidateID]
		st.attempts--
		if old.Success {
			st.successes--
		}
		st.latencyMS -= old.LatencyMS
		if st.attempts <= 0 {
			delete(t.stats, old.CandidateID)
		} else {
			t.stats[old.CandidateID] = st
		}
	}
	t.entries = append(t.entries, o)
	st := t.stats[o.CandidateID]
	st.attempts++
	if o.Success {
		st.successes++
	}
	st.latencyMS += o.LatencyMS
	t.stats[o.CandidateID] = st
}

// Adjustment is a small deterministic quality correction. Fewer than four
// samples, or an even success rate, leaves the SO score untouched.
func (t *OutcomeTable) Adjustment(id string) float64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.stats[id]
	if st.attempts < 4 {
		return 0
	}
	adj := (float64(st.successes)/float64(st.attempts) - 0.5) * 0.1
	if adj > 0.05 {
		adj = 0.05
	}
	if adj < -0.05 {
		adj = -0.05
	}
	return adj
}

func (t *OutcomeTable) Len() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}

var routerOutcomes = NewOutcomeTable(routerOutcomeCapacity)

func RecordOutcome(o RouterOutcome) { routerOutcomes.Record(o) }

func routerOutcomeCode(s string) string {
	for _, code := range routerOutcomeCodes {
		if s == code {
			return s
		}
	}
	return ""
}

func latencyBucket(ms int64) string {
	switch {
	case ms <= 0:
		return ""
	case ms < 100:
		return "lt_100ms"
	case ms < 1000:
		return "lt_1s"
	case ms < 10000:
		return "lt_10s"
	default:
		return "gte_10s"
	}
}

func adjustRouterScores(scores map[string]float64, policy RouterPolicy) map[string]float64 {
	if !policy.AdaptiveOutcomes || len(scores) == 0 {
		return scores
	}
	out := make(map[string]float64, len(scores))
	for id, s := range scores {
		s += routerOutcomes.Adjustment(id)
		if s < 0 {
			s = 0
		}
		if s > 1 {
			s = 1
		}
		out[id] = s
	}
	return out
}

// --- session affinity -------------------------------------------------------

const (
	routerSessionCapacity   = 1024
	routerDefaultSessionTTL = 5 * time.Minute
)

// SessionEntry is the last selection for one sessions key.
type SessionEntry struct {
	Selected  string
	LastStep  string
	ExpiresAt time.Time
}

// SessionStore is a bounded, expiring map. FIFO eviction keeps memory flat.
type SessionStore struct {
	mu       sync.Mutex
	capacity int
	entries  map[string]SessionEntry
	order    []string
}

func NewSessionStore(capacity int) *SessionStore {
	if capacity <= 0 {
		capacity = routerSessionCapacity
	}
	return &SessionStore{capacity: capacity, entries: make(map[string]SessionEntry)}
}

func (s *SessionStore) Get(key string) (SessionEntry, bool) {
	if s == nil || key == "" {
		return SessionEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok {
		return SessionEntry{}, false
	}
	if !e.ExpiresAt.IsZero() && time.Now().After(e.ExpiresAt) {
		delete(s.entries, key)
		// Drop the order slot too: a stale slot would make the next Put append
		// a second copy and a later eviction pop it, deleting the live entry.
		for i, k := range s.order {
			if k == key {
				s.order = append(s.order[:i], s.order[i+1:]...)
				break
			}
		}
		return SessionEntry{}, false
	}
	return e, true
}

func (s *SessionStore) Put(key string, e SessionEntry) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[key]; !ok {
		for len(s.order) >= s.capacity {
			delete(s.entries, s.order[0])
			s.order = s.order[1:]
		}
		s.order = append(s.order, key)
	}
	s.entries[key] = e
}

func (s *SessionStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

var routerSessions = NewSessionStore(routerSessionCapacity)

// routerSessionKey hashes the explicit session id, or the state when the
// caller supplied none. A raw id or prompt never becomes a store key.
func routerSessionKey(e stateEnvelope, state string) string {
	key := e.SessionID
	if key == "" {
		key = state
	}
	if key == "" {
		return ""
	}
	return sha256Hex([]byte(key))
}

func routerSessionExpiry(policy RouterPolicy, now time.Time) time.Time {
	switch policy.SessionAffinity {
	case "ttl":
		ttl := policy.SessionTTLSeconds
		if ttl <= 0 {
			ttl = int(routerDefaultSessionTTL / time.Second)
		}
		return now.Add(time.Duration(ttl) * time.Second)
	case "sticky":
		return time.Time{}
	}
	return time.Time{}
}

// --- post-check escalation --------------------------------------------------

// RouterPostCheckSignal is what a response tells the router after delivery.
// It carries codes only; the response body is never stored.
type RouterPostCheckSignal struct {
	ToolError  bool
	LowQuality bool
	HostFlag   string
}

func (s RouterPostCheckSignal) code(policy RouterPolicy) string {
	switch {
	case s.HostFlag != "":
		return "host_flag"
	case s.ToolError && (policy.PostCheck == "score" || policy.PostCheck == "tool_verify"):
		return "tool_error"
	case s.LowQuality && policy.PostCheck == "score":
		return "low_quality"
	}
	return ""
}

// PostCheckDecision turns a post-delivery signal into a candidate hint. It
// never rewrites the response; the host decides whether to act on it.
func PostCheckDecision(policy RouterPolicy, set CandidateSet, d RouterDecision, sig RouterPostCheckSignal, actor ...[]string) RouterDecision {
	return PostCheckDecisionWithSignals(policy, set, d, sig, nil, actor...)
}

// PostCheckDecisionWithSignals also applies the request's content signal codes
// to escalation candidates, matching the initial route filters.
func PostCheckDecisionWithSignals(policy RouterPolicy, set CandidateSet, d RouterDecision, sig RouterPostCheckSignal, signals []string, actor ...[]string) RouterDecision {
	if policy.PostCheck == "" || policy.PostCheck == "none" {
		return d
	}
	code := sig.code(policy)
	if code == "" {
		return d
	}
	d.Outcome = code
	d.Reason = "post_check:" + code
	var permissions []string
	if len(actor) > 0 {
		permissions = actor[0]
	}
	if next := postCheckNextCandidate(policy, set, d, signals, permissions); next != "" && next != d.Selected {
		d.Escalated = true
		d.NextCandidate = next
	}
	return d
}

func postCheckNextCandidate(policy RouterPolicy, set CandidateSet, d RouterDecision, signals, actor []string) string {
	if len(set.Items) == 0 {
		if !routerOpaqueFallbackAllowed(policy, actor) {
			return ""
		}
		if d.Fallback != "" {
			return d.Fallback
		}
		return policy.FallbackCandidate
	}
	allowed := make([]Candidate, 0, len(set.Items))
	for _, c := range set.Items {
		if !c.Available {
			continue
		}
		check := c
		p := policy
		if len(p.RiskAllowlist) == 0 && len(p.ConfirmRisk) == 0 {
			p.RiskAllowlist = []string{check.Risk}
		}
		if ok, _ := p.PermitsWithSignals(check, actor, signals); !ok || policy.needsConfirmation(c) {
			continue
		}
		if ok, _ := policy.CandidateAllowedByObjective(c); !ok {
			continue
		}
		allowed = append(allowed, c)
	}
	allowed, _ = FilterHealthy(allowed)
	available := make(map[string]Candidate, len(allowed))
	for _, c := range allowed {
		available[c.ID] = c
	}
	if _, ok := available[d.Fallback]; ok && d.Fallback != "" {
		return d.Fallback
	}
	if _, ok := available[policy.FallbackCandidate]; ok && policy.FallbackCandidate != "" {
		return policy.FallbackCandidate
	}
	current, _ := set.ByID(d.Selected)
	curRank := routerTierRank(candidateQualityTier(current))
	best := ""
	bestRank, bestCost := -1, 0
	for _, c := range allowed {
		if c.ID == d.Selected {
			continue
		}
		rank := routerTierRank(candidateQualityTier(c))
		if policy.EscalateTier != "" && candidateQualityTier(c) == policy.EscalateTier {
			rank += 10
		}
		if rank <= curRank {
			continue
		}
		if best == "" || rank > bestRank || (rank == bestRank && c.Cost < bestCost) ||
			(rank == bestRank && c.Cost == bestCost && c.ID < best) {
			best, bestRank, bestCost = c.ID, rank, c.Cost
		}
	}
	return best
}

// routerOpaqueFallbackAllowed permits an empty-snapshot fallback only when the
// policy imposes no candidate-shape restriction that cannot be checked without
// candidate metadata.
func routerOpaqueFallbackAllowed(policy RouterPolicy, actor []string) bool {
	have := make(map[string]bool, len(actor))
	for _, a := range actor {
		have[a] = true
	}
	for _, need := range policy.RequiredPermissions {
		if !have[need] {
			return false
		}
	}
	if len(policy.RiskAllowlist) > 0 || len(policy.ConfirmRisk) > 0 ||
		len(policy.AllowedEffectScopes) > 0 || policy.MaxCost > 0 ||
		policy.MaxLatencyMS > 0 || policy.MaxCostMicros > 0 ||
		policy.MaxDeadlineMS > 0 || len(policy.MCPServers) > 0 ||
		len(policy.ContentSignals) > 0 || policy.RequiredDataPolicy != nil ||
		policy.RequireSchemaMatch || policy.RequiredSchemaHash != "" ||
		len(policy.ProviderAllowlist) > 0 {
		return false
	}
	caps := policy.RequiredCapabilities
	return caps.MinContextTokens == 0 && len(caps.Modalities) == 0 &&
		!caps.Reasoning && !caps.Tools && !caps.StructuredOutput
}

// routerResponseSignal reduces a JSON-RPC response to post-check codes.
func routerResponseSignal(resp []byte) RouterPostCheckSignal {
	var env struct {
		Error  json.RawMessage `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(resp, &env) != nil {
		return RouterPostCheckSignal{}
	}
	sig := RouterPostCheckSignal{}
	if len(env.Error) > 0 && string(env.Error) != "null" {
		sig.ToolError = true
	}
	if len(env.Result) > 0 && string(env.Result) != "null" {
		var res struct {
			IsError  bool   `json:"isError"`
			HostFlag string `json:"host_flag"`
			Meta     struct {
				HostFlag string `json:"host_flag"`
			} `json:"_meta"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(env.Result, &res) == nil {
			if res.IsError {
				sig.ToolError = true
			}
			if res.HostFlag != "" {
				sig.HostFlag = res.HostFlag
			} else if res.Meta.HostFlag != "" {
				sig.HostFlag = res.Meta.HostFlag
			}
			text := ""
			for _, c := range res.Content {
				text += c.Text
			}
			if strings.TrimSpace(text) == "" {
				sig.LowQuality = true
			}
		}
	}
	return sig
}

// --- trace ------------------------------------------------------------------

var routerTraceSeq atomic.Uint64

// newRouterTraceIDs gives one routing request a trace and span pair. The values
// are digests of a counter, the state and the snapshot, so no prompt text or
// candidate id is exposed and two requests never share a trace.
func newRouterTraceIDs(state string, set CandidateSet) (string, string) {
	seq := routerTraceSeq.Add(1)
	seed := fmt.Sprintf("trace\x00%d\x00%d\x00%s\x00%s", time.Now().UnixNano(), seq, state, set.SnapshotHash)
	sum := sha256.Sum256([]byte(seed))
	trace := hex.EncodeToString(sum[:])[:32]
	spanSum := sha256.Sum256([]byte("span\x00" + trace))
	return trace, hex.EncodeToString(spanSum[:])[:16]
}

// --- replay -----------------------------------------------------------------

// ReplayRouterDecision re-runs the staged selection from recorded scores.
// It makes no SO call, so the same set, policy and scores give the same answer.
func ReplayRouterDecision(set CandidateSet, policy RouterPolicy, scores map[string]float64) (RouterDecision, error) {
	return TwoStageSelect(set, policy, func(group []Candidate) map[string]float64 {
		out := make(map[string]float64, len(group))
		for _, c := range group {
			if s, ok := scores[c.ID]; ok {
				out[c.ID] = s
			}
		}
		return out
	})
}
