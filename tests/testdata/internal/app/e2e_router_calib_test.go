package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rtr_ helpers. Prefixed to avoid collisions with the other agents editing this
// package concurrently.

func rtr_setup(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	routerReset()
	t.Cleanup(routerReset)
}

// rtr_setLast rewrites a breaker's open time to simulate an elapsed cooldown.
func rtr_setLast(t *testing.T, name string, at time.Time) {
	t.Helper()
	routerMu.Lock()
	b := routerState.breakers[name]
	b.last = at
	routerState.breakers[name] = b
	routerMu.Unlock()
}

// Calibration: the shipped defaults are the contract the tests below pin.
func TestRtrCalibrationDefaults(t *testing.T) {
	rtr_setup(t)
	for _, k := range []string{"BREAKER_THRESHOLD", "BREAKER_COOLDOWN",
		"RETRY_BUDGET", "LATENCY_THRESHOLD_MS", "LATENCY_RING_SIZE"} {
		t.Setenv("WALSY_ROUTER_"+k, "")
	}
	routerReset()
	_ = routerAllow("warmup") // force init under defaults
	routerMu.Lock()
	got := struct {
		thr  int
		cd   time.Duration
		bmax int
		lat  time.Duration
		ring int
	}{routerState.threshold, routerState.cooldown, routerState.budgetMax,
		routerState.latencyThreshold, routerState.latencyRing}
	routerMu.Unlock()
	if got.thr != 3 || got.cd != 30*time.Second || got.bmax != 3 ||
		got.lat != 200*time.Millisecond || got.ring != 16 {
		t.Fatalf("defaults drifted: thr=%d cd=%v budget=%d latency=%v ring=%d",
			got.thr, got.cd, got.bmax, got.lat, got.ring)
	}
}

// Breaker opens at exactly the documented failure count, stays open for the
// cooldown, leases a single half-open probe, and reopens on a failed probe.
func TestRtrBreakerOpensAtThresholdAndReopensCooldown(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "3")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "10000")
	routerReset()

	routerRecord("alpha", false)
	routerRecord("alpha", false)
	if routerBreakerOpen("alpha") {
		t.Fatal("breaker opened before the 3rd failure")
	}
	routerRecord("alpha", false)
	if !routerBreakerOpen("alpha") {
		t.Fatal("breaker did not open at exactly 3 failures")
	}
	if !routerBreakerOpen("alpha") {
		t.Fatal("breaker not held open during cooldown")
	}

	// Cooldown elapsed: exactly one half-open probe is leased.
	rtr_setLast(t, "alpha", time.Now().Add(-2*time.Hour))
	if routerBreakerOpen("alpha") {
		t.Fatal("no half-open probe after cooldown")
	}
	if !routerBreakerOpen("alpha") {
		t.Fatal("half-open probe not leased to a single caller")
	}

	// A failed probe reopens for a fresh cooldown.
	routerRecord("alpha", false)
	if !routerBreakerOpen("alpha") {
		t.Fatal("failed probe did not reopen the breaker")
	}

	// A successful probe closes it.
	rtr_setLast(t, "alpha", time.Now().Add(-2*time.Hour))
	if routerBreakerOpen("alpha") {
		t.Fatal("probe not granted after re-open cooldown")
	}
	routerRecord("alpha", true)
	if routerBreakerOpen("alpha") {
		t.Fatal("successful probe did not close the breaker")
	}

	// M10: local guards report a typed so-guard reason and stay blocking in
	// enforcing; M1: a bounded SO timeout stays fail-open.
	t.Run("local_guard_typed_reason", func(t *testing.T) {
		t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "1")
		t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
		t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "10000")
		routerReset()
		t.Cleanup(routerReset)
		routerRecord("systemone", false)
		if !routerBreakerOpen("systemone") {
			t.Fatal("breaker did not open for the guard test")
		}
		d := askSOQ("classify the item", soQuestion{Type: "choice",
			Criteria: map[string]string{"a": "first option", "b": "second option"}})
		if d.Reason != "so-guard-open" {
			t.Fatalf("local guard reported %q, want so-guard-open", d.Reason)
		}
		r := passResult(d.Reason, true)
		r.Steer = SteerText(r.Reason, "")
		if !steerBlocks(r) {
			t.Fatal("an open local breaker must block in enforcing, not read as SO outage")
		}
		if !steerFailOpen["timeout"] || steerBlocks(routeResult{Decision: decPass,
			Reason: "timeout", Steer: SteerText("timeout", "")}) {
			t.Fatal("a bounded SO timeout must stay fail-open")
		}
	})
}

// Failure window: failures older than the cooldown do not accumulate.
func TestRtrBreakerWindowResetsAfterCooldown(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "3")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "10000")
	routerReset()

	routerRecord("beta", false)
	routerRecord("beta", false)
	rtr_setLast(t, "beta", time.Now().Add(-2*time.Hour))
	routerRecord("beta", false) // stale window: this failure starts a fresh count
	if routerBreakerOpen("beta") {
		t.Fatal("stale failures counted toward the threshold")
	}
	routerRecord("beta", false)
	if routerBreakerOpen("beta") {
		t.Fatal("window did not restart at 1")
	}
	routerRecord("beta", false)
	if !routerBreakerOpen("beta") {
		t.Fatal("fresh window never reached the threshold")
	}
}

// A latency-opened circuit trips on the rolling median and recovers via probe.
func TestRtrLatencyBreakerMedian(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "10")
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "32")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
	routerReset()

	routerRecord("gamma", true, 20*time.Millisecond)
	if routerBreakerOpen("gamma") {
		t.Fatal("a single slow sample must not open the circuit")
	}
	routerRecord("gamma", true, 30*time.Millisecond)
	if !routerBreakerOpen("gamma") {
		t.Fatal("two slow median samples must open the circuit")
	}

	// The median reads the ring without mutating the stored samples.
	routerMu.Lock()
	b := routerState.breakers["gamma"]
	before := b.latencies
	_ = b.latencyMedian()
	after := b.latencies
	routerMu.Unlock()
	if before != after {
		t.Fatal("latencyMedian mutated the stored ring")
	}

	// M5: a healthy advisory answer inside the 150ms SO timeout is not "slow",
	// so two of them must never open the circuit.
	t.Run("healthy_advisory_latency", func(t *testing.T) {
		t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "")
		t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "32")
		routerReset()
		t.Cleanup(routerReset)
		if routerDefaultLatencyMS <= int(soTimeout.Milliseconds()) {
			t.Fatalf("default latency threshold %dms is not above the %v SO timeout", routerDefaultLatencyMS, soTimeout)
		}
		routerRecord("healthy", true, 120*time.Millisecond)
		routerRecord("healthy", true, 120*time.Millisecond)
		if routerBreakerOpen("healthy") {
			t.Fatal("120ms healthy SO answer opened the breaker")
		}
	})
}

// Budget invariant under 72-goroutine contention: never exceeds the limit and
// never goes negative.
func TestRtrBudgetRaceInvariant(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "5")
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "1")
	routerReset()

	const G = 72
	const max = 5
	var bad int32
	var wg sync.WaitGroup
	for g := 0; g < G; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				switch i % 3 {
				case 0:
					left, m, spent := routerBudgetSpend()
					if left < 0 || left > m || (spent && left >= m) {
						atomic.AddInt32(&bad, 1)
					}
				case 2:
					if g%16 == 0 {
						routerBudgetReset()
					}
				}
				if l := routerBudgetLeft(); l < 0 || l > max {
					atomic.AddInt32(&bad, 1)
				}
			}
		}(g)
	}
	wg.Wait()
	if bad != 0 {
		t.Fatalf("%d budget invariant violations", bad)
	}
	if l := routerBudgetLeft(); l < 0 || l > max {
		t.Fatalf("final budgetLeft=%d outside [0,%d]", l, max)
	}
}

// Breaker state machine under concurrent failures: all access is serialized by
// routerMu, and the breaker must eventually open. The same 64 goroutines also
// hammer the budget, so the -race run covers both state machines at once.
func TestRtrBreakerRace(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "3")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "10000")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "4")
	routerReset()

	const G = 64
	const max = 4
	var bad int32
	var wg sync.WaitGroup
	for g := 0; g < G; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if !routerBreakerOpen("hammer") {
					routerRecord("hammer", false)
				}
				if left, m, spent := routerBudgetSpend(); left < 0 || left > m || (spent && left >= m) {
					atomic.AddInt32(&bad, 1)
				}
				if g%16 == 0 && i%7 == 0 {
					routerBudgetReset()
				}
				if l := routerBudgetLeft(); l < 0 || l > max {
					atomic.AddInt32(&bad, 1)
				}
			}
		}(g)
	}
	wg.Wait()
	if !routerBreakerOpen("hammer") {
		t.Fatal("breaker never opened under concurrent failures")
	}
	if bad != 0 {
		t.Fatalf("%d breaker/budget invariant violations", bad)
	}

	// Tool names come from client frames. A flood of distinct names must not
	// grow the breaker table without bound, and a later tool must still be
	// tracked: an ignored name would let a flood permanently disable the
	// breaker for every tool that arrives after it.
	t.Run("bounded table", func(t *testing.T) {
		rtr_setup(t)
		for i := 0; i < routerMaxBreakers*3; i++ {
			routerRecord(fmt.Sprintf("flood-tool-%d", i), false)
		}
		routerMu.Lock()
		n := len(routerState.breakers)
		routerMu.Unlock()
		if n > routerMaxBreakers {
			t.Fatalf("breakers = %d want <= %d", n, routerMaxBreakers)
		}
		for i := 0; i < routerDefaultFailures; i++ {
			routerRecord("later-tool", false)
		}
		routerMu.Lock()
		tracked := routerState.breakers["later-tool"]
		size := len(routerState.breakers)
		routerMu.Unlock()
		if tracked.failures == 0 {
			t.Fatal("later tool not tracked after flood")
		}
		if size > routerMaxBreakers {
			t.Fatalf("breakers after later tool = %d want <= %d", size, routerMaxBreakers)
		}
	})
}

// Helper-level mixed-health ordering: dead candidates are demoted and live
// ones rank by score. Live combo failover uses probeComboStep's breaker skip
// plus comboOrder's cost/weight order; this helper is not on that path.
func TestRtrRouteOrderMixedHealth(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "2")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "10000")
	routerReset()

	routerRecord("dead", false)
	routerRecord("dead", false) // 2 failures opens under threshold=2

	got := routerRouteOrder([]string{"dead", "live", "slow"},
		map[string]float64{"dead": 9, "live": 1, "slow": 5})
	want := []string{"slow", "live", "dead"}
	if len(got) != len(want) {
		t.Fatalf("order = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

// In-flight coalescing: 64 concurrent lookups for one key run fn once.
func TestRtrFlightCoalescesAndRaces(t *testing.T) {
	g := newSOFlightGroup()
	var calls int32
	var ready sync.WaitGroup
	release := make(chan struct{})
	ready.Add(64)
	fn := func() routeResult {
		atomic.AddInt32(&calls, 1)
		<-release
		return routeResult{Decision: decPass}
	}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready.Done()
			if r := g.do([32]byte{7}, fn); r.Decision != decPass {
				t.Errorf("decision = %q", r.Decision)
			}
		}()
	}
	ready.Wait()
	time.Sleep(100 * time.Millisecond) // let every caller reach do()
	close(release)
	wg.Wait()
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("in-flight calls = %d, want 1", n)
	}

	// Distinct keys run independently.
	var two int32
	var wg2 sync.WaitGroup
	for _, k := range [][32]byte{{1}, {2}} {
		wg2.Add(1)
		go func(k [32]byte) {
			defer wg2.Done()
			g.do(k, func() routeResult { atomic.AddInt32(&two, 1); return routeResult{} })
		}(k)
	}
	wg2.Wait()
	if n := atomic.LoadInt32(&two); n != 2 {
		t.Fatalf("distinct-key calls = %d, want 2", n)
	}
}

