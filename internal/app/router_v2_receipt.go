package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	routerReceiptName      = "router-decisions.jsonl"
	routerRawTraceEnv      = "WALSY_ROUTER_RAW"
	routerRawTraceMaxRunes = 4096
)

var routerReceiptMu sync.Mutex

// RouterReceiptPath resolves the V2 sidecar. An empty string means HOME could
// not be resolved, so the caller must treat receipts as unavailable.
func RouterReceiptPath() string {
	home, err := userHomeDir()
	if err != nil {
		home, err = os.UserHomeDir()
	}
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, routerDir, routerReceiptName)
}

// routerReceiptEntry is the on-disk line: the typed record plus its chain hash.
// The hash lives outside routerReceipt so the shared record shape stays fixed.
type routerReceiptEntry struct {
	routerReceipt
	Hash string `json:"hash"`
}

func ensureRouterPrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("router state dir rejected")
	}
	return nil
}

// openRouterReceiptFile opens with O_NOFOLLOW and proves the inode is a regular
// file, so a symlink or FIFO swapped in at the path cannot redirect the write.
func openRouterReceiptFile(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag|noFollowFlag, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("router receipt path is not a regular file")
	}
	return f, nil
}

func routerReceiptHash(prev string, rec routerReceipt) (string, error) {
	body, err := canonicalJSON(rec)
	if err != nil {
		return "", err
	}
	sum := chainHash([]byte(prev), body)
	return hex.EncodeToString(sum[:]), nil
}

func readRouterReceiptTail(f *os.File, size int64) (routerReceiptEntry, bool, error) {
	if size == 0 {
		return routerReceiptEntry{}, false, nil
	}
	window := int64(maxReceiptLineBytes) + 2
	if size < window {
		window = size
	}
	buf := make([]byte, window)
	if _, err := f.ReadAt(buf, size-window); err != nil {
		return routerReceiptEntry{}, false, err
	}
	if buf[len(buf)-1] != '\n' {
		return routerReceiptEntry{}, false, errors.New("router receipt has a torn trailing line")
	}
	body := buf[:len(buf)-1]
	line := body[bytes.LastIndexByte(body, '\n')+1:]
	if len(line) == 0 {
		return routerReceiptEntry{}, false, errors.New("router receipt has an empty trailing line")
	}
	var e routerReceiptEntry
	if err := json.Unmarshal(line, &e); err != nil {
		return routerReceiptEntry{}, false, fmt.Errorf("router receipt tail: %w", err)
	}
	if e.Hash == "" || e.Seq < 0 {
		return routerReceiptEntry{}, false, errors.New("router receipt tail is malformed")
	}
	return e, true, nil
}

// AppendRouterReceipt appends one chained line. The package mutex serializes
// read-tail and append so two goroutines cannot fork the chain.
func AppendRouterReceipt(path string, d RouterDecision) error {
	if path == "" {
		return errors.New("router receipt: empty path")
	}
	routerReceiptMu.Lock()
	defer routerReceiptMu.Unlock()
	d = redactRouterDecision(d)
	if err := ensureRouterPrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := openRouterReceiptFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Mode().Perm() != 0600 {
		if err := f.Chmod(0600); err != nil {
			return err
		}
	}
	tail, ok, err := readRouterReceiptTail(f, st.Size())
	if err != nil {
		return err
	}
	seq, prev := 0, ""
	if ok {
		seq, prev = tail.Seq+1, tail.Hash
	}
	rec := routerReceipt{
		Seq:           seq,
		Prev:          prev,
		Status:        string(d.Status),
		Selected:      d.Selected,
		Reason:        d.Reason,
		JEVChoice:     d.JEVChoice,
		Fallback:      d.Fallback,
		SnapshotHash:  d.SnapshotHash,
		ManifestHash:  d.ManifestHash,
		PolicyHash:    d.PolicyHash,
		PolicyVersion: d.PolicyVersion,
		TraceID:       d.TraceID,
		SpanID:        d.SpanID,
		RawJEVHash:    d.RawJEVHash,
		Candidates:    d.Candidates,
		Stage:         d.Stage,
		PlanID:        d.PlanID,
		ExperimentID:  d.ExperimentID,
		ShadowSelect:  d.ShadowSelect,
		Outcome:       d.Outcome,
		LatencyMS:     d.LatencyMS,
		Cost:          d.Cost,
		Feedback:      d.Feedback,
		Escalated:     d.Escalated,
		NextCandidate: d.NextCandidate,
	}
	hash, err := routerReceiptHash(prev, rec)
	if err != nil {
		return err
	}
	line, err := canonicalJSON(routerReceiptEntry{routerReceipt: rec, Hash: hash})
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// VerifyRouterReceipts checks seq continuity, prev linkage and every hash. A
// missing file is a valid empty chain; a torn trailing line is not.
func VerifyRouterReceipts(path string) error {
	_, _, err := verifyRouterReceipts(path)
	return err
}

var routerReceiptVerifyEvery = 5 * time.Minute

// routerReceiptHealthCheck reports a broken chain without ever failing the
// transport: a receipt is evidence, not a startup dependency.
func routerReceiptHealthCheck() {
	path := RouterReceiptPath()
	if path == "" {
		return
	}
	if _, _, err := verifyRouterReceipts(path); err != nil {
		routerAudit("receipt", "status", "verify-failed", "reason", "chain")
		fmt.Fprintln(os.Stderr, "router receipt: chain verify failed:", err)
	}
}

// routerReceiptHealthLoop verifies at startup and then periodically until ctx
// ends, so a chain broken by disk damage is noticed while the daemon runs.
func routerReceiptHealthLoop(ctx context.Context) {
	routerReceiptHealthCheck()
	t := time.NewTicker(routerReceiptVerifyEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			routerReceiptHealthCheck()
		}
	}
}

