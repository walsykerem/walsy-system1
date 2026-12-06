package app

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
)

// receiptStoreReadBytes counts bytes read from the store by the loaders. The
// tail-cache test uses it to prove an incremental append reads only the new
// suffix; production code never reads it.
var receiptStoreReadBytes atomic.Int64

// receipt is the minimal, redacted audit record. It carries no prompt, key,
// raw confidence or endpoint: only reason-coded routing facts plus a random
// nonce and the hash of the previous record (H(n)=sha256(H(n-1)||canonicalJSON(receipt))).
type receipt struct {
	Seq        int    `json:"seq"`
	Nonce      string `json:"nonce"`
	Prev       string `json:"prev"`
	Event      string `json:"event"`
	Decision   string `json:"decision,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Method     string `json:"method,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Bucket     string `json:"bucket,omitempty"`
	ResponseID string `json:"response_id"` // always "none" - no endpoint request id exists

	// Redacted decision evidence. Values are populated by emitReceipt; keys are
	// unconditional so every chained line has the same canonical shape.
	Source        string `json:"source"`
	GateKey       string `json:"gate_key"`
	Item          string `json:"item"`
	Phase         string `json:"phase"`
	Choice        string `json:"choice"`
	AdmitDeny     string `json:"admit_deny"`
	Outcome       string `json:"outcome"`
	LatencyMS     int64  `json:"latency_ms"`
	FrameID       string `json:"frame_id"`
	TS            string `json:"ts"`
	Signature     string `json:"signature"`
	ExpiresAt     int64  `json:"expires_at"`
	ItemsSHA256   string `json:"items_sha256"`
	ReceiptSHA256 string `json:"receipt_sha256"`
	BuildSHA      string `json:"build_sha"`
}

// receiptChain is a hash chain persisted as newline-delimited JSON. Each append
// covers the previous digest, so an edited or dropped line breaks verification.
// A cross-process lock covers load, hash, write and head update; the on-disk
// tail is authoritative. Directory 0700, file 0600; symlinks are refused.
type receiptChain struct {
	mu       sync.Mutex
	head     []byte
	seq      int
	frames   map[string]bool // FrameIDs already chained by an inbound decision receipt
	diskInfo os.FileInfo     // store stamp behind the cached head
}

var errReceiptUnsafeFile = errors.New("receipt.chain is not a regular file")

// maxReceiptStoreBytes caps the live store. The append path rotates before the
// file crosses it, so a full reload never allocates more than this. A store that
// is already over the cap (for example from an older build) fails closed rather
// than being read whole. A var so focused tests can lower it.
var maxReceiptStoreBytes int64 = 8 << 20

var errReceiptStoreTooLarge = errors.New("receipt.chain exceeds the size cap")

// receiptStoreStamp names the exact store inode/bytes behind a cached head.
func receiptStoreStamp() (os.FileInfo, error) {
	path, err := receiptStorePath()
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return nil, errReceiptUnsafeFile
	}
	return st, nil
}

func sameReceiptStamp(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func stampReceiptChain(c *receiptChain) *receiptChain {
	if c != nil {
		if st, err := receiptStoreStamp(); err == nil {
			c.diskInfo = st
		}
	}
	return c
}

// syncReceiptDir makes newly created ledger directory entries survive a crash.
// It is a var only so the focused test can count calls without a new dependency.
var syncReceiptDir = func(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// receiptLockPath is stable even when the store is replaced.
func receiptLockPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "receipt.chain.lock"), nil
}

// withReceiptLock serialises the whole read/hash/append/sidecar sequence across
// processes. The in-process mutex is still needed for callers sharing a chain.
func withReceiptLock(fn func() error) error {
	path, err := receiptLockPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	// Validate the descriptor we actually opened: an Lstat-then-open pair would
	// let a symlink swapped in between be followed. O_NOFOLLOW refuses a symlink
	// at the path outright, O_NONBLOCK keeps a FIFO from blocking the open, and
	// fstat then proves the locked inode is regular.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return err
	} else if !st.Mode().IsRegular() {
		return errReceiptUnsafeFile
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// receiptPath is the evidence-facing path: the chain lives in the per-user
// evidence directory convention used by the arch-map artifacts.
func receiptPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "evidence", "receipt.chain"), nil
}

