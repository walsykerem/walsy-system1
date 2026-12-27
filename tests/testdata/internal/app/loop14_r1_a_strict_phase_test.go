package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLoop14AStrictObjectManyKeysLinear(t *testing.T) {
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i < 60000; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`"k`)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`":0`)
	}
	b.WriteByte('}')
	raw := b.String()
	done := make(chan error, 1)
	go func() {
		_, err := strictObject([]byte(raw), 8<<20, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("large unique object rejected: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("strictObject duplicate scan is quadratic")
	}
}

func TestLoop14AStrictObjectNestedRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		dup  bool
	}{
		{"top case fold", `{"Abc":1,"aBC":2}`, true},
		{"nested array", `{"a":[{"x":1,"X":2}]}`, true},
		{"nested object", `{"a":{"b":1,"B":2}}`, true},
		{"nested unique", `{"a":[{"b":1},{"c":2}]}`, false},
		{"huge number", `{"n":1e999999}`, false},
	} {
		_, err := strictObject([]byte(tc.raw), 8<<20, nil)
		if tc.dup && (err == nil || !strings.Contains(err.Error(), "duplicate key")) {
			t.Fatalf("%s: want duplicate key error, got %v", tc.name, err)
		}
		if !tc.dup && err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
	}
}

func TestLoop14AGateFramePhaseEmptyAndNullDefault(t *testing.T) {
	for _, phase := range []string{`""`, `null`} {
		raw := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"system1_decide","phase":"after-model","arguments":{"item":"gate_x","state":"yes","phase":` + phase + `}}}`
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("unmarshal request: %v", err)
		}
		framed := toolsGateFrame([]byte(raw), req)
		var env struct {
			Params map[string]json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(framed, &env); err != nil {
			t.Fatalf("framed JSON invalid: %v", err)
		}
		if string(env.Params["phase"]) != `"before-model"` {
			t.Fatalf("phase %s: want before-model, got %s", phase, env.Params["phase"])
		}
	}
}

func TestLoop14AStrictObjectDepthCap(t *testing.T) {
	deep := `{"a":` + strings.Repeat("[", maxStrictJSONDepth+2) + strings.Repeat("]", maxStrictJSONDepth+2) + `}`
	if _, err := strictObject([]byte(deep), 8<<20, nil); err == nil || !strings.Contains(err.Error(), "nesting too deep") {
		t.Fatalf("deep nesting: want depth error, got %v", err)
	}
	ok := `{"a":` + strings.Repeat("[", 8) + strings.Repeat("]", 8) + `}`
	if _, err := strictObject([]byte(ok), 8<<20, nil); err != nil {
		t.Fatalf("legitimate nesting rejected: %v", err)
	}
}
