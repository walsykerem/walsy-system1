package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

// dashboardOpenOptOut disables the browser side effect for CI and headless runs.
const dashboardOpenOptOut = "WALSY_SYSTEM1_NO_DASHBOARD_OPEN"

// dashboardClaim is the on-disk record of the process that owns the browser tab.
type dashboardClaim struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	ClaimedAt int64  `json:"claimedAt"`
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

// maybeOpenDashboard opens the dashboard once per live dashboard owner. Every
// MCP process races for the claim file; losers leave the existing tab alone.
func maybeOpenDashboard(addr string) {
	if os.Getenv(dashboardOpenOptOut) == "1" {
		return
	}
	u, err := dashboardURL(addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open skipped:", err)
		return
	}
	path, err := dashboardClaimPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open skipped:", err)
		return
	}
	if !claimDashboard(path, addr) {
		return
	}
	if err := openDashboardURL(u); err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open failed:", err)
		releaseDashboardClaim(path, addr)
		return
	}
	go watchDashboardClaim(path, addr)
}

const (
	dashboardClaimPollInterval = 100 * time.Millisecond
	dashboardClaimMissLimit    = 3
)

// watchDashboardClaim releases the claim when its own dashboard stops serving.
// A crashed process never runs this, so stale-claim recovery stays in place.
func watchDashboardClaim(path, addr string) {
	ticker := time.NewTicker(dashboardClaimPollInterval)
	defer ticker.Stop()
	seen := false
	misses := 0
	for range ticker.C {
		if !dashboardClaimMatches(path, addr) {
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
			releaseDashboardClaim(path, addr)
			return
		}
	}
}

func dashboardClaimMatches(path, addr string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var claim dashboardClaim
	return json.Unmarshal(b, &claim) == nil && claim.PID == os.Getpid() && claim.Addr == addr
}

func releaseDashboardClaim(path, addr string) {
	unlock, err := lockClaimFile(path)
	if err != nil {
		return
	}
	defer unlock()
	if !dashboardClaimMatches(path, addr) {
		return
	}
	_ = os.Remove(path)
}

func claimDashboard(path, addr string) bool {
	_, ok, err := claimOwner(path, dashboardClaim{PID: os.Getpid(), Addr: addr, ClaimedAt: time.Now().Unix()}, func(prev dashboardClaim) bool {
		return processAlive(prev.PID) && dashboardReachable(prev.Addr)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "dashboard: auto-open skipped:", err)
		return false
	}
	return ok
}

// claimOwner writes a claim only when no live owner holds path. The live test
// belongs to the caller: a dashboard claim needs a reachable tab, an instance
// claim only needs a live PID.
func claimOwner(path string, claim dashboardClaim, live func(dashboardClaim) bool) (dashboardClaim, bool, error) {
	unlock, err := lockClaimFile(path)
	if err != nil {
		return dashboardClaim{}, false, err
	}
	defer unlock()
	for attempt := 0; attempt < 3; attempt++ {
		if b, err := os.ReadFile(path); err == nil {
			var prev dashboardClaim
			if json.Unmarshal(b, &prev) == nil && live(prev) {
				return prev, false, nil
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return dashboardClaim{}, false, err
			}
		} else if !os.IsNotExist(err) {
			return dashboardClaim{}, false, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return dashboardClaim{}, false, err
		}
		b, err := json.Marshal(claim)
		if err == nil {
			_, err = f.Write(b)
		}
		if syncErr := f.Sync(); err == nil {
			err = syncErr
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
			return dashboardClaim{}, false, err
		}
		return claim, true, nil
	}
	return dashboardClaim{}, false, nil
}

const claimLockTimeout = 2 * time.Second

// lockClaimFile serialises the stale-check/remove/create sequence across
// processes. A lock left by a crashed process is broken after its short TTL.
func lockClaimFile(path string) (func(), error) {
	lock := path + ".lock"
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR|noFollowFlag, 0600)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("claim lock is not a regular file: %s", path)
	}
	deadline := time.Now().Add(claimLockTimeout)
	for {
		err := tryLockFileExclusive(f)
		if err == nil {
			return func() {
				_ = unlockFile(f)
				_ = f.Close()
			}, nil
		}
		if !lockWouldBlock(err) {
			_ = f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("claim lock busy: %s", path)
		}
		time.Sleep(5 * time.Millisecond)
	}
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
		return prev.PID > 0 && processAlive(prev.PID)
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
	unlock, err := lockClaimFile(path)
	if err != nil {
		return
	}
	defer unlock()
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cur dashboardClaim
	if json.Unmarshal(b, &cur) != nil || cur.PID != claim.PID {
		return
	}
	_ = os.Remove(path)
}

func dashboardReachable(addr string) bool {
	if _, err := dashboardURL(addr); err != nil {
		return false
	}
	client := http.Client{Timeout: 300 * time.Millisecond}
	resp, err := client.Get("http://" + addr + "/")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < http.StatusInternalServerError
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
