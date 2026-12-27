package app

import (
	"testing"
	"time"
)

// A burned key-ref slot reopens after its cooldown, and stays closed before it.
func TestRouterKeyRefExpiresAfterCooldown(t *testing.T) {
	pool := NewRouterKeyRefPool()
	now := time.Now()
	slot, ok := pool.Select("team_a", []string{"0"}, now)
	if !ok || slot != "0" {
		t.Fatalf("first Select = %q ok=%v, want slot 0", slot, ok)
	}
	pool.Burn("team_a", "0", now)
	if slot, ok := pool.Select("team_a", []string{"0"}, now.Add(4*time.Minute)); ok {
		t.Fatalf("slot %q reopened before the 5m cooldown", slot)
	}
	slot, ok = pool.Select("team_a", []string{"0"}, now.Add(6*time.Minute))
	if !ok || slot != "0" {
		t.Fatalf("Select after cooldown = %q ok=%v, want slot 0 reopened", slot, ok)
	}
}
