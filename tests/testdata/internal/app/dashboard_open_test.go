package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeDashboardOpener(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake opener uses POSIX shell scripts")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv(dashboardOpenOptOut, "")
	logPath := filepath.Join(t.TempDir(), "opened.txt")
	t.Setenv("FAKE_OPENER_LOG", logPath)
	binDir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" >> \"$FAKE_OPENER_LOG\"\nprintf 'opener stdout noise\\n'\n"
	gioScript := "#!/bin/sh\nprintf '%s\\n' \"$2\" >> \"$FAKE_OPENER_LOG\"\nprintf 'opener stdout noise\\n'\n"
	for name, body := range map[string]string{"open": script, "xdg-open": script, "gio": gioScript} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func openedURLs(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Fields(strings.TrimSpace(string(b)))
}

func waitForOpenedURLs(t *testing.T, path string, want int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if urls := openedURLs(path); len(urls) >= want {
			return urls
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("opener log = %q, want %d URL(s)", openedURLs(path), want)
	return nil
}

func TestDashboardAutoOpensOnceForLiveOwner(t *testing.T) {
	logPath := fakeDashboardOpener(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTestDashboard(t, ctx, cancel)
	addr, ok := mcpDashboardAddr.Load().(string)
	if !ok || addr == "" {
		t.Fatal("dashboard addr was not published")
	}
	wantURL, err := dashboardURL(addr)
	if err != nil {
		t.Fatal(err)
	}
	urls := waitForOpenedURLs(t, logPath, 1)
	if urls[0] != wantURL {
		t.Fatalf("opened URL = %q, want %q", urls[0], wantURL)
	}
	resp, err := authHTTPGet(wantURL)
	if err != nil {
		t.Fatalf("GET %q: %v", wantURL, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %q status = %d", wantURL, resp.StatusCode)
	}

	otherCtx, otherCancel := context.WithCancel(context.Background())
	defer otherCancel()
	startTestDashboard(t, otherCtx, otherCancel)
	time.Sleep(300 * time.Millisecond)
	if got := openedURLs(logPath); len(got) != 1 {
		t.Fatalf("opener called %d times, want 1: %v", len(got), got)
	}
}

func TestDashboardOpenOptOut(t *testing.T) {
	logPath := fakeDashboardOpener(t)
	t.Setenv(dashboardOpenOptOut, "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTestDashboard(t, ctx, cancel)
	time.Sleep(300 * time.Millisecond)
	if got := openedURLs(logPath); len(got) != 0 {
		t.Fatalf("opener called despite opt-out: %v", got)
	}
}

func TestDashboardOpenReclaimsStaleClaim(t *testing.T) {
	logPath := fakeDashboardOpener(t)
	path, err := dashboardClaimPath()
	if err != nil {
		t.Fatal(err)
	}
	stale, err := json.Marshal(dashboardClaim{PID: -1, Addr: "127.0.0.1:1", ClaimedAt: time.Now().Add(-time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, stale, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startTestDashboard(t, ctx, cancel)
	waitForOpenedURLs(t, logPath, 1)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var claim dashboardClaim
	if err := json.Unmarshal(b, &claim); err != nil {
		t.Fatal(err)
	}
	if claim.PID != os.Getpid() {
		t.Fatalf("claim PID = %d, want %d", claim.PID, os.Getpid())
	}
}

func TestDashboardOpenReleasesClaimAfterShutdown(t *testing.T) {
	logPath := fakeDashboardOpener(t)
	path, err := dashboardClaimPath()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	startTestDashboard(t, ctx, cancel)
	waitForOpenedURLs(t, logPath, 1)
	addr := mcpDashboardAddr.Load().(string)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var claim dashboardClaim
	if err := json.Unmarshal(b, &claim); err != nil {
		t.Fatal(err)
	}
	if !dashboardClaimMatches(path, addr, claim.Nonce) {
		t.Fatal("claim file does not match live dashboard owner")
	}
	if dashboardClaimMatches(path, addr, claim.Nonce+"x") {
		t.Fatal("stale nonce matched the live claim")
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("claim mode = %v, err = %v", st, err)
	}

	cancel()
	waitForClaimReleased(t, path)
	if got := openedURLs(logPath); len(got) != 1 {
		t.Fatalf("shutdown opened more URLs: %v", got)
	}

	nextCtx, nextCancel := context.WithCancel(context.Background())
	defer nextCancel()
	startTestDashboard(t, nextCtx, nextCancel)
	waitForOpenedURLs(t, logPath, 2)
}

func TestDashboardOpenExplicitCleanupRemovesClaim(t *testing.T) {
	logPath := fakeDashboardOpener(t)
	path, err := dashboardClaimPath()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cleanup := startDashboardWithMCP(ctx, "0")
	waitForOpenedURLs(t, logPath, 1)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("claim file missing before cleanup: %v", err)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("claim file survived explicit cleanup: %v", err)
	}
}

func TestDashboardOpenDoesNotReleaseForeignClaim(t *testing.T) {
	logPath := fakeDashboardOpener(t)
	path, err := dashboardClaimPath()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	startTestDashboard(t, ctx, cancel)
	waitForOpenedURLs(t, logPath, 1)
	foreign, err := json.Marshal(dashboardClaim{PID: -1, Addr: "127.0.0.1:1", ClaimedAt: time.Now().Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, foreign, 0600); err != nil {
		t.Fatal(err)
	}

	cancel()
	time.Sleep(500 * time.Millisecond)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("foreign claim removed: %v", err)
	}
	if string(got) != string(foreign) {
		t.Fatalf("foreign claim changed: %s", got)
	}
}

// startTestDashboard cancels and waits for claim release before t.TempDir
// cleanup runs, so a shutdown write never races RemoveAll.
func startTestDashboard(t *testing.T, ctx context.Context, cancel context.CancelFunc) {
	t.Helper()
	cleanup := startDashboardWithMCP(ctx, "0")
	t.Cleanup(func() {
		cancel()
		cleanup()
	})
}

func waitForClaimReleased(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("claim file %s was not released", path)
}
