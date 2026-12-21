package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"runtime/debug"
	"sync"
)

// buildInfoValue reads one stamped build setting. It returns empty when the
// binary was built without VCS stamping (for example, go test).
func buildInfoValue(key string) string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == key {
			return s.Value
		}
	}
	return ""
}

// healthSink is the consumer-side observability surface: coarse -32001 denial
// counts and the last degraded/no-answer reason. No prompts, labels or keys.
var healthSink = struct {
	mu           sync.Mutex
	denials      map[string]int
	decisionNote string
	degraded     bool
}{denials: map[string]int{}}

// soBreakerWasOpen latches that the SO breaker has been observed open, so a
// degraded note clears on its close instead of on any closed read. Guarded by
// healthSink.mu.
var soBreakerWasOpen bool

func recordDenial(reason string) {
	healthSink.mu.Lock()
	defer healthSink.mu.Unlock()
	if reason == "" {
		reason = "denied"
	}
	healthSink.denials[reason]++
}

func recordDecisionReason(reason string) {
	if reason != "so-degraded" && reason != "so-noul" {
		return
	}
	healthSink.mu.Lock()
	defer healthSink.mu.Unlock()
	healthSink.decisionNote = reason
	healthSink.degraded = true
}

var healthBuildSHA = buildInfoValue("vcs.revision")

// decisionItemsDigest is the static registry digest. decisionItemsJSON is
// embedded, so the value is derived once at init instead of per receipt.
var decisionItemsDigest = sha256.Sum256(decisionItemsJSON)

// healthFingerprint is the reproducible provenance surface. It never carries
// a key, raw prompt text, raw confidence or full endpoint credentials.
func healthFingerprint() map[string]any {
	soConfigMu.RLock()
	endpoint := soEndpoint
	soConfigMu.RUnlock()
	return healthFingerprintWithEndpoint(endpoint)
}

// healthFingerprintWithEndpoint lets async receipt writers use an endpoint
// captured at bridge construction instead of racing cleanup of the global.
func healthFingerprintWithEndpoint(endpoint string) map[string]any {
	items := decisionItemsDigest
	h := sha256.New()
	_, _ = h.Write(decisionItemsJSON)
	for _, p := range loadPrompts() {
		_, _ = fmt.Fprintf(h, "%d:%s%d:%s", len(p.Name), p.Name, len(p.Text), p.Text)
	}
	_, _ = h.Write([]byte(healthBuildSHA))
	host := ""
	if u, err := url.Parse(endpoint); err == nil {
		host = u.Host
	}
	admit := admitStats.snapshot()
	soBreakerOpen := routerBreakerOpenReadOnly("systemone")
	breakers := breakerSnapshotReadOnly()
	healthSink.mu.Lock()
	denials := make(map[string]int, len(healthSink.denials))
	totalDenials := 0
	for reason, n := range healthSink.denials {
		denials[reason] = n
		totalDenials += n
	}
	// A degraded note is history; it clears once the breaker that justified it
	// has actually been open and then closed. A note recorded without a trip
	// (single SO failure below threshold) stays until the breaker cycles.
	if soBreakerOpen {
		soBreakerWasOpen = true
	} else if soBreakerWasOpen {
		healthSink.degraded = false
		soBreakerWasOpen = false
	}
	decisionNote := healthSink.decisionNote
	degraded := healthSink.degraded
	healthSink.mu.Unlock()
	healthState := "ok"
	if soBreakerOpen || degraded {
		healthState = "degraded"
	} else if totalDenials > 0 {
		healthState = "denying"
	}
	providers, combo, mcpUpstream := breakerSlots(breakers)

	return map[string]any{
		"ok":               healthState != "degraded",
		"build_sha":        healthBuildSHA,
		"vcs_modified":     buildInfoValue("vcs.modified") == "true",
		"items_sha256":     hex.EncodeToString(items[:]),
		"receipt_sha256":   hex.EncodeToString(h.Sum(nil)),
		"so_mode":          soMode(),
		"so_endpoint_host": host,
		"decisions":        admit.N,
		"admit_counts": map[string]any{
			"n": admit.N, "admits": admit.Admits, "blocked": admit.Blocked, "reasons": admit.Reasons,
		},
		"health_state":         healthState,
		"last_decision_reason": decisionNote,
		"denials": map[string]any{
			"total": totalDenials, "reasons": denials,
		},
		"so_health": map[string]any{
			"breaker_open": soBreakerOpen,
			"state":        healthState,
			"breakers":     breakers,
			"providers":    providers,
			"combo":        combo,
			"mcp_upstream": mcpUpstream,
		},
		"degraded": healthState == "degraded",
		"release_aliases": []string{
			"walsy-system1", "systemone", "system one", "Smart Router (System One)",
		},
		"release": map[string]any{
			"version": "v0.5.109",
			"pr": map[string]any{
				"number":       4975,
				"merged_at":    nil,
				"code_present": true,
			},
		},
	}
}

// breakerSlots groups the breaker snapshot into the upstream classes the health
// surface reports. Configured providers and combo steps appear even before
// their first call (closed); leftover keys are MCP upstream tool breakers.
func breakerSlots(open map[string]bool) (providers, combo, mcpUpstream map[string]bool) {
	providers = make(map[string]bool)
	if reg, err := loadRegistry(); err == nil {
		for _, p := range reg {
			providers[p.Name] = open[p.Name]
		}
	}
	combo = make(map[string]bool)
	if steps, err := loadCombo(); err == nil {
		for _, s := range steps {
			name := s.Provider
			if s.Model != "" {
				name += "/" + s.Model
			}
			combo[name] = open[name]
		}
	}
	mcpUpstream = make(map[string]bool)
	for name, isOpen := range open {
		if name == "systemone" {
			continue
		}
		if _, ok := providers[name]; ok {
			continue
		}
		if _, ok := combo[name]; ok {
			continue
		}
		mcpUpstream[name] = isOpen
	}
	return providers, combo, mcpUpstream
}
