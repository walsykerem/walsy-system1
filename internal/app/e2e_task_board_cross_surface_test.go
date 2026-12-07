package app

// Cross-surface task-board E2E: frontend JSON API -> dashboard route ->
// state/receipt/audit -> router decision. Hermetic HOME and loopback SO only.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestE2ETaskBoardCrossSurfaceTracking(t *testing.T) {
	var soCalls atomic.Int64
	so := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		soCalls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}},"usage":{}}`)
	}))
	t.Cleanup(so.Close)

	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_SO_ENDPOINTS", "")
	t.Setenv("EVREN_API_KEY", "task-board-test-key")
	t.Setenv("WALSY_SO_MODE", "")
	oldEndpoint := soEndpoint
	soEndpoint = so.URL
	t.Cleanup(func() { soEndpoint = oldEndpoint })

	srv, home := feServer(t)
	c := feClient(t)
	const taskName = "E2E-CROSS-SURFACE-TASK"
	const taskTodo = "cross-surface task board tracking"
	const openState = `{"todo":["` + taskTodo + `"],"done":[],"who":"e2e","when":"S1","decide":true}`
	const completedState = `{"todo":["` + taskTodo + `"],"done":["` + taskTodo + `"],"who":"e2e","when":"S1","decide":true}`

	// create: the same JSON endpoint the task-board form calls.
	created := feJSON(t, c, srv, "/api/prompts/add", `{"name":"`+taskName+`","text":"`+taskTodo+`"}`)
	if created.code != http.StatusOK || !strings.Contains(created.body, `"ok":true`) {
		t.Fatalf("task create POST /api/prompts/add = %d %s", created.code, created.body)
	}
	sheet := feGet(t, c, srv, "/ui/prompts")
	if sheet.code != http.StatusOK || !strings.Contains(sheet.body, "TASK BOARD") || !strings.Contains(sheet.body, taskName) {
		t.Fatalf("dashboard route /ui/prompts = %d, task board or created task missing", sheet.code)
	}

	statePath := filepath.Join(home, ".walsy-system1", "task-state.json")
	writeRead := func(state string) string {
		t.Helper()
		if err := writeStateFile(statePath, []byte(state)); err != nil {
			t.Fatalf("write task state: %v", err)
		}
		stored, err := readStateFile(statePath)
		if err != nil || string(stored) != state {
			t.Fatalf("read task state = %q, %v", stored, err)
		}
		return string(stored)
	}
	openFromDisk := writeRead(openState)
	completed := writeRead(completedState)

	newFrame := func(id int, state, item string) []byte {
		params := map[string]any{
			"name": "task_board", "state": state, "phase": "before-model",
			"authority": true, "opt_in": true, "calibrated": true,
			"need_label": true, "no_scratch": true, "safe": true, "reversible": true,
		}
		if item != "" {
			params["item"] = item
		}
		b, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params,
		})
		if err != nil {
			t.Fatal(err)
		}
		return append(b, '\n')
	}

	d := newDecisionBridge()
	for _, tc := range []struct {
		phase, state, item, reason string
	}{
		{"create", "classify the task create request", "", "so-admit"},
		{"complete", completed, "antishirk.todo_ledger", "ledger-complete"},
		{"list", "classify the task list request", "", "so-admit"},
	} {
		r, _ := d.decideFrameDetailed(newFrame(100+len(tc.phase), tc.state, tc.item))
		if r.Reason != tc.reason || r.Decision != decPin {
			t.Fatalf("task %s router decision = %s/%s, want %s/pin", tc.phase, r.Decision, r.Reason, tc.reason)
		}
	}
	if got := soCalls.Load(); got != 2 {
		t.Fatalf("SO calls = %d, want 2 (create/list only; ledger is local)", got)
	}

	// Completion route consumes the bytes read back from disk, not the literal
	// used to seed the frame: a state that never reaches disk must change the
	// decision.
	openInput, err := json.Marshal(map[string]any{
		"state": openFromDisk, "method": "tools/call", "phase": "before-model",
		"authority": true, "opt_in": true, "calibrated": true,
		"need_label": true, "no_scratch": true, "safe": true, "reversible": true,
		"item": "antishirk.todo_ledger",
	})
	if err != nil {
		t.Fatal(err)
	}
	routeInput, err := json.Marshal(map[string]any{
		"state": completed, "method": "tools/call", "phase": "before-model",
		"authority": true, "opt_in": true, "calibrated": true,
		"need_label": true, "no_scratch": true, "safe": true, "reversible": true,
		"item": "antishirk.todo_ledger",
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := route(string(openInput), d.pin); r.Reason != "ledger-open" {
		t.Fatalf("open state from disk route = %s/%s", r.Decision, r.Reason)
	}
	completed = writeRead(completedState)
	if r := route(string(routeInput), d.pin); r.Reason != "ledger-complete" || r.Decision != decPin {
		t.Fatalf("completed state route = %s/%s", r.Decision, r.Reason)
	}

	// list: the frontend API and dashboard route still show the created task.
	list := feGet(t, c, srv, "/api/prompts")
	if list.code != http.StatusOK || !strings.Contains(list.body, taskName) {
		t.Fatalf("task list GET /api/prompts = %d %s", list.code, list.body)
	}
	listSheet := feGet(t, c, srv, "/ui/prompts")
	if listSheet.code != http.StatusOK || !strings.Contains(listSheet.body, taskName) {
		t.Fatalf("task list GET /ui/prompts = %d, missing task", listSheet.code)
	}

	chainPath, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	chain, err := os.ReadFile(chainPath)
	if err != nil {
		t.Fatalf("read receipt chain: %v", err)
	}
	for _, want := range []string{`"reason":"so-admit"`, `"reason":"ledger-complete"`, `"admit_deny":"admit"`} {
		if !strings.Contains(string(chain), want) {
			t.Errorf("receipt chain missing %s", want)
		}
	}
}
