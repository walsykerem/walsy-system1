package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func loopChoiceReply(choice string, conf, top float64) string {
	b, _ := json.Marshal(map[string]any{"model": "clef", "answers": map[string]any{"gate": map[string]any{
		"type": "choice", "choice": choice, "confidence": conf,
		"probabilities": map[string]float64{choice: top, "other": 1 - top},
	}}})
	return string(b)
}

func loopFrame(id int, state string) []byte {
	return w25_frame("tools/call", id, fmt.Sprintf(`"item":"intake.intent","state":%q,%s`, state, w25_caps))
}

func loopPlainFrame(id int, state string) []byte {
	return w25_frame("tools/call", id, fmt.Sprintf(`"state":%q,%s`, state, w25_caps))
}

func loopStatusEnv(t *testing.T, mode string, status int) {
	t.Helper()
	w25_env(t, mode)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	soEndpoint = srv.URL
}

func loopWaitReceipts(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(rcp_lines(t)) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("receipts = %d, want >= %d", len(rcp_lines(t)), n)
}

func loopReceipts(t *testing.T) []receipt {
	t.Helper()
	lines := rcp_lines(t)
	out := make([]receipt, 0, len(lines))
	for _, line := range lines {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("receipt line: %v", err)
		}
		out = append(out, r)
	}
	return out
}
