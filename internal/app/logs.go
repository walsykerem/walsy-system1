package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Calls are kept in memory for the life of the process: the LOGS sheet answers
// "how many, how big, when" since start. Payloads are never stored, only
// time, kind, outcome, duration and byte counts. Every call also appends one
// redacted line to the same audit.jsonl the API exposes, so a page refresh
// still sees earlier calls and the browser view and GET /api/logs agree.
const logRingSize = 200

// LogEntry is one outbound call, display-ready.
type LogEntry struct {
	TS      int64 // unix millis; the sheet renders this in the viewer's zone
	At      string
	Kind    string
	Outcome string
	MS      int64
	ReqB    int
	RespB   int
	Usage   string
	Credits float64
}

// LogTotals are the running sums shown above the ring buffer.
type LogTotals struct {
	Calls       int
	SinceTS     int64
	ReqB        int64
	RespB       int64
	Since       string
	CostPerCall float64
}

// auditRow is one redacted line of the shared relay audit JSONL. Only
// allowlisted metadata fields are decoded; keys and payloads never reach here.
type auditRow struct {
	TS                       string `json:"ts"`
	Event                    string `json:"event"`
	Method                   string `json:"method"`
	Mode                     string `json:"mode"`
	Status                   string `json:"status"`
	Count                    string `json:"count"`
	Phase                    string `json:"phase"`
	Tool                     string `json:"tool"`
	Reason                   string `json:"reason,omitempty"`
	Decision                 string `json:"decision,omitempty"`
	Bucket                   string `json:"bucket,omitempty"`
	Allow                    string `json:"allow,omitempty"`
	Source                   string `json:"source,omitempty"`
	Label                    string `json:"label,omitempty"`
	Latency                  string `json:"latency_ms,omitempty"`
	Credits                  string `json:"credits,omitempty"`
	Provider                 string `json:"provider,omitempty"`
	Outcome                  string `json:"outcome,omitempty"`
	Budget                   string `json:"budget,omitempty"`
	ID                       string `json:"id,omitempty"`
	Nonce                    string `json:"nonce,omitempty"`
	Prev                     string `json:"prev,omitempty"`
	Head                     string `json:"head,omitempty"`
	ResponseID               string `json:"response_id,omitempty"`
	Approver                 string `json:"approver,omitempty"`
	Hash                     string `json:"hash,omitempty"`
	RouterV2Status           string `json:"router_v2_status,omitempty"`
	RouterV2Selected         string `json:"router_v2_selected,omitempty"`
	RouterV2Reason           string `json:"router_v2_reason,omitempty"`
	RouterV2Stage            string `json:"router_v2_stage,omitempty"`
	RouterV2PolicyHashPrefix string `json:"router_v2_policy_hash_prefix,omitempty"`
	Policy                   string `json:"policy,omitempty"`
	PolicyVersion            string `json:"policy_version,omitempty"`
	TraceID                  string `json:"trace_id,omitempty"`
	SpanID                   string `json:"span_id,omitempty"`
	Shadow                   string `json:"shadow,omitempty"`
	Experiment               string `json:"experiment,omitempty"`
	Tenant                   string `json:"tenant,omitempty"`
	Region                   string `json:"region,omitempty"`
}

var auditAllowedFields = map[string]bool{
	"ts": true, "event": true, "method": true, "mode": true, "status": true,
	"count": true, "phase": true, "tool": true, "reason": true, "decision": true,
	"bucket": true, "allow": true, "source": true, "label": true,
	"latency_ms": true, "credits": true, "provider": true, "outcome": true,
	"budget": true, "id": true, "nonce": true, "prev": true, "head": true,
	"response_id": true, "approver": true, "hash": true,
	"router_v2_status": true, "router_v2_selected": true, "router_v2_reason": true,
	"router_v2_stage": true, "router_v2_policy_hash_prefix": true,
	"policy": true, "policy_version": true, "trace_id": true, "span_id": true,
	"shadow": true, "experiment": true, "tenant": true, "region": true,
}

