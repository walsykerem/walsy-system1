package app

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// This file is the end-to-end proof for the receipt ledger: it appends real
// receipts under a real temp HOME, recomputes every hash link from the first
// byte, and exercises the cross-process lock, corruption handling, concurrency
// and canonical encoding. Helpers are prefixed rcp_ so the package's many
// concurrent test files cannot collide.

func rcp_lines(t *testing.T) [][]byte {
	t.Helper()
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		return nil
	}
	return bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
}

// rcp_verify recomputes the whole chain from the first line, then checks the
// reloaded chain and the durable head sidecar. Returns (receipts, headHex).
func rcp_verify(t *testing.T) (int, string) {
	t.Helper()
	lines := rcp_lines(t)
	var prev []byte
	for i, line := range lines {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("line %d: unmarshal: %v", i, err)
		}
		if r.Seq != i+1 {
			t.Fatalf("line %d: seq=%d want %d", i, r.Seq, i+1)
		}
		if r.Prev != hex.EncodeToString(prev) {
			t.Fatalf("line %d: prev=%q want %q (chain not linked)", i, r.Prev, hex.EncodeToString(prev))
		}
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := chainHash(prev, body)
		prev = sum[:]
	}
	head := hex.EncodeToString(prev)
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("a valid chain failed to reload")
	}
	if c.seq != len(lines) || hex.EncodeToString(c.head) != head {
		t.Fatalf("reload seq/head = %d/%s want %d/%s", c.seq, hex.EncodeToString(c.head), len(lines), head)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(rec)) != head {
		t.Fatalf("head sidecar=%q want recomputed %q", strings.TrimSpace(string(rec)), head)
	}
	return len(lines), head
}

// (b) append N receipts and verify the chain link by recomputing each hash;
// (a) a tail body rewritten in place must fail closed on the head sidecar.
func TestRcpAppendLinksRecomputeAndRejectCorruption(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain did not load")
	}
	const n = 24
	for i := 0; i < n; i++ {
		r := receipt{Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call",
			Tool: fmt.Sprintf("rcp-%02d", i)}
		if _, err := c.appendReceipt(r); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	got, _ := rcp_verify(t)
	if got != n {
		t.Fatalf("receipts=%d want %d", got, n)
	}

	// Rewrite the newest body but keep its seq and prev: the chain is now
	// internally consistent, so only the head sidecar can catch it.
	lines := rcp_lines(t)
	var last receipt
	if err := json.Unmarshal(lines[len(lines)-1], &last); err != nil {
		t.Fatal(err)
	}
	last.Decision = decPass
	body, err := canonicalJSON(last)
	if err != nil {
		t.Fatal(err)
	}
	lines[len(lines)-1] = body
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(bytes.Join(lines, []byte("\n")), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("rewritten tail body loaded despite the head sidecar")
	}
}

// (a) chainHash must bind the previous digest, and reordering two receipts must
// break the link instead of silently producing a new valid head.
func TestRcpChainHashBindsPrevAndRejectsReorder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	body, err := canonicalJSON(receipt{Event: "decision", Decision: decPin})
	if err != nil {
		t.Fatal(err)
	}
	if chainHash([]byte("aa"), body) == chainHash([]byte("bb"), body) {
		t.Fatal("chainHash ignores the previous hash")
	}
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain did not load")
	}
	for i := 0; i < 3; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: fmt.Sprintf("t%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	lines := rcp_lines(t)
	lines[1], lines[2] = lines[2], lines[1]
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(bytes.Join(lines, []byte("\n")), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("reordered chain loaded: the prev link is not enforced")
	}
}

