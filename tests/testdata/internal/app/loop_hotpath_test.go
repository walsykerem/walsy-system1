package app

import (
	"testing"
)

func TestLoopHotPathCapitalizedPoliteFoldHit(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	prime := cch_frame(1, "classify the release risk", "")
	cch_admitted(t, d.decideFrame(prime), "prime")
	if stub.count() != 1 {
		t.Fatalf("prime posts=%d, want 1", stub.count())
	}

	replay := cch_frame(2, "Please Kindly classify the release risk", "")
	got := d.decideFrame(replay)
	if got.Reason != "cache-hit" {
		t.Fatalf("capitalized polite fold missed: reason=%q posts=%d", got.Reason, stub.count())
	}
	if stub.count() != 1 {
		t.Fatalf("capitalized polite fold posts=%d, want 1", stub.count())
	}
}

func TestLoopHotPathVolatilePruneKeepsOriginalEmptyContainer(t *testing.T) {
	if canonicalState(`{"a":1,"meta":{}}`) == canonicalState(`{"a":1}`) {
		t.Fatal("an original empty object was pruned into absence")
	}
	if canonicalState(`{"a":1,"meta":{"timestamp":5}}`) != canonicalState(`{"a":1}`) {
		t.Fatal("a volatile-only object did not drop out of the canonical key")
	}
	if canonicalState(`{"a":1,"meta":{"timestamp":5,"keep":"x"}}`) == canonicalState(`{"a":1}`) {
		t.Fatal("a non-volatile sibling was lost with the volatile key")
	}
}

func TestLoopHotPathVolatileOnlyContainerHit(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	prime := cch_frame(1, "classify the release risk", "")
	cch_admitted(t, d.decideFrame(prime), "prime")
	if stub.count() != 1 {
		t.Fatalf("prime posts=%d, want 1", stub.count())
	}

	replay := cch_frameRaw(2, `{"state":"classify the release risk","metadata":{"timestamp":1,"session_id":"s-1"},`+cch_caps+`}`)
	got := d.decideFrame(replay)
	if got.Reason != "cache-hit" {
		t.Fatalf("volatile-only container missed: reason=%q posts=%d", got.Reason, stub.count())
	}
	if stub.count() != 1 {
		t.Fatalf("volatile-only container posts=%d, want 1", stub.count())
	}
}
