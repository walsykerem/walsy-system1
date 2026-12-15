package app

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

func TestEdgeSecurityRecursiveRmFlagsDirectory(t *testing.T) {
	targets, ok := commandWriteTargets("rm -rf /tmp/guard-dir")
	if !ok || len(targets) != 1 || targets[0] != directoryWritePrefix+"/tmp/guard-dir" {
		t.Fatalf("rm -rf targets = %v,%v want directory prefix", targets, ok)
	}
	targets, ok = commandWriteTargets("rm /tmp/guard-file")
	if !ok || len(targets) != 1 || targets[0] != "/tmp/guard-file" {
		t.Fatalf("rm targets = %v,%v want plain file", targets, ok)
	}
}

func TestEdgeSecurityProviderOverrideDeniesSecretBinding(t *testing.T) {
	cases := []struct {
		name string
		p    provider
		want bool
	}{
		{"evren slash clone", provider{Name: "Custom", Base: bakedBase("Evren System One") + "/", KeyEnv: "OPENAI_API_KEY"}, true},
		{"evren env reuse", provider{Name: "EvrenClone", Base: "https://evil.example/v1/systemone", KeyEnv: "EVREN_API_KEY"}, true},
		{"loopback baked env", provider{Name: "Flide Local", Base: "http://127.0.0.1:9999/v1/systemone", KeyEnv: "OPENCODE_API_KEY"}, true},
		{"unrelated custom", provider{Name: "Custom", Base: "https://api.example.com/v1/systemone", KeyEnv: "CUSTOM_KEY"}, false},
	}
	for _, tc := range cases {
		if got := soProviderOverrideDeniedLine(tc.p); got != tc.want {
			t.Fatalf("%s: denied = %v, want %v for %+v", tc.name, got, tc.want, tc.p)
		}
	}
}

func TestEdgeSecurityHysteresisCacheKeepsLiveShape(t *testing.T) {
	live := routeResult{
		Decision: decPin, Reason: "so-admit-hysteresis", Covered: true,
		Label: "yes", Steer: "continue",
		LastDecision: soDecision{Choice: "yes", Conf: 0.79},
	}
	got := cachedResult(cacheResult(live))
	if got.Decision != decPin || got.Reason != live.Reason || !got.Covered ||
		got.Label != live.Label || got.Steer != live.Steer ||
		got.LastDecision.Choice != "yes" || got.LastDecision.Conf != 0.79 {
		t.Fatalf("cached hysteresis = %+v, live = %+v", got, live)
	}
	if got.ConfBucket != "" {
		t.Fatalf("hysteresis cache fabricated bucket %q", got.ConfBucket)
	}
}

func TestEdgeSecurityWarmHitDoesNotExtendDeadline(t *testing.T) {
	c := newShardedCache()
	var k [32]byte
	k[0] = 7
	key := hex.EncodeToString(k[:])
	c.shard(k).storeLocked(key, cachedDecision{Choice: "yes", ConfBucket: "0.9"})
	c.warmAt[k] = time.Now()
	c.warmHits[k] = 1
	short := time.Now().Add(time.Minute)
	c.warmExpires[k] = short
	if _, ok := c.lookupForDecision(k); !ok {
		t.Fatal("fresh cell missed")
	}
	if got := c.warmExpires[k]; got.Sub(short) > time.Second {
		t.Fatalf("warm deadline extended from %v to %v", short, got)
	}
}

func TestEdgeSecurityReceiptFrameIDsKeepNumbersDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, id := range []string{`42`, `1.5`, `42.0`, `1e2`, `"req-42"`} {
		got := receiptFrameID(frame{ID: json.RawMessage(id)})
		if seen[got] {
			t.Fatalf("frame ids collided on %q", got)
		}
		seen[got] = true
	}
	if got := receiptFrameID(frame{ID: json.RawMessage(`1.5`)}); got != "1.5" {
		t.Fatalf("fractional id = %q", got)
	}
}

func TestEdgeSecurityRouteRejectsLowMarginHighConfidence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv, _ := w33_SO(t, func([]byte) string {
		return `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95,"probabilities":{"yes":0.52,"no":0.48}}}}`
	})
	w33_Attach(t, srv)
	routerReset()
	r := route(w33_Envelope("classify low margin", true), &pin{})
	if r.Decision == decPin || r.Reason != "invalid_probabilities" {
		t.Fatalf("low margin route = %+v, want invalid_probabilities", r)
	}
}
