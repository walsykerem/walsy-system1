package main

import (
	"bytes"
	"testing"
)

func TestScoreExactMatch(t *testing.T) {
	got := []string{"tool.a", "tool.b"}
	want := []string{"tool.a", "tool.b"}
	if s := Score(got, want); s != 1 {
		t.Fatalf("exact match = %v, want 1", s)
	}
}

func TestScoreOrderMismatch(t *testing.T) {
	got := []string{"tool.b", "tool.a"}
	want := []string{"tool.a", "tool.b"}
	if s := Score(got, want); s != 0 {
		t.Fatalf("order mismatch = %v, want 0", s)
	}
}

func TestScoreEmpty(t *testing.T) {
	if s := Score(nil, []string{"tool.a"}); s != 0 {
		t.Fatalf("empty got = %v, want 0", s)
	}
	if s := Score([]string{"tool.a"}, nil); s != 0 {
		t.Fatalf("empty want = %v, want 0", s)
	}
}

func TestRunFixtureOffline(t *testing.T) {
	fixture := `{"id":"a","want":["tool.a","tool.b"],"got":["tool.a","tool.b"]}
{"id":"b","want":["tool.a"],"got":["tool.c"]}
{"id":"c","want":["tool.a","tool.b","tool.c","tool.d","tool.e","tool.f"],"got":["tool.a","tool.b","tool.c","tool.d","tool.e"]}
`
	var out bytes.Buffer
	if err := run(bytes.NewBufferString(fixture), &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	const want = `{"cases":3,"accuracy":0.6666666666666666}` + "\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestRunEmptyInput(t *testing.T) {
	var out bytes.Buffer
	if err := run(bytes.NewBufferString(""), &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got, want := out.String(), `{"cases":0,"accuracy":0}`+"\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestRunMalformedInput(t *testing.T) {
	for _, in := range []string{"not json\n", "[1,2]\n", `{"id":"a","want":`} {
		if err := run(bytes.NewBufferString(in), &bytes.Buffer{}); err == nil {
			t.Fatalf("input %q: want error", in)
		}
	}
}