func auditSafeFields(line []byte) (map[string]string, bool) {
	var raw map[string]json.RawMessage
	if json.Unmarshal(line, &raw) != nil {
		return nil, false
	}
	out := make(map[string]string, len(auditAllowedFields))
	for key, val := range raw {
		if !auditAllowedFields[key] {
			continue
		}
		var s string
		if json.Unmarshal(val, &s) != nil {
			continue
		}
		safe, ok := routerSafeField(s)
		if !ok {
			continue
		}
		out[key] = safe
	}
	return out, len(out) > 0
}

var (
	logMu      sync.Mutex
	logRing    []LogEntry
	logCalls   int
	logReqB    int64
	logRespB   int64
	logCredits float64
	logSince   = time.Now()
)

// clearLogs empties both views of call history: the in-memory ring and the
// redacted audit file. A missing file is already clear; an existing one is
// replaced atomically so a concurrent reader never sees a half-truncated JSONL.
func clearLogs() error {
	logMu.Lock()
	defer logMu.Unlock()
	path, err := auditLogPath()
	if err != nil {
		return err
	}
	if _, err := stateRootIfSafe(filepath.Dir(path)); err != nil {
		return err
	}
	// Share the append lock so rotation cannot replace the file during clear.
	lf, err := lockAuditFile(path)
	if err == nil {
		defer unlockAuditFile(lf)
		auditFileMu.Lock()
		defer auditFileMu.Unlock()
		if _, err := os.Lstat(path); err == nil {
			if err := writeStateFile(path, nil); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		// The rotated tail is best effort once the live file is clear.
		_ = os.Remove(path + ".1")
	} else if !os.IsNotExist(err) {
		return err
	}
	logRing = nil
	logCalls, logReqB, logRespB, logCredits = 0, 0, 0, 0
	logSince = time.Now()
	return nil
}

// usageCredits returns numeric credits from an SO usage object, if present.
func usageCredits(usage map[string]any) (float64, bool) {
	if c, ok := usage["credits"].(float64); ok {
		return c, true
	}
	for _, v := range usage {
		if m, ok := v.(map[string]any); ok {
			if c, ok := m["credits"].(float64); ok {
				return c, true
			}
		}
	}
	return 0, false
}

// logCall records one outbound call. usage is an optional API usage object.
func logCall(kind, outcome string, d time.Duration, reqB, respB int, usage map[string]any) {
	now := time.Now()
	credits, _ := usageCredits(usage) // credits stay numeric in RAM only
	e := LogEntry{
		TS:      now.UnixMilli(),
		At:      now.In(time.Local).Format("15:04:05"),
		Kind:    kind,
		Outcome: outcome,
		MS:      d.Milliseconds(),
		ReqB:    reqB,
		RespB:   respB,
		Usage:   usageLine(usage),
		Credits: credits,
	}
	logMu.Lock()
	logCalls++
	logReqB += int64(reqB)
	logRespB += int64(respB)
	logCredits += credits
	logRing = append(logRing, e)
	if len(logRing) > logRingSize {
		logRing = logRing[len(logRing)-logRingSize:]
	}
	// Keep logMu held across the audit append so clearLogs cannot empty the
	// file between the ring update and its persisted row.
	creditStr := strconv.FormatFloat(credits, 'f', -1, 64) // numeric amount only; never the usage object, key or answer
	// Same source as relayLog: only coarse labels and numeric totals reach disk.
	kv := []string{"method", kind, "status", outcome, "count", strconv.Itoa(reqB),
		"latency_ms", strconv.FormatInt(d.Milliseconds(), 10), "credits", creditStr}
	if kind == "systemone" {
		kv = append(kv, "source", "so")
	}
	routerAudit("call", kv...)
	logMu.Unlock()
}

// usageLine flattens an API usage object to "key=value" pairs, sorted and
// capped so one exotic response cannot stretch the row.
func usageLine(usage map[string]any) string {
	if len(usage) == 0 {
		return ""
	}
	parts := make([]string, 0, 6)
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if len(parts) >= 6 {
				return
			}
			switch v := m[k].(type) {
			case float64:
				parts = append(parts, fmt.Sprintf("%s%s=%g", prefix, k, v))
			case map[string]any:
				walk(prefix+k+".", v)
			}
		}
	}
	walk("", usage)
	return strings.Join(parts, " ")
}

