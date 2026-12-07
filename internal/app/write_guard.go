package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// writeGuard closes two holes the registry gate cannot see: a write to a path
// this session never touched, and one identical call repeated without limit.
// A non-write call with unparsable arguments fails open, like every other
// guard here; a write with no readable target path fails closed (check).
// shortcut: tool-name verbs, not per-server schemas; upgrade when a client
// ships tools/list input schemas worth parsing.
const (
	guardRepeatLimit     = 8
	guardMaxPaths        = 1024
	directoryWritePrefix = "\x00directory-destination:"
)

var writeVerbs = []string{
	"write", "edit", "create", "patch", "append",
	"delete", "remove", "move", "rename", "mkdir", "rm", "mv",
	"update", "put", "insert", "set", "save", "replace",
}

var pathArgs = []string{
	"path", "file_path", "filePath", "filepath", "file",
	"filename", "target", "source", "dest", "destination",
	"new_path", "old_path", "from", "to",
}

type writeGuard struct {
	mu    sync.Mutex
	paths map[string]struct{}
	seen  map[string]int
}

func newWriteGuard() *writeGuard {
	return &writeGuard{paths: map[string]struct{}{}, seen: map[string]int{}}
}

// toolArgs returns the arguments object of a tools/call frame, or nil.
func toolArgs(params json.RawMessage) json.RawMessage {
	var p struct {
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.Arguments) == 0 {
		return nil
	}
	return p.Arguments
}

// rawPath trims and expands ~ without cleaning, so a later `..` still applies
// to the directory a symlink named rather than to its lexical spelling.
func rawPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		if p == "~" {
			return home
		}
		return home + p[1:]
	}
	return p
}

func normalizedPath(p string) string {
	p = rawPath(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

// samePath licenses a write only when it names the exact path the read touched.
// Both sides resolve against the process CWD, as real tools do: an absolute
// read cannot license a bare write to a same-named file in the read's directory.
// Lexical equality keeps symlink, case and Unicode aliases from passing on
// canonical resolution alone; canonicalPath then walks symlinks component by
// component so `link/../file` cannot be cleaned into a different OS target.
func samePath(a, b string) bool {
	left := normalizedPath(a)
	right := normalizedPath(b)
	if left == "" || right == "" {
		return false
	}
	leftAbs, err := filepath.Abs(left)
	if err != nil {
		return false
	}
	rightAbs, err := filepath.Abs(right)
	if err != nil {
		return false
	}
	if leftAbs != rightAbs {
		return false
	}
	leftCanon := canonicalPath(a)
	rightCanon := canonicalPath(b)
	return leftCanon != "" && rightCanon != "" && leftCanon == rightCanon
}

// canonicalPath resolves symlinks one component at a time. Cleaning the whole
// path first would turn `/tmp/../private/tmp/x` into `/private/tmp/x` before
// seeing that /tmp is a symlink; the OS instead reaches a different file.
func canonicalPath(p string) string {
	p = rawPath(p)
	if p == "" {
		return ""
	}
	abs, err := absoluteRawPath(p)
	if err != nil {
		return ""
	}
	vol := filepath.VolumeName(abs)
	root := vol + string(filepath.Separator)
	if vol == "" {
		root = string(filepath.Separator)
	}
	cur := root
	rest := strings.TrimPrefix(abs, root)
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == filepath.Separator }) {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		if resolved, err := filepath.EvalSymlinks(next); err == nil {
			cur = filepath.Clean(resolved)
		} else {
			cur = next
		}
	}
	return filepath.Clean(cur)
}

