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
	guardRepeatLimit = 8
	guardMaxPaths    = 1024
)

var writeVerbs = []string{
	"write", "edit", "create", "patch", "append",
	"delete", "remove", "move", "rename", "mkdir", "rm", "mv",
	"update", "put", "insert", "set", "save", "replace",
}

var pathArgs = []string{
	"path", "file_path", "filePath", "filepath", "file",
	"filename", "target", "source", "dest", "destination",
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

func normalizedPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return filepath.Clean(p)
}

// samePath reports whether a write target (b) resolves inside the directory a
// read of (a) touched. Paths are made absolute so a bare read cannot license an
// unrelated absolute write, and the write side is resolved through symlinks so
// a link under the touched directory cannot redirect bytes outside it.
func samePath(a, b string) bool {
	root := absoluteDir(a)
	if root == "" {
		return false
	}
	// A symlink in the read path must not rename the allowed root: if the
	// lexical parent and its resolved form differ in the final component, the
	// read crossed a link and the resolved write target is outside the root the
	// caller touched. macOS /var -> /private/var keeps the final component.
	if filepath.Base(lexicalDir(a)) != filepath.Base(root) {
		return false
	}
	return pathWithin(root, canonicalPath(b))
}

func lexicalDir(p string) string {
	p = normalizedPath(p)
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	return filepath.Dir(filepath.Clean(abs))
}

func absoluteDir(p string) string {
	p = normalizedPath(p)
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	// Resolve the allowed root too: macOS /var -> /private/var would make a
	// touched path fail its own check after canonicalPath resolved the target.
	return canonicalPath(filepath.Dir(abs))
}

// canonicalPath resolves symlinks on the whole path, or on its deepest existing
// ancestor when the target does not exist yet. A broken symlink therefore still
// resolves to its lexical location rather than bypassing the root check.
func canonicalPath(p string) string {
	p = normalizedPath(p)
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	dir, base := filepath.Split(abs)
	for {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, base)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return filepath.Clean(abs)
		}
		base = filepath.Join(filepath.Base(dir), base)
		dir = parent
	}
}

func pathWithin(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	if root == "/" {
		return strings.HasPrefix(target, "/")
	}
	return target == root || strings.HasPrefix(target, root+string(filepath.Separator))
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
	paths := argumentPaths(args)
	if !isWriteTool(tool) {
		// Record every path the call named, bounded like the write cap.
		for _, path := range paths {
			if len(g.paths) >= guardMaxPaths {
				break
			}
			g.paths[path] = struct{}{}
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
var contentArgs = []string{"content", "new_content", "newContent", "text", "data", "patch", "diff", "body", "new_string", "contents", "file_text"}

// ambiguousWriteArgs flags calls whose body or target is not unique. The diff
// precheck uses one path/body pair; picking the first of several would let a
// second body or target escape the scan.
func ambiguousWriteArgs(args json.RawMessage) bool {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return false
	}
	pathSet := make(map[string]bool, len(pathArgs))
	for _, k := range pathArgs {
		pathSet[k] = true
	}
	known := make(map[string]bool, len(contentArgs))
	for _, k := range contentArgs {
		known[k] = true
	}
	bodies, unknown := 0, 0
	for k, v := range m {
		s, ok := v.(string)
		if !ok || s == "" || pathSet[k] {
			continue
		}
		if known[k] {
			bodies++
		} else {
			unknown++
		}
	}
	if unknown > 0 || bodies > 1 {
		return true
	}
	if bodies == 0 {
		return false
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

// commandVerbs name the tools that run a shell command, so the destructive-arg
// scan only judges those and not an ordinary write whose body mentions "rm".
// A false positive here only adds a regex scan, so the list errs wide: the
// language and shell runners a client can name are included, since a tool that
// executes text can delete files as easily as bash can.
var commandVerbs = []string{
	"run", "command", "bash", "shell", "exec", "terminal", "sh", "cmd",
	"execute", "script", "python", "node", "deno", "zsh", "fish", "pwsh", "powershell",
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
