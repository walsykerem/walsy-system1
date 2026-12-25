package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// setForEnvelope is the deterministic part of V2 candidate discovery. It never
// calls the network: the saved combo and the envelope's named item are enough
// to form a snapshot.
func setForEnvelope(e stateEnvelope) CandidateSet {
	items := make([]Candidate, 0, 8)
	if e.Item != "" {
		// Only a locally known item is verified. An unknown item is still an
		// observed candidate, but it is not certified by this registry.
		_, known := decisionItemFor(e.Item)
		c := Candidate{
			ID: "tool:" + e.Item, Kind: CandidateTool, Name: e.Item,
			Available: true, Verified: known, Risk: "low",
			ToolSchemaHash: schemaHashForTool(e.Item),
		}
		if pol, tool, ok := mcpPolicyForItem(e.Item); ok {
			c.Kind, c.Name, c.MCPPolicy = CandidateMCP, tool, pol
			c.ID = mcpCandidateID(*pol, tool)
			c.ToolSchemaHash = schemaHashForTool(tool)
		}
		items = append(items, c)
	}
	steps, err := loadCombo()
	if err == nil {
		providers, _, perr := loadRegistryWithOverrides()
		if perr == nil {
			for _, s := range steps {
				var p *provider
				for i := range providers {
					if providers[i].Name == s.Provider {
						p = &providers[i]
						break
					}
				}
				if p == nil || p.Base == "" {
					continue
				}
				model := comboModel(ComboStep{Name: s.Provider, Model: s.Model})
				if model == "" {
					continue
				}
				tier := "cheap"
				if providerJEVModelFor(p.Name) != "" {
					tier = "strong"
				}
				c := Candidate{
					ID: "model:" + p.Name + "/" + model, Kind: CandidateModel,
					Name: p.Name, Provider: p.Name, Model: model, Tier: tier,
					QualityTier: tier, Cost: p.Cost, Weight: s.Weight,
					RecentLatencyMS: routerRecentLatencyReadOnly(providerBreakerKey(p.Name, model)),
					Available:       !routerBreakerOpenReadOnly(providerBreakerKey(p.Name, model)),
					Verified:        true, Risk: "low",
					Capabilities: CandidateCapabilities{
						ContextTokens: p.Meta.ContextTokens,
						Modalities:    []string{"text"},
					},
					ContentSignals: append([]string{}, p.Meta.Signals...),
				}
				if p.Meta.Region != "" || p.Meta.Retention != "" || p.Meta.Tenant != "" || p.Meta.ZDR {
					c.DataPolicy = &DataPolicy{
						Region: p.Meta.Region, Retention: p.Meta.Retention,
						Tenant: p.Meta.Tenant, ZDR: p.Meta.ZDR,
					}
				}
				items = append(items, c)
			}
		}
	}
	return NewCandidateSet("envelope", items)
}

// firstMCPServerForTool returns the lexicographically first server that permits
// tool, so resolution never depends on Go's randomized map iteration order.
func firstMCPServerForTool(servers map[string]MCPPolicy, tool string) string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if servers[name].permitsTool(tool) {
			return name
		}
	}
	return ""
}

// mcpPolicyForItem enriches an "server/tool" or "server:tool" item from the
// live policy. A plain item that names a configured server is left to that
// server's own tool check; an unknown item is not guessed into MCP.
func mcpPolicyForItem(item string) (*MCPPolicy, string, bool) {
	servers := LiveRouterPolicy().MCPServers
	if len(servers) == 0 {
		return nil, "", false
	}
	server, tool := "", ""
	if i := strings.IndexAny(item, "/:"); i > 0 && i < len(item)-1 {
		server, tool = item[:i], item[i+1:]
	} else if _, ok := servers[item]; ok {
		server, tool = item, "*"
	} else if name := firstMCPServerForTool(servers, item); name != "" {
		server, tool = name, item
	}
	pol, ok := servers[server]
	if !ok && tool != "" && tool != "*" {
		if name := firstMCPServerForTool(servers, tool); name != "" {
			server = name
			pol, ok = servers[server]
		}
	}
	if !ok {
		return nil, "", false
	}
	tool = strings.TrimSpace(tool)
	pol.Server = server
	pol.AllowedTools = append([]string(nil), pol.AllowedTools...)
	pol.AllowedHosts = append([]string(nil), pol.AllowedHosts...)
	return &pol, tool, true
}