func absoluteRawPath(p string) (string, error) {
	if filepath.IsAbs(p) {
		return p, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if cwd == "" || strings.HasSuffix(cwd, string(filepath.Separator)) {
		return cwd + p, nil
	}
	return cwd + string(filepath.Separator) + p, nil
}

// check returns a block reason for a write to an unseen path or a runaway
// repeat. Every non-write call just records the paths it named.
func (g *writeGuard) check(tool string, args json.RawMessage) (string, bool) {
	sum := sha256.Sum256(append([]byte(tool+"\x00"), args...))
	key := hex.EncodeToString(sum[:])

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.paths, g.seen = map[string]struct{}{}, map[string]int{}
	}
	paths, writes := writePathsForTool(tool, args)
	if !writes {
		// Only a real read licenses a later write. Tool names with path-like
		// arguments but no read verb are not observations of the file.
		if isReadTool(tool) {
			for _, path := range paths {
				if len(g.paths) >= guardMaxPaths {
					break
				}
				g.paths[path] = struct{}{}
			}
		}
		return "", false
	}
	if len(paths) == 0 {
		// A write whose target cannot be read is not provably new: block it
		// instead of waving it through.
		return "write with no readable path: name the target path, or state why the path cannot be read", true
	}
	// Only writes carry the runaway-repeat guard: repeating a read is normal.
	// The seen map is capped like paths, so distinct blocked writes never grow
	// it without bound; a key already present keeps counting past the cap.
	if n, ok := g.seen[key]; ok {
		n++
		if n > guardRepeatLimit {
			// Reset so the next attempt is judged on its own, not locked out.
			delete(g.seen, key)
			return "repeated identical call " + strconv.Itoa(guardRepeatLimit) +
				" times: change the arguments or say why it must repeat", true
		}
		g.seen[key] = n
	} else if len(g.seen) < guardMaxPaths {
		g.seen[key] = 1
	}
	// Judge every path the call names: a rename whose dest was never read must
	// block even if its source was.
	for _, path := range paths {
		if dir, found := strings.CutPrefix(path, directoryWritePrefix); found {
			return "write to a path this session never touched under directory " + dir +
				": read the exact child or state why it is new", true
		}
		touched := false
		for seen := range g.paths {
			if samePath(seen, path) {
				touched = true
				break
			}
		}
		if !touched {
			return "write to a path this session never touched: " + path +
				": read it first, or state why it is new", true
		}
	}
	return "", false
}

// guardReasonCode is the short code the audit log can hold; the full text
// stays in the -32001 message.
func guardReasonCode(reason string) string {
	switch {
	case strings.HasPrefix(reason, "write to a path"):
		return "unread-write"
	case strings.HasPrefix(reason, "write with no readable path"):
		return "unread-path"
	case strings.HasPrefix(reason, "repeated identical"):
		return "repeat"
	}
	return "guard"
}

// Keep every string argument in the diff precheck: an unrecognised key that
// looks like a body must not ride past the scan because only the first known
// key was picked. Unknown string metadata is refused rather than guessed.
var baseContentArgs = []string{"content", "new_content", "newContent", "text", "data", "patch", "diff", "body", "new_string", "contents", "file_text"}
var editorContentArgs = []string{"new_text"}
var contentArgs = append(append([]string{}, baseContentArgs...), editorContentArgs...)

// writeMetaArgs are the non-body string keys a write tool may carry. Anything
// else is an unrecognised body and fails closed when no known body exists.
var writeMetaArgs = []string{"mode", "encoding", "description", "reason", "explanation", "format"}

// commandBodyArgs are the text payloads of command runners, not file bodies.
// They must not turn an ordinary command into a write just because it has a
// command string; shell redirects are judged separately from the command text.
var commandBodyArgs = []string{"command", "cmd", "command_line", "script", "text", "code", "args", "input"}

// ambiguousWriteArgs is the tool-agnostic wrapper; callers that know the tool
// should use ambiguousWriteArgsForTool so non-write commands keep their args.
func ambiguousWriteArgs(args json.RawMessage) bool {
	return ambiguousWriteArgsForTool("write_file", args)
}

// ambiguousWriteArgs flags calls whose body or target is not unique. The diff
// precheck uses one path/body pair; picking the first of several would let a
// second body or target escape the scan.
func ambiguousWriteArgsForTool(tool string, args json.RawMessage) bool {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return false
	}
	pathSet := make(map[string]bool, len(pathArgs))
	for _, k := range pathArgs {
		pathSet[k] = true
	}
	known := make(map[string]bool, len(baseContentArgs)+len(editorContentArgs))
	for _, k := range baseContentArgs {
		known[k] = true
	}
	if isEditorTool(tool) {
		for _, k := range editorContentArgs {
			known[k] = true
		}
	}
	meta := make(map[string]bool, len(writeMetaArgs)+len(commandBodyArgs))
	for _, k := range writeMetaArgs {
		meta[k] = true
	}
	// Command bodies are metadata only for command runners. On an editor tool,
	// "text"/"new_text" are file bodies and must reach the diff precheck.
	if isCommandTool(tool) {
		for _, k := range commandBodyArgs {
			meta[k] = true
		}
	}
	bodies, unknown := 0, 0
	writePaths, _ := writePathsForTool(tool, args)
	write := isWriteTool(tool) || len(writePaths) > 0 || (!isCommandTool(tool) && hasWriteBodyForTool(tool, args))
	for k, v := range m {
		s, ok := v.(string)
		if !ok || pathSet[k] || meta[k] {
			continue
		}
		// An empty unknown string is still an unrecognised body candidate:
		// {"new_text":""} must not slip past the wipe precheck.
		if known[k] {
			bodies++
		} else if s != "" || write {
			unknown++
		}
	}
	if bodies == 0 {
		// A write tool with no known body must not slip an unrecognised string
		// (e.g. new_text) past the diff/wipe precheck. Ordinary command args
		// stay free; path aliases are judged by writeGuard.check instead.
		return write && unknown > 0
	}
	if unknown > 0 || bodies > 1 {
		return true
	}
	seen := map[string]bool{}
	for _, p := range argumentPaths(args) {
		if seen[p] {
			continue
		}
		seen[p] = true
		if len(seen) > 1 {
			return true
		}
	}
	return false
}