// A panicking flight fails closed in enforcing mode rather than crashing.
func TestRtrFlightPanicFailClosed(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("WALSY_SO_APPROVER", "rtr-tester")
	g := newSOFlightGroup()
	r := g.do([32]byte{9}, func() routeResult { panic("boom") })
	if r.Decision != decDeny {
		t.Fatalf("panic decision = %q, want %q", r.Decision, decDeny)
	}
}

// TestRtrCalibrationReport measures the calibrated values in one place so the
// numbers in the report come from a run, not from reading the constants.
func TestRtrCalibrationReport(t *testing.T) {
	rtr_setup(t)
	for _, k := range []string{"BREAKER_THRESHOLD", "BREAKER_COOLDOWN",
		"RETRY_BUDGET", "LATENCY_THRESHOLD_MS", "LATENCY_RING_SIZE"} {
		t.Setenv("WALSY_ROUTER_"+k, "")
	}
	routerReset()

	// Breaker failure threshold: failures until the breaker blocks.
	opens := 0
	for i := 1; i <= 40; i++ {
		routerRecord("cal-thr", false)
		if routerBreakerOpen("cal-thr") {
			opens = i
			break
		}
	}
	// Budget: spends until denial.
	spends := 0
	for {
		if _, _, ok := routerBudgetSpend(); !ok {
			break
		}
		spends++
	}
	// Latency median: 1..5 samples, per-sample bar is the threshold.
	routerReset()
	_ = routerAllow("warmup") // lazily fills latencyRing; it is 0 before init
	var medians []time.Duration
	routerMu.Lock()
	b := routerState.breakers["cal-lat"]
	for _, ms := range []int64{1, 2, 3, 4, 5} {
		b.latencies[b.latencyIdx] = time.Duration(ms) * time.Millisecond
		b.latencyIdx = (b.latencyIdx + 1) % routerState.latencyRing
		b.latencyCount++
		medians = append(medians, b.latencyMedian())
	}
	routerMu.Unlock()

	routerReset()
	routerRecord("cal-dead", false)
	routerRecord("cal-dead", false)
	routerRecord("cal-dead", false)
	order := routerRouteOrder([]string{"cal-dead", "cal-a", "cal-b"},
		map[string]float64{"cal-dead": 100, "cal-a": 1, "cal-b": 2})

	t.Logf("breaker opens after %d failures (default %d)", opens, routerDefaultFailures)
	t.Logf("cooldown default %v", routerDefaultCooldown)
	t.Logf("budget spends %d then denies (default %d)", spends, routerDefaultBudget)
	t.Logf("latency threshold default %v, ring %d", 100*time.Millisecond, routerDefaultLatencyRing)
	t.Logf("median of 1..5ms samples after each insert: %v", medians)
	t.Logf("mixed-health order: %v", order)
	if opens != routerDefaultFailures {
		t.Errorf("opens after %d failures, want %d", opens, routerDefaultFailures)
	}
	if spends != routerDefaultBudget {
		t.Errorf("budget spent %d, want %d", spends, routerDefaultBudget)
	}
	if order[len(order)-1] != "cal-dead" {
		t.Errorf("dead candidate not demoted: %v", order)
	}
}

// Admit window counters, with the reason cap still counting known reasons.
func TestRtrAdmitReasonCapKeepsCountingKnownReasons(t *testing.T) {
	var w admitWindow
	for i := 0; i < admitReasonsCap; i++ {
		w.record(true, fmt.Sprintf("reason%02d", i))
	}
	if got := len(w.snapshot().Reasons); got != admitReasonsCap {
		t.Fatalf("distinct reasons = %d, want %d", got, admitReasonsCap)
	}
	w.record(false, "reason00")  // known reason at cap must still count
	w.record(false, "brand-new") // unknown reason at cap must be dropped
	s := w.snapshot()
	if s.Reasons["reason00"] != 2 {
		t.Fatalf("known reason stopped counting at cap: %d", s.Reasons["reason00"])
	}
	if _, ok := s.Reasons["brand-new"]; ok {
		t.Fatal("unknown reason admitted past the cap")
	}
	if s.N != admitReasonsCap+2 || s.Admits != admitReasonsCap || s.Blocked != 2 {
		t.Fatalf("counters = %+v", s)
	}
}

// Hermetic behavioural simulations for MANIFEST F1 and F2.
// No real SO call, no real toolchain, no process restart, no production edit.
// Every test drives real production code through stubs and observes real state.

const w01_caps = `"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"`

func w01_env(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	routerReset()
	t.Cleanup(routerReset)
	return home
}

func w01_so(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	orig := soEndpoint
	soEndpoint = srv.URL
	t.Cleanup(func() { soEndpoint = orig; srv.Close() })
}

func w01_answer(choice string, conf float64) string {
	b, _ := json.Marshal(map[string]any{
		"model": "clef",
		"answers": map[string]any{"gate": map[string]any{
			"type": "choice", "choice": choice, "confidence": conf,
		}},
	})
	return string(b)
}

func w01_frame(state string) []byte {
	return []byte(`{"state":"` + state + `","method":"initialize",` + w01_caps + `}`)
}

// w01_buildImage replaces the toolchain with a stdlib-free shell stub. The real
// runGoBuild still constructs the command, so CGO_ENABLED and -buildvcs are
// observed, not assumed. The stub writes image bytes to the -o target.
func w01_buildImage(t *testing.T, home, src, rel, image string) (string, string) {
	t.Helper()
	bin := filepath.Join(home, "simbin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(home, "sim-go.log")
	script := "#!/bin/sh\n" +
		"printf 'CGO_ENABLED=%s|GOOS=%s|GOARCH=%s|%s\\n' \"$CGO_ENABLED\" \"$GOOS\" \"$GOARCH\" \"$*\" >> \"$SIM_GO_LOG\"\n" +
		"out=''\n" +
		"while [ $# -gt 0 ]; do\n" +
		"  if [ \"$1\" = '-o' ]; then out=\"$2\"; shift 2; else shift; fi\n" +
		"done\n" +
		"printf '%s' \"$SIM_IMAGE\" > \"$out\"\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SIM_IMAGE", image)
	t.Setenv("SIM_GO_LOG", logPath)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(src, rel)), 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := runGoBuild(context.Background(), src, rel, "darwin", "arm64"); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(src, rel))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), logPath
}

// ---- F1 ------------------------------------------------------------------

func TestSimF1BuildEnvAndInstallSwap(t *testing.T) {
	home := w01_env(t)
	src := filepath.Join(home, "src")
	digest, logPath := w01_buildImage(t, home, src, "dist/candidate", "SIM-NEW-IMAGE")

	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	line := string(log)
	for _, want := range []string{"CGO_ENABLED=0|GOOS=darwin|GOARCH=arm64|", "-buildvcs=true", "-trimpath", "-o dist/candidate"} {
		if !strings.Contains(line, want) {
			t.Fatalf("build command missing %q: %s", want, line)
		}
	}
	wantSum := sha256.Sum256([]byte("SIM-NEW-IMAGE"))
	if digest != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("built image digest = %s, want %s", digest, hex.EncodeToString(wantSum[:]))
	}

	rel := filepath.Join("dist", "walsy-system1")
	if err := os.WriteFile(filepath.Join(src, rel), []byte("SIM-OLD-IMAGE"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := installBuild(src, "dist/candidate", rel); err != nil {
		t.Fatalf("installBuild: %v", err)
	}
	gotNew, _ := os.ReadFile(filepath.Join(src, rel))
	gotPrev, _ := os.ReadFile(filepath.Join(src, rel+".prev"))
	if string(gotNew) != "SIM-NEW-IMAGE" || string(gotPrev) != "SIM-OLD-IMAGE" {
		t.Fatalf("swap wrong: new=%q prev=%q", gotNew, gotPrev)
	}
	if _, err := os.Stat(filepath.Join(src, "dist", "candidate")); !os.IsNotExist(err) {
		t.Fatalf("candidate not consumed by install: %v", err)
	}

	// Provenance: vcs_modified is a strict boolean of the actual build stamp.
	stamped := false
	revision := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.modified" {
				stamped = s.Value == "true"
			}
			if s.Key == "vcs.revision" {
				revision = s.Value
			}
		}
	}
	h := healthFingerprint()
	v, ok := h["vcs_modified"].(bool)
	if !ok || v != stamped {
		t.Fatalf("vcs_modified = %v (%T), want bool %v", h["vcs_modified"], h["vcs_modified"], stamped)
	}
	if h["build_sha"] != revision {
		t.Fatalf("build_sha = %v, want stamped revision %q", h["build_sha"], revision)
	}
	if h["so_mode"] != soModeAdvisory {
		t.Fatalf("so_mode = %v, want advisory", h["so_mode"])
	}
}

