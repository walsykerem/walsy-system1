package app

import "sync"

// soFlightGroup coalesces identical in-flight SO lookups so N concurrent
// requests for the same state share one bounded POST. The flight key is the
// canonical gate key, which never contains a credential value.
type soFlightGroup struct {
	mu    sync.Mutex
	calls map[[32]byte]*soFlightCall
}

type soFlightCall struct {
	done chan struct{}
	d    routeResult
}

func newSOFlightGroup() *soFlightGroup {
	return &soFlightGroup{calls: make(map[[32]byte]*soFlightCall)}
}

// do runs fn once per key while a call is live. A waiter returns the same
// typed decision; no raw prompt, key or confidence crosses the boundary.
func (g *soFlightGroup) do(k [32]byte, fn func() routeResult) (out routeResult) {
	g.mu.Lock()
	if c, ok := g.calls[k]; ok {
		g.mu.Unlock()
		<-c.done
		return c.d
	}
	c := &soFlightCall{done: make(chan struct{})}
	g.calls[k] = c
	g.mu.Unlock()
	defer func() {
		if recover() != nil {
			if soMode() == soModeEnforcing {
				out = enforcingUnavailable()
			} else {
				out = passResult("so-flight-panic", true)
			}
			c.d = out
			// The status must name what actually happened: enforcing refuses,
			// every other mode passes through.
			if soMode() == soModeEnforcing {
				routerAudit("gate", "reason", "so-flight-panic", "status", "fail-closed")
			} else {
				routerAudit("gate", "reason", "so-flight-panic", "status", "fail-open")
			}
		}
		close(c.done)
		g.mu.Lock()
		if g.calls[k] == c {
			delete(g.calls, k)
		}
		g.mu.Unlock()
	}()
	out = fn()
	c.d = out
	return out
}