// receiptStorePath is the physical chain. The evidence path is a hard link to
// the same inode, so there is one chain and old readers keep working.
func receiptStorePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "receipt.chain"), nil
}

// linkReceiptEvidence exposes the stored chain at the evidence path without
// copying or fabricating a second ledger. A foreign file there fails closed.
func linkReceiptEvidence(store, evidence string) error {
	if err := os.MkdirAll(filepath.Dir(evidence), 0700); err != nil {
		return err
	}
	st, err := os.Lstat(evidence)
	if os.IsNotExist(err) {
		if err := os.Link(store, evidence); err != nil {
			return err
		}
		return syncReceiptDir(filepath.Dir(evidence))
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return errReceiptUnsafeFile
	}
	src, err := os.Lstat(store)
	if err != nil || !os.SameFile(st, src) {
		return errReceiptUnsafeFile
	}
	return nil
}

// receiptHeadPath is a durable sidecar written after every successful append.
// It records the newest digest, so an empty, shorter or rewritten store is
// truncation/loss, not a fresh chain.
func receiptHeadPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "receipt.chain.head"), nil
}

// chainWasPopulated reports whether a prior append ever completed.
func chainWasPopulated() (bool, error) {
	hp, err := receiptHeadPath()
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(hp)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// loadReceiptChain rebuilds in-memory chain state from the persisted tail.
// It fails closed (nil) on an unreadable, tampered or truncated chain.
func loadReceiptChain() *receiptChain {
	var out *receiptChain
	if err := withReceiptLock(func() error { out = loadReceiptChainLocked(); return nil }); err != nil {
		return nil
	}
	return out
}

// loadReceiptChainLocked rebuilds state while the caller holds the flock.
func loadReceiptChainLocked() *receiptChain {
	path, err := receiptStorePath()
	if err != nil {
		return &receiptChain{}
	}
	populated, err := chainWasPopulated()
	if err != nil {
		return nil
	}
	raw, err := readReceiptStore(path)
	if err != nil {
		if os.IsNotExist(err) && !populated {
			return &receiptChain{}
		}
		return nil
	}
	// A kill during a line write leaves an unterminated tail. A complete final
	// record missing only its newline is still a valid receipt, so keep and
	// terminate it; only a tail that does not parse is cut back to the last
	// complete line (under the lock).
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		if c := verifyReceiptChain(raw, populated); c != nil {
			if err := terminateReceiptLine(path); err != nil {
				return nil
			}
			return stampReceiptChain(c)
		}
		// The tail is a complete record but the chain failed for another reason
		// (stale head, seq/prev mismatch, edited body): that is tampering
		// evidence, so fail closed without rewriting a single byte.
		if lastReceiptLineParses(raw) {
			return nil
		}
		cut := bytes.LastIndexByte(raw, '\n') + 1
		if cut == 0 {
			// A populated store with no newline proves nothing, and truncating
			// it to zero would destroy the evidence: fail closed, bytes intact.
			return nil
		}
		// O_NOFOLLOW: a symlink planted at the store path must not turn a torn
		// tail repair into a truncate of some other same-uid file. O_NONBLOCK:
		// a FIFO swapped in here must fail the open, never hang it.
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
		if err != nil {
			return nil
		}
		err = f.Truncate(int64(cut))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil
		}
		raw = raw[:cut]
	}
	return stampReceiptChain(verifyReceiptChain(raw, populated))
}

// readReceiptStore opens the store without following a symlink and proves the
// opened inode is a regular file before reading it.
func readReceiptStore(path string) ([]byte, error) {
	// O_NONBLOCK keeps a FIFO planted at the store path from blocking startup;
	// the fstat below then rejects the non-regular inode.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errReceiptUnsafeFile
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxReceiptStoreBytes+1))
	if err != nil {
		return nil, err
	}
	receiptStoreReadBytes.Add(int64(len(raw)))
	if int64(len(raw)) > maxReceiptStoreBytes {
		return nil, errReceiptStoreTooLarge
	}
	return raw, nil
}