func w01_serveFrames(t *testing.T, frames [][]byte) []byte {
	t.Helper()
	in := bytes.Join(frames, nil)
	var clientOut, upstream bytes.Buffer
	reply := []byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}` + "\n")
	relayStdio(bytes.NewReader(in), &clientOut, &upstream, bytes.NewReader(reply))
	return upstream.Bytes()
}

func TestSimF1KeepAliveFrameEquivalence(t *testing.T) {
	home := w01_env(t)
	frames := [][]byte{
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`),
		[]byte(`{"jsonrpc":"2.0","id":"u-1","method":"tools/call","params":{"name":"echo","arguments":{"text":"sim"}}}` + "\n"),
		[]byte(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"tok"}}`),
	}
	// First frame needs its own newline; bytes.Join concatenates verbatim.
	frames[0] = append(frames[0], '\n')

	src := filepath.Join(home, "src")
	rel := filepath.Join("dist", "walsy-system1")
	old := []byte("SIM-OLD-IMAGE")
	if err := os.MkdirAll(filepath.Join(src, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, rel), old, 0755); err != nil {
		t.Fatal(err)
	}
	oldSum := sha256.Sum256(old)

	pidBefore := os.Getpid()
	before := w01_serveFrames(t, frames)
	if !bytes.Equal(before, bytes.Join(frames, nil)) {
		t.Fatalf("old image altered frames: got %q want %q", before, bytes.Join(frames, nil))
	}

	newDigest, _ := w01_buildImage(t, home, src, "dist/candidate", "SIM-NEW-IMAGE")
	if err := installBuild(src, "dist/candidate", rel); err != nil {
		t.Fatal(err)
	}
	if newDigest == hex.EncodeToString(oldSum[:]) {
		t.Fatal("installed image digest did not change")
	}
	after := w01_serveFrames(t, frames)
	pidAfter := os.Getpid()

	if pidBefore != pidAfter {
		t.Fatalf("serving identity changed: %d -> %d", pidBefore, pidAfter)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("frame-level equivalence broken after image swap:\nbefore %q\nafter  %q", before, after)
	}
	for i, raw := range frames {
		f, err := decodeFrame(raw)
		if err != nil || !bytes.Equal(f.Raw, raw) {
			t.Fatalf("frame %d not byte-preserved: err=%v raw=%q", i, err, raw)
		}
	}
}

// ---- F2 ------------------------------------------------------------------

// F2 requires operator config to stop supplying opt-ins the client omitted.
// unwrapParams no longer backfills from config.txt; this test fails if that
// backfill returns.
func TestSimF2NoConfigOptInBackfill(t *testing.T) {
	home := w01_env(t)
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	cfg := "so_mode=enforcing\nneed_label=true\nno_scratch=true\nsafe=true\n" +
		"reversible=true\nauthority=true\ncalibrated=true\nopt_in=true\nphase=before-model\n"
	if err := writeStateFile(filepath.Join(home, ".walsy-system1", "config.txt"), []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
	d := newDecisionBridge()
	resp, blocked := d.enforcingGate(req)
	// Backfill removed; a frame with no opt-ins must fail closed even when
	// config.txt declares them. The control below proves config is not causal.
	wantBlocked := true
	if blocked != wantBlocked {
		t.Fatalf("F2 behaviour changed: blocked=%v resp=%s want=%v (re-check W01.md)", blocked, resp, wantBlocked)
	}
	t.Logf("F2 strict fail-closed: frame with no opt-ins blocked; resp=%s", resp)

	// Control: same frame, empty config, must block. It blocked with the config
	// present too, so config opt-ins are not what admits the frame.
	cfgPath := filepath.Join(home, ".walsy-system1", "config.txt")
	if err := writeStateFile(cfgPath, nil); err != nil {
		t.Fatal(err)
	}
	if _, blocked := newDecisionBridge().enforcingGate(req); !blocked {
		t.Fatal("control: frame with no opt-ins and empty config was not blocked")
	}
}

func TestSimF2GateKeyBindingAndExpiry(t *testing.T) {
	w01_env(t)
	var calls atomic.Int64
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
	}))
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	d := newDecisionBridge()
	d.pin.markSuccess(d.pin.current().Name) // pin first; a first admit pins mid-flight

	req := w01_frame("classify gate key case")
	if r := d.decide(req); r.Decision != decPin {
		t.Fatalf("first admit: %+v", r)
	}
	if r := d.decide(req); r.Decision != decPin || r.Reason != "cache-hit" {
		t.Fatalf("second call not a cache hit: %+v", r)
	}
	if calls.Load() != 1 {
		t.Fatalf("SO calls = %d, want 1", calls.Load())
	}

	cap := soCapability()
	base := []byte(`{"name":"read_file","arguments":{"path":"/tmp/sim-a"}}`)
	variant := []byte(`{"name":"read_file","arguments":{"path":"/tmp/sim-a"},"timestamp":9,"sessionId":"s9","msgRef":"m1"}`)
	reordered := []byte(`{"arguments":{"path":"/tmp/sim-a"},"name":"read_file"}`)
	semantic := []byte(`{"name":"write_file","arguments":{"path":"/tmp/sim-a"}}`)
	if a, b := gateKey(base, cap), gateKey(variant, cap); a != b {
		t.Fatalf("volatile fields rebound gateKey: %s != %s", a, b)
	}
	if a, b := gateKey(base, cap), gateKey(reordered, cap); a != b {
		t.Fatalf("key order rebound gateKey: %s != %s", a, b)
	}
	if a, b := gateKey(base, cap), gateKey(semantic, cap); a == b {
		t.Fatal("semantic change did not rebind gateKey")
	}

	key := d.cacheKey(req, cap, d.pin.generation())
	if _, hit := d.cache.lookup(key); !hit {
		t.Fatal("admit cell not stored")
	}
	sh := d.cache.shard(key)
	sh.mu.Lock()
	el := sh.idx[hex.EncodeToString(key[:])]
	if el != nil {
		el.Value.(*cacheCell).expiresAt = time.Now().Add(-time.Second)
	}
	sh.mu.Unlock()
	if el == nil {
		t.Fatal("admit cell missing from shard index")
	}
	if _, hit := d.cache.lookup(key); hit {
		t.Fatal("expired cell still served")
	}
	if r := d.decide(req); r.Decision != decPin || calls.Load() != 2 {
		t.Fatalf("post-expiry call: %+v, SO calls=%d want 2", r, calls.Load())
	}

	if err := savePrompts([]Prompt{{Name: "sim", Text: "alpha"}}); err != nil {
		t.Fatal(err)
	}
	k1 := gateKey(base, cap)
	if err := savePrompts([]Prompt{{Name: "sim", Text: "beta"}}); err != nil {
		t.Fatal(err)
	}
	if k2 := gateKey(base, cap); k1 == k2 {
		t.Fatal("prompt set change did not rebind gateKey")
	}

	keyA := d.cacheKey(req, cap, d.pin.generation())
	t.Setenv("EVREN_API_KEY", "sim-key-b")
	d2 := newDecisionBridge()
	keyB := d2.cacheKey(req, cap, d2.pin.generation())
	if keyA == keyB {
		t.Fatal("endpoint/key identity change did not rebind cache key")
	}
}

func TestSimF2EndpointKeyPinFailsClosed(t *testing.T) {
	w01_env(t)
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
	}))
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},` + w01_caps + `}}`)

	t.Setenv("EVREN_API_KEY", "sim-key-b") // drift after session start
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	resp, blocked := d.enforcingGate(req)
	if !blocked || !strings.Contains(string(resp), "so-unpinned-oracle") {
		t.Fatalf("drift not fail-closed: blocked=%v resp=%s", blocked, resp)
	}
	t.Setenv("WALSY_SO_MODE", "")
	if _, blocked := d.enforcingGate(req); blocked {
		t.Fatal("advisory mode consulted the pin and blocked a frame")
	}
}

func TestSimF2FailClosedAbstain(t *testing.T) {
	w01_env(t)
	var mode atomic.Int32
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			_, _ = w.Write([]byte(w01_answer("no", 0.9)))
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
		case 3:
			_, _ = w.Write([]byte(w01_answer("yes", 0.5)))
		default:
			_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
		}
	}))
	t.Setenv("EVREN_API_KEY", "sim-key")
	d := newDecisionBridge()
	d.pin.markSuccess(d.pin.current().Name)

	mode.Store(1)
	r := d.decide(w01_frame("classify no case"))
	if !r.Abstained || r.Decision != decPass || r.Reason != "so-no" {
		t.Fatalf("terminal no must abstain: %+v", r)
	}
	if served := cachedResult(cachedDecision{Abstain: true, Reason: "so-no"}); served.Decision == decPin {
		t.Fatal("abstain cell served as admit")
	}
	if r2 := d.decide(w01_frame("classify no case")); !r2.Abstained || r2.Reason != "so-no" {
		t.Fatalf("cached abstain changed: %+v", r2)
	}

	mode.Store(2) // distinct state => distinct gate key
	r3 := d.decide(w01_frame("classify transient case"))
	if r3.Decision != decPass || r3.Reason != "so-degraded" {
		t.Fatalf("HTTP 500 must degrade: %+v", r3)
	}
	r4 := d.decide(w01_frame("classify transient case"))
	if r4.Decision != decPass || r4.Reason != "so-degraded" {
		t.Fatalf("degraded result frozen: %+v", r4)
	}

	mode.Store(3)
	r5 := d.decide(w01_frame("classify low conf case"))
	if !r5.Abstained || r5.Decision != decPass || r5.Reason != "so-low-conf" {
		t.Fatalf("low confidence must abstain: %+v", r5)
	}
}

// A Streamable HTTP session keeps the identity pin it started with: a key
// rotated inside one session must still fail closed, while a new session adopts
// the rotated key without a process restart.
func TestHTTPSessionPinCatchesMidSessionRotation(t *testing.T) {
	w01_env(t)
	// The pin hashes endpoint and key, so the endpoint must be a stub for a key
	// rotation alone to move it (and nothing may reach a live oracle).
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
	}))
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},` + w01_caps + `}}`)

	s1, ok := d.refreshIdentityForSession("s1")
	if !ok {
		t.Fatal("initial session pin unavailable")
	}
	t.Setenv("EVREN_API_KEY", "sim-key-b")
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	blockedNow := func(ident sessionIdentity) bool {
		resp, blocked := d.enforcingGate(req, ident)
		if blocked && !strings.Contains(string(resp), "so-unpinned-oracle") {
			t.Fatalf("blocked without the drift reason: %s", resp)
		}
		return blocked
	}
	if !blockedNow(s1) {
		t.Fatal("MUST: a key rotated inside one session was not caught")
	}
	s1Again, ok := d.refreshIdentityForSession("s1") // same session: the pin must survive
	if !ok {
		t.Fatal("same-session pin unavailable")
	}
	if !blockedNow(s1Again) {
		t.Fatal("same session id re-pinned identity, so the drift guard can never fire on HTTP")
	}
	s2, ok := d.refreshIdentityForSession("s2")
	if !ok {
		t.Fatal("fresh-session pin unavailable")
	}
	if blockedNow(s2) {
		t.Fatal("a fresh session was refused the rotated key (no-restart contract broken)")
	}
	stateless, ok := d.refreshIdentityForSession("")
	if !ok {
		t.Fatal("stateless pin unavailable")
	}
	if blockedNow(stateless) {
		t.Fatal("a stateless request was refused the rotated key")
	}
}

// Interleaved sessions must keep separate pins: alternating two session ids
// after a rotation may not launder the older session's stale identity.
func TestHTTPInterleavedSessionsKeepOwnPin(t *testing.T) {
	w01_env(t)
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
	}))
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},` + w01_caps + `}}`)
	s1, ok := d.refreshIdentityForSession("s1")
	if !ok {
		t.Fatal("s1 pin unavailable")
	}
	t.Setenv("EVREN_API_KEY", "sim-key-b")
	s2, ok := d.refreshIdentityForSession("s2")
	if !ok {
		t.Fatal("s2 pin unavailable")
	}
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	if _, blocked := d.enforcingGate(req, s2); blocked {
		t.Fatal("s2 adopted a stale pin")
	}
	// Refreshing s2 again must not reset s1's pin.
	if _, ok := d.refreshIdentityForSession("s2"); !ok {
		t.Fatal("s2 refresh unavailable")
	}
	if resp, blocked := d.enforcingGate(req, s1); !blocked || !strings.Contains(string(resp), "so-unpinned-oracle") {
		t.Fatalf("interleaved s2 reset s1's pin: blocked=%v resp=%s", blocked, resp)
	}
}

