package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loopToolFrame(id int, state string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"intake.intent","state":%q}}}`, id, state)
}

func loopReplyText(t *testing.T, reply map[string]any) string {
	t.Helper()
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("reply has no result: %v", reply)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("reply has no content: %v", reply)
	}
	part, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("reply content part: %v", content[0])
	}
	text, _ := part["text"].(string)
	return text
}

func TestLoopE2EStdioRepeatedDecideOnePost(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.9, 0.9))

	replies := toolsSession(t, loopToolFrame(1, "loop e2e stdio repeat"), loopToolFrame(2, "loop e2e stdio repeat"))
	if len(replies) != 2 {
		t.Fatalf("replies = %d, want 2", len(replies))
	}
	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for two tools/call frames", stub.count())
	}
	for i, reply := range replies {
		var got decideReply
		if err := json.Unmarshal([]byte(loopReplyText(t, reply)), &got); err != nil {
			t.Fatalf("reply %d: %v", i, err)
		}
		if got.Label != "build" || !got.Admitted || got.Action != "continue" {
			t.Fatalf("reply %d = %+v, want admitted build/continue", i, got)
		}
	}
}

func TestLoopE2EHTTPRepeatedFrameOnePostAndAudit(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.9, 0.9))
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(""))
	defer srv.Close()

	for id := 1; id <= 2; id++ {
		w25_do(t, "POST", srv.URL, string(loopFrame(id, "loop e2e http repeat")), "")
	}
	w25_waitCount(t, stub, 1)
	advisoryWG.Wait()
	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for two HTTP frames", stub.count())
	}

	n, head := rcp_verify(t)
	if n < 2 || head == "" {
		t.Fatalf("receipt chain seq/head = %d/%q, want >= 2 and a head", n, head)
	}
	reasons := make(map[string]int)
	for _, r := range loopReceipts(t) {
		if r.Decision != decPin || r.AdmitDeny != "admit" {
			continue
		}
		if r.Reason == "so-admit" || r.Reason == "cache-hit" {
			reasons[r.Reason]++
		}
	}
	if reasons["so-admit"] != 1 || reasons["cache-hit"] != 1 {
		t.Fatalf("decision receipts = %v, want one so-admit and one cache-hit", reasons)
	}

	clients := 0
	for _, line := range auditLines(t) {
		if strings.Contains(line, `"event":"relay_frame"`) && strings.Contains(line, `"phase":"client"`) {
			clients++
		}
	}
	if clients < 2 {
		t.Fatalf("client audit rows = %d, want >= 2", clients)
	}
}

func TestLoopE2EUnixRepeatedFrameOnePost(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.9, 0.9))

	dir, err := os.MkdirTemp("", "wlsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "loop.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan struct{})
	go func() {
		serveUnix(&w25_closeListener{Listener: l, done: done}, func() (net.Conn, error) {
			up, peer := net.Pipe()
			go func() {
				br := bufio.NewReader(peer)
				for i := 0; i < 2; i++ {
					_, _ = br.ReadBytes('\n')
				}
				_ = peer.Close()
			}()
			return up, nil
		})
	}()

	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	state := "loop e2e unix repeat"
	frames := append(append(loopFrame(1, state), '\n'), append(loopFrame(2, state), '\n')...)
	if _, err := conn.Write(frames); err != nil {
		t.Fatal(err)
	}
	w25_waitCount(t, stub, 1)
	loopWaitReceipts(t, 2)
	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for two unix frames", stub.count())
	}
	_ = conn.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("serveUnix did not close the accepted connection")
	}
}
