package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// R2-G2: a saturated advisory queue must backpressure, not drop the decision.
func TestEnqueueAdvisorySaturationDeliversEveryFrame(t *testing.T) {
	advCh := make(chan []byte, 1)
	frames := [][]byte{[]byte(`{"id":1}`), []byte(`{"id":2}`), []byte(`{"id":3}`)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, f := range frames {
			enqueueAdvisory(advCh, f)
		}
	}()
	for _, want := range frames {
		select {
		case got := <-advCh:
			if string(got) != string(want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("advisory frame %q dropped on a full queue", want)
		}
	}
	<-done
}

// R14-2: a pending entry whose response never arrives must age out on the
// next rememberPending, not survive until the id is reused.
func TestRememberPendingPrunesExpired(t *testing.T) {
	d := &decisionBridge{}
	expired := "expired"
	d.pending = map[string]pendingRoute{expired: {at: time.Now().Add(-routerPendingTTL - time.Second)}}
	d.pendingOrder = []string{expired}

	d.rememberPending("fresh", RouterDecision{}, stateEnvelope{})

	if _, ok := d.pending[expired]; ok {
		t.Fatal("expired pending entry survived rememberPending")
	}
	if len(d.pendingOrder) != 1 || d.pendingOrder[0] != "fresh" {
		t.Fatalf("pendingOrder = %v, want [fresh]", d.pendingOrder)
	}
}

// R16-2 / R17-5: only a finite confidence in [0,1] may satisfy the promotion
// gate. Sscanf accepted "Inf", "1.5" and "0.9junk".
func TestPromotionPreconditionsRejectsMalformedConfidence(t *testing.T) {
	cases := []struct {
		conf string
		want bool
	}{
		{"0.9", true},
		{"0.8", true},
		{"0.79", false},
		{"1.5", false},
		{"Inf", false},
		{"-Inf", false},
		{"NaN", false},
		{"0.9junk", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.conf, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir := filepath.Join(home, stateDirName)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfg := "m1_approval_owner=owner\nso_go_confidence=" + tc.conf + "\n"
			if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte(cfg), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := promotionPreconditionsMet(); got != tc.want {
				t.Fatalf("so_go_confidence=%q: got %v, want %v", tc.conf, got, tc.want)
			}
		})
	}
}