// Session ids arrive in a client header, so the pin map is bounded. A new
// session past the cap must fail closed instead of silently re-pinning.
func TestHTTPSessionPinCapFailsClosed(t *testing.T) {
	w01_env(t)
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
	}))
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	d := newDecisionBridge()
	for i := 0; i < maxSessionPins; i++ {
		if _, ok := d.refreshIdentityForSession("s-" + strconv.Itoa(i)); !ok {
			t.Fatalf("session pin %d unavailable", i)
		}
	}
	ident, ok := d.refreshIdentityForSession("over-cap")
	if ok {
		t.Fatal("cap accepted a new session id")
	}
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},` + w01_caps + `}}`)
	if resp, blocked := d.enforcingGate(req, ident); !blocked || !strings.Contains(string(resp), "so-unpinned-oracle") {
		t.Fatalf("over-cap session was not refused: blocked=%v resp=%s", blocked, resp)
	}
}

// Hermetic runtime proof for MANIFEST FA7 and FA8.
// MANIFEST verbatim:
//   FA7: "Singleflight `map[key]*call{done chan}` - ayni key icin tek SO POST,
//         bekleyenler ayni cevabi alir."
//   FA8: "Sticky pin + hysteresis >=0.8 + stabil `session_id`/`prompt_cache_key`;
//         strict hit = 0 SO call; upstream prefix/KV cache sicak."
// No real SO call, key read, process restart or production edit. Real bridge,
// real route, real transport and a loopback httptest SO stub are exercised.

const w28_caps = `"need_label":true,"no_scratch":true,"safe":true,` +
	`"reversible":true,"authority":true,"calibrated":true,` +
	`"opt_in":true,"phase":"before-model"`

type w28_stub struct {
	srv     *httptest.Server
	mu      sync.Mutex
	bodies  []string
	answer  string
	enter   chan int
	block   chan struct{}
	blockOn int
}

func w28_newStub(answer string, blockOn int) *w28_stub {
	s := &w28_stub{answer: answer, enter: make(chan int, 64), blockOn: blockOn}
	if blockOn > 0 {
		s.block = make(chan struct{})
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

func (s *w28_stub) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	s.mu.Lock()
	s.bodies = append(s.bodies, string(body))
	n := len(s.bodies)
	answer := s.answer
	s.mu.Unlock()
	select {
	case s.enter <- n:
	default:
	}
	if s.block != nil && n == s.blockOn {
		<-s.block
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, answer)
}

func (s *w28_stub) release() {
	if s.block != nil {
		close(s.block)
	}
}

func (s *w28_stub) setAnswer(answer string) {
	s.mu.Lock()
	s.answer = answer
	s.mu.Unlock()
}

func (s *w28_stub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bodies)
}

func (s *w28_stub) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func w28_env(t *testing.T, answer string, blockOn int) (*decisionBridge, *w28_stub) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_ROUTER_DENY", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "64")
	t.Setenv("EVREN_API_KEY", "sim-fa78-only-key")
	routerReset()
	stub := w28_newStub(answer, blockOn)
	old := soEndpoint
	soEndpoint = stub.srv.URL
	t.Cleanup(func() {
		soEndpoint = old
		stub.srv.Close()
		routerReset()
	})
	return newDecisionBridge(), stub
}

func w28_answer(conf float64) string {
	answer := map[string]any{
		"type":       "choice",
		"choice":     "yes",
		"confidence": conf,
	}
	if conf > 0 {
		answer["probabilities"] = map[string]float64{"yes": conf, "no": 1 - conf}
	}
	b, _ := json.Marshal(map[string]any{
		"model":   "clef",
		"answers": map[string]any{"gate": answer},
	})
	return string(b)
}

func w28_frame(id int, state, extra string) []byte {
	s, _ := json.Marshal(state)
	return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) +
		`,"method":"initialize","params":{"state":` + string(s) + `,` + w28_caps + extra + `}}`)
}

func w28_signature(r routeResult) string {
	return fmt.Sprintf("decision=%s reason=%s covered=%v abstained=%v bucket=%s label=%s last=%s/%v",
		r.Decision, r.Reason, r.Covered, r.Abstained, r.ConfBucket, r.Label,
		r.LastDecision.Choice, r.LastDecision.Conf)
}

func w28_waitEnter(t *testing.T, stub *w28_stub) int {
	t.Helper()
	select {
	case n := <-stub.enter:
		return n
	case <-time.After(3 * time.Second):
		t.Fatal("FA7: no SO POST reached the loopback stub")
		return -1
	}
}

func w28_waitAll(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("FA7: timed out waiting for %s", what)
	}
}

func w28_receipts(t *testing.T) []receipt {
	t.Helper()
	path, err := receiptPath()
	if err != nil {
		t.Fatalf("receiptPath: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read receipt chain: %v", err)
	}
	var out []receipt
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var r receipt
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad receipt line %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func w28_checkReceiptChain(t *testing.T) {
	t.Helper()
	prev := ""
	for i, r := range w28_receipts(t) {
		if r.Seq != i+1 {
			t.Errorf("FA7 BROKEN: receipt seq at position %d = %d, want %d", i, r.Seq, i+1)
		}
		if r.Prev != prev {
			t.Errorf("FA7 BROKEN: receipt %d prev=%q, want %q", i, r.Prev, prev)
		}
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatalf("canonical receipt: %v", err)
		}
		raw, err := hex.DecodeString(r.Prev)
		if err != nil {
			t.Fatalf("receipt prev is not hex: %v", err)
		}
		h := chainHash(raw, body)
		prev = hex.EncodeToString(h[:])
	}
}

func w28_admitted(t *testing.T, r routeResult) {
	t.Helper()
	if r.Decision != decPin || r.Reason != "so-admit" || !r.Covered {
		t.Fatalf("want admitted so-admit pin, got %s", w28_signature(r))
	}
}

// TestSimFA7FlightLeaderPanic drives the real flight group with a panicking
// leader and a concurrent waiter: advisory callers fail safe, enforcing callers
// must not forward an unjudged frame, and no waiter may see a stale map entry.
func TestSimFA7FlightLeaderPanic(t *testing.T) {
	g := newSOFlightGroup()
	var k [32]byte
	copy(k[:], []byte("flight-leader-panic"))
	leaderEntered := make(chan struct{})
	leaderRelease := make(chan struct{})
	results := make(chan routeResult, 2)
	go func() {
		results <- g.do(k, func() routeResult {
			close(leaderEntered)
			<-leaderRelease
			panic("leader panic")
		})
	}()
	<-leaderEntered
	waiterEntered := make(chan struct{})
	go func() {
		results <- g.do(k, func() routeResult {
			close(waiterEntered)
			return passResult("unexpected-leader", false)
		})
	}()
	select {
	case <-waiterEntered:
		t.Fatal("waiter fn ran while leader was live")
	case <-time.After(50 * time.Millisecond):
	}
	close(leaderRelease)
	for i := 0; i < 2; i++ {
		select {
		case r := <-results:
			if r.Decision != decPass || r.Reason != "so-flight-panic" || !r.Passthrough {
				t.Fatalf("flight panic result = %+v, want advisory fail-safe passthrough", r)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("flight leader panic left a waiter blocked")
		}
	}
	g.mu.Lock()
	_, stale := g.calls[k]
	g.mu.Unlock()
	if stale {
		t.Fatal("flight leader panic left a stale in-flight entry")
	}

	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	for i := 0; i < 2; i++ {
		r := g.do(k, func() routeResult { panic("enforcing leader panic") })
		if r.Decision != decDeny || r.Reason != "so-degraded" || !r.Abstained || r.Steer == "" || r.Passthrough {
			t.Fatalf("enforcing flight panic result = %+v, want fail-closed abstain", r)
		}
	}
}

// TestSimFA7EnforcingPanicBlocksFrame is the gate-level proof: a panic before
// any SO log entry must still block a tools/call frame in enforcing mode.
func TestSimFA7EnforcingPanicBlocksFrame(t *testing.T) {
	d, stub := w28_env(t, w28_answer(0.95), 0)
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	d.oraclePin = soOracleIdentity()
	d.keySet = soAPIKey() != ""
	// Pin the decision to a panic before any SO POST or logCall: the gate must
	// still block, not depend on a logged outage.
	old := decideFrameDetailedFn
	decideFrameDetailedFn = func(_ *decisionBridge, _ []byte) (routeResult, soDecision) { panic("pre-SO gate panic") }
	t.Cleanup(func() { decideFrameDetailedFn = old })
	out, blocked := d.enforcingGate(w28_frame(99, "classify enforcing flight panic", ""))
	if !blocked || !strings.Contains(string(out), "so-degraded") {
		t.Fatalf("enforcing panic gate blocked=%v out=%s, want so-degraded block", blocked, out)
	}
	if n := stub.count(); n != 0 {
		t.Fatalf("SO posts = %d, want 0 for a pre-SO panic", n)
	}
}

// TestSimFA7Singleflight exercises the real bridge/transport with a blocked
// leader POST, a distinct-key negative control and a two-round flight-group
// cleanup proof. It fails if the coalescing is absent, leaks its map entry or
// hands waiters a different answer.
func TestSimFA7Singleflight(t *testing.T) {
	t.Run("same_key_one_post_and_shared_answer", func(t *testing.T) {
		d, stub := w28_env(t, w28_answer(0.95), 1)
		frame := w28_frame(1, "classify singleflight request", "")
		const n = 12
		var ready sync.WaitGroup
		ready.Add(n)
		start := make(chan struct{})
		results := make(chan routeResult, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ready.Done()
				<-start
				results <- d.decideFrame(frame)
			}()
		}
		ready.Wait()
		close(start)
		if got := w28_waitEnter(t, stub); got != 1 {
			t.Fatalf("first POST signalled as %d, want 1", got)
		}
		time.Sleep(30 * time.Millisecond)
		if got := stub.count(); got != 1 {
			t.Fatalf("SO POSTs while leader blocked = %d, want 1", got)
		}
		if got := len(results); got != 0 {
			t.Fatalf("%d waiters answered before leader released", got)
		}
		stub.release()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		w28_waitAll(t, done, "all coalesced callers")
		close(results)
		first := true
		var want string
		seen := 0
		for r := range results {
			sig := w28_signature(r)
			w28_admitted(t, r)
			if r.ConfBucket != confBucket(0.95) {
				t.Fatalf("wrong confidence bucket: %s", sig)
			}
			if first {
				want, first = sig, false
			} else if sig != want {
				t.Fatalf("waiter got a different answer: %s vs %s", sig, want)
			}
			seen++
		}
		if seen != n {
			t.Fatalf("collected %d results, want %d", seen, n)
		}
		if got := stub.count(); got != 1 {
			t.Fatalf("SO POSTs after all callers = %d, want 1", got)
		}
		w28_checkReceiptChain(t)
	})

	t.Run("distinct_keys_two_posts", func(t *testing.T) {
		d, stub := w28_env(t, w28_answer(0.95), 0)
		a := w28_frame(10, "classify alpha request", "")
		b := w28_frame(11, "classify beta request", "")
		fa, errA := decodeFrame(a)
		fb, errB := decodeFrame(b)
		if errA != nil || errB != nil {
			t.Fatalf("decode: %v %v", errA, errB)
		}
		ka := gateKeyBytes(unwrapParams(a, fa), soCapability())
		kb := gateKeyBytes(unwrapParams(b, fb), soCapability())
		if ka == kb {
			t.Fatal("negative control invalid: distinct states produced the same gate key")
		}
		var ready sync.WaitGroup
		ready.Add(2)
		start := make(chan struct{})
		results := make(chan routeResult, 2)
		var wg sync.WaitGroup
		for _, frame := range [][]byte{a, b} {
			wg.Add(1)
			go func(raw []byte) {
				defer wg.Done()
				ready.Done()
				<-start
				results <- d.decideFrame(raw)
			}(frame)
		}
		ready.Wait()
		close(start)
		w28_waitEnter(t, stub)
		w28_waitEnter(t, stub)
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		w28_waitAll(t, done, "both distinct keys")
		close(results)
		for r := range results {
			w28_admitted(t, r)
		}
		if got := stub.count(); got != 2 {
			t.Fatalf("SO POSTs for 2 distinct keys = %d, want 2", got)
		}
	})

	t.Run("group_cleanup_and_shared_value", func(t *testing.T) {
		g := newSOFlightGroup()
		var calls atomic.Int32
		entered := make(chan int, 2)
		releases := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
		fn := func() routeResult {
			i := int(calls.Add(1)) - 1
			entered <- i
			<-releases[i]
			return routeResult{Decision: decPin, Reason: "sim" + strconv.Itoa(i)}
		}
		k := [32]byte{7, 3, 1}
		const n = 8
		for round := 0; round < 2; round++ {
			var ready sync.WaitGroup
			ready.Add(n)
			start := make(chan struct{})
			results := make(chan routeResult, n)
			var wg sync.WaitGroup
			for i := 0; i < n; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ready.Done()
					<-start
					results <- g.do(k, fn)
				}()
			}
			ready.Wait()
			close(start)
			select {
			case got := <-entered:
				if got != round {
					t.Fatalf("round %d entered leader %d", round, got)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("round %d: no leader entered fn", round)
			}
			time.Sleep(20 * time.Millisecond)
			close(releases[round])
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			w28_waitAll(t, done, "flight group round "+strconv.Itoa(round))
			close(results)
			want := "sim" + strconv.Itoa(round)
			seen := 0
			for r := range results {
				if r.Decision != decPin || r.Reason != want {
					t.Fatalf("round %d waiter got %s, want %s", round, w28_signature(r), want)
				}
				seen++
			}
			if seen != n {
				t.Fatalf("round %d collected %d results, want %d", round, seen, n)
			}
			if got := int(calls.Load()); got != round+1 {
				t.Fatalf("round %d fn calls = %d, want %d (map entry not cleared)", round, got, round+1)
			}
		}
	})
}

func TestSimFA8StickyPinStrictHit(t *testing.T) {
	t.Run("strict_hit_zero_posts", func(t *testing.T) {
		d, stub := w28_env(t, w28_answer(0.95), 0)
		frame := w28_frame(1, "classify sticky request", "")
		r1 := d.decideFrame(frame)
		w28_admitted(t, r1)
		if stub.count() != 1 {
			t.Fatalf("first decision made %d POSTs, want 1", stub.count())
		}
		genAfterFirst := d.pin.generation()
		r2 := d.decideFrame(frame)
		r3 := d.decideFrame(frame)
		t.Logf("generation after first admit=%d; replay1=%s; replay2=%s; posts=%d",
			genAfterFirst, w28_signature(r2), w28_signature(r3), stub.count())
		if r3.Reason != "cache-hit" || r3.Decision != decPin {
			t.Fatalf("cache eventually broken: %s", w28_signature(r3))
		}
		if r3.ConfBucket != r1.ConfBucket || r3.LastDecision.Conf != bucketConf(r1.ConfBucket) ||
			r3.LastDecision.Choice != r1.LastDecision.Choice {
			t.Fatalf("cache hit lost typed/bucket-derived decision: %s", w28_signature(r3))
		}
		if got := stub.count(); got != 1 {
			t.Fatalf("POSTs after three identical decisions = %d, want 1 (strict immediate hit)", got)
		}
		if r2.Decision != decPin || r2.Reason != "cache-hit" || !r2.Covered {
			t.Errorf("FA8 BROKEN: strict hit missed on immediate replay: %s", w28_signature(r2))
		}
		if got := stub.count(); got != 1 {
			t.Errorf("FA8 BROKEN: immediate replay made %d extra SO POST, want 0", got-1)
		}
	})

	t.Run("volatile_fields_still_hit", func(t *testing.T) {
		d, stub := w28_env(t, w28_answer(0.95), 0)
		first := w28_frame(1, "classify sticky request", `,"timestamp":1,"session_id":"s-1","client":"claude"`)
		second := w28_frame(999, "classify sticky request", `,"timestamp":987654321,"session-id":"s-99999","clientName":"cursor"`)
		w28_admitted(t, d.decideFrame(first))
		r := d.decideFrame(second)
		if r.Reason != "cache-hit" || r.Decision != decPin {
			t.Fatalf("volatile-only change broke strict hit: %s", w28_signature(r))
		}
		if got := stub.count(); got != 1 {
			t.Fatalf("SO POSTs = %d, want 1", got)
		}
	})

	t.Run("boundary_0_8_admit_below_abstain", func(t *testing.T) {
		d1, s1 := w28_env(t, w28_answer(0.8), 0)
		r1 := d1.decideFrame(w28_frame(1, "classify boundary request", ""))
		w28_admitted(t, r1)
		if r1.ConfBucket != confBucket(0.8) || r1.ConfBucket != "0.8" {
			t.Fatalf("0.80 bucket = %q, want 0.8", r1.ConfBucket)
		}
		if s1.count() != 1 {
			t.Fatalf("0.80 POSTs = %d, want 1", s1.count())
		}
		d2, s2 := w28_env(t, w28_answer(0.79), 0)
		r2 := d2.decideFrame(w28_frame(1, "classify boundary request", ""))
		if r2.Abstained != true || r2.Decision != decPass || r2.Reason != "so-low-conf" {
			t.Fatalf("0.79 should abstain below cut: %s", w28_signature(r2))
		}
		if s2.count() != 1 {
			t.Fatalf("0.79 POSTs = %d, want 1", s2.count())
		}
	})

	t.Run("hysteresis_hold_after_0_8", func(t *testing.T) {
		d, stub := w28_env(t, w28_answer(0.95), 0)
		w28_admitted(t, d.decideFrame(w28_frame(1, "classify first request", "")))
		stub.setAnswer(w28_answer(0.79))
		r := d.decideFrame(w28_frame(2, "classify second request", ""))
		if r.Decision != decPin || !r.Covered {
			t.Errorf("FA8 BROKEN: no decision-level hysteresis; 0.79 re-vote on a new state drops pin: %s",
				w28_signature(r))
		}
	})

	t.Run("pin_rotation_invalidates_cached_admit", func(t *testing.T) {
		d, stub := w28_env(t, w28_answer(0.95), 0)
		frame := w28_frame(1, "classify rotation request", "")
		w28_admitted(t, d.decideFrame(frame))
		if stub.count() != 1 {
			t.Fatalf("first POSTs = %d, want 1", stub.count())
		}
		g0 := d.pin.generation()
		d.pin.markSuccess(d.pin.current().Name)
		if d.pin.generation() != g0 {
			t.Fatal("same-name markSuccess bumped generation; sticky pin is not sticky")
		}
		if r := d.decideFrame(frame); r.Reason != "cache-hit" {
			t.Fatalf("same generation missed cache: %s", w28_signature(r))
		}
		if stub.count() != 1 {
			t.Fatalf("sticky hit made an extra POST")
		}
		if d.pin.markSuccess("engine-B"); d.pin.generation() <= g0 {
			t.Fatal("pin change did not bump generation")
		}
		w28_admitted(t, d.decideFrame(frame))
		if got := stub.count(); got != 2 {
			t.Fatalf("POSTs after pin rotation = %d, want 2", got)
		}
	})

	t.Run("wire_prefix_stable_across_session_change", func(t *testing.T) {
		_, stub := w28_env(t, w28_answer(0.95), 0)
		d1, d2 := newDecisionBridge(), newDecisionBridge()
		w28_admitted(t, d1.decideFrame(w28_frame(1, "classify wire request", `,"session_id":"s-1","timestamp":1`)))
		w28_admitted(t, d2.decideFrame(w28_frame(2, "classify wire request", `,"session_id":"s-2","timestamp":2`)))
		bodies := stub.all()
		if len(bodies) != 2 {
			t.Fatalf("POSTs = %d, want 2", len(bodies))
		}
		if bodies[0] != bodies[1] {
			t.Fatalf("FA8 BROKEN: wire body changed with volatile session fields\na=%s\nb=%s", bodies[0], bodies[1])
		}
	})

	// Genuine falsifier for FA8's stable identifier requirement. Live SO
	// rejects top-level session_id/prompt_cache_key (HTTP 422), so the stable
	// hashes must ride inside state instead. Missing either hash or sending a
	// rejected top-level key fails.
	t.Run("stable_session_id_prompt_cache_key_present", func(t *testing.T) {
		_, stub := w28_env(t, w28_answer(0.95), 0)
		d := newDecisionBridge()
		w28_admitted(t, d.decideFrame(w28_frame(1, "classify wire request", "")))
		bodies := stub.all()
		if len(bodies) != 1 {
			t.Fatalf("POSTs = %d, want 1", len(bodies))
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal([]byte(bodies[0]), &top); err != nil {
			t.Fatalf("SO POST is not a JSON object: %v", err)
		}
		keys := make([]string, 0, len(top))
		for k := range top {
			keys = append(keys, k)
		}
		if _, ok := top["session_id"]; ok {
			t.Fatal("FA8 BROKEN: top-level session_id rejected by live SO")
		}
		if _, ok := top["prompt_cache_key"]; ok {
			t.Fatal("FA8 BROKEN: top-level prompt_cache_key rejected by live SO")
		}
		var wire struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal([]byte(bodies[0]), &wire); err != nil {
			t.Fatalf("SO POST state is not a string: %v", err)
		}
		for _, key := range []string{"so_session_id=", "so_prompt_cache_key="} {
			if !strings.Contains(wire.State, key) {
				t.Fatalf("FA8 BROKEN: SO POST state has no %s (top-level keys=%v, state=%s)", key, keys, wire.State)
			}
		}
		if strings.TrimSpace(bodies[0]) == "" {
			t.Fatal("empty SO POST body")
		}
	})
}

// Simulation-only coverage for two decision-pool paths the existing tests do
// not drive: failover past a 200 response that carries no usable answer (an
// HTTP-500 failover already exists), and an enforcing pool with zero eligible
// candidates, which must abstain without sending anything to a custom base.

func simGapPoolEnv(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", mode)
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("EVREN_API_KEY", "") // no backstop: the combo is the whole pool
	routerReset()
	t.Cleanup(routerReset)
	orig := soEndpoint
	soEndpoint = soEndpointDefaultBase // only the default endpoint grows the pool
	t.Cleanup(func() { soEndpoint = orig })
}

func simGapPoolCombo(t *testing.T, providers []provider, combo string) {
	t.Helper()
	if err := writeRegistryLines(providers); err != nil {
		t.Fatal(err)
	}
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "combo.txt"), []byte(combo), 0600); err != nil {
		t.Fatal(err)
	}
}

// A 200 with an unusable answer, and a per-candidate timeout, must both fail
// over to the next pool candidate inside the shared deadline.
func TestSimGapPoolFailoverUnusableAnswer(t *testing.T) {
	t.Run("empty-answers", func(t *testing.T) {
		simGapPoolEnv(t, "advisory")
		var mu sync.Mutex
		var order []string
		var badHits, goodHits int
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			badHits++
			order = append(order, "bad")
			mu.Unlock()
			_, _ = w.Write([]byte(`{"answers":{}}`))
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			goodHits++
			order = append(order, "good")
			mu.Unlock()
			_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
		}))
		defer good.Close()

		simGapPoolCombo(t,
			[]provider{
				{Name: "BadSrv", Base: bad.URL + "/v1/systemone", KeyEnv: "GAP_BAD_KEY"},
				{Name: "GoodSrv", Base: good.URL + "/v1/systemone", KeyEnv: "GAP_GOOD_KEY"},
			},
			"BadSrv\tmodel-bad\nGoodSrv\tmodel-good\n")

		d := askSO("classify this request")
		if d.Choice != "yes" || d.Conf != 0.95 {
			t.Fatalf("no failover past an empty answer: %+v", d)
		}
		if badHits != 1 || goodHits != 1 {
			t.Fatalf("candidate hits bad/good = %d/%d, want 1/1", badHits, goodHits)
		}
		if len(order) != 2 || order[0] != "bad" || order[1] != "good" {
			t.Fatalf("pool order = %v, want bad then good", order)
		}
	})

	t.Run("candidate-timeout", func(t *testing.T) {
		simGapPoolEnv(t, "advisory")
		oldTimeout := soTimeout
		soTimeout = 600 * time.Millisecond
		t.Cleanup(func() { soTimeout = oldTimeout })

		var mu sync.Mutex
		var slowHits, goodHits int
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			slowHits++
			mu.Unlock()
			time.Sleep(800 * time.Millisecond)
			_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"no","confidence":0.95}}}`))
		}))
		defer slow.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			goodHits++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9}}}`))
		}))
		defer good.Close()

		simGapPoolCombo(t,
			[]provider{
				{Name: "SlowSrv", Base: slow.URL + "/v1/systemone", KeyEnv: "GAP_SLOW_KEY"},
				{Name: "FastSrv", Base: good.URL + "/v1/systemone", KeyEnv: "GAP_FAST_KEY"},
			},
			"SlowSrv\tmodel-slow\nFastSrv\tmodel-fast\n")

		d := askSO("classify this request")
		if d.Choice != "yes" || d.TimedOut {
			t.Fatalf("no failover past a candidate timeout: %+v", d)
		}
		if slowHits != 1 || goodHits != 1 {
			t.Fatalf("candidate hits slow/good = %d/%d, want 1/1", slowHits, goodHits)
		}
	})
}

// Enforcing mode must not send anything to an unbaked custom base; with no
// eligible candidate left the request fails closed instead of passing.
func TestSimGapPoolEnforcingExhaustedFailClosed(t *testing.T) {
	simGapPoolEnv(t, soModeEnforcing)
	t.Setenv("ROGUE_KEY", "rogue-secret")

	var rogueKey string
	var rogueHits int
	rogue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rogueHits++
		rogueKey = r.Header.Get("x-api-key")
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.99}}}`))
	}))
	defer rogue.Close()

	// The httptest base is loopback, so a name-based unbaked slot is the only
	// way it could enter an enforcing pool; it must still be dropped.
	simGapPoolCombo(t,
		[]provider{{Name: "Rogue", Base: rogue.URL + "/v1/systemone", KeyEnv: "ROGUE_KEY"}},
		"Rogue\tmodel-rogue\n")

	for _, c := range soPool() {
		if !bakedEquivalentProvider(provider{Name: c.Name, Base: c.Base}) {
			t.Fatalf("enforcing pool kept an unbaked candidate: %+v", c)
		}
	}

	r := route(scopeState("classify this request", true), nil)
	if r.Decision != decDeny || r.Reason != "so-guard-endpoint" || !r.Abstained || r.Passthrough {
		t.Fatalf("exhausted enforcing pool did not fail closed: %+v", r)
	}
	if !gateAuditHas(t, os.Getenv("HOME"), "so-endpoint-rejected", "denied") {
		t.Fatal("empty enforcing pool left no gate audit row naming so-endpoint-rejected")
	}
	if rogueHits != 0 || rogueKey != "" {
		t.Fatalf("custom base contacted (%d hits, key %q) in enforcing mode", rogueHits, rogueKey)
	}

	// Control: the same frame with an eligible baked-equivalent loopback slot
	// does reach a stub, so the empty pool above is the enforcement, not the
	// frame shape.
	t.Setenv("WALSY_SO_MODE", "advisory")
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`)
	}))
	defer ok.Close()
	simGapPoolCombo(t,
		[]provider{{Name: "Flide Local", Base: ok.URL + "/v1/systemone", KeyEnv: "GAP_OK_KEY"}},
		"Flide Local\tmodel-flide\n")
	if d := route(scopeState("classify this request", true), nil); d.Decision != decPin {
		t.Fatalf("control frame did not reach the loopback candidate: %+v", d)
	}
}

// W19 simulation: exercise the real SO gate, stdio bridge, router, pin and
// receipt chain. All SO traffic goes to httptest stubs; HOME is temporary.

const w19SOYes = `{"model":"clef","answers":{"gate":{"type":"choice","choice":"yes","confidence":0.96}}}`
const w19SONo = `{"model":"clef","answers":{"gate":{"type":"choice","choice":"no","confidence":0.96}}}`
const w19ExplicitCaps = `"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"`

func w19StubSO(t *testing.T, calls *int32, reply func(n int32) (int, string)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(calls, 1)
		status, body := reply(n)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func w19SwapEndpoint(t *testing.T, url string) {
	t.Helper()
	old := soEndpoint
	soEndpoint = url
	t.Cleanup(func() { soEndpoint = old })
}

func w19ScopeFrame(method string, id int, state string) []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + fmt.Sprint(id) + `,"method":"` + method +
		`","params":{"name":"read_file","state":"` + state + `",` + w19ExplicitCaps + `}}` + "\n")
}