// writeContent returns the new file body a write tool carries, if any, so the
// diff security precheck can scan exactly the text that would be written.
func writeContent(args json.RawMessage) (string, bool) {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return "", false
	}
	for _, k := range contentArgs {
		if v, ok := m[k].(string); ok {
			return v, true
		}
	}
	return "", false
}

// argumentPath returns the first path-valued argument, for callers that need a
// single target (e.g. the diff precheck).
func argumentPath(args json.RawMessage) string {
	paths := argumentPaths(args)
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// argumentPaths returns every path-valued argument in pathArgs order, so a call
// that names several targets (a rename's source and dest) has each one judged
// rather than only the first.
func argumentPaths(args json.RawMessage) []string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return nil
	}
	var out []string
	for _, k := range pathArgs {
		if v, ok := m[k].(string); ok && v != "" {
			out = append(out, normalizedPath(v))
		}
	}
	return out
}

// writePathsForTool returns the paths a call actually writes. A write verb is
// explicit, a shell redirect is structural, and an editor with no write verb
// still writes when it carries a body. Path recording alone is not a write.
func writePathsForTool(tool string, args json.RawMessage) ([]string, bool) {
	paths := argumentPaths(args)
	if isWriteTool(tool) {
		return paths, true
	}
	if isCommandTool(tool) {
		writes, ok := shellWrites(tool, args)
		if !ok {
			return nil, true
		}
		if len(writes) > 0 {
			return writes, true
		}
		return nil, false
	}
	if len(paths) > 0 && hasWriteBodyForTool(tool, args) {
		return paths, true
	}
	return paths, false
}

func hasWriteBodyForTool(tool string, args json.RawMessage) bool {
	if isReadTool(tool) {
		return false
	}
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return false
	}
	pathSet := make(map[string]bool, len(pathArgs))
	for _, k := range pathArgs {
		pathSet[k] = true
	}
	metaSet := make(map[string]bool, len(writeMetaArgs))
	for _, k := range writeMetaArgs {
		metaSet[k] = true
	}
	if isCommandTool(tool) {
		for _, k := range commandBodyArgs {
			metaSet[k] = true
		}
	}
	for k, v := range m {
		if _, ok := v.(string); !ok || pathSet[k] || metaSet[k] {
			continue
		}
		return true
	}
	return false
}

// shellWrites reads the command bodies of shell/runner tools. Redirects and
// destination arguments are writes even when the tool name has no write verb.
// A malformed quote fails closed: the caller sees writes=true with no path.
func shellWrites(tool string, args json.RawMessage) ([]string, bool) {
	if !isCommandTool(tool) {
		return nil, true
	}
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return nil, true
	}
	var out []string
	for _, k := range commandBodyArgs {
		switch v := m[k].(type) {
		case string:
			targets, ok := shellWriteTargets(v)
			if !ok {
				return nil, false
			}
			out = append(out, targets...)
		case []any:
			parts := make([]string, 0, len(v))
			for _, item := range v {
				body, ok := item.(string)
				if !ok || body == "" {
					continue
				}
				parts = append(parts, body)
				targets, ok := shellWriteTargets(body)
				if !ok {
					return nil, false
				}
				out = append(out, targets...)
			}
			if len(parts) > 1 {
				targets, ok := shellWriteTargets(strings.Join(parts, " "))
				if !ok {
					return nil, false
				}
				out = append(out, targets...)
			}
		}
	}
	return out, true
}

