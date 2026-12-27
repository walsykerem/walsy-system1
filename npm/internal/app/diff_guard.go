package app

import (
	"encoding/json"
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

// diffEnvRef matches a value that IS an environment reference, so a hash that
// merely starts with "$" is still refused.
var diffEnvRef = regexp.MustCompile(`^\$(?:\{[^}]*\}|[A-Z_][A-Z0-9_]*)$`)

// destructiveCommand shapes a shell command that removes or overwrites data
// wholesale, where there is no file body to diff. The leading class includes a
// quote or backtick, because raw arguments and shell substitution wrap the command in one.
// shortcut: long-option and path-prefixed forms of rm/truncate are matched,
// as are find -delete, git clean -f and git push --force; redirect-to-empty is
// not. Upgrade when a client ships tools/list schemas that name a shell, so the
// scan can be wider.
var destructiveCommand = regexp.MustCompile(`(?i)(^|[\s\x0b;&|("'\x60])(?:\S*/)?(rm[\s\x0b]+[^|;&\n]*(?:-[A-Za-z]*[rfR][A-Za-z]*\b|--(?:r|f)[a-z-]*)|\bmkfs(\.[a-z0-9]+)?\b|dd[\s\x0b]+[^|;]*\bof=|shred\b|truncate[\s\x0b]+[^|;&\n]*(?:(?:-[a-z]*s[\s\x0b]*|--s[a-z]*[=\s\x0b]*)[+\-<>/%\s\x0b]*(?:0+(?:[bBoO]0+)?(?:[kmgtpezyrqbBKMGTPEZYRQB][A-Za-z0-9]*)?|0+[xX]0+(?:[kmgtpzyrqKMGTPZYRQ][A-Za-z0-9]*)?)(?:$|[^A-Za-z0-9])|(?:-[a-z]*r[\s\x0b]*|--r[a-z]*[=\s\x0b]*)(?:\S*/)?(?:null|zero)\b)|\bfind[\s\x0b]+[^|;&\n]*[\s\x0b]-delete\b|\bgit[\s\x0b]+(?:(?:-[Cc]|--git-dir|--work-tree)(?:=|[\s\x0b]+)\S+[\s\x0b]+)?clean[\s\x0b]+(?:[^|;&\n]*[\s\x0b])?(?:-[a-zA-Z]*f|--force\b)|\bgit[\s\x0b]+(?:(?:-[Cc]|--git-dir|--work-tree)(?:=|[\s\x0b]+)\S+[\s\x0b]+)?reset[\s\x0b]+[^|;&\n]*--hard\b|\bgit[\s\x0b]+(?:(?:-[Cc]|--git-dir|--work-tree)(?:=|[\s\x0b]+)\S+[\s\x0b]+)?stash[\s\x0b]+(?:[^|;&\n]*[\s\x0b])?(?:clear|drop)\b|\bgit[\s\x0b]+(?:(?:-[Cc]|--git-dir|--work-tree)(?:=|[\s\x0b]+)\S+[\s\x0b]+)?push[\s\x0b]+[^|;&\n]*(?:--force(?:-with-lease)?\b|(?:[^|;&\n]*[\s\x0b])?-[a-zA-Z]*f\b|(?:[^|;&\n]*[\s\x0b])?\+[A-Za-z0-9._/@^{}-]+(?::[A-Za-z0-9._/@^{}-]+)?))`)

// bareRmCommand catches plain rm at command position, where the rm arm above
// only covers explicit recursive or force spellings.
// Its shell-word walker lives at the end of this file.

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
		f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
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
	raw := argText(args)
	folded := strings.NewReplacer("\\\r\n", "", "\\\n", "", "\"", "", "'", "", "\\", "", ":", " ").Replace(foldAnsiCQuotes(raw))
	if isCommandTool(tool) && (destructiveCommand.MatchString(raw) || destructiveCommand.MatchString(folded) ||
		bareRmCommand(raw) || bareRmCommand(folded)) {
		return diffVerdict{Refuse: true, Code: "diff-dangerous-command", Steer: diffSteer("diff-dangerous-command", "")}
	}
	return diffVerdict{}
}

