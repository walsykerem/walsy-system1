package app

import (
	"bufio"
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
	key := []byte("01234567890123456789012345678901")
	if err := os.WriteFile(filepath.Join(dir, "receipt.chain.key"), key, 0600); err != nil {
		t.Fatal(err)
	}
	var prev []byte
	var buf bytes.Buffer
	for i := 0; i < n; i++ {
		r := receipt{Seq: i + 1, Nonce: fmt.Sprintf("n%03d", i), Prev: hex.EncodeToString(prev),
			Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call",
			Tool: fmt.Sprintf("t%03d", i), ResponseID: "none", Choice: "redacted"}
		r.Signature = receiptSignatureWithPin(r, key)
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
	realDirSync := syncReceiptDir
	t.Cleanup(func() { syncReceiptDir = realDirSync })
	dirCalls := 0
	syncReceiptDir = func(dir string) error {
		dirCalls++
		return realDirSync(dir)
	}
	if err := writeReceiptHead(hp, sum); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("head fsync calls = %d, want 1", calls)
	}
	if err := writeReceiptHead(hp, chainHash(nil, []byte("y"))); err != nil {
		t.Fatal(err)
	}
	if dirCalls != 2 {
		t.Fatalf("head dir fsync calls = %d, want 2 for create and replace", dirCalls)
	}
	if err := writeReceiptHead(hp, sum); err != nil {
		t.Fatal(err)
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
func TestRcpInvalidHeadFailsClosed(t *testing.T) {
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
		if got := loadReceiptChain(); got != nil {
			t.Fatalf("invalid head %q accepted the ledger", torn)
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

func withReceiptCap(t *testing.T, cap int64) {
	t.Helper()
	old := maxReceiptStoreBytes
	maxReceiptStoreBytes = cap
	t.Cleanup(func() { maxReceiptStoreBytes = old })
}

// Rotation must keep seq/head/verification continuous and leave the evidence
// hard link pointing at the live store, so later appends still work.
func TestSimReceiptRotationPreservesChain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 4096)

	chain := loadReceiptChain()
	if chain == nil {
		t.Fatal("fresh chain should load")
	}
	const n = 40
	var head string
	for i := 1; i <= n; i++ {
		h, err := chain.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)})
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		head = h
	}

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > maxReceiptStoreBytes {
		t.Fatalf("live store %d bytes exceeds cap %d", st.Size(), maxReceiptStoreBytes)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	archives := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".archive") {
			archives++
		}
	}
	if archives == 0 {
		t.Fatal("store crossed the cap but no segment was archived")
	}

	// The whole store, header included, verifies and still ends at seq n/head.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := receiptLedgerKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	key, err := readReceiptLedgerKey(kp)
	if err != nil {
		t.Fatal(err)
	}
	vc := verifyReceiptChain(raw, true, key)
	if vc == nil || vc.seq != n || hex.EncodeToString(vc.head) != head {
		t.Fatalf("verify after rotation: got %v want seq=%d head=%s", vc, n, head)
	}

	// The evidence path must still be a hard link to the live store inode.
	ev, err := receiptPath()
	if err != nil {
		t.Fatal(err)
	}
	es, err := os.Lstat(ev)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(st, es) {
		t.Fatal("evidence path no longer hard-links the live store")
	}

	// A fresh process reloads and appends past the rotation without a seq reset.
	reloaded := loadReceiptChain()
	if reloaded == nil || reloaded.seq != n {
		t.Fatalf("reload seq=%v want %d", reloaded, n)
	}
	next, err := reloaded.appendReceipt(receipt{Event: "decision", FrameID: "after-rotation"})
	if err != nil {
		t.Fatalf("append after reload: %v", err)
	}
	final := loadReceiptChain()
	if final == nil || final.seq != n+1 || hex.EncodeToString(final.head) != next {
		t.Fatalf("final reload seq=%v want %d", final, n+1)
	}
}