func mcpCandidateID(pol MCPPolicy, tool string) string {
	cp := pol
	cp.AllowedTools = append([]string(nil), pol.AllowedTools...)
	cp.AllowedHosts = append([]string(nil), pol.AllowedHosts...)
	sort.Strings(cp.AllowedTools)
	sort.Strings(cp.AllowedHosts)
	b, _ := json.Marshal(cp)
	sum := sha256.Sum256(b)
	return "mcp:" + pol.Server + "/" + tool + ":" + hex.EncodeToString(sum[:])
}

var routerV2Cache = NewRouterCache(256)

// memoizeRouterAsk keeps one SO answer per identical question in a request.
// The live pass, the shadow pass and a cache-hit shadow path otherwise ask the
// same question several times and pay for each one.
func memoizeRouterAsk(ask func(string, soQuestion) soDecision) func(string, soQuestion) soDecision {
	if ask == nil {
		return nil
	}
	type key struct{ state, question string }
	memo := make(map[key]soDecision)
	return func(state string, q soQuestion) soDecision {
		b, _ := json.Marshal(q)
		k := key{state: state, question: string(b)}
		if d, ok := memo[k]; ok {
			return d
		}
		d := ask(state, q)
		memo[k] = d
		return d
	}
}

// routeV2 is the rollout and shadow boundary. It decides whether V2 acts at
// all, stamps the decision with the policy version and the request trace, and
// in shadow mode records the decision without applying it.
func routeV2(state string, e stateEnvelope, set CandidateSet, policy RouterPolicy, ask func(string, soQuestion) soDecision) (routeResult, bool) {
	ask = memoizeRouterAsk(ask)
	if len(set.Items) == 0 {
		return routeResult{}, false
	}
	if !SelectRollout(policy.Rollout, routeV2RolloutKey(state, e)) {
		return routeResult{}, false
	}
	shadow := policy.Rollout.Mode == "shadow"
	traceID, spanID := newRouterTraceIDs(state, set)
	stamp := func(dec RouterDecision, p RouterPolicy) RouterDecision {
		dec.TraceID, dec.SpanID = traceID, spanID
		dec.PolicyVersion = p.Version
		dec.ExperimentID = p.Rollout.ExperimentID
		return dec
	}
	policy, ok := applyRequestOverride(policy, e.Override)
	if !ok {
		dec := stamp(RouterDecision{
			Status: RouterNoDecision, Reason: "override_conflict",
			SnapshotHash: set.SnapshotHash, ManifestHash: set.ManifestHash,
			PolicyHash: policy.Hash(), Candidates: set.IDs(),
		}, policy)
		if shadow {
			recordShadowDecision(dec)
			return routeResult{}, false
		}
		r := passResult("router-v2-override-conflict", true)
		r.Router = &dec
		return r, true
	}
	if e.Override != nil && (e.Override.Tenant != "" || e.Override.Region != "") {
		auditOverride(*e.Override)
	}
	useCache := policy.SessionAffinity == "" || policy.SessionAffinity == "none"
	sessionKey := ""
	if !useCache {
		sessionKey = routerSessionKey(e, state)
		if entry, ok := routerSessions.Get(sessionKey); ok {
			policy.Sticky = entry.Selected
		}
	}
	routerV2Cache.SetTTL(time.Duration(policy.CacheTTLSeconds) * time.Second)
	cacheKey := routerRequestCacheKey(state, e, set, policy, policy.ModelCatalogVersion,
		policy.PromptVersion, RouterCacheGeneration())
	if useCache {
		if cached, ok := routerV2Cache.Get(cacheKey); ok {
			dec := stamp(cached, policy)
			if shadow {
				dec = observeShadow(state, e, set, policy, dec, ask, stamp)
				recordShadowDecision(dec)
				return routeResult{}, false
			}
			r := passResult("router-v2-cache", true)
			r.Router = &dec
			if dec.IsSelected() {
				r = routeResult{Decision: decPin, Reason: "router-v2-selected", Covered: true,
					Label: dec.Selected, Router: &dec}
				r.Steer = "use " + dec.Selected
			}
			return r, true
		}
	}
	dec := routeV2Select(state, e, set, policy, ask)
	dec = stamp(dec, policy)
	dec.RawJEVHash = routerDecisionJEVHash(dec)
	// Never cache a no-decision (SO timeout, local fallback): it would outlive
	// the outage that produced it and keep replaying the fallback pick.
	if useCache && dec.Status != RouterNoDecision && dec.Stage != "local" && dec.Reason != "no-decision" {
		routerV2Cache.Put(cacheKey, dec)
	}
	if shadow {
		dec = observeShadow(state, e, set, policy, dec, ask, stamp)
		recordShadowDecision(dec)
		return routeResult{}, false
	}
	if dec.IsSelected() && sessionKey != "" {
		routerSessions.Put(sessionKey, SessionEntry{
			Selected:  dec.Selected,
			LastStep:  e.Method,
			ExpiresAt: routerSessionExpiry(policy, time.Now()),
		})
	}
	if dec.IsSelected() {
		r := routeResult{Decision: decPin, Reason: "router-v2-selected", Covered: true,
			Label: dec.Selected, Router: &dec}
		r.Steer = "use " + dec.Selected
		return r, true
	}
	r := passResult("router-v2-"+dec.Reason, true)
	r.Router = &dec
	return r, true
}

