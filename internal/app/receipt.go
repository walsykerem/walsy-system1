package app

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// receiptStoreReadBytes counts bytes read from the store by the loaders. A
// focused test uses it to prove an oversized store is rejected without reading
// past the cap. Production code never reads it. An append reuses verified
// state only while the store inode, size, mtime and ctime still match; any
// change, including an in-place edit that restores mtime, forces a full reload.
var receiptStoreReadBytes atomic.Int64

// receiptLockMu hands the process-wide receipt lock to one goroutine at a time
// so bounded cross-process try-lock polling cannot starve a scheduled waiter.
var receiptLockMu sync.Mutex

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
	// Added after the original shape: omitempty keeps every stored line and
	// signature canonical, while new lines carry the policy and trace labels.
	PolicyVersion string `json:"policy_version,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
	SpanID        string `json:"span_id,omitempty"`
}

// legacyReceipt is the pre-evidence wire shape. An older build wrote receipts
// without the redacted evidence keys, so re-serialising such a line under
// receipt would add unconditional fields and fail the chain at the first old
// record. Accepting both shapes keeps an upgraded store verifiable; the hash
// still covers the body exactly as it was written.
type legacyReceipt struct {
	Seq        int    `json:"seq"`
	Nonce      string `json:"nonce"`
	Prev       string `json:"prev"`
	Event      string `json:"event"`
	Decision   string `json:"decision,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Method     string `json:"method,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Bucket     string `json:"bucket,omitempty"`
	ResponseID string `json:"response_id"`
}

// receiptChain is a hash chain persisted as newline-delimited JSON. Each append
// covers the previous digest, so an edited or dropped line breaks verification.
// A cross-process lock covers load, hash, write and head update; the on-disk
// tail is authoritative. Directory 0700, file 0600; symlinks are refused.
type receiptChain struct {
	mu     sync.Mutex
	head   []byte
	seq    int
	frames map[string]bool // FrameIDs already chained by an inbound decision receipt
	stamp  receiptStamp    // verified store state after the last append
	pin    []byte          // oracle pin the chain was verified with, if any
}

type receiptStamp struct {
	info   os.FileInfo
	size   int64
	modNS  int64
	change int64
}

func receiptStampFrom(fi os.FileInfo) (receiptStamp, bool) {
	if fi == nil || !fi.Mode().IsRegular() {
		return receiptStamp{}, false
	}
	change, ok := receiptFileChangeNS(fi)
	if !ok {
		return receiptStamp{}, false
	}
	return receiptStamp{info: fi, size: fi.Size(), modNS: fi.ModTime().UnixNano(), change: change}, true
}

func (s receiptStamp) matches(fi os.FileInfo) bool {
	if s.info == nil || fi == nil || !fi.Mode().IsRegular() {
		return false
	}
	change, ok := receiptFileChangeNS(fi)
	return ok && os.SameFile(s.info, fi) && s.size == fi.Size() &&
		s.modNS == fi.ModTime().UnixNano() && s.change == change
}

var errReceiptUnsafeFile = errors.New("receipt.chain is not a regular file")

// maxReceiptStoreBytes caps the live store. The append path rotates before the
// file crosses it, so a full reload never allocates more than this. A store that
// is already over the cap (for example from an older build) fails closed rather
// than being read whole. A var so focused tests can lower it.
var maxReceiptStoreBytes int64 = 8 << 20

var errReceiptStoreTooLarge = errors.New("receipt.chain exceeds the size cap")

// maxReceiptFieldBytes bounds one redacted field; maxReceiptLineBytes bounds a
// line streamed during migration. Both keep verification bounded in memory.
const (
	maxReceiptFieldBytes = 4096
	maxReceiptLineBytes  = 1 << 20
	receiptRotationName  = "receipt.chain.rotating"
)

var errReceiptTooLarge = errors.New("receipt exceeds the encoded-size budget")

var (
	errReceiptLedgerKey      = errors.New("receipt ledger key invalid")
	errReceiptSignatureBad   = errors.New("receipt signature invalid")
	errReceiptLedgerKeyExist = errors.New("receipt ledger key missing")
)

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
	home, err := userHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "receipt.chain.lock"), nil
}

