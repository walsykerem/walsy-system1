package app

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestR9_1RunHTTPExitsOnServeError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestR9HelperProcess$")
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "WALSY_SO_MODE=advisory", "WALSY_R9_HELPER=serve-http"}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("serveHTTPOrExit returned, want exit code 1")
	}
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
		t.Fatalf("exit = %v, want exit code 1 (output=%q)", err, out)
	}
	if !strings.Contains(string(out), "http serve:") {
		t.Fatalf("output = %q, want http serve error", out)
	}
}

func TestR9_2LiveInstanceExitsNonZero(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestR9HelperProcess$")
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "WALSY_SO_MODE=advisory", "WALSY_R9_HELPER=live-instance", "WALSY_R9_CLAIM_PID=" + strconv.Itoa(os.Getpid())}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatalf("duplicate tools exited 0, stderr=%q", stderr.String())
	}
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
		t.Fatalf("duplicate tools exit = %v, want exit code 1 (stderr=%q)", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), errMCPInstanceLive.Error()) {
		t.Fatalf("stderr = %q, want %q", stderr.String(), errMCPInstanceLive.Error())
	}
}

func TestR9HelperProcess(t *testing.T) {
	mode := os.Getenv("WALSY_R9_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "serve-http":
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_ = l.Close()
		serveHTTPOrExit(l, "")
	case "live-instance":
		pid := os.Getenv("WALSY_R9_CLAIM_PID")
		path, err := mcpInstanceClaimPath()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"pid":`+pid+`,"claimedAt":1}`), 0600); err != nil {
			t.Fatal(err)
		}
		os.Args = []string{"walsy-system1", "-transport", "tools"}
		Main()
	}
	os.Exit(0)
}