// routeV2Select is the pure part of V2: filter, narrow, ask and select. It has
// no cache, session or rollout side effects, so a shadow policy can reuse it.
func routeV2Select(state string, e stateEnvelope, set CandidateSet, policy RouterPolicy, ask func(string, soQuestion) soDecision) RouterDecision {
	if narrowed, ok := applyRequestOverride(policy, e.Override); !ok {
		return RouterDecision{
			Status: RouterNoDecision, Reason: "override_conflict",
			SnapshotHash: set.SnapshotHash, ManifestHash: set.ManifestHash,
			PolicyHash: policy.Hash(), Candidates: set.IDs(),
		}
	} else {
		policy = narrowed
	}
	signals := e.Signals.Codes()
	manifestHash := set.ManifestHash
	// Keep the input snapshot hash: it is the identity the cache key and receipt
	// are built from, and a filtered subset would never match it.
	snapshotHash := set.SnapshotHash
	allowed, reasons := FilterCandidatesWithSignals(set, policy, e.Permissions, signals)
	healthy, healthReasons := FilterHealthy(allowed)
	if len(healthReasons) > 0 {
		reasons = append(reasons, healthReasons...)
		sort.Strings(reasons)
	}
	allowed = healthy
	if len(allowed) == 0 {
		dec := RouterDecision{
			Status: RouterNoDecision, Reason: strings.Join(reasons, ","),
			SnapshotHash: set.SnapshotHash, ManifestHash: manifestHash,
			PolicyHash: policy.Hash(),
			Candidates: set.IDs(),
		}
		if confirm := ConfirmationCandidatesWithSignals(set, policy, e.Permissions, signals); len(confirm) > 0 {
			dec.Status = RouterNeedsConfirmation
			dec.Selected = confirm[0].ID
			dec.Reason = "confirmation_required"
			dec.Candidates = make([]string, len(confirm))
			for i, c := range confirm {
				dec.Candidates[i] = c.ID
			}
		}
		return dec
	}
	set = NewCandidateSet("filtered", allowed)
	set.ManifestHash = manifestHash
	set.SnapshotHash = snapshotHash
	if simple, _ := classifyComplexity(state, e, policy.Complexity); simple {
		allowed = narrowSimpleCandidates(allowed, state, policy)
		set = NewCandidateSet("filtered", allowed)
		set.ManifestHash = manifestHash
		set.SnapshotHash = snapshotHash
	}
	hint := routerSignalHint(e.Signals, policy.SessionSignalWindowSeconds)
	run := routerSOScore(state, hint, ask)
	dec, err := SelectWithFallback(set, policy, state, run.score)
	if run.terminal != nil {
		dec = *run.terminal
		dec.SnapshotHash = set.SnapshotHash
		dec.ManifestHash = manifestHash
		dec.PolicyHash = policy.Hash()
		dec.Candidates = set.IDs()
	} else if err != nil {
		dec = RouterDecision{Status: RouterNoDecision, Reason: "router_error",
			SnapshotHash: set.SnapshotHash, ManifestHash: manifestHash,
			PolicyHash: policy.Hash(), Candidates: set.IDs()}
	}
	return dec
}

// observeShadow keeps the real decision and adds what the shadow policy would
// have picked. A missing or broken shadow policy never changes the real one.
func observeShadow(state string, e stateEnvelope, set CandidateSet, policy RouterPolicy, dec RouterDecision, ask func(string, soQuestion) soDecision, stamp func(RouterDecision, RouterPolicy) RouterDecision) RouterDecision {
	dec.ShadowSelect = dec.Selected
	if dec.ShadowSelect == "" {
		dec.ShadowSelect = dec.JEVChoice
	}
	if policy.Rollout.ShadowPolicyPath == "" {
		return dec
	}
	shadowPolicy, err := LoadRouterPolicy(policy.Rollout.ShadowPolicyPath)
	if err != nil {
		return dec
	}
	sdec := stamp(routeV2Select(state, e, set, shadowPolicy, ask), shadowPolicy)
	if sdec.Selected != "" {
		dec.ShadowSelect = sdec.Selected
	} else if sdec.JEVChoice != "" {
		dec.ShadowSelect = sdec.JEVChoice
	}
	return dec
}