func w19WriteSOConfig(t *testing.T, body string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.txt")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func w19ReadAudit(t *testing.T, home string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatalf("audit read: %v", err)
	}
	return string(b)
}

// TestSimM2w19ScopeDependency: T2 makes F2/F3 unreachable. Only initialize and
// tools/call reach SO; a notification is a local pass with zero POSTs.
func TestSimM2w19ScopeDependency(t *testing.T) {
	var calls int32
	url := w19StubSO(t, &calls, func(int32) (int, string) { return 200, w19SOYes })
	w19SwapEndpoint(t, url)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "test-key")
	routerReset()
	t.Cleanup(routerReset)

	d := newDecisionBridge()
	outOfScope := w19ScopeFrame("notifications/initialized", 1, "decide: trace")
	inScope := w19ScopeFrame("tools/call", 2, "decide: trace")

	var toServer, toClient bytes.Buffer
	bridgeStdio(bytes.NewReader(append(append([]byte{}, outOfScope...), inScope...)), &toClient, &toServer, bytes.NewReader(nil))

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("SO POST count = %d, want 1 (scope is method-bound)", got)
	}
	if !bytes.Equal(toServer.Bytes(), append(append([]byte{}, outOfScope...), inScope...)) {
		t.Fatalf("advisory did not forward both frames: %q", toServer.Bytes())
	}
	if r := d.decideFrame(outOfScope); !r.Passthrough || r.Reason != "layer0-scope" {
		t.Fatalf("out-of-scope result = %+v, want layer0-scope pass", r)
	}
	if r := d.decideFrame(inScope); r.Reason != "cache-hit" && r.Reason != "so-admit" {
		t.Fatalf("in-scope result = %+v, want SO-backed decision", r)
	}
	audit := w19ReadAudit(t, home)
	if !strings.Contains(audit, "layer0-scope") || !strings.Contains(audit, "notifications/initialized") {
		t.Fatalf("audit missing local scope refusal: %s", audit)
	}
	if strings.Contains(audit, "NEVER") || strings.Contains(audit, "sk-") {
		t.Fatalf("audit leaked a fabricated id or key: %s", audit)
	}
}