func shellWriteTargets(body string) ([]string, bool) {
	redirects, ok := redirectTargetsChecked(body)
	if !ok {
		return nil, false
	}
	out := append([]string{}, redirects...)
	out = append(out, commandWriteTargets(body)...)
	nested, ok := embeddedWriteTargets(body)
	if !ok {
		return nil, false
	}
	out = append(out, nested...)
	if inlineCodeRunnerWrites(body) {
		return nil, false
	}
	return out, true
}

// inlineCodeRunnerWrites fails closed on interpreters given inline code. The
// code can open any path without a redirect or destination argument, so the
// guard cannot prove which paths are written.
func inlineCodeRunnerWrites(body string) bool {
	words := shellWords(body)
	for i := 0; i < len(words); i++ {
		if words[i].text == "" {
			continue
		}
		switch filepath.Base(words[i].text) {
		case "python", "python3", "node", "ruby", "perl", "php", "lua":
			for j := i + 1; j < len(words) && !words[j].sep; j++ {
				if words[j].text == "-c" || words[j].text == "-e" {
					return true
				}
			}
		}
	}
	return false
}

// embeddedWriteTargets inspects quoted operands passed to sh -c, eval and
// friends. The outer command can write through a nested shell even when the
// outer body has no redirect of its own. shellWords has already removed the
// outer quotes, so every operand is inspected rather than only those that
// still carry a quote character: stripping an operand's own quotes would
// unbalance a nested quoted redirect target.
func embeddedWriteTargets(body string) ([]string, bool) {
	var out []string
	words := shellWords(body)
	for _, w := range words {
		if w.text == "" || w.sep || isShellOperator(w.text) {
			continue
		}
		inner := w.text
		if inner == "" || inner == body {
			continue
		}
		redirects, ok := redirectTargetsChecked(inner)
		if !ok {
			return nil, false
		}
		out = append(out, redirects...)
		out = append(out, commandWriteTargets(inner)...)
		nested, ok := embeddedWriteTargets(inner)
		if !ok {
			return nil, false
		}
		out = append(out, nested...)
	}
	return out, true
}

func isShellOperator(word string) bool {
	switch word {
	case ">", ">>", ">|", "<", "<<", "&&", "||", ";":
		return true
	}
	return false
}

// redirectTargets is the test-facing form. shellWrites carries the strictness
// flag that lets an ambiguous quote fail closed.
func redirectTargets(cmd string) []string {
	out, _ := redirectTargetsChecked(cmd)
	return out
}

// redirectTargetsChecked scans unquoted redirect operators and reads their
// targets as shell words. A `>` inside quotes is data, and a target with an
// unbalanced quote is not guessed at.
func redirectTargetsChecked(cmd string) ([]string, bool) {
	var out []string
	single, double, escaped := false, false, false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && !single {
			escaped = true
			continue
		}
		if c == '\'' && !double {
			single = !single
			continue
		}
		if c == '"' && !single {
			double = !double
			continue
		}
		if single || double || c != '>' || (i > 0 && cmd[i-1] == '>') {
			continue
		}
		j := i + 1
		if j < len(cmd) && cmd[j] == '>' {
			j++
		}
		// >| is the noclobber override; it still names a file to write.
		if j < len(cmd) && cmd[j] == '|' {
			j++
		}
		for j < len(cmd) && (cmd[j] == ' ' || cmd[j] == '\t') {
			j++
		}
		if j >= len(cmd) {
			return nil, false
		}
		if cmd[j] == '&' {
			// 2>&1 and >&- move or close a descriptor, not a file.
			if j+1 < len(cmd) && (cmd[j+1] >= '0' && cmd[j+1] <= '9' || cmd[j+1] == '-') {
				i = j
				continue
			}
			j++
			for j < len(cmd) && (cmd[j] == ' ' || cmd[j] == '\t') {
				j++
			}
		}
		if j >= len(cmd) || strings.ContainsRune("|;)", rune(cmd[j])) {
			return nil, false
		}
		target, end, ok := redirectWord(cmd, j)
		if !ok {
			return nil, false
		}
		if p := normalizedPath(target); p != "" {
			out = append(out, p)
		}
		i = end - 1
	}
	return out, !single && !double && !escaped
}

