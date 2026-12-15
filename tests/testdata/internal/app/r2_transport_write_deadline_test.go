package app

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

type r2BrokenWriteDeadlineWriter struct {
	release chan struct{}
}

func (w *r2BrokenWriteDeadlineWriter) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }

func (w *r2BrokenWriteDeadlineWriter) Write(p []byte) (int, error) {
	<-w.release
	return len(p), nil
}

type r2BrokenSetDeadlineWriter struct{}

func (w *r2BrokenSetDeadlineWriter) SetDeadline(time.Time) error { return errors.New("unsupported") }

func (w *r2BrokenSetDeadlineWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestR2BrokenDeadlineSetterIsNotArmed(t *testing.T) {
	if armWriteDeadlineOK(&r2BrokenWriteDeadlineWriter{release: make(chan struct{})}, time.Second) {
		t.Fatal("writer whose SetWriteDeadline returns an error was reported as armed")
	}
	if armWriteDeadlineOK(&r2BrokenSetDeadlineWriter{}, time.Second) {
		t.Fatal("writer whose SetDeadline returns an error was reported as armed")
	}
}

func TestR2BrokenDeadlineSetterFallsBackToBoundedWrite(t *testing.T) {
	w := &r2BrokenWriteDeadlineWriter{release: make(chan struct{})}
	defer close(w.release)
	done := make(chan error, 1)
	go func() { done <- writeUpstreamFrame(w, []byte("frame\n")) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "upstream write timeout") {
			t.Fatalf("write = %v, want bounded timeout fallback", err)
		}
	case <-time.After(time.Second):
		t.Fatal("writer with failing deadline setter was treated as armed and blocked the write")
	}
}