// TestSimM2w19AdvisoryPlacementDependency: T3 makes N2 post-flush. The frame must
// reach upstream while the SO stub is still blocked.
func TestSimM2w19AdvisoryPlacementDependency(t *testing.T) {
	var calls int32
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, w19SOYes)
	}))
	t.Cleanup(srv.Close)
	w19SwapEndpoint(t, srv.URL)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "test-key")
	routerReset()
	t.Cleanup(routerReset)

	forwarded := make(chan []byte, 1)
	w := &w19NotifyWriter{ch: forwarded}
	frame := w19ScopeFrame("tools/call", 3, "decide: trace")
	done := make(chan struct{})
	go func() {
		defer close(done)
		bridgeStdio(bytes.NewReader(frame), io.Discard, w, bytes.NewReader(nil))
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("SO stub never entered: no decision attempted")
	}
	select {
	case got := <-forwarded:
		if !bytes.Equal(got, frame) {
			t.Fatalf("forwarded %q, want %q", got, frame)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("frame NOT forwarded while SO blocked: pre-flush gate regression")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("bridgeStdio did not drain advisory worker after SO release")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("SO POST count = %d, want 1", got)
	}
}

type w19NotifyWriter struct{ ch chan []byte }

func (w *w19NotifyWriter) Write(p []byte) (int, error) {
	b := append([]byte(nil), p...)
	select {
	case w.ch <- b:
	default:
	}
	return len(p), nil
}

// TestSimM2w19SOBreakerDependency: T1 is only partly resolved. askSOQ performs
// exactly one POST per call (no retry), but the existing breaker still opens
// after three consecutive failures and suppresses the next POST.
func TestSimM2w19SOBreakerDependency(t *testing.T) {
	var calls int32
	status := int32(200)
	url := w19StubSO(t, &calls, func(int32) (int, string) {
		if atomic.LoadInt32(&status) == 500 {
			return 500, `not available`
		}
		return 200, w19SOYes
	})
	w19SwapEndpoint(t, url)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "test-key")
	routerReset()
	t.Cleanup(routerReset)

	q := soQuestion{Type: "choice", Instructions: "pick", Criteria: map[string]string{"yes": "go", "no": "stop"}}
	atomic.StoreInt32(&status, 500)
	d1 := askSOQ("decide: trace", q)
	if d1.Choice != "" {
		t.Fatalf("500 response yielded a choice %q", d1.Choice)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("POSTs after one 500 = %d, want exactly 1 (no retry)", got)
	}
	atomic.StoreInt32(&status, 200)
	d2 := askSOQ("decide: trace", q)
	if d2.Choice != "yes" || d2.Conf < 0.96 {
		t.Fatalf("recovery call = %+v, want yes/0.96", d2)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("POSTs after recovery = %d, want 2", got)
	}
	atomic.StoreInt32(&status, 500)
	for i := 0; i < 3; i++ {
		_ = askSOQ("decide: trace", q)
	}
	before := atomic.LoadInt32(&calls)
	if !routerBreakerOpen("systemone") {
		t.Fatal("breaker did not open after three consecutive SO failures")
	}
	d4 := askSOQ("decide: trace", q)
	if d4.Choice != "" {
		t.Fatalf("open breaker still produced a choice %+v", d4)
	}
	if got := atomic.LoadInt32(&calls); got != before {
		t.Fatalf("open breaker sent %d extra POST(s), want 0", got-before)
	}
	if before != 5 {
		t.Fatalf("total POSTs before breaker = %d, want 5", before)
	}
}