// redirectWord reads one shell word, accepting only balanced quotes. An
// unmatched quote or an escape with nothing after it is ambiguous, so the
// caller refuses the whole command instead of guessing a target.
func redirectWord(cmd string, start int) (string, int, bool) {
	if cmd[start] == '\'' || cmd[start] == '"' {
		q := cmd[start]
		var b strings.Builder
		for j := start + 1; j < len(cmd); j++ {
			c := cmd[j]
			if c == '\\' && q == '"' {
				if j+1 >= len(cmd) {
					return "", 0, false
				}
				j++
				b.WriteByte(cmd[j])
				continue
			}
			if c == q {
				j++
				if j < len(cmd) && !strings.ContainsRune(" \t\n\r;|&>", rune(cmd[j])) {
					return "", 0, false
				}
				return b.String(), j, true
			}
			b.WriteByte(c)
		}
		return "", 0, false
	}
	var b strings.Builder
	j := start
	for j < len(cmd) && !strings.ContainsRune(" \t\n\r;|&>", rune(cmd[j])) {
		c := cmd[j]
		if c == '\'' || c == '"' || c == '\\' {
			return "", 0, false
		}
		b.WriteByte(c)
		j++
	}
	return b.String(), j, true
}

// commandDestinationPath marks a copy/move/install target that is an existing
// directory. Reading that directory cannot name the child the command creates,
// so the marker is refused unconditionally by check.
func commandDestinationPath(raw string) string {
	p := rawPath(raw)
	if p == "" {
		return ""
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		return directoryWritePrefix + p
	}
	return p
}

// commandName walks wrappers (sudo/env/nice/time) and their options so a
// writer hidden behind an assignment or an option value is still judged.
func commandName(words []shellWord, at int) (string, int) {
	name := filepath.Base(words[at].text)
	for name == "sudo" || name == "env" || name == "command" || name == "nice" || name == "time" {
		at++
		for at < len(words) {
			text := words[at].text
			if text == "" || words[at].sep {
				break
			}
			if name == "env" && strings.Contains(text, "=") {
				at++
				continue
			}
			if !strings.HasPrefix(text, "-") {
				break
			}
			option := text
			eq := strings.IndexByte(text, '=')
			if eq >= 0 {
				option = text[:eq]
			}
			if wrapperValueOption(name, option) && eq < 0 && at+1 < len(words) && !words[at+1].sep {
				at += 2
				continue
			}
			at++
		}
		if at >= len(words) || words[at].text == "" || words[at].sep {
			return "", at
		}
		name = filepath.Base(words[at].text)
	}
	return name, at
}

func wrapperValueOption(wrapper, option string) bool {
	switch wrapper {
	case "sudo":
		switch option {
		case "-u", "-g", "-C", "-p", "-r", "-t", "-T", "-P", "-D", "--user", "--group", "--close-from", "--prompt", "--chdir", "--chroot":
			return true
		}
	case "env":
		return option == "-u" || option == "-S" || option == "--unset" || option == "--split-string"
	case "nice":
		return option == "-n" || option == "--adjustment"
	}
	return false
}

// commandWriteTargets names files written by shell commands that carry no
// redirect. Only destinations are judged: a copy source is a read, not a write.
func commandWriteTargets(cmd string) []string {
	words := shellWords(cmd)
	var out []string
	for i := 0; i < len(words); i++ {
		if !words[i].sep || words[i].text == "" {
			continue
		}
		name, at := commandName(words, i)
		if at >= len(words) || words[at].text == "" {
			continue
		}
		i = at
		end := i + 1
		for end < len(words) && !words[end].sep {
			end++
		}
		args := words[i+1 : end]
		switch name {
		case "tee", "touch":
			for _, w := range args {
				if w.text == "" || strings.HasPrefix(w.text, "-") {
					continue
				}
				if p := rawPath(w.text); p != "" {
					out = append(out, p)
				}
			}
		case "cp", "mv", "install", "truncate", "shred":
			var dirs []string
			rest := args
			if name == "cp" || name == "mv" || name == "install" {
				dirs, rest = splitTargetDirectory(args)
			}
			if len(dirs) > 0 {
				for _, dir := range dirs {
					if p := commandDestinationPath(dir); p != "" {
						out = append(out, p)
					}
				}
				break
			}
			last := ""
			for _, w := range rest {
				if w.text == "" || strings.HasPrefix(w.text, "-") {
					continue
				}
				last = w.text
			}
			if name == "cp" || name == "mv" || name == "install" {
				if p := commandDestinationPath(last); p != "" {
					out = append(out, p)
				}
			} else if p := rawPath(last); p != "" {
				out = append(out, p)
			}
		case "dd":
			for _, w := range args {
				if strings.HasPrefix(w.text, "of=") {
					if p := rawPath(strings.TrimPrefix(w.text, "of=")); p != "" {
						out = append(out, p)
					}
				}
			}
		}
	}
	return out
}