// logsView returns totals and the ring newest-first.
func logsView() (LogTotals, []LogEntry) {
	logMu.Lock()
	defer logMu.Unlock()
	t := LogTotals{Calls: logCalls, ReqB: logReqB, RespB: logRespB,
		SinceTS: logSince.UnixMilli(), Since: logSince.In(time.Local).Format("15:04:05")}
	if logCalls > 0 {
		t.CostPerCall = logCredits / float64(logCalls)
	}
	out := make([]LogEntry, len(logRing))
	for i, e := range logRing {
		out[len(logRing)-1-i] = e
	}
	return t, out
}

// auditLogPath is the same file routerAudit writes. It is read-only here.
func auditLogPath() (string, error) {
	home, err := userHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, routerDir, routerAuditName), nil
}

// auditLogRows reads the shared audit JSONL newest-first. Unknown fields in a
// line are ignored, so even a hand-edited file cannot expose a key through the
// dashboard or the API.
func auditLogRows() ([]auditRow, error) {
	path, err := auditLogPath()
	if err != nil {
		return nil, err
	}
	// O_NOFOLLOW closes the swap window a Lstat-then-open pair leaves open: a
	// symlink planted at the path is refused by the open itself, and fstat then
	// proves the opened inode is a regular file (a FIFO would otherwise block).
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return []auditRow{}, nil
		}
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("audit file rejected")
	}
	rows := make([]auditRow, 0)
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		line, tooLong, err := readAuditLine(br, 1<<20)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if tooLong {
			continue
		}
		s := strings.TrimSpace(string(line))
		if s == "" {
			continue
		}
		var row auditRow
		if json.Unmarshal([]byte(s), &row) != nil {
			continue
		}
		rows = append(rows, row)
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

