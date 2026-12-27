package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestR1CoreFailedUpstreamNotificationSkipsAdvisory(t *testing.T) {
	htp_env(t)
	t.Setenv("WALSY_SO_ENDPOINT", "")
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(deadURL))
	defer srv.Close()
	note := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, note, nil)
	if resp.StatusCode != http.StatusAccepted || len(out) != 0 {
		t.Fatalf("notification = %d %q, want 202 with empty body", resp.StatusCode, out)
	}
	advisoryWG.Wait()
	if c := loadReceiptChain(); c != nil && c.seq != 0 {
		t.Fatalf("failed upstream notification emitted advisory receipt seq=%d", c.seq)
	}
}
