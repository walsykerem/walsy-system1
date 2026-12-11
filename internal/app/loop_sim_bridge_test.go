package app

import (
	"strings"
	"sync"
	"testing"
)

func TestLoopSimCacheHitKeepsTypedLabelAndSteer(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.9, 0.9))
	d := newDecisionBridge()

	first, decFirst := d.decideFrameDetailed(loopFrame(1, "loop sim cache one"))
	second, decSecond := d.decideFrameDetailed(loopFrame(2, "loop sim cache one"))

	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for two identical decisions", stub.count())
	}
	if first.Reason != "so-admit" || second.Reason != "cache-hit" {
		t.Fatalf("reasons = %q then %q, want so-admit then cache-hit", first.Reason, second.Reason)
	}
	for i, r := range []routeResult{first, second} {
		if r.Decision != decPin || !r.Covered || r.Label != "build" || r.Steer != "continue" {
			t.Fatalf("decision %d = %+v, want pinned build/continue", i, r)
		}
	}
	if decFirst.Choice != "build" || decFirst.Conf != 0.9 {
		t.Fatalf("live typed decision = %+v, want build/0.9", decFirst)
	}
	if decSecond.Choice != "build" || decSecond.Conf != 0.9 {
		t.Fatalf("cached typed decision = %+v, want build/0.9", decSecond)
	}
}

func TestLoopSimDistinctStateNoCacheCollision(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	d := newDecisionBridge()

	stub.setReply(loopChoiceReply("build", 0.9, 0.9))
	first, decFirst := d.decideFrameDetailed(loopFrame(1, "loop sim state one"))
	stub.setReply(loopChoiceReply("chat", 0.9, 0.9))
	second, decSecond := d.decideFrameDetailed(loopFrame(2, "loop sim state two"))

	if stub.count() != 2 {
		t.Fatalf("SO POST count = %d, want 2 for two distinct states", stub.count())
	}
	if first.Label != "build" || decFirst.Choice != "build" {
		t.Fatalf("first decision = %+v/%+v, want build", first, decFirst)
	}
	if second.Label != "chat" || decSecond.Choice != "chat" {
		t.Fatalf("second decision = %+v/%+v, want chat", second, decSecond)
	}
	if second.Reason != "registry-nonproceed" || second.Steer != "hand to main LLM" {
		t.Fatalf("second route = %+v, want registry-nonproceed with chat steer", second)
	}
}

func TestLoopSimLowConfidenceAbstainStable(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.6, 0.55))
	d := newDecisionBridge()

	first, decFirst := d.decideFrameDetailed(loopFrame(1, "loop sim low confidence"))
	second, decSecond := d.decideFrameDetailed(loopFrame(2, "loop sim low confidence"))

	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for two identical weak decisions", stub.count())
	}
	for i, r := range []routeResult{first, second} {
		if r.Reason != "so-low-conf" || !r.Abstained || r.Label != "build" || r.Steer != "continue" {
			t.Fatalf("abstain %d = %+v, want stable build/continue", i, r)
		}
	}
	if decFirst.Choice != "build" || decSecond.Choice != "build" {
		t.Fatalf("typed choices = %q then %q, want build on both", decFirst.Choice, decSecond.Choice)
	}
}

func TestLoopSimConcurrentRepeatsSinglePost(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.9, 0.9))
	d := newDecisionBridge()

	const n = 16
	results := make([]routeResult, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, _ := d.decideFrameDetailed(loopFrame(i+1, "loop sim concurrent repeat"))
			results[i] = r
		}(i)
	}
	wg.Wait()

	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for %d concurrent repeats", stub.count(), n)
	}
	for i, r := range results {
		if r.Label != "build" || r.Steer != "continue" {
			t.Fatalf("concurrent decision %d = %+v, want build/continue", i, r)
		}
	}
}

func TestLoopSimModeFlipFailOpenVsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		wantDec string
	}{
		{soModeAdvisory, decPass},
		{soModeEnforcing, decDeny},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			loopStatusEnv(t, tc.mode, 500)
			r := newDecisionBridge().decideFrame(loopPlainFrame(1, "loop sim degraded oracle"))
			if r.Reason != "so-degraded" || r.Decision != tc.wantDec || !r.Abstained {
				t.Fatalf("%s degraded decision = %+v, want %s/so-degraded/abstain", tc.mode, r, tc.wantDec)
			}
			if tc.mode == soModeEnforcing && !strings.Contains(r.Steer, "SO unavailable") {
				t.Fatalf("enforcing steer = %q, want explicit block text", r.Steer)
			}
		})
	}
}
