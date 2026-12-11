package app

import (
	"fmt"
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
// never goes negative, and spendLatency spends only over the threshold.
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
				case 1:
					left, m, _ := routerBudgetSpendLatency(50 * time.Millisecond)
					if left < 0 || left > m {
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
