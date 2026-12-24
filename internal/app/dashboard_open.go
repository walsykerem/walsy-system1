package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// dashboardOpenOptOut disables the browser side effect for CI and headless runs.
const dashboardOpenOptOut = "WALSY_SYSTEM1_NO_DASHBOARD_OPEN"

// dashboardClaim is the on-disk record of the process that owns the browser tab.
type dashboardClaim struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	ClaimedAt int64  `json:"claimedAt"`
	Nonce     string `json:"nonce,omitempty"`
}

func dashboardURL(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", fmt.Errorf("refusing non-loopback dashboard addr %q", addr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("invalid dashboard port %q", port)
	}
	return (&url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/"}).String(), nil
}

func dashboardClaimPath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "walsy-system1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "dashboard-open.json"), nil
}

// dashboardClaimPathExisting resolves the claim path without creating its
// directory: a release after shutdown must not resurrect a cache dir the
// owner already removed.
func dashboardClaimPathExisting() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "walsy-system1")
	if _, err := os.Stat(dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, "dashboard-open.json"), nil
}

// maybeOpenDashboard opens the dashboard once per live dashboard owner. Every
// MCP process races for the claim file; losers leave the existing tab alone.
// It returns the nonce of the claim it created, or "" when it did not claim.
func maybeOpenDashboard(ctx context.Context, addr string) string {
	if os.Getenv(dashboardOpenOptOut) == "1" || ctx.Err() != nil {
		return ""
	}
	u, err := dashboardURL(addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open skipped:", err)
		return ""
	}
	path, err := dashboardClaimPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open skipped:", err)
		return ""
	}
	claim, ok := claimDashboard(path, addr)
	if !ok {
		return ""
	}
	nonce := claim.Nonce
	if ctx.Err() != nil {
		releaseDashboardClaim(path, addr, nonce)
		return ""
	}
	if err := openDashboardURL(u); err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open failed:", err)
		releaseDashboardClaim(path, addr, nonce)
		return ""
	}
	dashboardClaimNonces.Store(addr, nonce)
	go watchDashboardClaim(ctx, path, addr, nonce)
	return nonce
}

const (
	dashboardClaimPollInterval = 100 * time.Millisecond
	dashboardClaimMissLimit    = 3
)

// watchDashboardClaim releases the claim when its own dashboard stops serving.
// A crashed process never runs this, so stale-claim recovery stays in place.
func watchDashboardClaim(ctx context.Context, path, addr, nonce string) {
	ticker := time.NewTicker(dashboardClaimPollInterval)
	defer ticker.Stop()
	seen := false
	misses := 0
	for {
		select {
		case <-ctx.Done():
			releaseDashboardClaim(path, addr, nonce)
			return
		case <-ticker.C:
		}
		if !dashboardClaimMatches(path, addr, nonce) {
			return
		}
		if dashboardReachable(addr) {
			seen = true
			misses = 0
			continue
		}
		if !seen {
			continue
		}
		misses++
		if misses >= dashboardClaimMissLimit {
			releaseDashboardClaim(path, addr, nonce)
			return
		}
	}
}

var dashboardClaimNonces sync.Map

func releaseDashboardClaimForAddr(addr string) {
	if addr == "" {
		return
	}
	path, err := dashboardClaimPathExisting()
	if err != nil {
		return
	}
	v, ok := dashboardClaimNonces.LoadAndDelete(addr)
	if !ok {
		return
	}
	releaseDashboardClaim(path, addr, v.(string))
}

// releaseDashboardClaimNonce releases only the claim created with nonce, so a
// late cleanup from an old listener cannot delete a newer owner's claim.
func releaseDashboardClaimNonce(addr, nonce string) {
	if addr == "" || nonce == "" {
		return
	}
	if v, ok := dashboardClaimNonces.Load(addr); !ok || v.(string) != nonce {
		return
	}
	dashboardClaimNonces.CompareAndDelete(addr, nonce)
	path, err := dashboardClaimPathExisting()
	if err != nil {
		return
	}
	releaseDashboardClaim(path, addr, nonce)
}

