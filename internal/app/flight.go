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
				// Fail closed: a panicked decision must never forward the frame.
				out = routeResult{Decision: decDeny, Reason: "so-flight-panic", Covered: true,
					Abstained: true, Steer: withSteer("blocked", "SO decision failed in enforcing mode")}
				c.d = out
				routerAudit("gate", "reason", "so-flight-panic", "status", "blocked")
			} else {
				out = passResult("so-flight-panic", true)
				c.d = out
				routerAudit("gate", "reason", "so-flight-panic", "status", "passthrough")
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