// (b) concurrent appends from many goroutines (each holding its own chain
// object) must append every receipt exactly once and produce a valid chain.
func TestRcpConcurrentAppendsExactlyOnceValidChain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const goroutines, perG = 16, 40
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			c := loadReceiptChain()
			if c == nil {
				errs <- fmt.Errorf("g%d: chain nil", g)
				return
			}
			for j := 0; j < perG; j++ {
				r := receipt{Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call",
					Tool: fmt.Sprintf("g%02d-j%02d", g, j)}
				if _, err := c.appendReceipt(r); err != nil {
					errs <- fmt.Errorf("g%d-j%d: %w", g, j, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	count, _ := rcp_verify(t)
	if count != goroutines*perG {
		t.Fatalf("receipts=%d want %d", count, goroutines*perG)
	}
	seen := map[string]int{}
	nonces := map[string]bool{}
	for _, line := range rcp_lines(t) {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatal(err)
		}
		seen[r.Tool]++
		if r.Nonce == "" || nonces[r.Nonce] {
			t.Fatalf("nonce %q blank or reused", r.Nonce)
		}
		nonces[r.Nonce] = true
	}
	if len(seen) != goroutines*perG {
		t.Fatalf("distinct tools=%d want %d", len(seen), goroutines*perG)
	}
	for g := 0; g < goroutines; g++ {
		for j := 0; j < perG; j++ {
			key := fmt.Sprintf("g%02d-j%02d", g, j)
			if seen[key] != 1 {
				t.Fatalf("receipt %s appended %d times", key, seen[key])
			}
		}
	}
}

// (b) a truncated/partial receipt file must not panic and must not silently
// drop an already-complete receipt; the next append must keep working.
func TestRcpPartialTailNoPanicNoSilentDrop(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain did not load")
	}
	for i := 0; i < 3; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: fmt.Sprintf("keep-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":4,"nonce":"half`); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got := loadReceiptChain() // must not panic on a torn JSON tail
	if got == nil {
		t.Fatal("torn tail wedged the ledger")
	}
	if got.seq != 3 {
		t.Fatalf("seq=%d want the 3 complete receipts kept", got.seq)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		t.Fatal("partial tail was not cut back")
	}
	if strings.Contains(string(raw), `"half`) {
		t.Fatal("partial receipt was retained")
	}
	if _, err := got.appendReceipt(receipt{Event: "decision", Decision: decPass, Tool: "after"}); err != nil {
		t.Fatalf("append after recovery: %v", err)
	}
	if n, _ := rcp_verify(t); n != 4 {
		t.Fatalf("receipts=%d want 4", n)
	}
}

// (b) the flock must be released on both a panic and an error return path, or
// the next caller wedges forever.
func TestRcpWithReceiptLockReleasedOnPanicAndError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("callback did not panic")
			}
		}()
		_ = withReceiptLock(func() error { panic("rcp-panic") })
	}()
	if err := withReceiptLock(func() error { return errors.New("rcp-error") }); err == nil {
		t.Fatal("callback error was not propagated through the lock")
	}

	done := make(chan error, 1)
	go func() { done <- withReceiptLock(func() error { return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reacquire after panic/error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("lock not released after a panic or error path")
	}
}

// (a) a leftover lock file with no live flock holder must not wedge the lock.
func TestRcpStaleLockFileDoesNotWedge(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	lp, err := receiptLockPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(lp), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lp, []byte("stale-no-owner\n"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- withReceiptLock(func() error { return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stale lock file wedged the lock: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("leftover lock file wedged withReceiptLock")
	}
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("chain unusable with a leftover lock file")
	}
	if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin}); err != nil {
		t.Fatalf("append with a leftover lock file: %v", err)
	}
}

const rcpLockHelperEnv = "WALSY_RCP_LOCK_HELPER"

