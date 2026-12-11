package app

import (
	"encoding/json"
	"testing"
)

func TestAmbiguousWriteArgs(t *testing.T) {
	cases := []struct {
		name string
		args string
		want bool
	}{
		{"single-body-single-path", `{"path":"a.txt","content":"x"}`, false},
		{"duplicate-body", `{"path":"a.txt","content":"x","newContent":"y"}`, true},
		{"multiple-paths", `{"path":"a.txt","target":"b.txt","content":"x"}`, true},
		{"duplicate-path-spelling", `{"path":"a.txt","file_path":"a.txt","content":"x"}`, false},
		{"no-body", `{"path":"a.txt","target":"b.txt"}`, false},
		{"known-body-aliases", `{"path":"a.txt","new_string":"x"}`, false},
		{"known-body-alias-contents", `{"path":"a.txt","contents":"x"}`, false},
		{"unknown-string-metadata", `{"path":"a.txt","content":"x","label":"note"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ambiguousWriteArgs(json.RawMessage(tc.args)); got != tc.want {
				t.Fatalf("ambiguousWriteArgs(%s) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}
