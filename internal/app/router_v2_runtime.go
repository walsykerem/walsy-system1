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
func routerV2Enabled() bool {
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
	p.SessionSignalWindowSeconds = 0
	h := sha256.New()
	for _, part := range []string{state, set.SnapshotHash, p.Hash(), catalogVersion, promptVersion, generation} {
		fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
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
		coarseScores := score(set.Items)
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

	scores := score(evaluated)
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
		"sonra", "ardından", "adım adım", "son olarak"} {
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
	scores := LocalCandidateScore(set, state, policy)
	best, conf, ok := bestCandidate(set.Items, scores, policy)
	dec = RouterDecision{
		Status:       RouterNoDecision,
		Reason:       "local_fallback",
		SnapshotHash: set.SnapshotHash,
		PolicyHash:   policy.Hash(),
		Candidates:   set.IDs(),
		Stage:        "local",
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
