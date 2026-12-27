package app

import "testing"

func TestR1CoreReplayCacheReplacementAdjustsBytes(t *testing.T) {
	c := newReplayCache()
	key := [32]byte{7}
	c.put(key, map[string]any{"result": "first"}, 100)
	c.put(key, map[string]any{"result": "second"}, 25)
	if c.bytes != 25 {
		t.Fatalf("bytes = %d, want 25 after replacing a cached reply", c.bytes)
	}
	if len(c.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(c.entries))
	}
}

func TestR1CoreCanonicalReplayJSONNormalizesNumbers(t *testing.T) {
	a := canonicalReplayJSON([]byte(`{"b":2,"a":1}`))
	b := canonicalReplayJSON([]byte(`{"a":1.0,"b":2e0}`))
	if a != b {
		t.Fatalf("canonical replay mismatch:\n %s\n %s", a, b)
	}
	c := canonicalReplayJSON([]byte(`{"a":1.0000000000000001,"b":2}`))
	if a == c {
		t.Fatalf("distinct large-precision numbers collapsed to %s", a)
	}
}
