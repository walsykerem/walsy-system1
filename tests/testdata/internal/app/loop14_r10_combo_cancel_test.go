package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestR10_2DashboardRunCancelable(t *testing.T) {
	srv, _ := feServer(t)
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer up.Close()
	defer close(release)
	cmbProvider(t, "R10-SLOW", up.URL)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "R10-SLOW"})

	old := comboDashboardDeadline
	comboDashboardDeadline = 100 * time.Millisecond
	defer func() { comboDashboardDeadline = old }()
	start := time.Now()
	body := cmbRun(t, c, srv)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("dashboard combo run took %v, want bounded by deadline", elapsed)
	}
	if !strings.Contains(body, "CANCELED") {
		t.Fatalf("canceled run did not render CANCELED:\n%s", body)
	}
}

func TestR10_2CanceledParentMakesNoRequest(t *testing.T) {
	resetRouterForTest(t)
	hit := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit++ }))
	defer up.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := RunComboContext(ctx, []ComboStep{{Name: "x", Base: up.URL}}, time.Second)
	if !out.Canceled || len(out.Steps) != 0 || hit != 0 {
		t.Fatalf("canceled parent made a request: %+v hit=%d", out, hit)
	}
}
