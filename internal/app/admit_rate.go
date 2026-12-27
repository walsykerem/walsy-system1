package app

import (
	"math"
	"strconv"
	"sync"
)

// admitReasonsCap bounds the coarse reason baseline kept for operator feedback.
const admitReasonsCap = 16

// admitWindow counts admitted vs blocked decisions in memory. Only coarse
// counts and short reason codes reach routerAudit/health; no raw confidence or
// label is kept or logged.
type admitWindow struct {
	mu      sync.Mutex
	n       int
	admits  int
	blocked int
	reasons map[string]int
}

// admitCounts is a mutex-safe copy for health/operator surfaces.
type admitCounts struct {
	N, Admits, Blocked int
	Reasons            map[string]int
}

// record counts one decision. reason is optional and must be a coarse code;
// raw labels and confidence never enter the baseline.
func (w *admitWindow) record(admitted bool, reason ...string) {
	w.mu.Lock()
	w.n++
	if admitted {
		w.admits++
	} else {
		w.blocked++
	}
	if len(reason) > 0 {
		r := reason[0]
		if len(r) > 32 {
			r = r[:32]
		}
		// A reason already in the map keeps counting even at the cap; only a
		// brand-new reason past the cap is dropped.
		if _, known := w.reasons[r]; r != "" && (known || len(w.reasons) < admitReasonsCap) {
			if w.reasons == nil {
				w.reasons = make(map[string]int, admitReasonsCap)
			}
			w.reasons[r]++
		}
	}
	emit := w.n%100 == 0
	n, admits, blocked := w.n, w.admits, w.blocked
	if emit {
		// Reset so the next row is a real 100-decision window, not a lifetime
		// total wearing a window100 label.
		w.n, w.admits, w.blocked = 0, 0, 0
	}
	w.mu.Unlock()
	if !emit {
		return
	}
	routerAudit("admit_rate", "count", strconv.Itoa(admits),
		"status", "window100", "reason", strconv.Itoa(blocked))
	cfg := readSOConfig()
	base := admitRateFloat(cfg["admit_baseline"], 0.8, 0, 1)
	tol := admitRateFloat(cfg["drift_tolerance"], 0.1, 0, 1)
	if admitRateDrifted(admits, n, base, tol) {
		routerAudit("drift_alarm", "count", strconv.Itoa(admits),
			"status", "window100", "reason", "admit_baseline")
	}
}

// admitRateFloat rejects NaN, infinities and out-of-range values. ParseFloat
// accepts all of them, and a NaN baseline or a negative tolerance silently
// disables or inverts the drift alarm.
func admitRateFloat(raw string, def, min, max float64) float64 {
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < min || v > max {
		return def
	}
	return v
}

func admitRateDrifted(admits, n int, base, tol float64) bool {
	if n <= 0 {
		return false
	}
	rate := float64(admits) / float64(n)
	return rate < base-tol || rate > base+tol
}

// snapshot returns a copy of the window counters under the mutex.
func (w *admitWindow) snapshot() admitCounts {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := admitCounts{N: w.n, Admits: w.admits, Blocked: w.blocked,
		Reasons: make(map[string]int, len(w.reasons))}
	for k, v := range w.reasons {
		out.Reasons[k] = v
	}
	return out
}

// admitStats is the process-wide admit/block window. No persistence, no TTL.
var admitStats = &admitWindow{}