// receiptSegment is the first line of a rotated store. It pins the seq and head
// the segment continues from, so a reload resumes the same chain instead of
// resetting to seq 1 and reporting a rollback.
type receiptSegment struct {
	BaseSeq  int    `json:"base_seq"`
	BaseHead string `json:"base_head"`
}

// rotateReceiptStore archives the current segment and rewrites the live store
// in place (same inode, so the evidence hard link still points at it) with a
// segment header continuing from baseSeq/baseHead. The caller holds the flock.
// The archive is made durable before the live store is truncated, so a crash in
// between leaves the records recoverable and the next load fails closed instead
// of silently resetting the chain.
// shortcut: the frame-dedup set is not carried across segments, so a FrameID
// archived before a rotation could chain twice; carry it in the header if that
// ever matters.
func rotateReceiptStore(path string, baseSeq int, baseHead []byte) error {
	raw, err := readReceiptStore(path)
	if err != nil {
		return err
	}
	archive := filepath.Join(filepath.Dir(path), "receipt.chain."+strconv.Itoa(baseSeq)+".archive")
	af, err := os.OpenFile(archive, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	if _, err := af.Write(raw); err != nil {
		af.Close()
		return err
	}
	if err := af.Sync(); err != nil {
		af.Close()
		return err
	}
	if err := af.Close(); err != nil {
		return err
	}
	if err := syncReceiptDir(filepath.Dir(path)); err != nil {
		return err
	}
	hdr, err := json.Marshal(receiptSegment{BaseSeq: baseSeq, BaseHead: hex.EncodeToString(baseHead)})
	if err != nil {
		return err
	}
	lf, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	if st, err := lf.Stat(); err != nil {
		lf.Close()
		return err
	} else if !st.Mode().IsRegular() {
		lf.Close()
		return errReceiptUnsafeFile
	}
	if _, err := lf.Write(append(hdr, '\n')); err != nil {
		lf.Close()
		return err
	}
	if err := lf.Sync(); err != nil {
		lf.Close()
		return err
	}
	return lf.Close()
}

// verifyArchivedSegment proves the archive a live segment header names as its
// base: it must exist, verify as a chain on its own, and end exactly at
// baseSeq/baseHead. Recursion terminates because an archive's header must name
// a strictly smaller base_seq, and every base_seq is positive.
func verifyArchivedSegment(baseSeq int, baseHead []byte) bool {
	path, err := receiptStorePath()
	if err != nil {
		return false
	}
	archive := filepath.Join(filepath.Dir(path), "receipt.chain."+strconv.Itoa(baseSeq)+".archive")
	raw, err := readReceiptStore(archive)
	if err != nil {
		return false
	}
	first, _, _ := bytes.Cut(bytes.TrimSpace(raw), []byte("\n"))
	if bytes.HasPrefix(first, []byte(`{"base_seq":`)) {
		var seg receiptSegment
		if err := json.Unmarshal(first, &seg); err != nil || seg.BaseSeq >= baseSeq {
			return false
		}
	}
	c := verifyReceiptChain(raw, false)
	return c != nil && c.seq == baseSeq && bytes.Equal(c.head, baseHead)
}

// readReceiptTail reads only the bytes appended after offset. It refuses the
// same unsafe inodes as readReceiptStore.
func readReceiptTail(offset int64) ([]byte, error) {
	path, err := receiptStorePath()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errReceiptUnsafeFile
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	tail, err := io.ReadAll(io.LimitReader(f, maxReceiptStoreBytes+1))
	if err != nil {
		return nil, err
	}
	receiptStoreReadBytes.Add(int64(len(tail)))
	if int64(len(tail)) > maxReceiptStoreBytes {
		return nil, errReceiptStoreTooLarge
	}
	return tail, nil
}

// verifyReceiptChain parses and hash-chains raw under the caller's lock. raw may
// end without a trailing newline. It returns nil (fail closed) for any malformed,
// truncated or rolled-back store.
func verifyReceiptChain(raw []byte, populated bool) *receiptChain {
	// A zero-length store is only a fresh chain if no prior append ever
	// completed. A populated chain truncated in place must not reset to seq 1.
	// Whitespace-only content is never a valid chain.
	if len(raw) == 0 {
		if populated {
			return nil
		}
		return &receiptChain{}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	var prev []byte
	baseSeq := 0
	// digests[i] is the chain head after line i+1.
	digests := make([][]byte, 0, len(lines)+1)
	if len(lines) > 0 && bytes.HasPrefix(lines[0], []byte(`{"base_seq":`)) {
		var seg receiptSegment
		if err := json.Unmarshal(lines[0], &seg); err != nil || seg.BaseSeq <= 0 || !validReceiptDigest(seg.BaseHead) {
			return nil
		}
		hb, err := hex.DecodeString(seg.BaseHead)
		if err != nil {
			return nil
		}
		prev = hb
		baseSeq = seg.BaseSeq
		// Seed the digest chain with the base head so the sidecar one-behind
		// repair still works across a rotation.
		digests = append(digests, hb)
		lines = lines[1:]
	}
	frames := map[string]bool{}
	for i, line := range lines {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil || r.Seq != baseSeq+i+1 || r.Prev != hex.EncodeToString(prev) {
			return nil
		}
		if r.Event != "outbound_response" && r.FrameID != "" {
			frames[r.FrameID] = true
		}
		body, err := canonicalJSON(r)
		if err != nil {
			return nil
		}
		sum := chainHash(prev, body)
		prev = sum[:]
		digests = append(digests, prev)
	}
	if populated {
		hp, err := receiptHeadPath()
		if err != nil {
			return nil
		}
		recorded, err := os.ReadFile(hp)
		if err != nil {
			return nil
		}
		rec := strings.TrimSpace(string(recorded))
		// The line is written before the sidecar is updated, so a crash in
		// between leaves the sidecar exactly one line behind. That is an
		// interrupted append, not a rollback: the next append rewrites the
		// sidecar. A torn sidecar (empty or partial hex) is likewise a crash
		// artifact, so repair it from the verified head instead of poisoning
		// the ledger forever. Any other mismatch fails closed.
		switch {
		case rec == hex.EncodeToString(prev):
		case len(digests) >= 2 && rec == hex.EncodeToString(digests[len(digests)-2]):
		case !validReceiptDigest(rec):
			var sum [32]byte
			copy(sum[:], prev)
			if err := writeReceiptHead(hp, sum); err != nil {
				return nil
			}
		default:
			return nil
		}
	}
	return &receiptChain{head: prev, seq: baseSeq + len(lines), frames: frames}
}

// verifyReceiptTail extends a previously verified chain with only the bytes
// appended since it was loaded. It still checks the head sidecar, so a
// rollback is refused; any malformed or relinked suffix returns nil and the
// caller falls back to a full reload.
func verifyReceiptTail(tail []byte, base *receiptChain) *receiptChain {
	if base == nil || len(tail) == 0 || tail[len(tail)-1] != '\n' {
		return nil
	}
	lines := bytes.Split(tail[:len(tail)-1], []byte("\n"))
	prev := append([]byte(nil), base.head...)
	behind := append([]byte(nil), base.head...)
	frames := make(map[string]bool, len(base.frames))
	for k, v := range base.frames {
		frames[k] = v
	}
	for i, line := range lines {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil ||
			r.Seq != base.seq+i+1 || r.Prev != hex.EncodeToString(prev) {
			return nil
		}
		if r.Event != "outbound_response" && r.FrameID != "" {
			frames[r.FrameID] = true
		}
		body, err := canonicalJSON(r)
		if err != nil {
			return nil
		}
		behind = prev
		sum := chainHash(prev, body)
		prev = sum[:]
	}
	hp, err := receiptHeadPath()
	if err != nil {
		return nil
	}
	recorded, err := os.ReadFile(hp)
	if err != nil {
		return nil
	}
	rec := strings.TrimSpace(string(recorded))
	// The sidecar is written after the line, so an interrupted append leaves
	// it exactly one record behind; both that and a torn digest are allowed.
	switch {
	case rec == hex.EncodeToString(prev):
	case rec == hex.EncodeToString(behind):
	case !validReceiptDigest(rec):
	default:
		return nil
	}
	return &receiptChain{head: prev, seq: base.seq + len(lines), frames: frames}
}

// lastReceiptLineParses reports whether the unterminated tail after the last
// newline is a complete JSON receipt. A torn tail fails; a whole record that
// merely lost its newline parses. Used to tell an interrupted write apart from
// an integrity failure, which must never rewrite the store.
func lastReceiptLineParses(raw []byte) bool {
	tail := raw
	if i := bytes.LastIndexByte(raw, '\n'); i >= 0 {
		tail = raw[i+1:]
	}
	var r receipt
	return len(tail) > 0 && json.Unmarshal(tail, &r) == nil
}

// validReceiptDigest reports whether s is a complete lowercase hex SHA-256.
func validReceiptDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// terminateReceiptLine appends the newline a crash may have dropped so the next
// append cannot splice two JSON objects onto one line.
func terminateReceiptLine(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return err
	} else if !st.Mode().IsRegular() {
		return errReceiptUnsafeFile
	}
	if _, err := f.Write([]byte("\n")); err != nil {
		return err
	}
	return f.Sync()
}

// receiptNonce returns a fresh crypto/rand nonce. Failure fails closed: callers
// omit the receipt rather than mint a predictable one.
func receiptNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// appendReceipt writes one chained receipt. It returns the new head digest.
// The on-disk tail is authoritative: processes sharing the store reload it under
// a cross-process lock, so no writer can reuse another writer's seq or prev.
func (c *receiptChain) appendReceipt(r receipt) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out string
	err := withReceiptLock(func() error {
		// Reload under the lock only when the store changed; another process may
		// have written between appends, but a stable stamp reuses the head.
		disk := c
		if c.diskInfo == nil {
			disk = loadReceiptChainLocked()
		} else if st, err := receiptStoreStamp(); err != nil || !sameReceiptStamp(c.diskInfo, st) {
			// Another writer appended: verify only the new suffix against the
			// cached head instead of reparsing the whole store. Anything it
			// cannot prove (shrink, relink, torn tail, sidecar rollback) falls
			// back to the full reload, which keeps the fail-closed checks.
			var next *receiptChain
			if err == nil && os.SameFile(c.diskInfo, st) && st.Size() > c.diskInfo.Size() {
				if tail, terr := readReceiptTail(c.diskInfo.Size()); terr == nil {
					next = verifyReceiptTail(tail, c)
				}
			}
			if next != nil {
				disk = stampReceiptChain(next)
			} else {
				disk = loadReceiptChainLocked()
			}
		}
		if disk == nil {
			return errReceiptUnsafeFile
		}
		if disk != c {
			c.frames = disk.frames
		}
		// An outbound mirror of a frame already chained as a decision is the same
		// request, not a second one. Unmatched server frames (no inbound receipt)
		// still chain, so the outbound side keeps its own decision point.
		if r.Event == "outbound_response" && r.FrameID != "" && disk.frames[r.FrameID] {
			out = hex.EncodeToString(disk.head)
			return nil
		}
		nonce, err := receiptNonce()
		if err != nil {
			return err
		}
		r.Nonce = nonce
		r.Seq = disk.seq + 1
		r.ResponseID = "none" // never fabricated, never "NEVER"
		r.Choice = "redacted" // raw SO answer is never persisted
		prev := hex.EncodeToString(disk.head)
		r.Prev = prev
		body, err := canonicalJSON(r)
		if err != nil {
			return err
		}
		sum := chainHash(disk.head, body)
		path, err := receiptStorePath()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		newStore := false
		if st, err := os.Lstat(path); err == nil {
			if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
				return errReceiptUnsafeFile
			}
		} else if os.IsNotExist(err) {
			newStore = true
		} else {
			return err
		}
		line := append(body, '\n')
		// Rotate before the live store crosses the cap, so a reload never reads
		// more than maxReceiptStoreBytes. The segment header keeps seq/head
		// continuous and truncating in place preserves the evidence hard link.
		rotated := false
		if !newStore && disk.seq > 0 {
			if st, err := os.Lstat(path); err != nil {
				return err
			} else if st.Size()+int64(len(line)) > maxReceiptStoreBytes {
				if err := rotateReceiptStore(path, disk.seq, disk.head); err != nil {
					return err
				}
				rotated = true
			}
		}
		if rotated {
			// The live segment no longer carries archived FrameIDs; drop them
			// from the in-memory dedup set so it cannot grow across rotations.
			disk.frames = make(map[string]bool)
			c.frames = disk.frames
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		// The Lstat above names the store, but a FIFO swapped in after it would
		// block this open; the descriptor, not the path, is what gets written.
		if st, err := f.Stat(); err != nil {
			return err
		} else if !st.Mode().IsRegular() {
			return errReceiptUnsafeFile
		}
		if err := f.Chmod(0600); err != nil {
			return err
		}
		if _, err := f.Write(line); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		if newStore {
			if err := syncReceiptDir(filepath.Dir(path)); err != nil {
				return err
			}
		}
		if st, err := receiptStoreStamp(); err == nil {
			c.diskInfo = st
		} else {
			c.diskInfo = nil
		}
		// The line is durable now: advance before the sidecar steps, or a later
		// failure reuses this seq and breaks every later append.
		c.head, c.seq = sum[:], r.Seq
		if r.Event != "outbound_response" && r.FrameID != "" {
			if c.frames == nil {
				c.frames = map[string]bool{}
			}
			c.frames[r.FrameID] = true
		}
		evidence, err := receiptPath()
		if err != nil {
			return err
		}
		if err := linkReceiptEvidence(path, evidence); err != nil {
			return err
		}
		hp, err := receiptHeadPath()
		if err != nil {
			return err
		}
		if err := writeReceiptHead(hp, sum); err != nil {
			return err
		}
		out = hex.EncodeToString(sum[:])
		return nil
	})
	return out, err
}