func dashboardClaimMatches(path, addr, nonce string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var claim dashboardClaim
	return json.Unmarshal(b, &claim) == nil && claim.PID == os.Getpid() &&
		claim.Addr == addr && (nonce == "" || claim.Nonce == nonce)
}

func releaseDashboardClaim(path, addr, nonce string) {
	// A late watcher release must not recreate the lock file after cleanup
	// already removed the claim and its cache directory.
	if !dashboardClaimMatches(path, addr, nonce) {
		return
	}
	_ = withStateFileLock(path, 2*time.Second, func() error {
		if !dashboardClaimMatches(path, addr, nonce) {
			return nil
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	})
}

func claimDashboard(path, addr string) (dashboardClaim, bool) {
	claim, ok, err := claimOwner(path, dashboardClaim{PID: os.Getpid(), Addr: addr, ClaimedAt: time.Now().Unix()}, func(prev dashboardClaim) bool {
		return processAlive(prev.PID) && dashboardReachable(prev.Addr)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open skipped:", err)
		return dashboardClaim{}, false
	}
	return claim, ok
}

func newClaimNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

func writeClaimAtomic(path string, claim dashboardClaim) error {
	b, err := json.Marshal(claim)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".claim-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	_ = syncDir(dir)
	return nil
}

// claimOwner writes a claim only when no live owner holds path. The live test
// belongs to the caller: a dashboard claim needs a reachable tab, an instance
// claim only needs a live PID.
func claimOwner(path string, claim dashboardClaim, live func(dashboardClaim) bool) (dashboardClaim, bool, error) {
	if claim.Nonce == "" {
		claim.Nonce = newClaimNonce()
	}
	var out dashboardClaim
	var ok bool
	err := withStateFileLock(path, 2*time.Second, func() error {
		if b, err := os.ReadFile(path); err == nil {
			var prev dashboardClaim
			if json.Unmarshal(b, &prev) == nil && live(prev) {
				out, ok = prev, false
				return nil
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := writeClaimAtomic(path, claim); err != nil {
			return err
		}
		out, ok = claim, true
		return nil
	})
	if err != nil {
		return dashboardClaim{}, false, err
	}
	return out, ok, nil
}

var errMCPInstanceLive = errors.New("another walsy-system1 MCP process is running")

func mcpInstanceClaimPath() (string, error) {
	path, err := dashboardClaimPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "instance.json"), nil
}

func claimMCPInstance() (dashboardClaim, string, error) {
	path, err := mcpInstanceClaimPath()
	if err != nil {
		return dashboardClaim{}, "", err
	}
	claim, ok, err := claimOwner(path, dashboardClaim{PID: os.Getpid(), ClaimedAt: time.Now().Unix()}, func(prev dashboardClaim) bool {
		return processIsMCP(prev.PID)
	})
	if err != nil {
		return dashboardClaim{}, path, err
	}
	if !ok {
		return claim, path, fmt.Errorf("%w (pid %d)", errMCPInstanceLive, claim.PID)
	}
	return claim, path, nil
}

func releaseMCPInstance(path string, claim dashboardClaim) {
	_ = withStateFileLock(path, 2*time.Second, func() error {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var cur dashboardClaim
		if json.Unmarshal(b, &cur) != nil || cur.PID != claim.PID {
			return nil
		}
		if claim.Nonce != "" && cur.Nonce != claim.Nonce {
			return nil
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	})
}

func dashboardReachable(addr string) bool {
	if _, err := dashboardURL(addr); err != nil {
		return false
	}
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func openDashboardURL(rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", rawURL)
	default:
		switch {
		case commandExists("xdg-open"):
			cmd = exec.Command("xdg-open", rawURL)
		case commandExists("gio"):
			cmd = exec.Command("gio", "open", rawURL)
		default:
			return fmt.Errorf("no browser opener found")
		}
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func commandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
