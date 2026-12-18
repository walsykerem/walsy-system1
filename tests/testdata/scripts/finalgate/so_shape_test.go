package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestAskAcceptsProviderReplyShape proves the gate accepts the reply the
// provider actually sends: model, usage and answers together. A reply that
// names no model is refused, because a stub must not pass for clef.
func TestAskAcceptsProviderReplyShape(t *testing.T) {
	cases := []struct {
		name, raw, wantChoice, wantErr string
	}{
		{
			"full provider reply",
			`{"model":"clef","routed_model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.93}},"usage":{"total_tokens":12},"session_id":"s1","prompt_cache_key":"k1","id":"r1"}`,
			"done", "",
		},
		{"no model named", `{"answers":{"claim":{"type":"choice","choice":"done","confidence":0.93}}}`, "", "names no model"},
		{"other model named", `{"model":"other","answers":{"claim":{"type":"choice","choice":"done","confidence":0.93}}}`, "", "is not clef"},
		{"wrong answer type", `{"model":"clef","answers":{"claim":{"type":"score","choice":"done","confidence":0.93}}}`, "", "not choice"},
		{"low margin", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.95,"probabilities":{"done":0.52,"missing":0.48}}}}`, "", "invalid_probabilities"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old := http.DefaultTransport
			defer func() { http.DefaultTransport = old }()
			http.DefaultTransport = fix5RoundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(tc.raw)),
					Header:     http.Header{},
				}, nil
			})
			choice, conf, err := ask(claim{id: "c1", text: "evidence"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ask error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ask error = %v, want none", err)
			}
			if choice != tc.wantChoice || conf < 0.9 {
				t.Fatalf("ask = %q %v, want %q with confidence >= 0.9", choice, conf, tc.wantChoice)
			}
		})
	}
}