// withReceiptLock serialises the whole read/hash/append/sidecar sequence across
// processes. The in-process mutex is still needed for callers sharing a chain.
func withReceiptLock(fn func() error) error {
	receiptLockMu.Lock()
	defer receiptLockMu.Unlock()
	path, err := receiptLockPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if _, err := stateRootIfSafe(filepath.Dir(path)); err != nil {
		return err
	}
	// Validate the descriptor we actually opened: an Lstat-then-open pair would
	// let a symlink swapped in between be followed. O_NOFOLLOW refuses a symlink
	// at the path outright, O_NONBLOCK keeps a FIFO from blocking the open, and
	// fstat then proves the locked inode is regular.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|noFollowFlag|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return err
	} else if !st.Mode().IsRegular() {
		return errReceiptUnsafeFile
	}
	if err := lockFileExclusiveBounded(f, 2*time.Second); err != nil {
		return err
	}
	defer func() { _ = unlockFile(f) }()
	return fn()
}

// receiptPath is the evidence-facing path: the chain lives in the per-user
// evidence directory convention used by the arch-map artifacts.
func receiptPath() (string, error) {
	home, err := userHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "evidence", "receipt.chain"), nil
}

// receiptStorePath is the physical chain. The evidence path is a hard link to
// the same inode, so there is one chain and old readers keep working.
func receiptStorePath() (string, error) {
	home, err := userHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "receipt.chain"), nil
}

// linkReceiptEvidence exposes the stored chain at the evidence path without
// copying or fabricating a second ledger. A foreign file there fails closed.
func linkReceiptEvidence(store, evidence string) error {
	dir := filepath.Dir(evidence)
	if st, err := os.Lstat(filepath.Dir(dir)); err == nil && !st.IsDir() {
		return fmt.Errorf("state dir unsafe: %s", filepath.Dir(dir))
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if _, err := stateRootIfSafe(dir); err != nil {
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
	home, err := userHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "receipt.chain.head"), nil
}

// readReceiptHead reads the sidecar without following a planted symlink or
// blocking on a FIFO, and refuses any non-regular inode.
func readReceiptHead(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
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
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return nil, err
	}
	if len(raw) > 4096 {
		return nil, errReceiptUnsafeFile
	}
	return raw, nil
}

// chainWasPopulated reports whether a prior append ever completed. A missing
// head sidecar is not proof of a fresh chain: nonempty stores, archives and an
// in-flight rotation marker all attest to earlier appends.
func chainWasPopulated() (bool, error) {
	hp, err := receiptHeadPath()
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(hp)
	if err == nil {
		return true, nil
	}
	if !os.IsNotExist(err) {
		return false, err
	}
	path, err := receiptStorePath()
	if err != nil {
		return false, err
	}
	if st, err := os.Lstat(path); err == nil && st.Size() > 0 {
		return true, nil
	} else if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Name() == receiptRotationName || strings.HasSuffix(e.Name(), ".archive") {
			return true, nil
		}
	}
	return false, nil
}

func receiptLedgerKeyPath() (string, error) {
	home, err := userHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, "receipt.chain.key"), nil
}

func readReceiptLedgerKey(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return nil, errReceiptLedgerKey
	}
	raw, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || len(raw) != 32 {
		return nil, errReceiptLedgerKey
	}
	return raw, nil
}

func createReceiptLedgerKey(path string) ([]byte, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".receipt-key-*")
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Write(key[:]); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	if err := syncReceiptDir(dir); err != nil {
		return nil, err
	}
	return append([]byte(nil), key[:]...), nil
}

// loadOrCreateReceiptLedgerKey returns the persisted HMAC key. A populated
// ledger without its key fails closed; only a truly fresh store mints one.
func loadOrCreateReceiptLedgerKey(populated bool, storePath string) ([]byte, error) {
	path, err := receiptLedgerKeyPath()
	if err != nil {
		return nil, err
	}
	key, err := readReceiptLedgerKey(path)
	if err == nil {
		return key, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	if populated {
		return nil, errReceiptLedgerKeyExist
	}
	if st, serr := os.Lstat(storePath); serr == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() || st.Size() != 0 {
			return nil, errReceiptUnsafeFile
		}
	} else if !os.IsNotExist(serr) {
		return nil, serr
	}
	return createReceiptLedgerKey(path)
}

// pinArg keeps the optional oracle pin call sites source-compatible.
func pinArg(pins [][]byte) []byte {
	if len(pins) > 0 {
		return pins[0]
	}
	return nil
}

// loadReceiptChain rebuilds in-memory chain state from the persisted tail.
// It fails closed (nil) on an unreadable, tampered or truncated chain.
func loadReceiptChain(pins ...[]byte) *receiptChain {
	var out *receiptChain
	if err := withReceiptLock(func() error { out = loadReceiptChainLocked(); return nil }); err != nil {
		return nil
	}
	return out
}

