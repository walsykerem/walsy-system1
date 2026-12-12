package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestFix14HysteresisAdmitSurvivesCacheHit(t *testing.T) {
	d, stub := w28_env(t, w28_answer(0.87), 0)
	w28_admitted(t, d.decideFrame(w28_frame(1, "fix14 hysteresis first", "")))
	stub.setAnswer(w28_answer(0.79))

	frame := w28_frame(2, "fix14 hysteresis second", "")
	live := d.decideFrame(frame)
	if live.Decision != decPin || live.Reason != "so-admit-hysteresis" || !live.Covered || live.Abstained {
		t.Fatalf("live hysteresis admit = %s", w28_signature(live))
	}

	cached := d.decideFrame(frame)
	if cached.Decision != decPin || cached.Reason != live.Reason ||
		cached.Covered != live.Covered || cached.Abstained != live.Abstained ||
		cached.ConfBucket != live.ConfBucket ||
		cached.Label != live.Label || cached.Steer != live.Steer ||
		cached.LastDecision.Choice != live.LastDecision.Choice ||
		cached.LastDecision.Conf != live.LastDecision.Conf {
		t.Fatalf("cached hysteresis admit = %s, live = %s", w28_signature(cached), w28_signature(live))
	}
	if cached.LastDecision.Conf == 0 || cached.ConfBucket != "" {
		t.Fatalf("cached admit conf=%v bucket=%q, want typed sub-cut answer with honest empty bucket",
			cached.LastDecision.Conf, cached.ConfBucket)
	}
	if got := stub.count(); got != 2 {
		t.Fatalf("SO POSTs = %d, want 2 (replay served from cache)", got)
	}
}

func TestFix14ClaimIgnoresUnrelatedLivePID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv(dashboardOpenOptOut, "1")

	path, err := mcpInstanceClaimPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const stale = `{"pid":1,"claimed_at":1}`
	if err := os.WriteFile(path, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}

	claim, claimPath, err := claimMCPInstance()
	if err != nil {
		t.Fatalf("claimMCPInstance error = %v, want takeover of stale unrelated claim", err)
	}
	if claimPath != path || claim.PID != os.Getpid() {
		t.Fatalf("claim = %+v path=%q, want self claim at %q", claim, claimPath, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == stale {
		t.Fatal("instance.json still holds the stale unrelated claim")
	}

	self := `{"pid":` + strconv.Itoa(os.Getpid()) + `,"claimedAt":3}`
	if err := os.WriteFile(path, []byte(self), 0600); err != nil {
		t.Fatal(err)
	}
	claim, claimPath, err = claimMCPInstance()
	if !errors.Is(err, errMCPInstanceLive) {
		t.Fatalf("claimMCPInstance error = %v, want %v", err, errMCPInstanceLive)
	}
	if claimPath != path || claim.PID != os.Getpid() {
		t.Fatalf("claim = %+v path=%q, want reported live owner at %q", claim, claimPath, path)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != self {
		t.Fatalf("instance.json = %q, want unchanged %q", data, self)
	}
}
