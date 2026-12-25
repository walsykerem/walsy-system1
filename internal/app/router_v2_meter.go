package app

import (
	"sync"
	"time"
	"unicode/utf8"
)

type RouterMeterSnapshot struct {
	Requests int64 `json:"requests"`
	Tokens   int64 `json:"tokens"`
	Denials  int64 `json:"denials"`
	Selected int64 `json:"selected"`
}

const routerMeterWindow = time.Minute

type routerMeterEntry struct {
	windowStart time.Time
	requests    int64
	tokens      int64
	denials     int64
	selected    int64
}

// RouterLocalMeter is the process-local observed half of the quota model. It
// never decides admission; EnvelopeScore reads it to rank a request that is
// already inside its hard limits.
type RouterLocalMeter struct {
	mu      sync.Mutex
	entries map[string]routerMeterEntry
	clock   func() time.Time
}

func NewRouterLocalMeter() *RouterLocalMeter {
	return &RouterLocalMeter{entries: make(map[string]routerMeterEntry), clock: time.Now}
}

func (m *RouterLocalMeter) now() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

func (m *RouterLocalMeter) Observe(scope string, tokens int, denied, selected bool) {
	scope, ok := NormalizeRouterScope(scope)
	if !ok {
		return
	}
	if tokens < 0 {
		tokens = 0
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[scope]
	if e.windowStart.IsZero() || !now.Before(e.windowStart.Add(routerMeterWindow)) {
		e = routerMeterEntry{windowStart: now}
	}
	e.requests++
	e.tokens += int64(tokens)
	if denied {
		e.denials++
	}
	if selected {
		e.selected++
	}
	m.entries[scope] = e
}

func (m *RouterLocalMeter) Snapshot(scope string) RouterMeterSnapshot {
	scope, ok := NormalizeRouterScope(scope)
	if !ok {
		return RouterMeterSnapshot{}
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[scope]
	if !ok {
		return RouterMeterSnapshot{}
	}
	if !now.Before(e.windowStart.Add(routerMeterWindow)) {
		delete(m.entries, scope)
		return RouterMeterSnapshot{}
	}
	return RouterMeterSnapshot{Requests: e.requests, Tokens: e.tokens, Denials: e.denials, Selected: e.selected}
}

// RouterEnvelopeTokens estimates tokens without loading a tokenizer. It is a
// budget signal, not a billable count.
func RouterEnvelopeTokens(s string) int {
	n := utf8.RuneCountInString(s)
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}

// EnvelopeScore is 1.0 for a small envelope on an idle meter and approaches
// zero as token, denial or size pressure grows. Hard limits remain the gate;
// this only orders requests that already passed them.
func EnvelopeScore(raw, scope string, meter *RouterLocalMeter, q RouterQuota) float64 {
	tokens := RouterEnvelopeTokens(raw)
	score := 1.0
	if q.TPM > 0 {
		used := float64(tokens)
		if meter != nil {
			used += float64(meter.Snapshot(scope).Tokens)
		}
		score -= 0.5 * routerClamp01(used/float64(q.TPM))
	}
	if meter != nil {
		snap := meter.Snapshot(scope)
		if snap.Requests > 0 {
			score -= 0.25 * routerClamp01(float64(snap.Denials)/float64(snap.Requests))
		}
	}
	score -= 0.25 * routerClamp01(float64(tokens)/2048)
	if score < 0 {
		return 0
	}
	if score > 1 {
		return 1
	}
	return score
}

func routerClamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

var routerLocalMeter = NewRouterLocalMeter()
var routerAdmission = NewRouterAdmission()
