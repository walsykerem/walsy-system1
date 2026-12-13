package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFix14HysteresisReachesToolsTransport(t *testing.T) {
	w28_env(t, w28_answer(0.87), 0)
	answer := func(conf float64) string {
		b, _ := json.Marshal(map[string]any{
			"model": "clef",
			"answers": map[string]any{"gate": map[string]any{
				"type": "choice", "choice": "build", "confidence": conf,
				"probabilities": map[string]float64{"build": conf, "chat": 1 - conf},
			}},
		})
		return string(b)
	}
	answers := []string{answer(0.87), answer(0.79), answer(0.79)}
	var calls atomic.Int32
	seq := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		i := int(calls.Add(1)) - 1
		if i >= len(answers) {
			i = len(answers) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answers[i])
	}))
	old := soEndpoint
	soEndpoint = seq.URL
	t.Cleanup(func() {
		soEndpoint = old
		seq.Close()
	})

	call := func(id int, state string) []byte {
		b, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/call",
			"params": map[string]any{
				"name": "system1_decide",
				"arguments": map[string]any{
					"item": "intake.intent", "state": state, "phase": "before-model",
				},
			},
		})
		return b
	}
	state := "fix14 transport hysteresis"
	input := bytes.Join([][]byte{
		call(11, "fix14 transport first"),
		call(12, state),
		call(13, state),
	}, []byte("\n"))
	var out bytes.Buffer
	runToolsServer(bytes.NewReader(input), &out)

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("transport replies = %d, want 3: %q", len(lines), out.String())
	}
	var reply struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if len(reply.Result.Content) != 1 {
		t.Fatalf("reply content = %d, want 1", len(reply.Result.Content))
	}
	var got decideReply
	if err := json.Unmarshal([]byte(reply.Result.Content[0].Text), &got); err != nil {
		t.Fatalf("decode decideReply: %v", err)
	}
	if got.Confidence != 0.79 {
		t.Fatalf("cached transport reply conf = %v, want 0.79", got.Confidence)
	}
	receipts := w28_receipts(t)
	if len(receipts) == 0 || receipts[len(receipts)-1].Reason != "so-admit-hysteresis" {
		t.Fatalf("last receipt reason = %q, want so-admit-hysteresis", lastReason(receipts))
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("SO calls = %d, want 2 (third frame must hit cache)", n)
	}
}

func lastReason(rs []receipt) string {
	if len(rs) == 0 {
		return ""
	}
	return rs[len(rs)-1].Reason
}