// The head sidecar must stay the newest digest across rotations.
func TestSimReceiptRotationHeadConsistent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 2048)

	chain := loadReceiptChain()
	if chain == nil {
		t.Fatal("fresh chain should load")
	}
	const n = 20
	var head string
	for i := 1; i <= n; i++ {
		h, err := chain.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("h%d", i)})
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		head = h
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
		t.Fatalf("head sidecar %q != newest digest %q", strings.TrimSpace(string(rec)), head)
	}

	reloaded := loadReceiptChain()
	if reloaded == nil || reloaded.seq != n || hex.EncodeToString(reloaded.head) != head {
		t.Fatalf("reload seq=%v head does not match sidecar", reloaded)
	}
}

// An oversized or corrupt store must be refused with a bounded read, leaving
// the bytes untouched (no silent truncate, no whole-file allocation).
func TestSimReceiptOversizedStoreBoundedFailClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 64)

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}

	oversized := bytes.Repeat([]byte("x"), int(maxReceiptStoreBytes)+16)
	if err := os.WriteFile(path, oversized, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte("deadbeef\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before := receiptStoreReadBytes.Load()
	if loadReceiptChain() != nil {
		t.Fatal("oversized store must fail closed")
	}
	if got := receiptStoreReadBytes.Load() - before; got > maxReceiptStoreBytes+1 {
		t.Fatalf("oversized load read %d bytes, bound is %d", got, maxReceiptStoreBytes+1)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, oversized) {
		t.Fatal("oversized store was modified instead of left intact")
	}

	// A populated but non-chain store is corrupt evidence: fail closed, intact.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	garbage := []byte("{\"nope\":true}\n")
	if err := os.WriteFile(path, garbage, 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("corrupt store must fail closed")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, garbage) {
		t.Fatalf("corrupt store was modified: %q err=%v", after, err)
	}
}

func fix9ArchiveCount(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".archive") {
			n++
		}
	}
	return n
}

// A stale sidecar must be reconciled before the live segment is replaced, and
// a matching sidecar must still load a header-only segment after a crash.
func TestReceiptFix9RotationReconcilesStaleSidecar(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 2048)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	var behind string
	rotated := false
	for i := 1; i <= 40; i++ {
		if behind != "" {
			if err := os.WriteFile(hp, []byte(behind+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		head, err := c.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)})
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		behind = head
		if fix9ArchiveCount(t, filepath.Dir(path)) > 0 {
			rotated = true
			break
		}
	}
	if !rotated {
		t.Fatal("no rotation occurred")
	}
	recorded, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(recorded)); got != behind {
		t.Fatalf("sidecar after rotation = %s, want verified head %s", got, behind)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	end := bytes.IndexByte(raw, '\n')
	if end < 0 || !bytes.HasPrefix(raw, []byte(`{"base_seq":`)) {
		t.Fatalf("live store does not start with a segment header: %q", raw)
	}
	var seg receiptSegment
	if err := json.Unmarshal(raw[:end], &seg); err != nil {
		t.Fatal(err)
	}
	base, err := hex.DecodeString(seg.BaseHead)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptHead(hp, receiptHeadSum(base)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw[:end+1], 0600); err != nil {
		t.Fatal(err)
	}
	reloaded := loadReceiptChain()
	if reloaded == nil || reloaded.seq != seg.BaseSeq || !bytes.Equal(reloaded.head, base) {
		t.Fatalf("header-only reload = %v, want seq %d head %s", reloaded, seg.BaseSeq, seg.BaseHead)
	}
}

