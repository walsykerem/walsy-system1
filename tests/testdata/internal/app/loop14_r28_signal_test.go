package app

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestR28_1SecondSignalTerminates(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestR28_1HelperProcess$")
	cmd.Env = append(os.Environ(), "WALSY_R28_HELPER=1", "HOME="+t.TempDir())
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = outW
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	inR.Close()
	outW.Close()
	defer inW.Close()
	defer outR.Close()
	time.Sleep(200 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("helper exit = %v, want signal exit", err)
		}
		ws, ok := ee.Sys().(syscall.WaitStatus)
		if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGINT {
			t.Fatalf("helper status = %v, want SIGINT", ee)
		}
	case <-time.After(time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("second SIGINT did not kill helper within 1s")
	}
}

func TestR28_1HelperProcess(t *testing.T) {
	if os.Getenv("WALSY_R28_HELPER") != "1" {
		return
	}
	upstreamWaitDelay = 30 * time.Second
	runStdio([]string{"sh", "-c", "sleep 30 & wait"})
	os.Exit(0)
}

func TestR28_1RunStdioWaitDelayBoundsDescendantStderr(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldDelay := upstreamWaitDelay
	upstreamWaitDelay = 100 * time.Millisecond
	defer func() { upstreamWaitDelay = oldDelay }()

	oldIn, oldOut := os.Stdin, os.Stdout
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin, os.Stdout = inR, outW
	defer func() {
		os.Stdin, os.Stdout = oldIn, oldOut
		outR.Close()
		inR.Close()
		outW.Close()
		inW.Close()
	}()

	done := make(chan struct{})
	go func() {
		runStdio([]string{"sh", "-c", "(sleep 30) & exit 0"})
		close(done)
	}()
	inW.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runStdio hung on a descendant holding stderr past WaitDelay")
	}
}