// syncReceiptHeadFile flushes the head temp file before it is renamed into
// place. A var so the focused test can prove the durability step runs without
// simulating a power loss.
var syncReceiptHeadFile = func(f *os.File) error { return f.Sync() }

// writeReceiptHead replaces the sidecar atomically; a kill during a rewrite
// must not leave a torn digest that looks like a rollback.
func writeReceiptHead(path string, sum [32]byte) error {
	_, statErr := os.Lstat(path)
	newHead := os.IsNotExist(statErr)
	if statErr != nil && !newHead {
		return statErr
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-head-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(hex.EncodeToString(sum[:]) + "\n"); err != nil {
		f.Close()
		return err
	}
	// Flush the digest before the rename: without this a crash can expose an
	// empty head file, which would poison the chain as a rollback forever.
	if err := syncReceiptHeadFile(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if newHead {
		return syncReceiptDir(filepath.Dir(path))
	}
	return nil
}

// canonicalJSON returns the byte-stable encoding that chainHash commits to: a
// plain encoding/json marshal of the receipt struct. Field order (not key
// sorting) defines the canonical form, and HTML escaping stays on. Changing
// either would silently invalidate every stored chain, so only add fields at
// the end if that is ever unavoidable.
func canonicalJSON(v any) ([]byte, error) { return json.Marshal(v) }

// chainHash computes sha256(prev || canonicalJSON(receipt)).
func chainHash(prev, body []byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write(prev)
	_, _ = h.Write(body)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}