// The crash window between the sidecar reconciliation and the segment header:
// a one-behind sidecar must already name the verified base head, or the
// header-only segment proves nothing.
func TestReceiptFix9RotationReconcilesSidecarBeforeHeader(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	var behind string
	for i := 0; i < 3; i++ {
		head, err := c.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			behind = head
		}
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(behind+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rotateReceiptStore(path, c.seq, c.head); err != nil {
		t.Fatal(err)
	}
	got := loadReceiptChain()
	if got == nil || got.seq != c.seq || !bytes.Equal(got.head, c.head) {
		t.Fatalf("header-only reload after rotation = %v, want seq %d head %s", got, c.seq, hex.EncodeToString(c.head))
	}
}

// A valid pre-cap store larger than the cap is verified by streaming, archived
// once, and resumed from the verified head; new appends then work.
func TestReceiptFix9OversizedStoreMigrates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 2048)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	key := []byte("01234567890123456789012345678901")
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "receipt.chain.key"), key, 0600); err != nil {
		t.Fatal(err)
	}
	var store []byte
	var prev []byte
	const n = 30
	for i := 1; i <= n; i++ {
		r := receipt{Seq: i, Prev: hex.EncodeToString(prev), Event: "decision",
			FrameID: strings.Repeat("x", 100), ResponseID: "none"}
		r.Signature = receiptSignatureWithPin(r, key)
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := chainHash(prev, body)
		store = append(store, body...)
		store = append(store, '\n')
		prev = sum[:]
	}
	if int64(len(store)) <= maxReceiptStoreBytes {
		t.Fatalf("test store %d bytes is not over cap %d", len(store), maxReceiptStoreBytes)
	}
	if err := os.WriteFile(path, store, 0600); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(hex.EncodeToString(prev)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	c := loadReceiptChain()
	if c == nil || c.seq != n || !bytes.Equal(c.head, prev) {
		t.Fatalf("migration chain = %v, want seq %d head %x", c, n, prev)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > maxReceiptStoreBytes {
		t.Fatalf("live store %d still above cap %d", st.Size(), maxReceiptStoreBytes)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(current, []byte(`{"base_seq":`)) {
		t.Fatalf("migrated store has no continuation header: %q", current)
	}
	if fix9ArchiveCount(t, filepath.Dir(path)) == 0 {
		t.Fatal("oversized store was not archived")
	}
	if _, err := c.appendReceipt(receipt{Event: "decision", FrameID: "after-migration"}); err != nil {
		t.Fatalf("append after migration: %v", err)
	}
	if got := loadReceiptChain(); got == nil || got.seq != n+1 {
		t.Fatalf("reload after migration = %v, want seq %d", got, n+1)
	}
}

// Oversized fields and any encoded line that cannot fit after rotation are
// refused before bytes are written.
func TestReceiptFix9RejectsOversizedEncodedReceipt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	tooLong := receipt{Event: "decision", Reason: strings.Repeat("x", maxReceiptFieldBytes+1)}
	if _, err := c.appendReceipt(tooLong); err != errReceiptTooLarge {
		t.Fatalf("oversized field err = %v, want %v", err, errReceiptTooLarge)
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("rejected receipt wrote a store: %v", err)
	}

	// One small durable receipt first so the next append hits the rotation
	// budget check rather than the fresh-store check.
	if _, err := c.appendReceipt(receipt{Event: "decision"}); err != nil {
		t.Fatal(err)
	}
	frame := strings.Repeat("f", 900)
	probe := receipt{Seq: 2, Prev: hex.EncodeToString(c.head), Event: "decision",
		FrameID: frame, ResponseID: "none", Choice: "redacted"}
	body, err := canonicalJSON(probe)
	if err != nil {
		t.Fatal(err)
	}
	header, err := receiptSegmentHeader(c.seq, c.head)
	if err != nil {
		t.Fatal(err)
	}
	cap := int64(len(header) + len(body)) // line len = len(body)+1, so header+line > cap
	if int64(len(body)+1) > cap {
		t.Fatal("test setup: line alone exceeds cap")
	}
	withReceiptCap(t, cap)
	store, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(store)+len(body)+1) <= cap {
		t.Fatal("test setup: rotation would not be triggered")
	}
	if _, err := c.appendReceipt(receipt{Event: "decision", FrameID: frame}); err != errReceiptTooLarge {
		t.Fatalf("oversized rotated line err = %v, want %v", err, errReceiptTooLarge)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, store) || c.seq != 1 {
		t.Fatalf("rejected append changed state: seq=%d store=%q", c.seq, after)
	}
}