// recordShadowDecision writes the sidecar receipt and one audit row. It never
// steers or pins: the caller returns to the live path after this.
func recordShadowDecision(dec RouterDecision) {
	if path := RouterReceiptPath(); path != "" {
		if err := AppendRouterReceipt(path, dec); err != nil {
			routerAudit("router-receipt", "status", "dropped", "reason", "append-failed")
		}
	}
	kv := []string{"mode", "shadow"}
	if s := string(dec.Status); s != "" {
		kv = append(kv, "status", s)
	}
	if dec.Reason != "" {
		kv = append(kv, "reason", dec.Reason)
	}
	if dec.Stage != "" {
		kv = append(kv, "stage", dec.Stage)
	}
	if dec.Selected != "" {
		kv = append(kv, "selected", dec.Selected)
	}
	if dec.ShadowSelect != "" {
		kv = append(kv, "shadow", dec.ShadowSelect)
	}
	if dec.ExperimentID != "" {
		kv = append(kv, "experiment", dec.ExperimentID)
	}
	if dec.TraceID != "" {
		kv = append(kv, "trace_id", dec.TraceID, "span_id", dec.SpanID)
	}
	if dec.PolicyVersion > 0 {
		kv = append(kv, "policy_version", strconv.Itoa(dec.PolicyVersion))
	}
	routerAudit("router_v2", kv...)
}

// auditOverride records which request override narrowed the policy, and never
// the value that was rejected.
func auditOverride(ov requestOverride) {
	kv := []string{"reason", "applied"}
	if ov.Tenant != "" {
		kv = append(kv, "tenant", ov.Tenant)
	}
	if ov.Region != "" {
		kv = append(kv, "region", ov.Region)
	}
	routerAudit("override", kv...)
}

type routerSOScoreRun struct {
	score    func([]Candidate) map[string]float64
	terminal *RouterDecision
}

// routerSOScore asks one choice question over the group. It is the only place
// candidate labels and the signal hint reach System One.
func routerSOScore(state, hint string, ask func(string, soQuestion) soDecision) *routerSOScoreRun {
	run := &routerSOScoreRun{}
	run.score = func(group []Candidate) map[string]float64 {
		criteria := make(map[string]string, len(group))
		for _, c := range group {
			criteria[c.ID] = c.Kind.String() + " " + c.Name + hint
		}
		d := ask(state, soQuestion{
			Type:         "choice",
			Instructions: "Choose the one candidate that best completes the request. Answer only with a candidate id." + hint,
			Criteria:     criteria,
		})
		if d.TimedOut {
			run.terminal = &RouterDecision{Status: RouterNoDecision, Reason: "so-timeout", Stage: "so"}
			return nil
		}
		if d.AnswerType == "noul" {
			run.terminal = &RouterDecision{Status: RouterNeedsConfirmation, Reason: "so-noul", Stage: "so"}
			return nil
		}
		if d.Reason != "" {
			return nil
		}
		if len(d.Probabilities) > 0 {
			return d.Probabilities
		}
		if d.Choice == "" {
			return nil
		}
		return map[string]float64{d.Choice: d.Conf}
	}
	return run
}

// routerSignalHint is the only place request signals reach the decision engine:
// fixed codes plus the configured session window, never raw request text.
func routerSignalHint(s *ContentSignals, windowSeconds int) string {
	codes := s.Codes()
	if len(codes) == 0 {
		return ""
	}
	hint := " Request signals: " + strings.Join(codes, ",") + "."
	if s.Complexity != "" {
		hint += " complexity=" + s.Complexity + "."
	}
	if windowSeconds > 0 {
		hint += " Session signal window: " + strconv.Itoa(windowSeconds) + "s."
	}
	return hint
}

func routerDecisionJEVHash(d RouterDecision) string {
	b := []byte(d.Status.String() + "\x00" + d.Selected + "\x00" + d.JEVChoice + "\x00" + d.Stage)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (k CandidateKind) String() string   { return string(k) }
func (s CandidateStatus) String() string { return string(s) }