// foldAnsiCQuotes decodes bash $'...' escapes so a quoted size such as
// $'\x30' cannot hide a zero from the destructive-command scan.
func foldAnsiCQuotes(s string) string {
	if !strings.Contains(s, "$'") && !strings.Contains(s, "$\"") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '"' {
			b.WriteByte('"')
			i += 2
			continue
		}
		if s[i] != '$' || i+1 >= len(s) || s[i+1] != '\'' {
			b.WriteByte(s[i])
			i++
			continue
		}
		i += 2
		for i < len(s) && s[i] != '\'' {
			if s[i] != '\\' || i+1 >= len(s) {
				b.WriteByte(s[i])
				i++
				continue
			}
			i++
			esc := s[i]
			i++
			switch esc {
			case 'a':
				b.WriteByte('\a')
			case 'b':
				b.WriteByte('\b')
			case 'e', 'E':
				b.WriteByte(0x1b)
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'v':
				b.WriteByte('\v')
			case '\\', '\'', '"', '?':
				b.WriteByte(esc)
			case 'c':
				if i < len(s) {
					ch := s[i]
					i++
					if ch == '?' {
						b.WriteByte(0x7f)
					} else {
						b.WriteByte(ch & 0x1f)
					}
				} else {
					b.WriteByte('c')
				}
			case 'x', 'u', 'U':
				n := 2
				if esc == 'u' {
					n = 4
				} else if esc == 'U' {
					n = 8
				}
				v, k := uint64(0), 0
				for k < n && i < len(s) {
					d := ansiHex(s[i])
					if d < 0 {
						break
					}
					v = v*16 + uint64(d)
					i++
					k++
				}
				if k == 0 {
					b.WriteByte(esc)
				} else if esc == 'x' || v <= 0x7f {
					b.WriteByte(byte(v))
				} else {
					b.WriteRune(rune(v))
				}
			default:
				if esc >= '0' && esc <= '7' {
					v, k := int(esc-'0'), 1
					for k < 3 && i < len(s) && s[i] >= '0' && s[i] <= '7' {
						v = v*8 + int(s[i]-'0')
						i++
						k++
					}
					b.WriteByte(byte(v))
				} else {
					b.WriteByte(esc)
				}
			}
		}
		if i < len(s) {
			i++
		}
	}
	return b.String()
}

func ansiHex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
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
	for _, m := range diffSecretAssign.FindAllStringSubmatch(foldKey(line), -1) {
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

func bareRmCommand(cmd string) bool {
	words := shellWords(cmd)
	for i := 0; i < len(words); i++ {
		if !words[i].sep || words[i].text == "" {
			continue
		}
		if words[i].text == "case" && words[i].sep {
			j := i + 1
			for j < len(words) && words[j].text != "in" {
				j++
			}
			j++
			for j < len(words) && !words[j].sep {
				j++
			}
			i = j - 1
			continue
		}
		if shellControlKeywords.has(words[i].text) {
			if i+1 < len(words) {
				words[i+1].sep = true
			}
			continue
		}
		name, at, _, ok := commandName(words, i)
		if !ok {
			return true
		}
		if strings.EqualFold(name, "rm") {
			return true
		}
		if name == "xargs" && xargsRunsRm(words, at) {
			return true
		}
	}
	return false
}

// xargsRunsRm sees through the option values xargs takes before its command.
func xargsRunsRm(words []shellWord, at int) bool {
	for at < len(words) && !words[at].sep {
		t := words[at].text
		at++
		if t == "" {
			continue
		}
		if t == "--" {
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		if strings.HasPrefix(t, "--") {
			if !strings.Contains(t, "=") && xargsLongValueOpts.has(t) {
				at++
			}
			continue
		}
		for k := 1; k < len(t); k++ {
			if strings.ContainsRune("ILnPsEad", rune(t[k])) {
				if k == len(t)-1 {
					at++
				}
				break
			}
		}
	}
	if at >= len(words) {
		return false
	}
	name, _, _, ok := commandName(words, at)
	if !ok {
		return true
	}
	return strings.EqualFold(name, "rm")
}

var xargsLongValueOpts = stringKeySet("--arg-file", "--delimiter", "--eof", "--replace",
	"--max-lines", "--max-args", "--max-procs", "--max-chars")
