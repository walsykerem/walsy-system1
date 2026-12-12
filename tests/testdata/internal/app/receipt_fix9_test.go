package app

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	var store []byte
	var prev []byte
	const n = 30
	for i := 1; i <= n; i++ {
		r := receipt{Seq: i, Prev: hex.EncodeToString(prev), Event: "decision",
			FrameID: strings.Repeat("x", 100), ResponseID: "none"}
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
	if archived, err := os.ReadFile(archive); err != nil || verifyReceiptChain(archived, false) == nil {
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
	var store, prev []byte
	for i := 1; i <= n; i++ {
		r := receipt{Seq: i, Prev: hex.EncodeToString(prev), Event: "decision",
			FrameID: strings.Repeat("x", 100), ResponseID: "none"}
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