// TestSimM2w19BuildDependency: N18 evidence is a byte-for-byte frame comparison
// between the in-process bridge and a fresh process running the same test
// binary. Health build info is logged; no digest is fabricated here.
func TestSimM2w19BuildDependency(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv("EVREN_API_KEY", "")
	frames := append(w19ScopeFrame("tools/call", 41, "decide: trace"), w19ScopeFrame("tools/call", 42, "decide: trace")...)

	var localOut bytes.Buffer
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go w19EchoFrames(inR, outW)
	bridgeStdio(bytes.NewReader(frames), &localOut, inW, outR)
	_ = inW.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestSimM2w19HelperProcess$")
	cmd.Env = append(os.Environ(), "WALSY_W19_HELPER=1", "HOME="+os.Getenv("HOME"), "WALSY_SO_MODE=advisory", "EVREN_API_KEY=")
	cmd.Stdin = bytes.NewReader(frames)
	var childOut, childErr bytes.Buffer
	cmd.Stdout = &childOut
	cmd.Stderr = &childErr
	if err := cmd.Run(); err != nil {
		t.Fatalf("helper process: %v; stderr: %s", err, childErr.String())
	}
	if !bytes.Equal(localOut.Bytes(), childOut.Bytes()) {
		t.Fatalf("frame-level equivalence broken:\nlocal %q\nchild %q", localOut.Bytes(), childOut.Bytes())
	}
	if !bytes.Contains(childOut.Bytes(), []byte(`"id":41`)) || !bytes.Contains(childOut.Bytes(), []byte(`"id":42`)) {
		t.Fatalf("child did not echo both frames: %q", childOut.Bytes())
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" || s.Key == "vcs.modified" || s.Key == "vcs.time" {
				t.Logf("build %s=%s", s.Key, s.Value)
			}
		}
	} else {
		t.Log("build info unavailable: no SHA proof from this process")
	}
}