// Re-exec helper: hold the receipt flock until the parent kills this process.
func TestRcpLockHolderHelperProcess(t *testing.T) {
	if os.Getenv(rcpLockHelperEnv) != "1" {
		return
	}
	home := os.Getenv("WALSY_RCP_LOCK_HOME")
	if home == "" {
		fmt.Fprintln(os.Stderr, "helper: no home")
		os.Exit(2)
	}
	_ = os.Setenv("HOME", home)
	err := withReceiptLock(func() error {
		if err := os.WriteFile(os.Getenv("WALSY_RCP_LOCK_READY"), []byte("1"), 0600); err != nil {
			return err
		}
		var b [1]byte
		_, _ = os.Stdin.Read(b[:]) // hold until killed
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper lock:", err)
		os.Exit(3)
	}
	os.Exit(0)
}

// (a) flock is tied to the open file description, so a lock held by a killed
// process must be released by the kernel, not wedge the next writer.
func TestRcpLockAutoReleasedWhenHolderKilled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ready := filepath.Join(home, "lock-ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestRcpLockHolderHelperProcess$")
	cmd.Env = append(os.Environ(), rcpLockHelperEnv+"=1",
		"WALSY_RCP_LOCK_HOME="+home, "WALSY_RCP_LOCK_READY="+ready)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("helper never acquired the lock: %s", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	done := make(chan error, 1)
	go func() { done <- withReceiptLock(func() error { return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("lock after a killed holder: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("flock wedged after the holder process was killed")
	}
}

// (a) canonicalJSON must be byte-stable and round-trip stable: the loader
// re-marshals every stored receipt and must reproduce the appended bytes.
func TestRcpCanonicalJSONDeterministic(t *testing.T) {
	r := receipt{Seq: 7, Nonce: "n", Prev: strings.Repeat("a", 64), Event: "decision",
		Decision: decPin, Reason: "so-<admit>&", Method: "tools/call", Tool: "a>b&c",
		ResponseID: "none", Source: "so", Choice: "redacted",
		TS: "2026-01-01T00:00:00Z", LatencyMS: -3}
	first, err := canonicalJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500; i++ {
		got, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, first) {
			t.Fatalf("canonicalJSON nondeterministic at iteration %d", i)
		}
	}
	var back receipt
	if err := json.Unmarshal(first, &back); err != nil {
		t.Fatal(err)
	}
	again, err := canonicalJSON(back)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, again) {
		t.Fatalf("canonicalJSON round-trip unstable:\n%s\n%s", first, again)
	}
	if !bytes.Contains(first, []byte(`\u003c`)) {
		t.Fatalf("expected stable HTML escaping in canonical form: %s", first)
	}
}

// rcp_writeFixedChain writes a deterministic, hand-chained store (fixed nonces)
// so two independent runs can be compared byte for byte.
func rcp_writeFixedChain(t *testing.T, home string, n int) string {
	t.Helper()
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var prev []byte
	var buf bytes.Buffer
	for i := 0; i < n; i++ {
		r := receipt{Seq: i + 1, Nonce: fmt.Sprintf("n%03d", i), Prev: hex.EncodeToString(prev),
			Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call",
			Tool: fmt.Sprintf("t%03d", i), ResponseID: "none", Choice: "redacted"}
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := chainHash(prev, body)
		prev = sum[:]
		buf.Write(body)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "receipt.chain"), buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "receipt.chain.head"),
		[]byte(hex.EncodeToString(prev)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(prev)
}

// (c) head stability: the same receipt bytes must produce the same head in two
// independent homes (no map-iteration or formatting nondeterminism).
func TestRcpHeadHashStableAcrossIdenticalStores(t *testing.T) {
	h1, h2 := t.TempDir(), t.TempDir()
	head1 := rcp_writeFixedChain(t, h1, 12)
	head2 := rcp_writeFixedChain(t, h2, 12)
	if head1 != head2 {
		t.Fatalf("identical chains produced different heads: %s vs %s", head1, head2)
	}
	t.Setenv("HOME", h1)
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fixed chain failed to load")
	}
	if hex.EncodeToString(c.head) != head1 {
		t.Fatalf("loaded head=%s want %s", hex.EncodeToString(c.head), head1)
	}
	if c.seq != 12 {
		t.Fatalf("seq=%d want 12", c.seq)
	}
	// Repeat loads of the same store must be stable.
	for i := 0; i < 3; i++ {
		again := loadReceiptChain()
		if again == nil || hex.EncodeToString(again.head) != head1 {
			t.Fatalf("reload %d changed the head", i)
		}
	}
	t.Logf("CALIB fixed-chain head stable: %s", head1)
}

// (c) throughput: >=500 appends to a real temp HOME, then verify the whole
// chain and confirm the head is stable across reloads.
func TestRcpChainThroughputCalibration(t *testing.T) {
	if testing.Short() {
		t.Skip("calibration skipped in -short")
	}
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain did not load")
	}
	const n = 500
	start := time.Now()
	for i := 0; i < n; i++ {
		r := receipt{Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call",
			Tool: fmt.Sprintf("cal-%04d", i)}
		if _, err := c.appendReceipt(r); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	count, head := rcp_verify(t)
	if count != n || head == "" {
		t.Fatalf("verify count=%d head=%q", count, head)
	}
	for i := 0; i < 3; i++ {
		again := loadReceiptChain()
		if again == nil || hex.EncodeToString(again.head) != head {
			t.Fatalf("reload %d changed the head", i)
		}
	}
	t.Logf("CALIB execute-append: n=%d elapsed=%v throughput=%.1f receipts/s head=%s",
		n, elapsed, float64(n)/elapsed.Seconds(), head)
}

// (Fix 1) The head temp file must be flushed before it is renamed into place:
// a torn/empty sidecar would otherwise poison every later load as a rollback.
// The seam proves the step runs and that a failed flush aborts before the
// rename, leaving the previous head intact.
func TestRcpWriteReceiptHeadFsyncsBeforeRename(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(hp), 0700); err != nil {
		t.Fatal(err)
	}
	sum := chainHash(nil, []byte("x"))

	realSync := syncReceiptHeadFile
	t.Cleanup(func() { syncReceiptHeadFile = realSync })
	calls := 0
	syncReceiptHeadFile = func(f *os.File) error {
		calls++
		return realSync(f)
	}
	if err := writeReceiptHead(hp, sum); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("head fsync calls = %d, want 1", calls)
	}
	rec, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(rec)); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("head = %q, want %s", got, hex.EncodeToString(sum[:]))
	}

	// A failed flush must abort before the rename and keep the old head.
	old := strings.Repeat("a", 64)
	if err := os.WriteFile(hp, []byte(old+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	syncReceiptHeadFile = func(f *os.File) error { return errors.New("rcp-sync") }
	if err := writeReceiptHead(hp, sum); err == nil {
		t.Fatal("writeReceiptHead ignored a failed fsync")
	}
	after, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(after)); got != old {
		t.Fatalf("head replaced despite failed fsync: %q", got)
	}
}

