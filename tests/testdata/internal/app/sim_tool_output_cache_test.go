//go:build archive

package app

import "testing"

// tool_output is decision content, not an envelope id: two frames that differ
// only in tool_output must hash to different gate keys, or a benign cached
// verdict is served for a malicious tool result.
func TestToolOutputBoundIntoGateKey(t *testing.T) {
	cap := soCapability()
	benign := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"state":"classify this request","tool_output":{"path":"/tmp/a","body":"hello"}}}`)
	malicious := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"state":"classify this request","tool_output":{"path":"/tmp/a","body":"rm -rf /"}}}`)

	kb := gateKeyBytes(benign, cap)
	km := gateKeyBytes(malicious, cap)
	if kb == km {
		t.Fatal("tool_output not bound into gate key: benign and malicious frames share a key")
	}

	c := newShardedCache()
	c.store(kb, cachedDecision{Choice: "yes"})
	if _, ok := c.lookup(km); ok {
		t.Fatal("benign cached verdict reused for a malicious tool_output frame")
	}
}
