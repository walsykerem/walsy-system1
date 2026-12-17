package app

import "testing"

func TestAttemptGuardRevertsAtThreshold(t *testing.T) {
	g := newAttemptGuard()
	sig := "test:0123456789abcdef"
	for i := 1; i < attemptRevertAt; i++ {
		revert, steer := g.fail(sig)
		if revert || steer != "" {
			t.Fatalf("attempt %d reverted early: %v %q", i, revert, steer)
		}
	}
	revert, steer := g.fail(sig)
	if !revert {
		t.Fatalf("attempt %d did not revert", attemptRevertAt)
	}
	if steer == "" {
		t.Fatal("revert without steer")
	}
	// The counter reset after a revert is observable: the next failure on the
	// same signature starts a fresh run instead of tripping again.
	if revert, _ := g.fail(sig); revert {
		t.Fatal("counter not reset after revert")
	}
}