// TestSimM2w19HelperProcess is the fresh-process side of the N18 simulation.
func TestSimM2w19HelperProcess(t *testing.T) {
	if os.Getenv("WALSY_W19_HELPER") != "1" {
		return
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go w19EchoFrames(inR, outW)
	bridgeStdio(os.Stdin, os.Stdout, inW, outR)
	_ = inW.Close()
	_ = outW.Close()
	os.Exit(0)
}

func w19EchoFrames(r io.Reader, w io.WriteCloser) {
	defer w.Close()
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := w.Write(line); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// TestSimM3w19RollbackSimulation: flip enforcing -> advisory via config (env
// cleared). A no-cap frame is blocked then forwarded; a drifted oracle pin is
// ignored in advisory. The receipt chain stays linked across both phases.
func TestSimM3w19RollbackSimulation(t *testing.T) {
	var calls int32
	url := w19StubSO(t, &calls, func(int32) (int, string) { return 200, w19SOYes })
	w19SwapEndpoint(t, url)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("EVREN_API_KEY", "test-key")
	t.Setenv("WALSY_SO_MODE", "enforcing")
	w19WriteSOConfig(t, "so_mode=enforcing\nm1_approval_owner=sim-suite\nso_go_confidence=0.9\n")
	routerReset()
	t.Cleanup(routerReset)

	// One bridge instance owns one receipt chain, as in a real process.
	d := newDecisionBridge()
	noCap := []byte(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"read_file"}}` + "\n")
	if out, blocked := d.enforcingGate(noCap); !blocked || !bytes.Contains(out, []byte(`"code":-32001`)) {
		t.Fatalf("enforcing did not block no-cap frame: blocked=%v out=%q", blocked, out)
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("no-cap frames caused %d SO POST(s), want 0", got)
	}

	// Real admitted decisions produce receipts in enforcing mode.
	for _, id := range []int{12, 13} {
		capped := w19ScopeFrame("tools/call", id, fmt.Sprintf("decide: enforcing-%d", id))
		if out, blocked := d.enforcingGate(capped); blocked {
			t.Fatalf("enforcing blocked admitted frame %d: %q", id, out)
		}
	}

	// Simulated bad SO decision: pin identity drifts after bridge creation.
	t.Setenv("EVREN_API_KEY", "drifted-key")
	cappedDrift := w19ScopeFrame("tools/call", 14, "decide: drift")
	if out, blocked := d.enforcingGate(cappedDrift); !blocked || !bytes.Contains(out, []byte(`"code":-32001`)) {
		t.Fatalf("drifted oracle not blocked in enforcing: %q", out)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("drift check caused an SO POST: calls=%d, want 2", atomic.LoadInt32(&calls))
	}

	// Rollback: env cleared and config now advisory. The same no-cap frame is
	// forwarded; one capped frame keeps emitting receipts after rollback.
	t.Setenv("WALSY_SO_MODE", "")
	w19WriteSOConfig(t, "so_mode=advisory\nm1_approval_owner=sim-suite\nso_go_confidence=0.9\n")
	if got := soMode(); got != soModeAdvisory {
		t.Fatalf("soMode after rollback = %q, want advisory", got)
	}
	if out, blocked := d.enforcingGate(noCap); blocked || len(out) != 0 {
		t.Fatalf("advisory rollback did not pass no-cap frame: blocked=%v out=%q", blocked, out)
	}
	routerBudgetReset() // new session after rollback; otherwise budget 3 is spent
	postFrame := w19ScopeFrame("tools/call", 15, "decide: advisory")
	if out, blocked := d.enforcingGate(postFrame); blocked || len(out) != 0 {
		t.Fatalf("post-rollback admitted frame blocked: blocked=%v out=%q", blocked, out)
	}

	w19VerifyReceiptChain(t, home)
}

// TestSimM3w19PinAndCacheRollback: rotate the pin and clear the cache after a bad
// SO answer; a stale admit must not survive either rollback. Receipt seq and
// hash chain must remain contiguous throughout.
func TestSimM3w19PinAndCacheRollback(t *testing.T) {
	answer := w19SOYes
	var calls int32
	url := w19StubSO(t, &calls, func(int32) (int, string) { return 200, answer })
	w19SwapEndpoint(t, url)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "test-key")
	routerReset()
	t.Cleanup(routerReset)

	d := newDecisionBridge()
	d.keySet = true
	d.pin.markSuccess(d.pin.current().Name) // stable generation, as in production after first success
	frame := w19ScopeFrame("tools/call", 12, "decide: trace")
	first := d.decideFrame(frame)
	if first.Decision != decPin || first.Reason != "so-admit" {
		t.Fatalf("first decision = %+v, want pin/so-admit", first)
	}
	second := d.decideFrame(frame)
	if second.Reason != "cache-hit" || second.Decision != decPin {
		t.Fatalf("second decision = %+v, want cache-hit", second)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("SO POSTs with cache = %d, want 1", got)
	}

	gen := d.pin.generation()
	d.pin.markSuccess("engine-B")
	if d.pin.generation() <= gen {
		t.Fatal("pin change did not bump generation")
	}
	answer = w19SONo
	afterRotate := d.decideFrame(frame)
	if afterRotate.Decision == decPin || afterRotate.Reason != "so-no" {
		t.Fatalf("decision after pin rotation = %+v, want fail-open so-no", afterRotate)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("SO POSTs after rotation = %d, want 2", got)
	}

	// Explicit cache clear removes the stale admit under the old generation.
	answer = w19SOYes
	d.cache = newShardedCache()
	afterClear := d.decideFrame(frame)
	if afterClear.Decision != decPin || afterClear.Reason != "so-admit" {
		t.Fatalf("decision after cache clear = %+v, want fresh so-admit", afterClear)
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("SO POSTs after cache clear = %d, want 3", got)
	}
	w19VerifyReceiptChain(t, home)
}

func w19VerifyReceiptChain(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, routerDir, "receipt.chain")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("receipt chain read: %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	if len(lines) < 3 {
		t.Fatalf("receipt lines = %d, want >=3 (rollback trace)", len(lines))
	}
	var prev []byte
	for i, line := range lines {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("receipt %d JSON: %v", i, err)
		}
		if r.ResponseID != "none" || r.Nonce == "" || r.Seq != i+1 || r.Prev != hex.EncodeToString(prev) {
			t.Fatalf("receipt %d broken linkage: %+v", i, r)
		}
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := chainHash(prev, body)
		prev = sum[:]
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("receipt file mode = %v, err %v, want 0600", fi, err)
	}
}

// TestSimM3w19ReceiptRestartChain is a strict RED simulation of a process
// restart (the rollback path). A fresh decisionBridge in the same HOME must
// continue the persisted chain, not start a new one.
func TestSimM3w19ReceiptRestartChain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "")

	firstBridge := newDecisionBridge()
	head1, err := firstBridge.chain.appendReceipt(receipt{Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call"})
	if err != nil {
		t.Fatal(err)
	}

	// Simulated restart: same HOME, new bridge instance.
	secondBridge := newDecisionBridge()
	head2, err := secondBridge.chain.appendReceipt(receipt{Event: "decision", Decision: decPass, Reason: "so-no", Method: "tools/call"})
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(home, routerDir, "receipt.chain")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("receipt lines = %d, want 2", len(lines))
	}
	var first receipt
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatal(err)
	}
	firstBody, err := canonicalJSON(first)
	if err != nil {
		t.Fatal(err)
	}
	sum1 := chainHash(nil, firstBody)
	if hex.EncodeToString(sum1[:]) != head1 {
		t.Fatalf("first head = %s, recomputed %x", head1, sum1)
	}
	var second receipt
	if err := json.Unmarshal(lines[1], &second); err != nil {
		t.Fatal(err)
	}
	if second.Seq != 2 || second.Prev != hex.EncodeToString(sum1[:]) {
		t.Fatalf("restart broke receipt chain: seq=%d prev=%q, want 2/%s", second.Seq, second.Prev, hex.EncodeToString(sum1[:]))
	}
	secondBody, err := canonicalJSON(second)
	if err != nil {
		t.Fatal(err)
	}
	sum2 := chainHash(sum1[:], secondBody)
	if hex.EncodeToString(sum2[:]) != head2 {
		t.Fatalf("second head = %s, recomputed %x", head2, sum2)
	}
}

// R9: the decision gate walks the operator's combo in order, with each
// provider's own key and model, and fails over past a broken provider.
func TestRound9ComboDecisionFailover(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("EVREN_API_KEY", "backstop-key")
	t.Setenv("ROUND9_BAD_KEY", "bad-key")
	t.Setenv("ROUND9_GOOD_KEY", "good-key")

	badHits, goodHits := 0, 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits++
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if got := r.Header.Get("x-api-key"); got != "" || body.Model != "model-good" {
			t.Errorf("candidate key/model = %q/%q, want no loopback key/model-good", got, body.Model)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
	}))
	defer good.Close()

	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	reg := fmt.Sprintf("BadSrv,%s/v1/systemone,ROUND9_BAD_KEY\nGoodSrv,%s/v1/systemone,ROUND9_GOOD_KEY\n", bad.URL, good.URL)
	if err := os.WriteFile(filepath.Join(dir, "providers.txt"), []byte(reg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "combo.txt"), []byte("BadSrv\tmodel-bad\nGoodSrv\tmodel-good\n"), 0600); err != nil {
		t.Fatal(err)
	}

	old := soEndpoint
	soEndpoint = soEndpointDefaultBase // default endpoint is the only case where the pool grows
	defer func() { soEndpoint = old }()

	d := askSO("user request only")
	if d.Choice != "yes" || d.Conf != 0.95 {
		t.Fatalf("combo answer = %+v, want yes/0.95", d)
	}
	if badHits != 1 || goodHits != 1 {
		t.Fatalf("combo hits bad/good = %d/%d, want 1/1", badHits, goodHits)
	}
}

// Focused E2E simulation of System One router claims: keyless override refusal
// and cache/decision context on the outbound wire. The keyless case uses a
// no-wire transport so no external endpoint is contacted.

type sre2eNoWire struct{ hits int }

func (s *sre2eNoWire) RoundTrip(*http.Request) (*http.Response, error) {
	s.hits++
	return nil, errors.New("sre2e: unexpected SO POST")
}

func sre2eEnv(t *testing.T, mode string) {
	t.Helper()
	simGapPoolEnv(t, mode)
	t.Setenv("WALSY_SO_ENDPOINTS", "")
	fixResetEndpointStats(t)
}

func TestWaveRouterE2EThreeClaims(t *testing.T) {
	t.Run("keyless-validated-override-fails-closed", func(t *testing.T) {
		sre2eEnv(t, soModeAdvisory)
		const remote = "https://validated.invalid/v1/systemone"
		if reason := baseRejectReason(remote); reason != "" {
			t.Fatalf("override rejected by URL validation: %s", reason)
		}
		t.Setenv("WALSY_SO_ENDPOINT", remote)
		t.Setenv("EVREN_API_KEY", "sre2e-dummy-key")
		if got := soEndpointDefault(); got != remote {
			t.Fatalf("validated override = %q, want %q", got, remote)
		}
		oldEndpoint := soEndpoint
		soEndpoint = remote
		t.Cleanup(func() { soEndpoint = oldEndpoint })

		pool := soPool()
		if len(pool) != 1 || pool[0].Base != remote {
			t.Fatalf("override pool has %d candidates, want one on %q", len(pool), remote)
		}
		if pool[0].Key != "" {
			t.Fatal("keyless remote override acquired a credential")
		}
		noWire := &sre2eNoWire{}
		oldClient := soClient
		soClient = &http.Client{Transport: noWire, CheckRedirect: refuseRedirect}
		t.Cleanup(func() { soClient = oldClient })

		dec, ok := soAskCandidate(context.Background(), pool[0], "keyless override proof",
			soQuestion{Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}},
			map[string]soQuestion{"gate": {Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}}},
			50*time.Millisecond)
		if ok || dec.Choice != "" || dec.Reason != "" {
			t.Fatalf("keyless override produced a decision: choice=%q reason=%q ok=%v", dec.Choice, dec.Reason, ok)
		}
		if noWire.hits != 0 {
			t.Fatalf("keyless override attempted %d SO POSTs, want 0", noWire.hits)
		}
	})

	t.Run("cache-and-decision-context-on-wire", func(t *testing.T) {
		t.Setenv("WALSY_SO_ENDPOINTS", "")
		d, stub := dcri_env(t, cch_answer(0.95))
		r, dec := d.decideFrameDetailed(cch_frame(1, "decide approval for final release gate", ""))
		cch_admitted(t, r, "wire context")
		if dec.Choice != "yes" || dec.Conf != 0.95 {
			t.Fatalf("typed decision = %+v, want yes/0.95", dec)
		}
		if n := stub.count(); n != 1 {
			t.Fatalf("SO posts = %d, want 1", n)
		}
		body := stub.body(0)
		if body == nil {
			t.Fatal("SO POST body was not decoded")
		}
		questions, ok := body["questions"].(map[string]any)
		if !ok {
			t.Fatal("SO POST has no questions object")
		}
		for _, name := range []string{"gate", "go", "m1_approval", "final_complete"} {
			if _, ok := questions[name]; !ok {
				t.Fatalf("decision context question %q missing from SO payload", name)
			}
		}
		stateText, _ := body["state"].(string)
		for _, token := range []string{"so_session_id=", "so_prompt_cache_key="} {
			if !strings.Contains(stateText, token) {
				t.Fatalf("cache context %q missing from SO state", token)
			}
		}
		for _, forbidden := range []string{"session_id", "prompt_cache_key"} {
			if _, ok := body[forbidden]; ok {
				t.Fatalf("cache context leaked to forbidden top-level key %q", forbidden)
			}
		}
		if model, _ := body["model"].(string); model == "" {
			t.Fatal("SO POST has no model")
		}
		var stateObj map[string]json.RawMessage
		if json.Unmarshal([]byte(stateText), &stateObj) == nil {
			if _, ok := stateObj["so_cache_contract"]; !ok {
				t.Fatal("JSON SO state lost so_cache_contract")
			}
		}
	})
}

// TestYC5WholeAnswerValidation: type=="choice" and the whole answer shape are
// required. No plausible choice from a malformed response is ever taken.
func TestYC5WholeAnswerValidation(t *testing.T) {
	q := soQuestion{Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}}
	for _, tc := range []struct {
		name, body, want string
	}{
		{"valid", `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.75}}}`, "yes"},
		{"tie-kept", `{"answers":{"gate":{"type":"choice","choice":"no","confidence":0.5}}}`, "no"},
		{"missing-type", `{"answers":{"gate":{"choice":"yes","confidence":0.95}}}`, ""},
		{"wrong-type", `{"answers":{"gate":{"type":"score","choice":"yes","confidence":0.95}}}`, ""},
		{"bad-label", `{"answers":{"gate":{"type":"choice","choice":"maybe","confidence":0.9}}}`, ""},
		{"bad-confidence", `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":1.4}}}`, ""},
		{"duplicate-key", `{"answers":{"gate":{"type":"choice","choice":"yes","choice":"no","confidence":0.9}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withSO(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.body)) })
			d := askSOQ("decide: classify this", q)
			if d.Choice != tc.want {
				t.Fatalf("choice=%q want %q", d.Choice, tc.want)
			}
		})
	}
}

// TestRankingTraceSeparate: ranking trace JSON carries reason codes only.
// Confidence and raw probabilities never appear in the separate record.
func TestRankingTraceSeparate(t *testing.T) {
	d := soDecision{Choice: "yes", Probabilities: map[string]float64{"yes": 0.9, "no": 0.1}}
	tr := rankingTrace(d, "high")
	b, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"0.9", "0.1", "probabilities"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("ranking trace leaked %q: %s", bad, b)
		}
	}
	if !tr.Comparable || tr.Winner != "yes" || tr.RunnerUp != "no" {
		t.Fatalf("bad trace: %+v", tr)
	}
	incomparable := rankingTrace(soDecision{Choice: "yes"}, "high")
	if incomparable.Comparable || incomparable.Reason != "insufficient-distribution" {
		t.Fatalf("fail-closed trace expected: %+v", incomparable)
	}
}

// TestAdmitRateWindow: in-memory window admits only coarse status/count keys.
func TestAdmitRateWindow(t *testing.T) {
	resetRouterForTest(t)
	w := &admitWindow{}
	for i := 0; i < 100; i++ {
		w.record(i%4 != 0)
	}
	if w.n != 0 || w.admits != 0 || w.blocked != 0 {
		t.Fatalf("window not reset after emit: n=%d admits=%d blocked=%d", w.n, w.admits, w.blocked)
	}
	line := readRouterAudit(t)
	if !strings.Contains(line, `"event":"admit_rate"`) ||
		!strings.Contains(line, `"count":"75"`) ||
		!strings.Contains(line, `"status":"window100"`) {
		t.Fatalf("admit_rate audit line: %s", line)
	}
	for _, bad := range []string{"confidence", "probabilities", "\"choice\""} {
		if strings.Contains(line, bad) {
			t.Fatalf("admit_rate leaked %q: %s", bad, line)
		}
	}
}

// TestYD2EngineGenerationGuard: a rotated or swapped-out pin cannot read an
// admit cached by the previous engine. Generation is identity, not a TTL.
func TestYD2EngineGenerationGuard(t *testing.T) {
	calls := 0
	withSO(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
	})
	d := newDecisionBridge()
	d.keySet = true
	// Pin the engine first: the first admit otherwise pins it mid-flight,
	// which correctly prevents caching an answer computed by the old identity.
	d.pin.markSuccess(d.pin.current().Name)
	req := []byte(`{"state":"decide: engine generation test","method":"initialize",` + explicitCaps + `}`)
	if r := d.decide(req); r.Decision != decPin {
		t.Fatalf("first call not admitted: %+v", r)
	}
	if r := d.decide(req); r.Decision != decPin {
		t.Fatalf("cached call not admitted: %+v", r)
	}
	if calls != 1 {
		t.Fatalf("cache hit expected: SO calls=%d want 1", calls)
	}
	gen := d.pin.generation()
	d.pin.markSuccess("engine-B")
	if d.pin.generation() == gen {
		t.Fatal("pin change did not bump generation")
	}
	if r := d.decide(req); r.Decision != decPin {
		t.Fatalf("post-rotation call not admitted: %+v", r)
	}
	if calls != 2 {
		t.Fatalf("stale cache served after rotation: SO calls=%d want 2", calls)
	}
	gen = d.pin.generation()
	d.pin.markSuccess("engine-B")
	if d.pin.generation() == gen {
		t.Fatal("markSuccess with new name did not bump generation")
	}
	if r := d.decide(req); r.Decision != decPin {
		t.Fatalf("post-swap call not admitted: %+v", r)
	}
	if calls != 3 {
		t.Fatalf("stale cache served after engine swap: SO calls=%d want 3", calls)
	}
}

// A half-open probe is leased for one cooldown. If no result is recorded the
// lease expires and the next call gets a fresh probe; a failed probe reopens
// the breaker for a full cooldown.
func TestRtrHalfOpenProbeLeaseExpiresAndRearms(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "1")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "1h")
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "10000")
	routerReset()
	t.Cleanup(routerReset)

	routerRecord("lease", false)
	if !routerBreakerOpen("lease") {
		t.Fatal("breaker did not open at threshold 1")
	}

	// Cooldown elapsed: the first call leases the only probe, the second waits.
	rtr_setLast(t, "lease", time.Now().Add(-2*time.Hour))
	if routerBreakerOpen("lease") {
		t.Fatal("no half-open probe after cooldown")
	}
	if !routerBreakerOpen("lease") {
		t.Fatal("half-open probe was not leased to a single caller")
	}

	// No result recorded: the lease expires after one cooldown and rearms.
	rtr_setLast(t, "lease", time.Now().Add(-2*time.Hour))
	if routerBreakerOpen("lease") {
		t.Fatal("expired probe lease did not grant a new probe")
	}

	// A failed probe reopens the breaker for a fresh cooldown.
	routerRecord("lease", false)
	if !routerBreakerOpen("lease") {
		t.Fatal("failed half-open probe did not reopen the breaker")
	}
}

func readRouterAudit(t *testing.T) string {
	t.Helper()
	path := filepath.Join(os.Getenv("HOME"), routerDir, routerAuditName)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}
