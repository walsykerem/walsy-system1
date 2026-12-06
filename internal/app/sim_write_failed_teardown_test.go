package app

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

// endlessFrameReader never reaches EOF, so a failed client writer cannot rely
// on a finite stdin drain to release the bridge.
type endlessFrameReader struct{ frame []byte }

func (r endlessFrameReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.frame[i%len(r.frame)]
	}
	return len(p), nil
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("client write failed") }

func TestSimWriteFailedTeardownWithStreamingClient(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")

	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	reply := []byte(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n")
	done := make(chan struct{})
	go func() {
		defer close(done)
		bridgeStdio(endlessFrameReader{frame: frame}, failWriter{}, io.Discard, bytes.NewReader(reply))
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("bridgeStdio pinned by streaming client after client write failed")
	}
}
