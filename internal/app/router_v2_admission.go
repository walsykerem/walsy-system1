package app

import (
	"strings"
	"sync"
	"time"
)

// RouterQuota is the admission budget for one request. Per-scope limits apply
// to the caller's scope; Public* limits apply across every scope sharing the
// meter, so one noisy scope cannot drain the process-wide pool.
type RouterQuota struct {
	MaxConcurrency       int    `json:"max_concurrency,omitempty"`
	RPM                  int    `json:"rpm,omitempty"`
	TPM                  int    `json:"tpm,omitempty"`
	WindowSeconds        int    `json:"window_seconds,omitempty"`
	PublicMaxConcurrency int    `json:"public_max_concurrency,omitempty"`
	PublicRPM            int    `json:"public_rpm,omitempty"`
	PublicTPM            int    `json:"public_tpm,omitempty"`
	FairShare            bool   `json:"fair_share,omitempty"`
	Pin                  string `json:"pin,omitempty"`
}

const routerQuotaDefaultWindow = 60 * time.Second

type routerAdmitEvent struct {
	at     time.Time
	tokens int
}

type routerAdmissionMeter struct {
	scopeEvents map[string][]routerAdmitEvent
	poolEvents  []routerAdmitEvent
	inflight    map[string]int
	poolFlight  int
	maxWindow   time.Duration
}

// RouterAdmission is the process-local quota gate. It never blocks: a caller
// that cannot be admitted gets a reason and must decide how to degrade.
type RouterAdmission struct {
	mu    sync.Mutex
	meter routerAdmissionMeter
}

func NewRouterAdmission() *RouterAdmission {
	return &RouterAdmission{meter: routerAdmissionMeter{
		scopeEvents: make(map[string][]routerAdmitEvent),
		inflight:    make(map[string]int),
	}}
}

// RouterAdmissionLease holds one concurrency slot. Release is idempotent.
type RouterAdmissionLease struct {
	admission *RouterAdmission
	scope     string
	once      sync.Once
}

func (l *RouterAdmissionLease) Release() {
	if l == nil || l.admission == nil {
		return
	}
	l.once.Do(func() {
		l.admission.mu.Lock()
		defer l.admission.mu.Unlock()
		if l.admission.meter.inflight[l.scope] > 0 {
			l.admission.meter.inflight[l.scope]--
		}
		if l.admission.meter.poolFlight > 0 {
			l.admission.meter.poolFlight--
		}
	})
}

// NormalizeRouterScope rejects an unsafe scope id instead of folding it into a
// shared bucket: two different callers must never end up under one quota.
func NormalizeRouterScope(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "public", true
	}
	if len(s) > 64 || s[0] == '.' || s[0] == '-' || s[0] == '_' {
		return "", false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') &&
			c != '.' && c != '-' && c != '_' {
			return "", false
		}
	}
	return s, true
}

// Admit applies concurrency, RPM and TPM limits in that order and returns a
// fixed reason token on rejection. A pin naming its own requesting scope is
// refused: self-pinning would let one scope reserve capacity from itself.
func (a *RouterAdmission) Admit(scope, pin string, tokens int, q RouterQuota, now time.Time) (*RouterAdmissionLease, string) {
	scope, ok := NormalizeRouterScope(scope)
	if !ok {
		return nil, "scope"
	}
	if tokens < 0 {
		tokens = 0
	}
	if q.Pin != "" || pin != "" {
		if pin == "" {
			pin = q.Pin
		}
		pinScope, pinOK := NormalizeRouterScope(pin)
		if !pinOK {
			return nil, "pin"
		}
		if pinScope == scope {
			return nil, "pin_self"
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	m := &a.meter
	if q.MaxConcurrency > 0 && m.inflight[scope] >= q.MaxConcurrency {
		return nil, "concurrency"
	}
	if q.PublicMaxConcurrency > 0 && m.poolFlight >= q.PublicMaxConcurrency {
		return nil, "public_concurrency"
	}
	if q.WindowSeconds <= 0 {
		q.WindowSeconds = int(routerQuotaDefaultWindow / time.Second)
	}
	window := time.Duration(q.WindowSeconds) * time.Second
	if window > m.maxWindow {
		m.maxWindow = window
	}
	cutoff := now.Add(-window)
	retention := now.Add(-m.maxWindow)
	events := pruneRouterAdmitEvents(m.scopeEvents[scope], retention)
	m.scopeEvents[scope] = events
	m.poolEvents = pruneRouterAdmitEvents(m.poolEvents, retention)
	ownRPM, ownTokens := routerAdmitWindow(events, cutoff)
	poolRPM, poolTokens := routerAdmitWindow(m.poolEvents, cutoff)

	if q.RPM > 0 && ownRPM >= q.RPM {
		return nil, "rpm"
	}
	if q.TPM > 0 && ownTokens+tokens > q.TPM {
		return nil, "tpm"
	}
	if q.PublicRPM > 0 && poolRPM >= q.PublicRPM {
		return nil, "public_rpm"
	}
	if q.PublicTPM > 0 && poolTokens+tokens > q.PublicTPM {
		return nil, "public_tpm"
	}
	if q.FairShare {
		limit := q.RPM
		if limit == 0 {
			limit = q.PublicRPM
		}
		if limit > 1 {
			active := 0
			for _, evs := range m.scopeEvents {
				if c, _ := routerAdmitWindow(evs, cutoff); c > 0 {
					active++
				}
			}
			if ownRPM == 0 {
				active++
			}
			share := (limit + active - 1) / active
			if ownRPM >= share {
				return nil, "fairness"
			}
		}
	}

	ev := routerAdmitEvent{at: now, tokens: tokens}
	m.scopeEvents[scope] = append(events, ev)
	m.poolEvents = append(m.poolEvents, ev)
	m.inflight[scope]++
	m.poolFlight++
	return &RouterAdmissionLease{admission: a, scope: scope}, ""
}

func pruneRouterAdmitEvents(events []routerAdmitEvent, cutoff time.Time) []routerAdmitEvent {
	i := 0
	for i < len(events) && events[i].at.Before(cutoff) {
		i++
	}
	if i == 0 {
		return events
	}
	return append([]routerAdmitEvent(nil), events[i:]...)
}

func routerAdmitWindow(events []routerAdmitEvent, cutoff time.Time) (int, int) {
	count, tokens := 0, 0
	for _, ev := range events {
		if !ev.at.Before(cutoff) {
			count++
			tokens += ev.tokens
		}
	}
	return count, tokens
}

func sumRouterAdmitTokens(events []routerAdmitEvent) int {
	n := 0
	for _, ev := range events {
		n += ev.tokens
	}
	return n
}
