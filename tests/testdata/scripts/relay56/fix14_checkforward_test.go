package main

import (
	"encoding/json"
	"testing"
)

func forwardedEcho(t *testing.T, want frame) map[string]any {
	t.Helper()
	raw, err := json.Marshal(withCaps(want))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestVerifyForwardedParamsExactly(t *testing.T) {
	want := call(2, "read_file", map[string]any{"path": "/tmp/relay56-x.txt"})
	cases := []struct {
		name    string
		mutate  func(map[string]any)
		wantErr bool
	}{
		{name: "valid echo"},
		{
			name: "changed argument value",
			mutate: func(p map[string]any) {
				p["arguments"].(map[string]any)["path"] = "/tmp/relay56-y.txt"
			},
			wantErr: true,
		},
		{
			name: "missing expected argument",
			mutate: func(p map[string]any) {
				delete(p["arguments"].(map[string]any), "path")
			},
			wantErr: true,
		},
		{
			name: "extra non-cap param",
			mutate: func(p map[string]any) {
				p["injected"] = "value"
			},
			wantErr: true,
		},
		{
			name: "extra argument field",
			mutate: func(p map[string]any) {
				p["arguments"].(map[string]any)["extra"] = "value"
			},
			wantErr: true,
		},
		{
			name: "wrong tool name",
			mutate: func(p map[string]any) {
				p["name"] = "write_file"
			},
			wantErr: true,
		},
		{
			name: "wrong tool name type",
			mutate: func(p map[string]any) {
				p["name"] = 42
			},
			wantErr: true,
		},
		{
			name: "wrong cap value",
			mutate: func(p map[string]any) {
				p["safe"] = false
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := forwardedEcho(t, want)
			params := got["params"].(map[string]any)
			if tc.mutate != nil {
				tc.mutate(params)
			}
			err := verifyForwarded(got, want)
			if tc.wantErr && err == nil {
				t.Fatal("verifyForwarded accepted mutated forward, want rejection")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("verifyForwarded rejected valid echo: %v", err)
			}
		})
	}
}