// verifyRouterReceipts is the one verifier. It also returns how many lines
// verified and the head hash, so a caller can report chain health, not just a
// boolean. On error the count and head cover only the lines verified before it.
func verifyRouterReceipts(path string) (int, string, error) {
	if path == "" {
		return 0, "", errors.New("router receipt: empty path")
	}
	routerReceiptMu.Lock()
	defer routerReceiptMu.Unlock()
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, "", nil
		}
		return 0, "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return 0, "", errors.New("router receipt: symlink rejected")
	}
	if !st.Mode().IsRegular() {
		return 0, "", errors.New("router receipt: not a regular file")
	}
	f, err := openRouterReceiptFile(path, os.O_RDONLY)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	br := bufio.NewReader(f)
	seq, prev := 0, ""
	for {
		line, rerr := readBoundedReceiptLine(br)
		if len(line) == 0 {
			if rerr == nil {
				continue
			}
			if rerr == io.EOF {
				return seq, prev, nil
			}
			return seq, prev, rerr
		}
		if rerr != nil && rerr != io.EOF {
			return seq, prev, rerr
		}
		if line[len(line)-1] != '\n' {
			return seq, prev, errors.New("router receipt: unterminated line")
		}
		body := line[:len(line)-1]
		if len(body) == 0 {
			return seq, prev, errors.New("router receipt: empty line")
		}
		var e routerReceiptEntry
		if err := json.Unmarshal(body, &e); err != nil {
			return seq, prev, fmt.Errorf("router receipt: malformed line: %w", err)
		}
		if e.Hash == "" {
			return seq, prev, errors.New("router receipt: line has no hash")
		}
		want, err := routerReceiptHash(prev, e.routerReceipt)
		if err != nil {
			return seq, prev, err
		}
		if want != e.Hash {
			return seq, prev, fmt.Errorf("router receipt: hash mismatch at seq %d", e.Seq)
		}
		if e.Seq != seq {
			return seq, prev, fmt.Errorf("router receipt: sequence gap at %d", e.Seq)
		}
		if e.Prev != prev {
			return seq, prev, fmt.Errorf("router receipt: prev mismatch at seq %d", e.Seq)
		}
		prev, seq = e.Hash, seq+1
		if rerr == io.EOF {
			return seq, prev, nil
		}
	}
}

func RouterRawTraceEnabled() bool {
	switch os.Getenv(routerRawTraceEnv) {
	case "on", "1":
		return true
	}
	return false
}

var (
	rawJEVBearerRE     = regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._~+/=-]{8,}`)
	rawJEVKeyRE        = regexp.MustCompile(`(?i)(^|[^a-z0-9])(sk-|evren_|gsk_)[a-z0-9_-]{8,}`)
	rawJEVPrivateKeyRE = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	rawJEVEmailRE      = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
)

// ScanRawJEV rejects the short list of unambiguous secret shapes. Errors name
// the category only, so a rejected value never reaches a log or an error string.
func ScanRawJEV(rec RawJEVRecord) error {
	for _, field := range []struct{ name, value string }{
		{"stage", rec.Stage},
		{"choice", rec.Choice},
		{"reason", rec.Reason},
	} {
		if field.value == "" {
			continue
		}
		if utf8.RuneCountInString(field.value) > routerRawTraceMaxRunes {
			return fmt.Errorf("raw jev %s rejected: oversized", field.name)
		}
		switch {
		case rawJEVPrivateKeyRE.MatchString(field.value):
			return fmt.Errorf("raw jev %s rejected: private key", field.name)
		case rawJEVBearerRE.MatchString(field.value):
			return fmt.Errorf("raw jev %s rejected: bearer token", field.name)
		case rawJEVKeyRE.MatchString(field.value):
			return fmt.Errorf("raw jev %s rejected: api key", field.name)
		case rawJEVEmailRE.MatchString(field.value):
			return fmt.Errorf("raw jev %s rejected: email address", field.name)
		}
	}
	if strings.ContainsAny(rec.Stage+rec.Choice+rec.Reason, "\x00") {
		return errors.New("raw jev rejected: control byte")
	}
	return nil
}

// WriteRawJEV is a no-op unless the operator opted in. Scan runs before any
// directory or file is created, so a rejected record leaves no trace on disk.
func WriteRawJEV(path string, rec RawJEVRecord) error {
	if !RouterRawTraceEnabled() {
		return nil
	}
	if path == "" {
		return errors.New("raw jev: empty path")
	}
	if err := ScanRawJEV(rec); err != nil {
		return err
	}
	if err := ensureRouterPrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := openRouterReceiptFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Mode().Perm() != 0600 {
		if err := f.Chmod(0600); err != nil {
			return err
		}
	}
	line, err := canonicalJSON(rec)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}