// (Fix 1) An empty or torn sidecar is a crash artifact, not a rollback. The
// verified chain must load and the sidecar must be repaired; a full-length
// wrong digest is still a real rollback and must fail closed.
func TestRcpTornHeadRecoversWithoutPoisoning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain did not load")
	}
	for i := 0; i < 3; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: fmt.Sprintf("h-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	_, head := rcp_verify(t)
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}

	for _, torn := range []string{"", head[:10], head[:63], strings.Repeat("z", 64)} {
		if err := os.WriteFile(hp, []byte(torn), 0600); err != nil {
			t.Fatal(err)
		}
		got := loadReceiptChain()
		if got == nil {
			t.Fatalf("torn head %q poisoned the ledger", torn)
		}
		if got.seq != 3 || hex.EncodeToString(got.head) != head {
			t.Fatalf("torn head %q: seq/head = %d/%s want 3/%s",
				torn, got.seq, hex.EncodeToString(got.head), head)
		}
		rec, err := os.ReadFile(hp)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(rec)) != head {
			t.Fatalf("torn head %q not repaired: %q", torn, strings.TrimSpace(string(rec)))
		}
	}

	if err := os.WriteFile(hp, []byte(strings.Repeat("0", 64)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("full-length mismatched head loaded as a valid chain")
	}
}

// (Fix 2) A complete final receipt missing only its trailing newline is still a
// receipt: keep it, terminate it, and let the next append continue the chain.
func TestRcpUnterminatedFinalRecordKept(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain did not load")
	}
	for i := 0; i < 3; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: fmt.Sprintf("u-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	_, head := rcp_verify(t)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		t.Fatal("fixture store should end with a newline")
	}
	if err := os.WriteFile(path, raw[:len(raw)-1], 0600); err != nil {
		t.Fatal(err)
	}

	got := loadReceiptChain()
	if got == nil {
		t.Fatal("complete final receipt missing only its newline was dropped")
	}
	if got.seq != 3 || hex.EncodeToString(got.head) != head {
		t.Fatalf("seq/head = %d/%s want 3/%s", got.seq, hex.EncodeToString(got.head), head)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(after, []byte("\n")) {
		t.Fatal("recovered record was not terminated")
	}
	// The next append must not splice a JSON object onto the recovered line.
	if _, err := got.appendReceipt(receipt{Event: "decision", Decision: decPass, Tool: "u-after"}); err != nil {
		t.Fatalf("append after newline recovery: %v", err)
	}
	if n, _ := rcp_verify(t); n != 4 {
		t.Fatalf("receipts = %d, want 4", n)
	}
}

// (Fix 3) The lock path must not be a symlink: opening it with O_NOFOLLOW and
// validating the descriptor closes the Lstat-then-open race.
func TestRcpLockRejectsSymlinkPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	lp, err := receiptLockPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(lp), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, lp); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := withReceiptLock(func() error { called = true; return nil }); err == nil {
		t.Fatal("withReceiptLock followed a symlinked lock path")
	}
	if called {
		t.Fatal("callback ran even though the lock path was unsafe")
	}

	if err := os.Remove(lp); err != nil {
		t.Fatal(err)
	}
	if err := withReceiptLock(func() error { called = true; return nil }); err != nil {
		t.Fatalf("regular lock path refused: %v", err)
	}
	if !called {
		t.Fatal("callback did not run for a regular lock path")
	}
}
