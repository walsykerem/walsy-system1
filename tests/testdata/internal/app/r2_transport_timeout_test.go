package app

import (
	"testing"
	"time"
)

// newTransportServer is the one place every loopback HTTP server is built, so
// the slow-client bounds must be set there instead of left to net/http defaults.
func TestHTTPTransportServerTimeoutFields(t *testing.T) {
	srv := newTransportServer("127.0.0.1:0", mcpHTTPHandler(), httpWriteTimeout)
	if srv.ReadHeaderTimeout != httpReadHeaderTimeout {
		t.Fatalf("ReadHeaderTimeout = %v, want %v", srv.ReadHeaderTimeout, httpReadHeaderTimeout)
	}
	if srv.IdleTimeout != httpIdleTimeout {
		t.Fatalf("IdleTimeout = %v, want %v", srv.IdleTimeout, httpIdleTimeout)
	}
	if srv.ReadTimeout != httpReadTimeout {
		t.Fatalf("ReadTimeout = %v, want %v", srv.ReadTimeout, httpReadTimeout)
	}
	if srv.WriteTimeout != httpWriteTimeout {
		t.Fatalf("WriteTimeout = %v, want %v", srv.WriteTimeout, httpWriteTimeout)
	}
	for name, d := range map[string]time.Duration{
		"ReadHeaderTimeout": srv.ReadHeaderTimeout,
		"IdleTimeout":       srv.IdleTimeout,
		"ReadTimeout":       srv.ReadTimeout,
		"WriteTimeout":      srv.WriteTimeout,
	} {
		if d <= 0 {
			t.Fatalf("%s = %v, want a positive bound", name, d)
		}
	}
}
