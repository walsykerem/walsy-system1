package app

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// diffVerdict is the local precheck over a proposed write. Refuse is final for
// this call: the caller turns Code into a reason-code and Steer into the next
// action, never a model call. A clean diff is Refuse=false with empty fields.
type diffVerdict struct {
	Refuse bool
	Code   string
	Steer  string
}

// diffDeleteLines is the pure-deletion size that gets a second look. A diff
// that only removes lines is the shape of an accidental wipe, not a fix.
const diffDeleteLines = 20

var diffSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN[ A-Z]*PRIVATE KEY-----`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), // JWT bearer token
	regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{12,}`),                   // prefixed client secret / key
}

// diffEnvRef matches a value that IS an environment reference, so a hash that
// merely starts with "$" is still refused.
var diffEnvRef = regexp.MustCompile(`^\$(?:\{[^}]*\}|[A-Z_][A-Z0-9_]*)$`)

// diffSecretAssign matches a credential key assigned a quoted or bare literal.
// An auth scheme prefix (Bearer/Basic/...) is skipped so the literal after it
// is judged, not the short scheme word.
var diffSecretAssign = regexp.MustCompile(`(?i)\\?["']?\b(password|passwd|pwd|secret|api[_-]?key|secret[_-]?key|access[_-]?token|auth[_-]?token|client[_-]?secret|private[_-]?key|proxy[_-]?authorization|authorization|set[_-]?cookie|cookie|token|aws_secret_access_key|aws_access_key_id)\b\\?["']?\s*[:=]\s*(?:(?:bearer|basic|token|digest|negotiate)\s+)?("([^"]*)"|'([^']*)'|([^\s,;#]{6,}))`)

// destructiveCommand shapes a shell command that removes or overwrites data
// wholesale, where there is no file body to diff. The leading class includes a
// quote or backtick, because raw arguments and shell substitution wrap the command in one.
// shortcut: long-option and path-prefixed forms of rm/truncate are matched;
// other wholesale deleters (find -delete, git clean, redirect-to-empty) are
// not. Upgrade when a client ships tools/list schemas that name a shell, so the
// scan can be wider.
var destructiveCommand = regexp.MustCompile("(?i)(^|[\\s;&|(\"'\\x60])(?:\\S*/)?(rm\\s+[^|;&\\n]*(?:-[firvdR]*[rfR][firvdR]*\\b|--[a-z-]*(?:recursive|force))|mkfs(\\.[a-z0-9]+)?\\b|dd\\s+[^|;]*\\bof=|shred\\b|truncate\\s+(-s\\s*|--size[=\\s]*)?0\\b)")

// diffSecurityCheck is the write gate's security precheck: it scans only the
// lines the write ADDS, so a file that already carries a secret does not block
// every later edit. It also refuses an emptying write and a pure deletion.
// Pure: no I/O, no network, no model, no globals written.
// shortcut: line-multiset diff, not an LCS; a reordered line counts as added,
// which is the safe direction. Upgrade when reorder-only edits start refusing.
func diffSecurityCheck(path, oldContent, newContent string) diffVerdict {
	added, removed := diffLines(oldContent, newContent)
	for _, line := range added {
		if kind := diffSecretKind(line); kind != "" {
			return diffVerdict{Refuse: true, Code: "diff-secret", Steer: diffSteer("diff-secret", kind)}
		}
	}
	if strings.TrimSpace(newContent) == "" && strings.TrimSpace(oldContent) != "" {
		return diffVerdict{Refuse: true, Code: "diff-wipe", Steer: diffSteer("diff-wipe", path)}
	}
	if len(added) == 0 && len(removed) >= diffDeleteLines {
		return diffVerdict{Refuse: true, Code: "diff-destructive", Steer: diffSteer("diff-destructive", path)}
	}
	return diffVerdict{}
}

// oldContentOnDisk lets the diff gate judge a wipe or a pure deletion against
// what the file really holds. A read error or an oversized file falls back to
// empty, which only loses the wipe/destructive arms, never the secret arm.
// shortcut: 4 MiB cap, raise when larger files need wipe detection.
func oldContentOnDisk(path string) string {
	return oldContentOnDiskRead(path, readBoundedRegular)
}

// diffSecurityRecheck resolves the current path again immediately before relay.
func diffSecurityRecheck(path, body string) diffVerdict {
	return diffSecurityCheck(path, oldContentOnDisk(path), body)
}

func readBoundedRegular(f *os.File, max int) ([]byte, error) {
	return io.ReadAll(io.LimitReader(f, int64(max+1)))
}

