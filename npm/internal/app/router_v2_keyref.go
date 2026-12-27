package app

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const RouterKeyRefHeader = "X-Walsy-Key-Ref"

// RouterKeyRef names a credential slot without carrying the credential. Scope
// and slot are separate fields so the same slot id in two scopes stays two
// distinct credentials.
type RouterKeyRef struct {
	Scope string
	Slot  string
}

func validRouterKeyPart(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// ParseRouterKeyRef is strict: one "scope.slot" token, no list, no padding and
// no secret-shaped value. A caller that needs to send a key sends the key, not
// its reference, and never both in one field.
func ParseRouterKeyRef(v string) (RouterKeyRef, error) {
	if v == "" || len(v) > 129 || strings.TrimSpace(v) != v {
		return RouterKeyRef{}, errors.New("key ref: malformed")
	}
	parts := strings.Split(v, ".")
	if len(parts) != 2 || !validRouterKeyPart(parts[0]) || !validRouterKeyPart(parts[1]) {
		return RouterKeyRef{}, errors.New("key ref: expected scope.slot")
	}
	return RouterKeyRef{Scope: parts[0], Slot: parts[1]}, nil
}

// RouterKeyRefFromHeaders reads the single strict header. Duplicate headers
// are rejected instead of picking one.
func RouterKeyRefFromHeaders(h http.Header) (RouterKeyRef, bool, error) {
	values := h.Values(RouterKeyRefHeader)
	if len(values) == 0 {
		return RouterKeyRef{}, false, nil
	}
	if len(values) > 1 {
		return RouterKeyRef{}, true, errors.New("key ref: duplicate header")
	}
	ref, err := ParseRouterKeyRef(values[0])
	return ref, true, err
}

// RouterKeyRefPool burns a slot inside one scope only. A burn in scope "a"
// leaves slot "0" usable in scope "b".
type RouterKeyRefPool struct {
	mu       sync.Mutex
	burned   map[string]time.Time
	rotation map[string]int
	cooldown time.Duration
}

func NewRouterKeyRefPool() *RouterKeyRefPool {
	return &RouterKeyRefPool{
		burned:   make(map[string]time.Time),
		rotation: make(map[string]int),
		cooldown: 5 * time.Minute,
	}
}

func routerKeyRefBurnKey(scope, slot string) string {
	return scope + "\x00" + slot
}

// Select returns the next unburned slot and advances this scope's rotation.
// Slot order is caller-supplied and must be stable; values are opaque ids, not
// key material.
func (p *RouterKeyRefPool) Select(scope string, slots []string, now time.Time) (string, bool) {
	scope, ok := NormalizeRouterScope(scope)
	if !ok || len(slots) == 0 {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	start := p.rotation[scope]
	if start < 0 || start >= len(slots) {
		start = 0
	}
	for i := 0; i < len(slots); i++ {
		idx := (start + i) % len(slots)
		slot := slots[idx]
		if !validRouterKeyPart(slot) {
			continue
		}
		if _, dead := p.burned[routerKeyRefBurnKey(scope, slot)]; dead {
			continue
		}
		p.rotation[scope] = (idx + 1) % len(slots)
		return slot, true
	}
	return "", false
}

func (p *RouterKeyRefPool) pruneLocked(now time.Time) {
	if p.cooldown <= 0 {
		return
	}
	for k, until := range p.burned {
		if !now.Before(until) {
			delete(p.burned, k)
		}
	}
}

func (p *RouterKeyRefPool) Usable(scope, slot string, now time.Time) bool {
	scope, ok := NormalizeRouterScope(scope)
	if !ok || !validRouterKeyPart(slot) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	_, dead := p.burned[routerKeyRefBurnKey(scope, slot)]
	return !dead
}

// Burn marks one slot in one scope unusable for the cooldown.
func (p *RouterKeyRefPool) Burn(scope, slot string, now time.Time) {
	scope, ok := NormalizeRouterScope(scope)
	if !ok || !validRouterKeyPart(slot) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	cooldown := p.cooldown
	if cooldown <= 0 {
		cooldown = 5 * time.Minute
	}
	p.burned[routerKeyRefBurnKey(scope, slot)] = now.Add(cooldown)
}

// routerKeySlots returns stable opaque slot ids for key indices.
func routerKeySlots(n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, strconv.Itoa(i))
	}
	return out
}

var routerKeyRefs = NewRouterKeyRefPool()