// receiptStoreState is the one typed snapshot the loader judges. raw is the
// bounded read of the physical store; populated records durable evidence that
// an earlier append completed, so an empty store can still be a truncation.
type receiptStoreState struct {
	path      string
	populated bool
	raw       []byte
	pin       []byte
}

func (s receiptStoreState) exists() bool { return len(s.raw) > 0 }
func (s receiptStoreState) torn() bool   { return s.exists() && s.raw[len(s.raw)-1] != '\n' }

func (s receiptStoreState) verified() *receiptChain {
	return verifyReceiptChain(s.raw, s.populated, s.pin)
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
	pin, err := loadOrCreateReceiptLedgerKey(populated, path)
	if err != nil {
		return nil
	}
	raw, err := readReceiptStore(path)
	if err != nil {
		if errors.Is(err, errReceiptStoreTooLarge) {
			return migrateOversizedReceiptStore(path, populated, pin)
		}
		if os.IsNotExist(err) && !populated {
			return &receiptChain{pin: pin}
		}
		return nil
	}
	state := receiptStoreState{path: path, populated: populated, raw: raw, pin: pin}
	if !state.exists() && state.populated {
		if recovered := recoverRotatedReceiptStore(path, pin); recovered != nil {
			return recovered
		}
		return nil
	}
	// A kill during a line write leaves an unterminated tail. A complete final
	// record missing only its newline is still a valid receipt, so keep and
	// terminate it; only a tail that does not parse is cut back to the last
	// complete line (under the lock).
	if state.torn() {
		if c := state.verified(); c != nil {
			if err := terminateReceiptLine(path); err != nil {
				return nil
			}
			return c
		}
		// The tail is a complete record but the chain failed for another reason
		// (stale head, seq/prev mismatch, edited body): that is tampering
		// evidence, so fail closed without rewriting a single byte.
		if lastReceiptLineParses(raw) {
			return nil
		}
		cut := bytes.LastIndexByte(raw, '\n') + 1
		if cut == 0 {
			// A kill during the segment-header write can leave fewer bytes than
			// the header prefix. No receipt line starts this way, so the
			// verified archive plus the durable marker can still rebuild the
			// segment; without both, recovery returns nil and the bytes stay.
			if bytes.HasPrefix([]byte(`{"base_seq":`), raw) {
				if recovered := recoverRotatedReceiptStore(path, pin); recovered != nil {
					return recovered
				}
			}
			// A populated store with no newline proves nothing, and truncating
			// it to zero would destroy the evidence: fail closed, bytes intact.
			return nil
		}
		// Prove the complete prefix before touching the store: a chain that
		// already fails verification (stale head, edited body) must stay
		// byte-identical even when a torn tail follows it.
		candidate := receiptStoreState{path: path, populated: state.populated, raw: raw[:cut], pin: pin}
		if candidate.verified() == nil {
			return nil
		}
		// O_NOFOLLOW: a symlink planted at the store path must not turn a torn
		// tail repair into a truncate of some other same-uid file. O_NONBLOCK:
		// a FIFO swapped in here must fail the open, never hang it.
		f, err := os.OpenFile(path, os.O_WRONLY|noFollowFlag|syscall.O_NONBLOCK, 0600)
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
		state.raw = raw
	}
	verified := state.verified()
	if verified != nil && len(verified.pin) == 0 {
		verified.pin = pin
	}
	trimmed := bytes.TrimSpace(state.raw)
	if verified != nil && bytes.HasPrefix(trimmed, []byte(`{"base_seq":`)) {
		first := trimmed
		if end := bytes.IndexByte(first, '\n'); end >= 0 {
			first = first[:end]
		}
		var seg receiptSegment
		if json.Unmarshal(first, &seg) != nil || !receiptArchiveProves(filepath.Dir(path), seg, pin) {
			return nil
		}
	}
	if verified == nil && isReceiptHeaderOnly(state.raw) {
		if recovered := recoverRotatedReceiptStore(path, pin); recovered != nil {
			return recovered
		}
	}
	return verified
}

func isReceiptHeaderOnly(raw []byte) bool {
	t := bytes.TrimSpace(raw)
	return bytes.HasPrefix(t, []byte(`{"base_seq":`)) && bytes.IndexByte(t, '\n') < 0
}