// A crash after O_TRUNC but before the new header is recoverable only from the
// verified archive plus the durable marker. A forged marker fails closed.
func TestReceiptFix9RecoversSegmentHeaderLostToCrash(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 2048)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	var baseHead string
	baseSeq := 0
	for i := 1; i <= 40; i++ {
		head, err := c.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)})
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		current, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.HasPrefix(current, []byte(`{"base_seq":`)) {
			baseSeq = i - 1
			break
		}
		baseHead = head
	}
	if baseSeq <= 0 || baseHead == "" {
		t.Fatal("no rotation observed")
	}
	archive := filepath.Join(filepath.Dir(path), fmt.Sprintf("receipt.chain.%d.archive", baseSeq))
	kp, err := receiptLedgerKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	key, err := readReceiptLedgerKey(kp)
	if err != nil {
		t.Fatal(err)
	}
	if archived, err := os.ReadFile(archive); err != nil || verifyReceiptChain(archived, false, key) == nil {
		t.Fatalf("rotation archive missing or invalid: %v", err)
	}

	// Simulate the crash window: sidecar reconciled to the base, store empty,
	// marker durable, header not yet written.
	if err := os.WriteFile(hp, []byte(baseHead+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	base, err := hex.DecodeString(baseHead)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptRotationMarker(baseSeq, base, 0); err != nil {
		t.Fatal(err)
	}
	recovered := loadReceiptChain()
	if recovered == nil || recovered.seq != baseSeq || hex.EncodeToString(recovered.head) != baseHead {
		t.Fatalf("crash recovery = %v, want seq %d head %s", recovered, baseSeq, baseHead)
	}

	// A marker naming a head the archive does not prove must fail closed.
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(baseHead+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptRotationMarker(baseSeq, c.head, 0); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("forged rotation marker accepted as seq %d", got.seq)
	}
}

// A kill during the continuation-header write can leave fewer bytes than the
// header prefix; the verified archive plus the durable marker must still
// rebuild the segment instead of refusing the chain forever.
func TestReceiptFix9RecoversTornSegmentHeaderPrefix(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	for i := 0; i < 3; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := rotateReceiptStore(path, c.seq, c.head); err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptRotationMarker(c.seq, c.head, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"base`), 0600); err != nil {
		t.Fatal(err)
	}
	got := loadReceiptChain()
	if got == nil || got.seq != c.seq || !bytes.Equal(got.head, c.head) {
		t.Fatalf("torn-header recovery = %v, want seq %d head %s", got, c.seq, hex.EncodeToString(c.head))
	}
	if _, err := got.appendReceipt(receipt{Event: "decision", FrameID: "after-torn"}); err != nil {
		t.Fatalf("append after torn-header recovery: %v", err)
	}
}

// A marker with no archive proves nothing: no copy of the segment exists, so
// the loader must stay fail-closed rather than resume from the marker.
func TestReceiptFix9MarkerWithoutArchiveFailsClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := fix9RotatedChain(t)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(path),
		fmt.Sprintf("receipt.chain.%d.archive", c.seq))); err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptRotationMarker(c.seq, c.head, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("marker without archive accepted as seq %d", got.seq)
	}
}

// A sidecar naming a head the archive does not prove is a rollback signal, so
// the marker may not be used to resume from it.
func TestReceiptFix9MarkerWithStaleSidecarFailsClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := fix9RotatedChain(t)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptRotationMarker(c.seq, c.head, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(strings.Repeat("a", 64)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("stale sidecar with marker accepted as seq %d", got.seq)
	}
}

// A truncated live store with no marker names no continuation point, so it must
// not be read as a fresh chain.
func TestReceiptFix9TruncatedStoreWithoutMarkerFailsClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := fix9RotatedChain(t)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("truncated store without marker accepted as seq %d (want %d)", got.seq, c.seq)
	}
}