// oldContentOnDiskRead injects the read so the timeout cleanup path is testable
// without a slow filesystem. On timeout the caller closes the shared file.
func oldContentOnDiskRead(path string, read func(*os.File, int) ([]byte, error)) string {
	if path == "" {
		return ""
	}
	st, err := os.Lstat(path)
	if err != nil {
		return ""
	}
	if st.Mode()&os.ModeSymlink != 0 {
		// A write through a symlink still edits the target. Resolve it so the
		// wipe/deletion guards see the real old bytes; O_NOFOLLOW below pins
		// the resolved target.
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		st, err = os.Lstat(path)
		if err != nil {
			return ""
		}
	}
	if !st.Mode().IsRegular() {
		return ""
	}
	const max = 4 << 20
	// A slow device can block even the first read after fstat accepts it. Bound
	// the whole open/stat/read, or a write call waits before the gate can answer.
	type result struct {
		b   []byte
		err error
	}
	ch := make(chan result, 1)
	var mu sync.Mutex
	var openFile *os.File
	closed := false
	go func() {
		// The path comes from tool arguments and can be a FIFO or a device.
		// O_NONBLOCK keeps the open from stalling, O_NOFOLLOW pins the symlink
		// target, and fstat rejects every non-regular target.
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			ch <- result{err: err}
			return
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			_ = f.Close()
			return
		}
		openFile = f
		mu.Unlock()
		defer func() {
			mu.Lock()
			if openFile == f {
				openFile = nil
			}
			mu.Unlock()
			_ = f.Close()
		}()
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			ch <- result{err: err}
			return
		}
		b, err := read(f, max)
		ch <- result{b: b, err: err}
	}()
	select {
	case r := <-ch:
		if r.err != nil || len(r.b) > max {
			return ""
		}
		return string(r.b)
	case <-time.After(2 * time.Second):
		// Slow or pathological file: lose the wipe/deletion arms, never the
		// secret arm, rather than hold the tool call hostage.
		mu.Lock()
		closed = true
		if openFile != nil {
			_ = openFile.Close()
		}
		mu.Unlock()
		// shortcut: Close may not wake a kernel-blocked regular-file read;
		// upgrade with a cancellable descriptor if FUSE/NFS paths appear.
		return ""
	}
}

// argsSecretCheck covers a call that carries no file body to diff: a shell
// redirect, or a tool whose body key is not one of the five known ones. It
// scans the raw arguments, which is the secure direction: a credential shape
// anywhere in a tool call is refused rather than assumed harmless.
// shortcut: shape scan over the argument text, not a parse of every schema;
// upgrade when a tool legitimately needs to pass a key to a secret store.
func argsSecretCheck(args json.RawMessage) diffVerdict {
	if kind := diffSecretKind(argText(args)); kind != "" {
		return diffVerdict{Refuse: true, Code: "diff-secret", Steer: diffSteer("diff-secret", kind)}
	}
	return diffVerdict{}
}