// readReceiptStore opens the store without following a symlink and proves the
// opened inode is a regular file before reading it.
func readReceiptStore(path string) ([]byte, error) {
	// O_NONBLOCK keeps a FIFO planted at the store path from blocking startup;
	// the fstat below then rejects the non-regular inode.
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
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
	BaseSeq      int    `json:"base_seq"`
	BaseHead     string `json:"base_head"`
	ArchiveIndex int    `json:"archive_index,omitempty"`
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
	header, err := receiptSegmentHeader(baseSeq, baseHead)
	if err != nil {
		return err
	}
	hp, err := receiptHeadPath()
	if err != nil {
		return err
	}
	// Reconcile the sidecar to the verified head before the live segment is
	// replaced: a one-behind sidecar would not be provable from the new
	// segment's header after a crash.
	if err := writeReceiptHead(hp, receiptHeadSum(baseHead)); err != nil {
		return err
	}
	archive := filepath.Join(filepath.Dir(path), "receipt.chain."+strconv.Itoa(baseSeq)+".archive")
	af, err := os.OpenFile(archive, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|noFollowFlag|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	if st, err := af.Stat(); err != nil || !st.Mode().IsRegular() {
		af.Close()
		return errReceiptUnsafeFile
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
	// Durable before O_TRUNC: a crash before the new header can then be
	// recovered from the verified archive instead of looking like a fresh
	// or corrupt store.
	if err := writeReceiptRotationMarker(baseSeq, baseHead, 0); err != nil {
		return err
	}
	if err := writeReceiptSegment(path, header); err != nil {
		return err
	}
	return clearReceiptRotationMarker()
}

// receiptVerifier verifies one line at a time. Both the in-memory loader and
// the oversized-store migration use it so their accept/reject rules cannot drift.
type receiptVerifier struct {
	prev      []byte
	baseSeq   int
	lines     int
	frames    map[string]bool
	digests   [][]byte
	hasHeader bool
	total     int
	pin       []byte
	// legacy stays true while every record predates the evidence keys. Such a
	// store was written by a build that had no head sidecar, so a missing
	// sidecar is expected rather than rollback evidence.
	legacy bool
}

// newReceiptVerifier takes the oracle pin for HMAC checks. nil means the key is
// not available in this process; the unkeyed chain is still verified.
func newReceiptVerifier(pins ...[]byte) *receiptVerifier {
	pin := pinArg(pins)
	return &receiptVerifier{frames: map[string]bool{}, legacy: true, pin: pin}
}

func (v *receiptVerifier) addLine(line []byte) bool {
	if len(v.digests) == 0 && bytes.HasPrefix(line, []byte(`{"base_seq":`)) {
		var seg receiptSegment
		if err := json.Unmarshal(line, &seg); err != nil || seg.BaseSeq <= 0 || !validReceiptDigest(seg.BaseHead) {
			return false
		}
		if body, err := canonicalJSON(seg); err != nil || !bytes.Equal(line, body) {
			return false
		}
		hb, err := hex.DecodeString(seg.BaseHead)
		if err != nil {
			return false
		}
		v.prev = hb
		v.baseSeq = seg.BaseSeq
		// Seed the digest chain with the base head so the sidecar one-behind
		// repair still works on a header-only segment.
		v.digests = append(v.digests, hb)
		v.hasHeader = true
		v.total++
		return true
	}
	var r receipt
	if err := json.Unmarshal(line, &r); err != nil ||
		r.Seq != v.baseSeq+v.lines+1 || r.Prev != hex.EncodeToString(v.prev) {
		return false
	}
	if r.Event != "outbound_response" && r.FrameID != "" {
		v.frames[r.FrameID] = true
	}
	body, legacy, ok := receiptLineBody(line, r)
	if !ok {
		return false
	}
	// Every receipt line carries a ledger-key signature. Verification without
	// the persisted key fails closed instead of trusting an unverified row.
	if v.pin == nil || r.Signature == "" ||
		!hmac.Equal([]byte(receiptSignatureWithPin(r, v.pin)), []byte(r.Signature)) {
		return false
	}
	if !legacy {
		v.legacy = false
	}
	sum := chainHash(v.prev, body)
	v.prev = sum[:]
	v.digests = append(v.digests, v.prev)
	if len(v.digests) > 2 {
		v.digests = v.digests[len(v.digests)-2:]
	}
	v.lines++
	v.total++
	return true
}

func (v *receiptVerifier) finish(populated bool) *receiptChain {
	if v.lines == 0 && !v.hasHeader {
		return nil
	}
	if populated && !verifyReceiptSidecar(v.digests, v.total, v.hasHeader, v.legacy) {
		return nil
	}
	return &receiptChain{head: v.prev, seq: v.baseSeq + v.lines, frames: v.frames, pin: v.pin}
}

// verifyReceiptSidecar checks the durable head. A torn sidecar is a crash
// artifact and is repaired; a different complete digest is a rollback unless
// it is exactly one verified record behind. A missing sidecar is repaired for
// a one-record chain without a segment header, the only window where no sidecar
// write was due, and for an all-legacy store written by a build that had no
// sidecar at all.
func verifyReceiptSidecar(digests [][]byte, total int, hasHeader, legacy bool) bool {
	if len(digests) == 0 {
		return false
	}
	hp, err := receiptHeadPath()
	if err != nil {
		return false
	}
	prev := digests[len(digests)-1]
	recorded, err := readReceiptHead(hp)
	if err != nil {
		if !os.IsNotExist(err) || hasHeader || (total > 1 && !legacy) {
			return false
		}
		return writeReceiptHead(hp, receiptHeadSum(prev)) == nil
	}
	rec := strings.TrimSpace(string(recorded))
	switch {
	case rec == hex.EncodeToString(prev):
		return true
	case len(digests) >= 2 && rec == hex.EncodeToString(digests[len(digests)-2]):
		// Crash window after the line was durable but before the sidecar
		// advanced. Repair forward now so another failed advance cannot leave
		// the sidecar two records behind on the next load.
		return writeReceiptHead(hp, receiptHeadSum(prev)) == nil
	default:
		return false
	}
}

// receiptArchiveProves checks that a rotated segment base names a real archived
// predecessor with receipt lines, not a forged header pointing at the sidecar.
func receiptArchiveProves(dir string, seg receiptSegment, pin []byte) bool {
	base := "receipt.chain." + strconv.Itoa(seg.BaseSeq)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(seg.BaseHead)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if name != base+".archive" {
			mid := strings.TrimSuffix(strings.TrimPrefix(name, base+"."), ".archive")
			if !strings.HasPrefix(name, base+".") || !strings.HasSuffix(name, ".archive") || mid == strings.TrimPrefix(name, base+".") {
				continue
			}
			if _, err := strconv.Atoi(mid); err != nil {
				continue
			}
		}
		archive := filepath.Join(dir, name)
		if !archiveHasReceiptLines(archive) {
			continue
		}
		archived := verifyArchivedReceiptSegment(archive, pin)
		if archived != nil && archived.seq == seg.BaseSeq && bytes.Equal(archived.head, want) {
			return true
		}
	}
	return false
}

func archiveHasReceiptLines(archive string) bool {
	f, err := os.OpenFile(archive, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	br := bufio.NewReaderSize(f, 4096)
	first, err := br.ReadBytes('\n')
	if len(first) == 0 || (err != nil && err != io.EOF) {
		return false
	}
	if !bytes.HasPrefix(bytes.TrimSpace(first), []byte(`{"base_seq":`)) {
		return true
	}
	if err == io.EOF {
		return false
	}
	second, _ := br.ReadBytes('\n')
	return len(bytes.TrimSpace(second)) > 0
}

// verifyReceiptChain parses and hash-chains raw under the caller's lock. raw may
// end without a trailing newline. It returns nil (fail closed) for any malformed,
// truncated or rolled-back store.
func verifyReceiptChain(raw []byte, populated bool, pins ...[]byte) *receiptChain {
	pin := pinArg(pins)
	if len(raw) == 0 {
		if populated {
			return nil
		}
		return &receiptChain{pin: pin}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	trimmed := bytes.TrimSuffix(raw, []byte("\n"))
	v := newReceiptVerifier(pin)
	for _, line := range bytes.Split(trimmed, []byte("\n")) {
		if !v.addLine(line) {
			return nil
		}
	}
	return v.finish(populated)
}

// receiptLineBody returns the line bytes when they are canonical for either the
// current receipt shape or the legacy one, so an upgraded store keeps appending.
func receiptLineBody(line []byte, r receipt) ([]byte, bool, bool) {
	if body, err := canonicalJSON(r); err == nil && bytes.Equal(line, body) {
		return body, false, true
	}
	var l legacyReceipt
	if err := json.Unmarshal(line, &l); err != nil {
		return nil, false, false
	}
	if body, err := canonicalJSON(l); err == nil && bytes.Equal(line, body) {
		return body, true, true
	}
	return nil, false, false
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
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|noFollowFlag|syscall.O_NONBLOCK, 0600)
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
		path, err := receiptStorePath()
		if err != nil {
			return err
		}
		populated, err := chainWasPopulated()
		if err != nil {
			return err
		}
		pin, err := loadOrCreateReceiptLedgerKey(populated, path)
		if err != nil {
			return err
		}
		disk := (*receiptChain)(nil)
		cacheUsed := false
		if fi, statErr := os.Lstat(path); statErr == nil && c.stamp.matches(fi) {
			disk = &receiptChain{head: c.head, seq: c.seq, frames: c.frames, pin: pin}
			cacheUsed = true
		} else {
			disk = loadReceiptChainLocked()
		}
		if disk == nil {
			return errReceiptUnsafeFile
		}
		if len(disk.pin) == 0 {
			disk.pin = pin
		}
		c.pin = pin
		c.frames = disk.frames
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
		r.Signature = receiptSignatureWithPin(r, pin)
		if !receiptSignatureValidWithPin(r, pin) {
			return errReceiptSignatureBad
		}
		if !receiptFieldsWithinBudget(r) {
			return errReceiptTooLarge
		}
		body, err := canonicalJSON(r)
		if err != nil {
			return err
		}
		sum := chainHash(disk.head, body)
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
		if int64(len(line)) > maxReceiptStoreBytes {
			return errReceiptTooLarge
		}
		// Rotate before the live store crosses the cap, so a reload never reads
		// more than maxReceiptStoreBytes. The segment header keeps seq/head
		// continuous and truncating in place preserves the evidence hard link.
		rotated := false
		if !newStore && disk.seq > 0 {
			if st, err := os.Lstat(path); err != nil {
				return err
			} else if st.Size()+int64(len(line)) > maxReceiptStoreBytes {
				header, err := receiptSegmentHeader(disk.seq, disk.head)
				if err != nil {
					return err
				}
				if int64(len(header)+1+len(line)) > maxReceiptStoreBytes {
					return errReceiptTooLarge
				}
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
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|noFollowFlag|syscall.O_NONBLOCK, 0600)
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
		} else if cacheUsed && !rotated {
			if !c.stamp.matches(st) {
				return errReceiptUnsafeFile
			}
			hp, err := receiptHeadPath()
			if err != nil {
				return err
			}
			recorded, err := readReceiptHead(hp)
			if err != nil || strings.TrimSpace(string(recorded)) != hex.EncodeToString(c.head) {
				return errReceiptUnsafeFile
			}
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
		// The line is durable now: advance before the sidecar steps, or a later
		// failure reuses this seq and breaks every later append.
		c.head, c.seq = sum[:], r.Seq
		c.stamp = receiptStamp{}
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
		if st, statErr := f.Stat(); statErr == nil {
			if stamp, ok := receiptStampFrom(st); ok {
				c.stamp = stamp
			}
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
	// The rename replaces a directory entry even when the head already exists,
	// so its directory entry needs the same flush as a new sidecar.
	return syncReceiptDir(filepath.Dir(path))
}

func receiptHeadSum(h []byte) [32]byte {
	var sum [32]byte
	copy(sum[:], h)
	return sum
}

// receiptSegmentHeader is the durable continuation point of a rotated store.
func receiptSegmentHeader(baseSeq int, baseHead []byte) ([]byte, error) {
	return json.Marshal(receiptSegment{BaseSeq: baseSeq, BaseHead: hex.EncodeToString(baseHead)})
}

func writeReceiptSegment(path string, header []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|noFollowFlag|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	if st, err := f.Stat(); err != nil {
		f.Close()
		return err
	} else if !st.Mode().IsRegular() {
		f.Close()
		return errReceiptUnsafeFile
	}
	line := append(append([]byte(nil), header...), '\n')
	if _, err := f.Write(line); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// receiptRotationPath is the durable marker that a segment replacement is in
// flight. It is cleared once the new segment header is on disk.
func receiptRotationPath() (string, error) {
	path, err := receiptStorePath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), receiptRotationName), nil
}

func writeReceiptRotationMarker(baseSeq int, baseHead []byte, archiveIndex int) error {
	mp, err := receiptRotationPath()
	if err != nil {
		return err
	}
	header, err := json.Marshal(receiptSegment{
		BaseSeq:      baseSeq,
		BaseHead:     hex.EncodeToString(baseHead),
		ArchiveIndex: archiveIndex,
	})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(mp), ".receipt-rotate-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(append(header, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := syncReceiptHeadFile(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, mp); err != nil {
		return err
	}
	return syncReceiptDir(filepath.Dir(mp))
}

func clearReceiptRotationMarker() error {
	mp, err := receiptRotationPath()
	if err != nil {
		return err
	}
	if err := os.Remove(mp); err != nil && !os.IsNotExist(err) {
		return err
	}
	return syncReceiptDir(filepath.Dir(mp))
}

// recoverRotatedReceiptStore reconstructs a segment header lost to a crash
// after O_TRUNC. The marker alone is not trusted: its base must match a fully
// verified archive and the durable head sidecar.
func recoverRotatedReceiptStore(path string, pin []byte) *receiptChain {
	mp, err := receiptRotationPath()
	if err != nil {
		return nil
	}
	mf, err := os.OpenFile(mp, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer mf.Close()
	if st, err := mf.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > 1<<16 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(mf, 1<<16))
	if err != nil {
		return nil
	}
	var seg receiptSegment
	if err := json.Unmarshal(bytes.TrimSpace(raw), &seg); err != nil ||
		seg.BaseSeq <= 0 || !validReceiptDigest(seg.BaseHead) || seg.ArchiveIndex < 0 {
		return nil
	}
	base, err := hex.DecodeString(seg.BaseHead)
	if err != nil {
		return nil
	}
	archiveName := "receipt.chain." + strconv.Itoa(seg.BaseSeq) + ".archive"
	if seg.ArchiveIndex > 0 {
		archiveName = "receipt.chain." + strconv.Itoa(seg.BaseSeq) + "." + strconv.Itoa(seg.ArchiveIndex) + ".archive"
	}
	archive := filepath.Join(filepath.Dir(path), archiveName)
	archived := verifyArchivedReceiptSegment(archive, pin)
	if archived == nil || archived.seq != seg.BaseSeq || !bytes.Equal(archived.head, base) {
		return nil
	}
	hp, err := receiptHeadPath()
	if err != nil {
		return nil
	}
	recorded, err := readReceiptHead(hp)
	if err != nil || strings.TrimSpace(string(recorded)) != seg.BaseHead {
		return nil
	}
	header, err := receiptSegmentHeader(seg.BaseSeq, base)
	if err != nil {
		return nil
	}
	if err := writeReceiptSegment(path, header); err != nil {
		return nil
	}
	if err := writeReceiptHead(hp, receiptHeadSum(base)); err != nil {
		return nil
	}
	_ = clearReceiptRotationMarker()
	return verifyReceiptChain(append(append([]byte(nil), header...), '\n'), true, pin)
}

// verifyReceiptStream is the one streamed verification path. It reads one
// bounded line at a time so an oversized store or archive never buffers a
// whole line beyond the cap. Both archived-segment verification and oversized
// store migration use it, so their accept/reject rules cannot drift.
func verifyReceiptStream(r io.Reader, populated bool, pin []byte) *receiptChain {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReaderSize(r, 64<<10)
	}
	v := newReceiptVerifier(pin)
	for {
		line, err := readBoundedReceiptLine(br)
		if len(line) > 0 {
			line = bytes.TrimSuffix(line, []byte("\n"))
			if len(line) == 0 || !v.addLine(line) {
				return nil
			}
		}
		if err == io.EOF {
			return v.finish(populated)
		}
		if err != nil {
			return nil
		}
	}
}

// verifyArchivedReceiptSegment proves the chain end of a rotated segment copy.
// A migration archive is over the read cap by construction, so it is streamed
// when readReceiptStore refuses it.
func verifyArchivedReceiptSegment(archive string, pin []byte) *receiptChain {
	araw, err := readReceiptStore(archive)
	if err == nil {
		return verifyReceiptChain(araw, false, pin)
	}
	if !errors.Is(err, errReceiptStoreTooLarge) {
		return nil
	}
	f, err := os.OpenFile(archive, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	return verifyReceiptStream(bufio.NewReaderSize(f, 64<<10), false, pin)
}

// migrateOversizedReceiptStore verifies a legacy >cap store with bounded
// memory, archives it once, then resumes from the verified head.
func migrateOversizedReceiptStore(path string, populated bool, pin []byte) *receiptChain {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	chain := verifyReceiptStream(bufio.NewReaderSize(f, 64<<10), populated, pin)
	if chain == nil {
		return nil
	}
	hp, err := receiptHeadPath()
	if err != nil {
		return nil
	}
	header, err := receiptSegmentHeader(chain.seq, chain.head)
	if err != nil {
		return nil
	}
	// Reconcile the sidecar before the live store is truncated and mark the
	// rotation in flight: this path archives an over-cap store, so a kill after
	// O_TRUNC has no other record of where the segment must resume.
	if err := writeReceiptHead(hp, receiptHeadSum(chain.head)); err != nil {
		return nil
	}
	dir := filepath.Dir(path)
	archive := filepath.Join(dir, "receipt.chain."+strconv.Itoa(chain.seq)+".archive")
	archiveIndex := 0
	var af *os.File
	for n := 1; ; n++ {
		af, err = os.OpenFile(archive, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollowFlag|syscall.O_NONBLOCK, 0600)
		if os.IsExist(err) {
			archiveIndex = n
			archive = filepath.Join(dir, "receipt.chain."+strconv.Itoa(chain.seq)+"."+strconv.Itoa(n)+".archive")
			continue
		}
		if err != nil {
			return nil
		}
		break
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		af.Close()
		return nil
	}
	n, err := io.CopyBuffer(af, f, make([]byte, 32<<10))
	if err != nil || n != st.Size() {
		af.Close()
		return nil
	}
	if err := af.Sync(); err != nil {
		af.Close()
		return nil
	}
	if err := af.Close(); err != nil {
		return nil
	}
	if err := syncReceiptDir(dir); err != nil {
		return nil
	}
	if err := writeReceiptRotationMarker(chain.seq, chain.head, archiveIndex); err != nil {
		return nil
	}
	if err := writeReceiptSegment(path, header); err != nil {
		return nil
	}
	if err := clearReceiptRotationMarker(); err != nil {
		return nil
	}
	return chain
}

func receiptFieldsWithinBudget(r receipt) bool {
	for _, s := range []string{r.Nonce, r.Prev, r.Event, r.Decision, r.Reason,
		r.Method, r.Tool, r.Bucket, r.ResponseID, r.Source, r.GateKey, r.Item,
		r.Phase, r.Choice, r.AdmitDeny, r.Outcome, r.FrameID, r.TS, r.Signature,
		r.ItemsSHA256, r.ReceiptSHA256, r.BuildSHA,
		r.PolicyVersion, r.TraceID, r.SpanID} {
		if len(s) > maxReceiptFieldBytes {
			return false
		}
	}
	return true
}

// RouterReplayInput is one verified router receipt projected onto the inputs
// ReplayRouterDecision consumes. The receipt records the winner and the
// candidate ids, not the raw score vector, so the projection is explicit about
// what it can and cannot recover.
type RouterReplayInput struct {
	Seq           int
	Hash          string
	Status        string
	Selected      string
	NextCandidate string
	Reason        string
	Candidates    []string
	Stage         string
	Outcome       string
	PolicyHash    string
	Fallback      string
}

// CandidateSet rebuilds the recorded candidate set. Receipts keep only ids, so
// policy gates that need permissions, capabilities or a data policy must be
// replayed against the live manifest instead of this synthetic set.
func (in RouterReplayInput) CandidateSet() CandidateSet {
	items := make([]Candidate, 0, len(in.Candidates))
	for _, id := range in.Candidates {
		if id == "" {
			continue
		}
		items = append(items, Candidate{
			ID: id, Kind: CandidateTool, Name: id,
			Available: true, Risk: "low",
		})
	}
	return NewCandidateSet("receipt:"+strconv.Itoa(in.Seq), items)
}

// Scores is winner-preserving, not score-faithful: the recorded winner gets
// 1.0 and every other candidate 0.0. Replaying it proves the winner survives
// the policy and stage narrowing; it cannot recover the original margins.
func (in RouterReplayInput) Scores() map[string]float64 {
	scores := make(map[string]float64, len(in.Candidates))
	for _, id := range in.Candidates {
		if id != "" {
			scores[id] = 0
		}
	}
	if in.Selected != "" {
		scores[in.Selected] = 1
	}
	return scores
}

// Replay runs the recorded exchange through the V2 replay path.
func (in RouterReplayInput) Replay(policy RouterPolicy) (RouterDecision, error) {
	return ReplayRouterDecision(in.CandidateSet(), policy, in.Scores())
}

// LoadRouterReplayInputs verifies the router receipt chain at path and parses
// it into replay inputs. A missing file is an empty replay, matching
// VerifyRouterReceipts; a broken chain or malformed line is an error.
func LoadRouterReplayInputs(path string) ([]RouterReplayInput, error) {
	if err := VerifyRouterReceipts(path); err != nil {
		return nil, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []RouterReplayInput
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var entry routerReceiptEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, fmt.Errorf("router receipt line %d: %w", line, err)
		}
		out = append(out, RouterReplayInput{
			Seq: entry.Seq, Hash: entry.Hash, Status: entry.Status,
			Selected: entry.Selected, NextCandidate: entry.NextCandidate,
			Reason: entry.Reason, Candidates: append([]string(nil), entry.Candidates...),
			Stage: entry.Stage, Outcome: entry.Outcome,
			PolicyHash: entry.PolicyHash, Fallback: entry.Fallback,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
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