// The migration path archives an over-cap store, so it needs the same marker
// and sidecar reconciliation before O_TRUNC, and recovery has to stream the
// archive because it is over the read cap by construction.
func TestReceiptFix9MigrationCrashWindowRecovers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 2048)
	path, hp, headHex := fix9WriteOverCapStore(t, 30)
	head, err := hex.DecodeString(headHex)
	if err != nil {
		t.Fatal(err)
	}

	orig := syncReceiptDir
	sawMarker := false
	syncReceiptDir = func(dir string) error {
		if err := orig(dir); err != nil {
			return err
		}
		mp, err := receiptRotationPath()
		if err != nil {
			return err
		}
		if _, err := os.Lstat(mp); err == nil && !sawMarker {
			sawMarker = true
			st, err := os.Lstat(path)
			if err != nil || st.Size() <= maxReceiptStoreBytes {
				t.Errorf("live store already truncated when the marker became durable: %v (%v)", st, err)
			}
			if recorded, err := os.ReadFile(hp); err != nil || strings.TrimSpace(string(recorded)) != headHex {
				t.Errorf("sidecar not reconciled before truncation: %q (%v)", recorded, err)
			}
		}
		return nil
	}
	c := loadReceiptChain()
	syncReceiptDir = orig
	if c == nil || c.seq != 30 || !bytes.Equal(c.head, head) {
		t.Fatalf("migration chain = %v, want seq 30 head %s", c, headHex)
	}
	if !sawMarker {
		t.Fatal("migration truncated the live store without a durable rotation marker")
	}

	if err := writeReceiptRotationMarker(30, head, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"base`), 0600); err != nil {
		t.Fatal(err)
	}
	got := loadReceiptChain()
	if got == nil || got.seq != 30 || !bytes.Equal(got.head, head) {
		t.Fatalf("migration crash recovery = %v, want seq 30 head %s", got, headHex)
	}
	if _, err := got.appendReceipt(receipt{Event: "decision", FrameID: "after-crash"}); err != nil {
		t.Fatalf("append after migration crash recovery: %v", err)
	}
}

// fix9RotatedChain appends three receipts and rotates the store, leaving a
// header-only live segment plus a verified archive of the full chain.
func fix9RotatedChain(t *testing.T) *receiptChain {
	t.Helper()
	c := &receiptChain{}
	for i := 0; i < 3; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := rotateReceiptStore(path, c.seq, c.head); err != nil {
		t.Fatal(err)
	}
	return c
}

// fix9WriteOverCapStore writes a valid store larger than the current cap and
// its matching head sidecar, returning the store path, sidecar path and the
// verified head as hex.
func fix9WriteOverCapStore(t *testing.T, n int) (string, string, string) {
	t.Helper()
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	key := []byte("01234567890123456789012345678901")
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "receipt.chain.key"), key, 0600); err != nil {
		t.Fatal(err)
	}
	var store, prev []byte
	for i := 1; i <= n; i++ {
		r := receipt{Seq: i, Prev: hex.EncodeToString(prev), Event: "decision",
			FrameID: strings.Repeat("x", 100), ResponseID: "none"}
		r.Signature = receiptSignatureWithPin(r, key)
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := chainHash(prev, body)
		store = append(store, body...)
		store = append(store, '\n')
		prev = sum[:]
	}
	if int64(len(store)) <= maxReceiptStoreBytes {
		t.Fatalf("test store %d bytes is not over cap %d", len(store), maxReceiptStoreBytes)
	}
	if err := os.WriteFile(path, store, 0600); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(hex.EncodeToString(prev)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path, hp, hex.EncodeToString(prev)
}

// A missing sidecar on a multi-record chain is not a fresh chain; only the
// one-record crash window may repair it.
func TestReceiptFix9MissingSidecar(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	for i := 0; i < 3; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision"}); err != nil {
			t.Fatal(err)
		}
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(hp); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("missing sidecar on a 3-record chain accepted as seq %d", got.seq)
	}

	t.Setenv("HOME", t.TempDir())
	one := &receiptChain{}
	if _, err := one.appendReceipt(receipt{Event: "decision"}); err != nil {
		t.Fatal(err)
	}
	hp, err = receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(hp); err != nil {
		t.Fatal(err)
	}
	repaired := loadReceiptChain()
	if repaired == nil || repaired.seq != 1 {
		t.Fatalf("one-record crash window = %v, want seq 1", repaired)
	}
	if _, err := os.Lstat(hp); err != nil {
		t.Fatalf("sidecar not repaired: %v", err)
	}
}