// argText is the argument text the shape scans read. The raw bytes come first
// and are always scanned. A client may also send the same credential (or "rm")
// escaped, so the raw JSON holds no literal shape while the tool receives the
// decoded value: that form is scanned too, only when an escape is present,
// so the common call stays one scan.
// shortcut: only whole-string escapes/arrays are re-decoded; a credential
// assembled from JSON pieces beyond that (e.g. two concatenated fields) is out
// of scan scope.
func argText(args json.RawMessage) string {
	raw := string(args)
	// An array-shaped command also needs the decoded pass: it carries no
	// whitespace between its words, so "rm -rf" never appears in the raw bytes.
	// Any backslash re-decodes: "\t" and "\f" are shell whitespace that the raw
	// bytes spell as two inert characters, which hid a destructive argv.
	if !strings.Contains(raw, `\`) && !strings.Contains(raw, `[`) {
		return raw
	}
	var v any
	if json.Unmarshal(args, &v) != nil {
		return raw
	}
	dec, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return raw + "\n" + string(dec) + "\n" + flattenArgStrings(v)
}

// flattenArgStrings joins the string values of decoded arguments so an
// array-shaped command ("rm","-rf","/") reaches the shape scans as one command
// line. Array words join with a space, which is what a shell would see. Map
// entries join with a newline and keys are sorted, so the text is deterministic
// and two unrelated fields cannot fuse into one command: the destructive
// argument tail stops at a newline.
func flattenArgStrings(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, flattenArgStrings(e))
		}
		return strings.Join(parts, " ")
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+" "+flattenArgStrings(x[k]))
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// argsDestructiveCheck refuses a shell command that deletes or overwrites data
// wholesale. It only judges command tools, so an ordinary write whose body
// mentions "rm" is not refused.
func argsDestructiveCheck(tool string, args json.RawMessage) diffVerdict {
	if isCommandTool(tool) && destructiveCommand.MatchString(argText(args)) {
		return diffVerdict{Refuse: true, Code: "diff-dangerous-command", Steer: diffSteer("diff-dangerous-command", "")}
	}
	return diffVerdict{}
}

// argsGuardCheck is the argument-level precheck for a call that carries no file
// body to diff: a credential shape anywhere, or a destructive shell command.
func argsGuardCheck(tool string, args json.RawMessage) diffVerdict {
	if v := argsSecretCheck(args); v.Refuse {
		return v
	}
	return argsDestructiveCheck(tool, args)
}

// diffSecretKind names what refused, without echoing the secret itself.
func diffSecretKind(line string) string {
	for _, re := range diffSecretPatterns {
		if re.MatchString(line) {
			return "credential-shaped literal"
		}
	}
	// Every assignment on the line is judged: an env ref or placeholder in
	// the first one must not hide a literal secret in a later one.
	for _, m := range diffSecretAssign.FindAllStringSubmatch(line, -1) {
		val := m[3]
		if val == "" {
			val = m[4]
		}
		if val == "" {
			val = m[5]
		}
		if kind := literalSecretKind(m[1], val); kind != "" {
			return kind
		}
	}
	return ""
}

// placeholderValues are values that are placeholders in their entirety, not
// words that happen to appear inside a real credential.
var placeholderValues = map[string]bool{
	"your": true, "xxx": true, "changeme": true, "change-me": true,
	"placeholder": true, "redacted": true, "example": true, "dummy": true,
	"todo": true, "****": true,
}

// literalSecretKind reports a literal credential assignment. Env refs and
// placeholders are the correct pattern and pass.
func literalSecretKind(key, val string) string {
	v := strings.TrimSpace(val)
	if len(v) < 6 {
		return ""
	}
	lower := strings.ToLower(v)
	// Env refs are prefixes. A placeholder is skipped only when it IS the whole
	// value: a real secret containing "your"/"$"/"example" must not ride along.
	for _, p := range []string{"os.", "env.", "process.env", "{{", "<"} {
		if strings.HasPrefix(lower, p) {
			return ""
		}
	}
	// A leading $ alone is not an env ref: bcrypt ($2a$...), argon2 and random
	// literals start with one. Only ${...} and $UPPER_CASE are references.
	if diffEnvRef.MatchString(v) {
		return ""
	}
	if placeholderValues[lower] {
		return ""
	}
	// A literal credential value of 6+ chars is refused even when it is all
	// lowercase with no digits (the 15-char lowercase case). Env refs and
	// placeholders were already skipped above.
	return key + " assigned a literal value"
}

// diffLines returns the added and removed lines as multisets: duplicate lines
// are counted, so moving a duplicated line does not look like an addition.
func diffLines(oldContent, newContent string) (added, removed []string) {
	have := map[string]int{}
	for _, l := range strings.Split(oldContent, "\n") {
		have[strings.TrimSuffix(l, "\r")]++
	}
	for _, l := range strings.Split(newContent, "\n") {
		l = strings.TrimSuffix(l, "\r")
		if have[l] > 0 {
			have[l]--
			continue
		}
		added = append(added, l)
	}
	kept := map[string]int{}
	for _, l := range strings.Split(newContent, "\n") {
		kept[strings.TrimSuffix(l, "\r")]++
	}
	for _, l := range strings.Split(oldContent, "\n") {
		l = strings.TrimSuffix(l, "\r")
		if kept[l] > 0 {
			kept[l]--
			continue
		}
		removed = append(removed, l)
	}
	return added, removed
}

// diffSteer is the one concrete next action per refusal code.
func diffSteer(code, detail string) string {
	switch code {
	case "diff-secret":
		return "keep the secret in the environment or a key store and write a reference instead; the " + detail + " stays in local history."
	case "diff-wipe":
		return "this write empties " + detail + ": delete the file deliberately, or write the content it should hold."
	case "diff-destructive":
		return "this diff only removes lines from " + detail + ": confirm the deletion is intended, or split it into a smaller reviewed change."
	case "diff-dangerous-command":
		return "this command deletes or overwrites files wholesale: do it deliberately outside the relay, or narrow it to the exact paths and files you mean."
	}
	return ""
}
