package app

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// setForEnvelope is the deterministic part of V2 candidate discovery. It never
// calls the network: the saved combo and the envelope's named item are enough
// to form a snapshot.
func setForEnvelope(e stateEnvelope) CandidateSet {
	items := make([]Candidate, 0, 8)
	if e.Item != "" {
		c := Candidate{
			ID: "tool:" + e.Item, Kind: CandidateTool, Name: e.Item,
			Available: true, Verified: true, Risk: "low",
		}
		if pol, tool, ok := mcpPolicyForItem(e.Item); ok {
			c.Kind, c.Name, c.MCPPolicy = CandidateMCP, tool, pol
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
				items = append(items, Candidate{
					ID: "model:" + p.Name + "/" + model, Kind: CandidateModel,
					Name: p.Name, Provider: p.Name, Model: model, Tier: tier,
					Available: true, Verified: true, Risk: "low",
				})
			}
		}
	}
	return NewCandidateSet("envelope", items)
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
	} else {
		for name, candidate := range servers {
			if candidate.permitsTool(item) {
				server, tool = name, item
				break
			}
		}
	}
	pol, ok := servers[server]
	if !ok {
		return nil, "", false
	}
	pol.Server = server
	pol.AllowedTools = append([]string(nil), pol.AllowedTools...)
	pol.AllowedHosts = append([]string(nil), pol.AllowedHosts...)
	return &pol, tool, true
}

var routerV2Cache = NewRouterCache(256)

func routeV2(state string, e stateEnvelope, set CandidateSet, policy RouterPolicy, ask func(string, soQuestion) soDecision) (routeResult, bool) {
	if len(set.Items) == 0 {
		return routeResult{}, false
	}
	cacheKey := RouterCacheKey(state, set, policy)
	if cached, ok := routerV2Cache.Get(cacheKey); ok {
		r := passResult("router-v2-cache", true)
		r.Router = &cached
		if cached.IsSelected() {
			r = routeResult{Decision: decPin, Reason: "router-v2-selected", Covered: true,
				Label: cached.Selected, Router: &cached}
			r.Steer = "use " + cached.Selected
		}
		return r, true
	}
	allowed, reasons := FilterCandidates(set, policy, e.Permissions)
	if len(allowed) == 0 {
		dec := RouterDecision{
			Status: RouterNoDecision, Reason: strings.Join(reasons, ","),
			SnapshotHash: set.SnapshotHash, PolicyHash: policy.Hash(),
			Candidates: set.IDs(),
		}
		if confirm := ConfirmationCandidates(set, policy, e.Permissions); len(confirm) > 0 {
			dec.Status = RouterNeedsConfirmation
			dec.Selected = confirm[0].ID
			dec.Reason = "confirmation_required"
			dec.Candidates = make([]string, len(confirm))
			for i, c := range confirm {
				dec.Candidates[i] = c.ID
			}
		}
		routerV2Cache.Put(cacheKey, dec)
		r := passResult("router-v2-filtered", true)
		r.Router = &dec
		return r, true
	}
	set = NewCandidateSet("filtered", allowed)
	score := func(group []Candidate) map[string]float64 {
		criteria := make(map[string]string, len(group))
		for _, c := range group {
			criteria[c.ID] = c.Kind.String() + " " + c.Name
		}
		d := ask(state, soQuestion{
			Type:         "choice",
			Instructions: "Choose the one candidate that best completes the request. Answer only with a candidate id.",
			Criteria:     criteria,
		})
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
	dec, err := TwoStageSelect(set, policy, score)
	if err != nil {
		dec = RouterDecision{Status: RouterNoDecision, Reason: "router_error",
			SnapshotHash: set.SnapshotHash, PolicyHash: policy.Hash(), Candidates: set.IDs()}
	}
	dec.RawJEVHash = routerRawHash(dec)
	routerV2Cache.Put(cacheKey, dec)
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

func routerRawHash(d RouterDecision) string {
	b := []byte(d.Status.String() + "\x00" + d.Selected + "\x00" + d.JEVChoice + "\x00" + d.Stage)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (k CandidateKind) String() string   { return string(k) }
func (s CandidateStatus) String() string { return string(s) }