// A streamed segment line must be rejected before an unbounded ReadBytes
// buffer can grow past the line cap.
func TestReceiptFix9BoundedLineReaderRejectsOversize(t *testing.T) {
	br := bufio.NewReaderSize(bytes.NewReader(bytes.Repeat([]byte("x"), maxReceiptLineBytes+1)), 64<<10)
	if _, err := readBoundedReceiptLine(br); !errors.Is(err, errReceiptLineTooLarge) {
		t.Fatalf("oversize line error = %v, want %v", err, errReceiptLineTooLarge)
	}
}

// A collision suffix is carried in the crash marker so recovery verifies the
// archive the rotation actually wrote, not a stale canonical path.
func TestReceiptFix9RotationRecoversCollidedArchive(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := fix9RotatedChain(t)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	canonical := filepath.Join(dir, fmt.Sprintf("receipt.chain.%d.archive", c.seq))
	valid, err := os.ReadFile(canonical)
	if err != nil {
		t.Fatal(err)
	}
	suffixed := filepath.Join(dir, fmt.Sprintf("receipt.chain.%d.1.archive", c.seq))
	if err := os.WriteFile(suffixed, valid, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(canonical, []byte("STALE\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"base`), 0600); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptHead(hp, receiptHeadSum(c.head)); err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptRotationMarker(c.seq, c.head, 1); err != nil {
		t.Fatal(err)
	}
	got := loadReceiptChain()
	if got == nil || got.seq != c.seq || !bytes.Equal(got.head, c.head) {
		t.Fatalf("collided-archive recovery = %v, want seq %d head %s", got, c.seq, hex.EncodeToString(c.head))
	}
	mp, err := receiptRotationPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mp); !os.IsNotExist(err) {
		t.Fatalf("rotation marker not cleared: %v", err)
	}
	if stale, err := os.ReadFile(canonical); err != nil || string(stale) != "STALE\n" {
		t.Fatalf("stale canonical archive changed: %q, %v", stale, err)
	}
}

func TestSimReceiptAppendCacheAndInPlaceTamper(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	chain := loadReceiptChain()
	if chain == nil {
		t.Fatal("fresh chain should load")
	}
	if _, err := chain.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: "first"}); err != nil {
		t.Fatal(err)
	}
	before := receiptStoreReadBytes.Load()
	if _, err := chain.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: "second"}); err != nil {
		t.Fatal(err)
	}
	if got := receiptStoreReadBytes.Load() - before; got != 0 {
		t.Fatalf("unchanged-store append read %d bytes, want cached verification", got)
	}

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(raw, []byte(`"tool":"first"`), []byte(`"tool":"firsT"`), 1)
	if bytes.Equal(raw, tampered) {
		t.Fatal("tamper fixture did not match stored line")
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := chain.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: "third"}); err == nil {
		t.Fatal("append accepted in-place tampered store with restored mtime")
	}
	if got := len(rcp_lines(t)); got != 2 {
		t.Fatalf("store lines = %d, want 2", got)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	oldHead, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte("0000000000000000000000000000000000000000000000000000000000000000"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := chain.appendReceipt(receipt{Event: "decision", Decision: decPin, Tool: "sidecar-tamper"}); err == nil {
		t.Fatal("append accepted a tampered head sidecar")
	}
	if err := os.WriteFile(hp, oldHead, 0600); err != nil {
		t.Fatal(err)
	}
	if got := len(rcp_lines(t)); got != 2 {
		t.Fatalf("store lines after sidecar tamper = %d, want 2", got)
	}
}