// splitTargetDirectory separates cp/mv/install's explicit destination option
// from the source operands, so the source is not mistaken for the write target.
func splitTargetDirectory(args []shellWord) ([]string, []shellWord) {
	var dirs []string
	var rest []shellWord
	for i := 0; i < len(args); i++ {
		text := args[i].text
		if text == "" {
			continue
		}
		switch {
		case text == "-t" || text == "--target-directory":
			if i+1 < len(args) {
				if p := rawPath(args[i+1].text); p != "" {
					dirs = append(dirs, p)
				}
				i++
			}
		case strings.HasPrefix(text, "--target-directory="):
			if p := rawPath(strings.TrimPrefix(text, "--target-directory=")); p != "" {
				dirs = append(dirs, p)
			}
		case strings.HasPrefix(text, "-t="):
			if p := rawPath(strings.TrimPrefix(text, "-t=")); p != "" {
				dirs = append(dirs, p)
			}
		case strings.HasPrefix(text, "-t") && len(text) > 2:
			if p := rawPath(text[2:]); p != "" {
				dirs = append(dirs, p)
			}
		default:
			rest = append(rest, args[i])
		}
	}
	return dirs, rest
}

type shellWord struct {
	text string
	sep  bool
}

// shellWords splits a command body on unquoted whitespace and shell
// separators. `sep` marks the first word of each command, so an argument that
// merely spells "tee" is not mistaken for the command itself.
func shellWords(cmd string) []shellWord {
	var out []shellWord
	var b strings.Builder
	single, double, escaped := false, false, false
	sep := true
	flush := func() {
		if b.Len() > 0 {
			out = append(out, shellWord{text: b.String(), sep: sep})
			b.Reset()
		}
		sep = false
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if escaped {
			b.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && !single {
			escaped = true
			continue
		}
		if c == '\'' && !double {
			single = !single
			continue
		}
		if c == '"' && !single {
			double = !double
			continue
		}
		if !single && !double {
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				flush()
				continue
			}
			if c == ';' || c == '|' || c == '&' {
				flush()
				sep = true
				if i+1 < len(cmd) && cmd[i+1] == c {
					i++
				}
				continue
			}
		}
		b.WriteByte(c)
	}
	flush()
	return out
}

// toolSegments splits snake/kebab and camelCase before lowercasing, so
// "write_file"/"writeFile" both yield "write" while "confirm_plan" (which holds
// "rm") yields "confirm"+"plan" only.
func toolSegments(tool string) []string {
	var b strings.Builder
	runes := []rune(tool)
	for i, r := range runes {
		if i > 0 && r >= 'A' && r <= 'Z' &&
			((runes[i-1] >= 'a' && runes[i-1] <= 'z') || (runes[i-1] >= '0' && runes[i-1] <= '9')) {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return strings.FieldsFunc(strings.ToLower(b.String()), func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
}

func isWriteTool(tool string) bool {
	for _, seg := range toolSegments(tool) {
		for _, v := range writeVerbs {
			if seg == v {
				return true
			}
		}
	}
	return false
}

// readVerbs name the tools whose path arguments are observations of a file.
// A tool with no read verb cannot license a write merely by naming a path.
var readVerbs = []string{
	"read", "get", "grep", "search", "list", "view", "inspect", "stat", "cat",
	"status",
}

func isReadTool(tool string) bool {
	if isWriteTool(tool) || isCommandTool(tool) || isEditorTool(tool) {
		return false
	}
	for _, seg := range toolSegments(tool) {
		for _, v := range readVerbs {
			if seg == v {
				return true
			}
		}
	}
	return false
}

// commandVerbs name the tools that run a shell command, so the destructive-arg
// scan only judges those and not an ordinary write whose body mentions "rm".
// A false positive here only adds a regex scan, so the list errs wide: the
// language and shell runners a client can name are included, since a tool that
// executes text can delete files as easily as bash can.
var commandVerbs = []string{
	"run", "command", "bash", "shell", "exec", "terminal", "sh", "cmd",
	"execute", "script", "python", "node", "deno", "zsh", "fish", "pwsh", "powershell",
}

func isEditorTool(tool string) bool {
	for _, seg := range toolSegments(tool) {
		if seg == "editor" {
			return true
		}
	}
	return false
}

func isCommandTool(tool string) bool {
	for _, seg := range toolSegments(tool) {
		for _, v := range commandVerbs {
			if seg == v {
				return true
			}
		}
	}
	return false
}
