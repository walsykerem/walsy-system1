package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type fix5RoundTrip func(*http.Request) (*http.Response, error)

func (f fix5RoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFix5_10StrictClaimVerdict(t *testing.T) {
	cases := []struct {
		name, raw string
		wantDone  bool
	}{
		{"dup-choice", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"missing","confidence":0.9},"claim":{"type":"choice","choice":"done","confidence":0.9}}}`, false},
		{"case-choice", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"missing","confidence":0.9,"Choice":"done"}}}`, false},
		{"two-docs", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"missing","confidence":0.9}}}{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.9}}}`, false},
		{"case-top", `{"ANSWERS":{"claim":{"type":"choice","choice":"done","confidence":0.9}}}`, false},
		{"over-1mib", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.9},"pad":"` + strings.Repeat("x", 1<<20) + `"}}`, false},
		{"confidence-1.5", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":1.5}}}`, false},
		{"noul-abstain", `{"model":"clef","answers":{"claim":{"type":"noul","noul":true,"confidence":0.9}}}`, false},
		{"bad-probabilities", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.9,"probabilities":{"done":0.9,"missing":0.9}}}}`, false},
		{"nested-unknown", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.9,"extra":1}}}`, false},
		{"good", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.9}}}`, true},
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
			choice, _, err := ask(claim{id: "c1", text: "evidence"})
			done := err == nil && choice == "done"
			if done != tc.wantDone {
				t.Fatalf("malformed reply accepted as done: %s", tc.raw[:min(len(tc.raw), 160)])
			}
		})
	}
}
