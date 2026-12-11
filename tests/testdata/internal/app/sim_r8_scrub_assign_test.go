//go:build archive

package app

import (
	"strings"
	"testing"
)

// R8: scrubText must judge every credential assignment on its own. The diff
// guard's first-match heuristic (and its 6-byte floor) must not let a
// placeholder or short first value hide a later real secret, and a short
// quoted value must not survive because of that floor.
func TestScrubTextRedactsEveryAssign(t *testing.T) {
	cases := []struct {
		name string
		in   string
		leak []string
	}{
		{
			name: "placeholder-first-real-second",
			in:   `{"password":"changeme","token":"realsecret12345"}`,
			leak: []string{"changeme", "realsecret12345"},
		},
		{
			name: "short-first-real-second",
			in:   `{"password":"abc","token":"realsecret12345"}`,
			leak: []string{"abc", "realsecret12345"},
		},
		{
			name: "short-quoted-alone",
			in:   `{"password":"abc"}`,
			leak: []string{"abc"},
		},
		{
			name: "spaced-placeholder-first-real-second",
			in:   `{"password": "changeme", "token": "realsecret12345"}`,
			leak: []string{"changeme", "realsecret12345"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := scrubText(c.in)
			for _, leak := range c.leak {
				if strings.Contains(out, leak) {
					t.Fatalf("credential %q survived scrubText: %s", leak, out)
				}
			}
			if !strings.Contains(out, credentialWithheld) {
				t.Fatalf("redaction marker missing: %s", out)
			}
		})
	}
}
