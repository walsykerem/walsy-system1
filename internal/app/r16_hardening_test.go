package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestR16CommandWriteTargets(t *testing.T) {
	root := t.TempDir()
	readPath := filepath.Join(root, "read.txt")
	unreadPath := filepath.Join(root, "unread.txt")
	if err := os.WriteFile(readPath, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	guard := newWriteGuard()
	if reason, writes := guard.check("read_file", r16Args(t, map[string]any{"path": readPath})); writes || reason != "" {
		t.Fatalf("read priming: reason=%q writes=%v", reason, writes)
	}
	cases := []struct {
		name    string
		tool    string
		args    map[string]any
		blocked bool
	}{
		{
			name:    "array_redirect",
			tool:    "run_command",
			args:    map[string]any{"command": []any{"python3", "-c", "print('x')", ">", unreadPath}},
			blocked: true,
		},
		{
			name:    "python_inline_write",
			tool:    "run_command",
			args:    map[string]any{"command": "printf ok > " + readPath + "; python3 -c 'open(\"" + unreadPath + "\",\"w\").write(\"PWNED\")'"},
			blocked: true,
		},
		{
			name:    "python_inline_array_write",
			tool:    "run_command",
			args:    map[string]any{"command": []any{"sh", "-c", "printf ok > " + readPath + "; python3 -c 'open(\"" + unreadPath + "\",\"w\").write(\"PWNED\")'"}},
			blocked: true,
		},
		{
			name:    "nested_shell_redirect",
			tool:    "run_command",
			args:    map[string]any{"command": "sh -c 'printf x > \"" + unreadPath + "\"'"},
			blocked: true,
		},
		{
			name:    "target_flag",
			tool:    "run_command",
			args:    map[string]any{"command": `cp -t ` + unreadPath + ` ` + readPath},
			blocked: true,
		},
		{
			name: "readonly_tool_metadata",
			tool: "git_status",
			args: map[string]any{"path": unreadPath, "label": "x"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason, writes := guard.check(tc.tool, r16Args(t, tc.args))
			if tc.blocked && (!writes || reason == "") {
				t.Fatalf("expected blocked write, got reason=%q writes=%v", reason, writes)
			}
			if !tc.blocked && (writes || reason != "") {
				t.Fatalf("expected no write, got reason=%q writes=%v", reason, writes)
			}
		})
	}
}

func r16Args(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