// readAuditLine bounds one JSONL row and drains the rest of an oversized line so
// later valid rows stay readable.
func readAuditLine(br *bufio.Reader, limit int) ([]byte, bool, error) {
	var buf []byte
	tooLong := false
	for {
		frag, err := br.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(frag) > limit {
				tooLong = true
				buf = nil
			} else {
				buf = append(buf, frag...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 && !tooLong {
				return nil, false, io.EOF
			}
			return buf, tooLong, nil
		}
		if err != nil {
			return nil, false, err
		}
		return buf, tooLong, nil
	}
}

// normalizeAuditTail makes hand-edited JSONL readable: a leading BOM, CRLF/CR
// endings and invalid UTF-8 bytes must not hide otherwise valid rows.
func normalizeAuditTail(data []byte) []byte {
	s := strings.TrimPrefix(string(data), "\ufeff")
	s = strings.ToValidUTF8(s, "\ufffd")
	s = strings.ReplaceAll(s, "\n\ufeff", "\n")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return []byte(strings.ReplaceAll(s, "\r", "\n"))
}

// auditLogRowsTail returns at most limit newest rows, reading only the file's
// tail. The UI opens this on every sheet click; a full scan of a large audit
// file made the LOGS sheet render megabytes of rows and stall the click.
func auditLogRowsTail(limit int) ([]auditRow, error) {
	if limit <= 0 {
		return []auditRow{}, nil
	}
	path, err := auditLogPath()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return []auditRow{}, nil
		}
		return nil, err
	}
	defer f.Close()
	// fstat the opened handle: a Lstat of the path races a swap between stat
	// and open, and a symlink is already refused by O_NOFOLLOW.
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("audit file rejected")
	}
	const tailBytes = 1 << 20
	var off int64
	if st.Size() > tailBytes {
		off = st.Size() - tailBytes
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, tailBytes))
	if err != nil {
		return nil, err
	}
	data = normalizeAuditTail(data)
	if off > 0 {
		// Seek may start mid-line; only lines after the first newline are whole.
		// When the window begins exactly on a line boundary, keep that line.
		var prev [1]byte
		boundary := false
		if _, rerr := f.ReadAt(prev[:], off-1); rerr == nil {
			boundary = prev[0] == '\n' || prev[0] == '\r'
		}
		if !boundary {
			if i := bytes.IndexByte(data, '\n'); i >= 0 {
				data = data[i+1:]
			} else {
				data = nil
			}
		}
	}
	lines := bytes.Split(data, []byte{'\n'})
	rows := make([]auditRow, 0, limit)
	for i := len(lines) - 1; i >= 0 && len(rows) < limit; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var row auditRow
		if json.Unmarshal(line, &row) != nil {
			continue
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// auditLogEntries maps redacted audit rows onto the existing LOGS table, so
// the sheet and GET /api/logs show the same persisted source.
func auditLogEntries(rows []auditRow) (LogTotals, []LogEntry) {
	entries := make([]LogEntry, 0, len(rows))
	var bytes int64
	for _, row := range rows {
		kind := row.Event
		if kind == "" {
			kind = row.Phase
		}
		name := row.Method
		if name == "" {
			name = row.Mode
		}
		if name == "" {
			name = row.Tool
		}
		if name == "" {
			name = row.Provider
		}
		// MCP decision rows carry no status/method; surface their redacted
		// metadata instead of rendering an empty outcome cell.
		outcome := strings.TrimSpace(strings.Join([]string{
			row.Status, row.Reason, row.Decision, row.Bucket, row.Allow,
			row.Source, row.Label, row.Outcome,
		}, " "))
		if name != "" {
			outcome = strings.TrimSpace(name + " " + outcome)
		}
		count := 0
		_, _ = fmt.Sscan(row.Count, &count)
		bytes += int64(count)
		ms := int64(0)
		_, _ = fmt.Sscan(row.Latency, &ms)
		ts, _ := strconv.ParseInt(row.TS, 10, 64)
		at := "-"
		if ts > 0 {
			at = time.UnixMilli(ts).In(time.Local).Format("15:04:05")
		}
		entries = append(entries, LogEntry{TS: ts, At: at, Kind: kind, Outcome: outcome, ReqB: count, MS: ms})
	}
	return LogTotals{Calls: len(entries), ReqB: bytes, Since: "PERSISTED AUDIT"}, entries
}

// auditSignalRows drops MCP transport chatter (capability probes, relay frames,
// provider pinning notices) from the sheet. Calls and decisions are the rows a
// reader acts on; raw chatter stays available through GET /api/logs.
func auditSignalRows(rows []auditRow) []auditRow {
	out := make([]auditRow, 0, len(rows))
	for _, row := range rows {
		switch row.Event {
		case "call":
			// Combo probes are reachability checks, not decisions; the raw audit
			// keeps them, but they must not accumulate on the LOGS sheet.
			if row.Method != "combo" {
				out = append(out, row)
			}
		case "decision", "drift_alarm", "writeguard", "diffguard":
			out = append(out, row)
		case "gate":
			if row.Tool != "" || row.Decision != "" || row.Label != "" {
				out = append(out, row)
			}
		case "relay_frame":
			if row.Mode == "tools/call" || row.Method != "" {
				out = append(out, row)
			}
		}
	}
	return out
}

// uiLogsSheet renders the LOGS sheet iframe document. The in-memory call ring
// keeps byte/usage detail; persisted MCP decision rows are merged in so one
// sheet covers both, and a fresh load falls back to audit rows entirely.
func uiLogsSheet(w http.ResponseWriter, r *http.Request) {
	t, entries := logsView()
	rows, err := auditLogRowsTail(logRingSize * 4)
	if err == nil {
		rows = auditSignalRows(rows)
		if len(rows) > logRingSize {
			rows = rows[:logRingSize]
		}
		if t.Calls == 0 {
			t, entries = auditLogEntries(rows)
		} else {
			// The ring holds call rows only; MCP decisions write straight to
			// audit.jsonl. Merge those so one LOGS sheet shows both transports.
			mcp := make([]auditRow, 0, len(rows))
			for _, row := range rows {
				if row.Event != "call" {
					mcp = append(mcp, row)
				}
			}
			_, extra := auditLogEntries(mcp)
			entries = append(entries, extra...)
		}
		// Each source is newest-first; the merged list must be too, or the sheet
		// shows MCP rows after every in-memory call regardless of their time.
		sort.SliceStable(entries, func(i, j int) bool { return entries[i].TS > entries[j].TS })
	}
	msg, msgMs := "", 0
	if r != nil {
		msg = r.URL.Query().Get("msg")
		msgMs = uiMsgMs(r)
	}
	renderPage(w, uiPage{Title: "Logs", LogsSheetMode: true, Log: t, Logs: entries, Msg: msg, MsgMs: msgMs})
}
