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
	mu       sync.Mutex
	canon    map[string]string
	seen     map[string]int
	readTxn  map[string]*pendingRead
	inflight map[string]int
	// overflow records that a read license was dropped because canon hit
	// guardMaxPaths, so a later refusal can name the cap instead of the path.
	overflow bool
}

// pendingRead holds the fresh paths of one in-flight read. A license becomes
// active only after the upstream read succeeds, so a failed read or a write
// racing ahead of the reply cannot spend it.
type pendingRead struct {
	paths    map[string]string
	poisoned bool
}

func newWriteGuard() *writeGuard {
	return &writeGuard{canon: map[string]string{}, seen: map[string]int{}}
}

// licenseKey is the key a read licenses and a write must match: the lexical
// absolute path. Lexical spelling is deliberate: two spellings that happen to
// resolve to the same file (symlink, case, Unicode alias) are different keys,
// so an alias cannot license the write it aliases.
func licenseKey(p string) string {
	abs, err := absoluteRawPath(normalizedPath(p))
	if err != nil {
		return ""
	}
	return abs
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
		home, err := userHomeDir()
		if err != nil {
			return ""
		}
		if p == "~" {
			return home
		}
		return home + p[1:]
	}
	return rawPathReject(p)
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

// guardCheck is a permission decision whose state mutation is deferred so a
// caller can reject on a later boundary (budget, diff guard) without recording
// a read license or repeat count for a call that was never relayed.
type guardCheck struct {
	reason  string
	blocked bool
	commit  func()
	undo    func()
}

func (g *writeGuard) check(tool string, args json.RawMessage) (string, bool) {
	c := g.inspectWith("", false, tool, args)
	if c.commit != nil {
		c.commit()
	}
	return c.reason, c.blocked
}

func (g *writeGuard) inspectID(id string, tool string, args json.RawMessage) guardCheck {
	return g.inspectWith(id, true, tool, args)
}

func (g *writeGuard) inspectWith(id string, deferRead bool, tool string, args json.RawMessage) guardCheck {
	sum := sha256.Sum256(append([]byte(tool+"\x00"), args...))
	key := hex.EncodeToString(sum[:])

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.canon, g.seen = map[string]string{}, map[string]int{}
	}
	paths, writes := writePathsForTool(tool, args)
	if !writes {
		// Only a real read licenses a later write. Tool names with path-like
		// arguments but no read verb are not observations of the file.
		if !isReadTool(tool) && !editorViewRead(tool, args) {
			return guardCheck{}
		}
		// A read notification has no reply that can confirm success, so it
		// never licenses a later write.
		if deferRead && id == "" {
			return guardCheck{commit: func() {}}
		}
		pending := map[string]string{}
		added := 0
		queuedTotal := 0
		for _, txn := range g.readTxn {
			queuedTotal += len(txn.paths)
		}
		var readPaths []string
		if p := firstArgumentPathRaw(args); p != "" {
			readPaths = []string{p}
		}
		for _, path := range readPaths {
			key := licenseKey(path)
			if key == "" {
				continue
			}
			_, touched := g.canon[key]
			if !touched {
				if _, queued := pending[key]; !queued && len(g.canon)+queuedTotal+added >= guardMaxPaths {
					g.overflow = true
					break
				}
				if _, queued := pending[key]; !queued {
					added++
				}
			}
			pending[key] = canonicalPath(path)
		}
		return guardCheck{commit: func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if !deferRead {
				for k, v := range pending {
					g.canon[k] = v
				}
				return
			}
			if txn, active := g.readTxn[id]; active {
				// Duplicate in-flight ids cannot be matched to a reply, so fail
				// closed for both reads instead of activating the wrong path.
				txn.paths = nil
				txn.poisoned = true
				return
			}
			if g.inflight[id] > 1 {
				return
			}
			fresh := map[string]string{}
			for k, v := range pending {
				if _, ok := g.canon[k]; !ok {
					fresh[k] = v
				}
			}
			if g.readTxn == nil {
				g.readTxn = map[string]*pendingRead{}
			}
			if len(g.readTxn) >= guardMaxPaths {
				return
			}
			g.readTxn[id] = &pendingRead{paths: fresh}
		}}
	}
	if len(paths) == 0 {
		// A write whose target cannot be read is not provably new: block it
		// instead of waving it through.
		return guardCheck{reason: "write with no readable path: name the target path, or state why the path cannot be read", blocked: true}
	}
	// Only writes carry the runaway-repeat guard: repeating a read is normal.
	// The seen map is capped like paths, so distinct blocked writes never grow
	// it without bound; a key already present keeps counting past the cap.
	// Reserve the count while holding g.mu so two concurrent identical calls
	// cannot both observe the last allowed slot.
	var seenCommit func()
	var undo func()
	if n, ok := g.seen[key]; ok {
		n++
		g.seen[key] = n
		seenCommit = func() {}
		undo = func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.seen[key] <= 1 {
				delete(g.seen, key)
			} else {
				g.seen[key]--
			}
		}
		if n > guardRepeatLimit {
			return guardCheck{
				reason: "repeated identical call " + strconv.Itoa(guardRepeatLimit) +
					" times: change the arguments or say why it must repeat",
				blocked: true,
				commit:  seenCommit,
				undo:    undo,
			}
		}
	} else {
		var evict string
		evictedCount := 0
		if len(g.seen) >= guardMaxPaths {
			// Evict the counter least likely to catch a loop (lowest count) and
			// never the key this call is guarding.
			lowest := 0
			for old, count := range g.seen {
				if old == key {
					continue
				}
				if evict == "" || count < lowest {
					evict, lowest = old, count
				}
			}
		}
		if evict != "" {
			evictedCount = g.seen[evict]
			delete(g.seen, evict)
		}
		g.seen[key] = 1
		seenCommit = func() {}
		undo = func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.seen[key] <= 1 {
				delete(g.seen, key)
			} else {
				g.seen[key]--
			}
			if evict != "" {
				if _, ok := g.seen[evict]; !ok {
					g.seen[evict] = evictedCount
				}
			}
		}
	}
	if seenCommit == nil {
		seenCommit = func() {}
	}
	// Judge every path the call names: a rename whose dest was never read must
	// block even if its source was.
	for _, path := range paths {
		if dir, found := strings.CutPrefix(path, directoryWritePrefix); found {
			return guardCheck{
				reason: "write to a path this session never touched under directory " + dir +
					": read the exact child or state why it is new",
				blocked: true,
				commit:  seenCommit,
			}
		}
		// The read licensed this key; samePath rechecks the exact lexical and
		// canonical target, so a symlink or case alias cannot spend the license.
		key := licenseKey(path)
		if canon, touched := g.canon[key]; !touched || canon != canonicalPath(path) || !samePath(path, key) {
			reason := "write to a path this session never touched: " + path +
				": read it first, or state why it is new"
			if g.overflow {
				reason = "write to a path this session never touched: " + path +
					": the read-license table hit its " + strconv.Itoa(guardMaxPaths) +
					"-path cap, so this read is not licensed; restart the relay to clear it"
			}
			return guardCheck{
				reason:  reason,
				blocked: true,
				commit:  seenCommit,
			}
		}
	}
	return guardCheck{commit: seenCommit, undo: undo}
}

// noteForward records one client request id just before it is relayed. A
// second in-flight request carrying the same id makes every reply for that id
// ambiguous, so any pending read with that id is poisoned. The table is capped;
// false tells the caller to refuse rather than grow it without bound.
func (g *writeGuard) noteForward(id string) bool {
	if id == "" {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inflight == nil {
		g.inflight = map[string]int{}
	}
	if g.inflight[id] > 0 {
		if txn, ok := g.readTxn[id]; ok {
			txn.paths = nil
			txn.poisoned = true
		}
	} else if len(g.inflight) >= guardMaxPaths {
		return false
	}
	g.inflight[id]++
	return true
}

func (g *writeGuard) cancel(id string) {
	if id == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if n := g.inflight[id]; n > 1 {
		g.inflight[id] = n - 1
	} else {
		delete(g.inflight, id)
	}
	if txn, ok := g.readTxn[id]; ok {
		txn.paths = nil
		txn.poisoned = true
	}
}

// resolveRead activates a pending read license only when the upstream response
// reports success; an error or unusable reply discards the pending paths.
func (g *writeGuard) resolveRead(id string, frame []byte) {
	if id == "" {
		return
	}
	var envelope struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(frame, &envelope) == nil && envelope.Method != "" {
		return
	}
	failed := readResponseFailed(frame)
	g.mu.Lock()
	defer g.mu.Unlock()
	if n := g.inflight[id]; n > 1 {
		g.inflight[id] = n - 1
	} else if n == 1 {
		delete(g.inflight, id)
	}
	txn := g.readTxn[id]
	delete(g.readTxn, id)
	if failed || txn == nil || txn.poisoned {
		return
	}
	for k, v := range txn.paths {
		if _, ok := g.canon[k]; !ok {
			g.canon[k] = v
		}
	}
}

func readResponseFailed(frame []byte) bool {
	if len(frame) == 0 {
		return true
	}
	var env map[string]json.RawMessage
	if json.Unmarshal(frame, &env) != nil {
		return true
	}
	if e, ok := env["error"]; ok && string(e) != "null" && len(e) > 0 {
		return true
	}
	r, ok := env["result"]
	if !ok || string(r) == "null" || len(r) == 0 {
		return true
	}
	var res struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(r, &res) != nil {
		return true
	}
	return res.IsError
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
var editorContentArgs = []string{"new_text", "new_str"}
var contentArgs = append(append([]string{}, baseContentArgs...), editorContentArgs...)

// editorSubCommands are the dispatch values an editor tool accepts. The body
// key changes per sub-command, so the dispatch key and the editor-only keys are
// metadata once the value is recognised. An unrecognised value stays unknown
// and the call fails closed as ambiguous.
var editorSubCommands = stringKeySet("view", "create", "str_replace", "insert", "undo_edit", "write")
var editorDispatchArgs = []string{"command", "old_str", "old_string"}

// writeMetaArgs are the non-body string keys a write tool may carry. Anything
// else is an unrecognised body and fails closed when no known body exists.
var writeMetaArgs = []string{"mode", "encoding", "description", "reason", "explanation", "format"}

// commandBodyArgs are the text payloads of command runners, not file bodies.
// They must not turn an ordinary command into a write just because it has a
// command string; shell redirects are judged separately from the command text.
var commandBodyArgs = []string{"command", "cmd", "command_line", "script", "text", "code", "args", "argv", "input", "commands"}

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
	folded := map[string]int{}
	for k := range m {
		folded[lowerArgKey(k)]++
	}
	for _, n := range folded {
		if n > 1 {
			return true
		}
	}
	pathSet := foldedKeySet(pathArgs...)
	content := baseContentArgs
	if isEditorTool(tool) {
		content = append(append([]string{}, baseContentArgs...), editorContentArgs...)
	}
	known := foldedKeySet(content...)
	metaArgs := writeMetaArgs
	// Command bodies are metadata only for command runners. On an editor tool,
	// "text"/"new_text" are file bodies and must reach the diff precheck.
	if isCommandTool(tool) {
		metaArgs = append(append([]string{}, writeMetaArgs...), commandBodyArgs...)
	}
	// An editor dispatch key is metadata only when the value is a known
	// sub-command; anything else stays unknown and the call fails closed.
	if isEditorTool(tool) && editorSubCommands[strings.ToLower(argStringFold(m, "command"))] {
		metaArgs = append(append([]string{}, metaArgs...), editorDispatchArgs...)
	}
	meta := foldedKeySet(metaArgs...)
	bodies, unknown := 0, 0
	writePaths, _ := writePathsForTool(tool, args)
	write := (isWriteTool(tool) && !editorViewRead(tool, args)) || len(writePaths) > 0 || (!isCommandTool(tool) && hasWriteBodyForTool(tool, args))
	for k, v := range m {
		fk := lowerArgKey(k)
		if pathSet[fk] || meta[fk] {
			continue
		}
		s, ok := v.(string)
		if !ok {
			// Structured values (e.g. edits arrays) can carry file bodies; a
			// scalar flag or number is metadata, not a diff precheck body.
			switch v.(type) {
			case []any, map[string]any:
				if write {
					unknown++
				}
			}
			continue
		}
		// An empty unknown string is still an unrecognised body candidate:
		// {"new_text":""} must not slip past the wipe precheck.
		if known[fk] {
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
	seen := optionSet{}
	for _, k := range contentArgs {
		fk := lowerArgKey(k)
		if seen[fk] {
			continue
		}
		seen[fk] = true
		v, found, dup := argValueFold(m, fk)
		if dup {
			return "", false
		}
		if !found {
			continue
		}
		if s, ok := v.(string); ok {
			return s, true
		}
	}
	return "", false
}

// editorViewRead reports a pure editor view call. A view carrying any body
// key stays a write so an unrecognised sub-command cannot smuggle content.
func editorViewRead(tool string, args json.RawMessage) bool {
	if !isEditorTool(tool) {
		return false
	}
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return false
	}
	view := false
	for k, v := range m {
		if lowerArgKey(k) == "command" {
			if s, ok := v.(string); ok && strings.EqualFold(strings.TrimSpace(s), "view") {
				view = true
			}
		}
	}
	if !view {
		return false
	}
	for _, k := range contentArgs {
		if _, found, _ := argValueFold(m, lowerArgKey(k)); found {
			return false
		}
	}
	return true
}

// writeContentForTool picks the body an editor call would write, chosen by its
// sub-command. str_replace and insert carry new_str; create carries file_text.
func writeContentForTool(tool string, args json.RawMessage) (string, bool) {
	if !isEditorTool(tool) {
		return writeContent(args)
	}
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return "", false
	}
	var order []string
	switch strings.ToLower(argStringFold(m, "command")) {
	case "create", "write":
		order = []string{"file_text", "new_str"}
	case "str_replace", "insert":
		// shortcut: only the new fragment reaches the precheck, so a reorder or
		// a pure deletion inside an editor call is not judged. Upgrade when the
		// precheck can reconstruct the prior body (old_str plus file_text).
		order = []string{"new_str", "new_string", "new_text", "file_text"}
	default:
		return writeContent(args)
	}
	for _, k := range order {
		v, found, dup := argValueFold(m, lowerArgKey(k))
		if dup {
			return "", false
		}
		if !found {
			continue
		}
		if s, ok := v.(string); ok {
			return s, true
		}
	}
	return writeContent(args)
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
	seen := optionSet{}
	for _, k := range pathArgs {
		fk := lowerArgKey(k)
		if seen[fk] {
			continue
		}
		seen[fk] = true
		for _, raw := range argValuesFold(m, fk) {
			v, ok := raw.(string)
			if !ok || v == "" {
				continue
			}
			if p := normalizedPath(v); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// firstArgumentPathRaw returns only the single path a read tool observed, so
// extra path-like keys cannot license a write the tool never read.
func firstArgumentPathRaw(args json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, k := range pathArgs {
		vals := argValuesFold(m, lowerArgKey(k))
		if len(vals) > 1 {
			return ""
		}
		for _, raw := range vals {
			v, ok := raw.(string)
			if !ok || v == "" {
				continue
			}
			if p := normalizedPath(v); p != "" {
				return v
			}
		}
	}
	return ""
}

// argumentPathsRaw keeps .. components so canonicalPath can see which file a
// symlinked prefix actually reaches. licenseKey still cleans the license name.
func argumentPathsRaw(args json.RawMessage) []string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return nil
	}
	var out []string
	seen := optionSet{}
	for _, k := range pathArgs {
		fk := lowerArgKey(k)
		if seen[fk] {
			continue
		}
		seen[fk] = true
		for _, raw := range argValuesFold(m, fk) {
			v, ok := raw.(string)
			if !ok {
				continue
			}
			if p := rawPath(v); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// writePathsForTool returns the paths a call actually writes. A write verb is
// explicit, a shell redirect is structural, and an editor with no write verb
// still writes when it carries a body. Path recording alone is not a write.
func writePathsForTool(tool string, args json.RawMessage) ([]string, bool) {
	paths := argumentPathsRaw(args)
	isWrite := isWriteTool(tool) && !editorViewRead(tool, args)
	if isCommandTool(tool) {
		writes, ok := shellWrites(tool, args)
		if !ok {
			return nil, true
		}
		if isWrite {
			return append(paths, writes...), true
		}
		if len(writes) > 0 {
			return writes, true
		}
		return nil, false
	}
	if isWrite {
		return paths, true
	}
	if len(paths) > 0 && hasWriteBodyForTool(tool, args) {
		return paths, true
	}
	return paths, false
}

func hasWriteBodyForTool(tool string, args json.RawMessage) bool {
	if isReadTool(tool) || editorViewRead(tool, args) {
		return false
	}
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return false
	}
	pathSet := foldedKeySet(pathArgs...)
	metaArgs := writeMetaArgs
	if isCommandTool(tool) {
		metaArgs = append(append([]string{}, writeMetaArgs...), commandBodyArgs...)
	}
	metaSet := foldedKeySet(metaArgs...)
	for k, v := range m {
		fk := lowerArgKey(k)
		if _, ok := v.(string); !ok || pathSet[fk] || metaSet[fk] {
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
	// A command runner with a payload key outside the known body/meta sets
	// fails closed instead of relaying a possible unread write.
	known := foldedKeySet(append(append([]string{}, commandBodyArgs...), writeMetaArgs...)...)
	for _, p := range pathArgs {
		known[lowerArgKey(p)] = true
	}
	for k := range m {
		if _, ok := known[lowerArgKey(k)]; !ok {
			return nil, false
		}
	}
	var out []string
	for _, k := range commandBodyArgs {
		matched := argValuesFold(m, lowerArgKey(k))
		if len(matched) > 1 {
			return nil, false
		}
		if len(matched) == 0 {
			continue
		}
		switch v := matched[0].(type) {
		case string:
			targets, ok := shellWriteTargetsChecked(v)
			if !ok {
				return nil, false
			}
			out = append(out, targets...)
		case []any:
			if lowerArgKey(k) == "commands" {
				for _, item := range v {
					body, ok := item.(string)
					if !ok {
						return nil, false
					}
					targets, ok := shellWriteTargetsChecked(body)
					if !ok {
						return nil, false
					}
					out = append(out, targets...)
				}
				continue
			}
			parts := make([]string, 0, len(v))
			for _, item := range v {
				body, ok := item.(string)
				if !ok {
					return nil, false
				}
				parts = append(parts, body)
			}
			targets, ok := argvWriteTargets(parts)
			if !ok {
				return nil, false
			}
			out = append(out, targets...)
		}
	}
	return out, true
}

func shellWriteTargets(body string) ([]string, bool) {
	return shellWriteTargetsChecked(body)
}

var shellRunnerCommands = stringKeySet("sh", "bash", "zsh", "dash", "ksh", "fish", ".", "source")

func argvWriteTargets(argv []string) ([]string, bool) {
	if len(argv) == 0 {
		return nil, true
	}
	for _, text := range argv {
		if shellExpansion(text) || shellGuardExpansion(text) {
			// An array element can still be shell-evaluated by the client.
			return nil, false
		}
	}
	words := make([]shellWord, len(argv))
	for i, text := range argv {
		words[i] = shellWord{text: text, sep: i == 0}
	}
	if argvControlRejects(words) || inlineCodeRunnerWritesWords(words) || shellScriptRunnerWritesWords(words) {
		return nil, false
	}
	return commandWriteTargetsWords(words)
}

func argvShellWriteTargets(args []shellWord) ([]string, bool) {
	for i := 0; i < len(args); i++ {
		t := args[i].text
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "--") {
			switch t {
			case "--command":
				if i+1 >= len(args) {
					return nil, false
				}
				return shellWriteTargetsChecked(args[i+1].text)
			case "--help", "--version":
				return nil, true
			case "--rcfile", "--init-file":
				i++
				if i >= len(args) {
					return nil, false
				}
			case "--noprofile", "--norc", "--posix", "--login", "--restricted", "--verbose",
				"--noediting", "--debugger":
			default:
				return nil, false
			}
			continue
		}
		if strings.HasPrefix(t, "-") && t != "-" {
			if strings.ContainsRune(t[1:], 'c') {
				if i+1 >= len(args) {
					return nil, false
				}
				return shellWriteTargetsChecked(args[i+1].text)
			}
			if strings.ContainsRune(t[1:], 's') {
				return nil, false
			}
			if t == "-o" || t == "+o" {
				i++
				if i >= len(args) {
					return nil, false
				}
			}
			continue
		}
		return nil, false
	}
	return nil, false
}

func shellWriteTargetsChecked(body string) ([]string, bool) {
	if shellExpansion(body) || shellGuardExpansion(body) {
		// The shell resolves the real operand, so no static path is trustworthy.
		return nil, false
	}
	redirects, ok := redirectTargetsChecked(body)
	if !ok {
		return nil, false
	}
	out := append([]string{}, redirects...)
	cmds, ok := commandWriteTargets(body)
	if !ok {
		return nil, false
	}
	out = append(out, cmds...)
	if inlineCodeRunnerWrites(body) || shellScriptRunnerWrites(body) {
		return nil, false
	}
	return out, true
}

// shellExpansion reports whether the body lets the shell compute the real
// operand ($VAR, `cmd`, $(cmd), <(cmd), >(cmd)). The path the guard sees is
// then not the path that gets written, so the caller must fail closed.
func shellExpansion(body string) bool {
	single, double, escaped := false, false, false
	braceDepth := 0
	for i := 0; i < len(body); i++ {
		c := body[i]
		if escaped {
			escaped = false
			continue
		}
		if single {
			if c == '\'' {
				single = false
			}
			continue
		}
		if double {
			switch c {
			case '\\':
				escaped = true
			case '"':
				double = false
			case '`', '$':
				return true
			}
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '\'' {
			single = true
			continue
		}
		if c == '"' {
			double = true
			continue
		}
		if c == '`' || c == '$' {
			return true
		}
		if (c == '>' || c == '<') && i+1 < len(body) && body[i+1] == '(' {
			return true
		}
		switch c {
		case '{':
			if i+1 < len(body) && body[i+1] != ' ' && body[i+1] != '\t' && body[i+1] != '\n' {
				braceDepth++
			}
		case ',':
			if braceDepth > 0 {
				return true
			}
		case '.':
			if braceDepth > 0 && i+1 < len(body) && body[i+1] == '.' {
				return true
			}
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case ' ', '\t', '\n':
			braceDepth = 0
		}
	}
	return false
}

var (
	inlineRunners  = stringKeySet("python", "node", "ruby", "perl", "php", "lua", "deno", "bun", "awk", "gawk")
	runnerInfoOpts = stringKeySet("-V", "--version", "-h", "--help")
	runnerCodeOpts = stringKeySet("-c", "-e", "-", "--eval", "--print", "-r", "-f")
)

// inlineCodeRunnerWrites fails closed on interpreters given inline code. The
// code can open any path without a redirect or destination argument, so the
// guard cannot prove which paths are written.
func inlineCodeRunnerWrites(body string) bool {
	// A here-doc feeds program text to whatever reads stdin, so the body can
	// open any path without a redirect or destination argument.
	if strings.Contains(body, "<<") {
		return true
	}
	return inlineCodeRunnerWritesWords(shellWords(body))
}

func inlineCodeRunnerWritesWords(words []shellWord) bool {
	for i := 0; i < len(words); i++ {
		if words[i].text == "" {
			continue
		}
		name := filepath.Base(words[i].text)
		// python3.11, perl5.36 and ruby3.2 are the same runner as their bare
		// name; a version suffix must not turn the interpreter unknown.
		if j := strings.IndexFunc(name, func(r rune) bool { return r >= '0' && r <= '9' }); j > 0 {
			name = name[:j]
		}
		if !inlineRunners.has(strings.TrimRight(name, "-.")) {
			continue
		}
		sawInfo, sawArg := false, false
		for j := i + 1; j < len(words) && !words[j].sep; j++ {
			t := words[j].text
			if t == "" {
				continue
			}
			if runnerInfoOpts.has(t) {
				sawInfo = true
				continue
			}
			sawArg = true
			if runnerCodeOpts.has(t) {
				return true
			}
		}
		// A bare interpreter reads stdin too; only an explicit informational
		// invocation such as `python3 --version` proves it cannot write.
		if sawArg || !sawInfo {
			return true
		}
	}
	return false
}

// shellScriptRunnerWrites fails closed when a shell is given a script file. Its
// writes live in the file, so no outer redirect names the paths it touches.
func shellScriptRunnerWrites(body string) bool {
	return shellScriptRunnerWritesWords(shellWords(body))
}

func shellScriptRunnerWritesWords(words []shellWord) bool {
	for i, w := range words {
		if w.text == "." && !w.sep {
			continue
		}
		base := filepath.Base(w.text)
		switch base {
		case "sh", "bash", "zsh", "dash", "ksh", "fish", "source", ".":
		default:
			continue
		}
		inline := false
		skipNext := false
		for _, next := range words[i+1:] {
			if next.sep {
				break
			}
			t := next.text
			if t == "" {
				continue
			}
			if skipNext {
				skipNext = false
				continue
			}
			if t == "-" || t == "--" {
				return true
			}
			if strings.HasPrefix(t, "-") {
				if t == "--command" || (len(t) > 1 && t[1] != '-' && strings.ContainsRune(t[1:], 'c')) {
					inline = true
					skipNext = true
				}
				continue
			}
			return true
		}
		if skipNext || (!inline && base != "." && base != "source") {
			return true
		}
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
		// rawPath keeps .. because the shell resolves symlinks before it.
		if p := rawPath(target); p != "" && !streamDevice(p) {
			out = append(out, p)
		}
		i = end - 1
	}
	return out, !single && !double && !escaped
}

// streamDevice reports standard stream and null devices, which a redirect
// never writes as a file. Real devices (for example /dev/sda) stay judged.
func streamDevice(p string) bool {
	switch p {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/fd/0", "/dev/fd/1", "/dev/fd/2":
		return true
	}
	return len(p) == len("/dev/fd/")+1 && strings.HasPrefix(p, "/dev/fd/") && p[len(p)-1] >= '0' && p[len(p)-1] <= '9'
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
				next := cmd[j+1]
				if doubleQuoteEscape(next) {
					j++
					if next != '\n' {
						b.WriteByte(next)
					}
					continue
				}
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

var commandWrappers = stringKeySet("sudo", "env", "command", "nice", "time", "nohup", "exec",
	"setsid", "unbuffer", "stdbuf", "chrt", "ionice", "taskset", "timeout", "doas", "busybox")

// commandName walks wrappers (sudo/env/nice/time), their options and leading
// NAME=value assignments so a writer hidden behind any of them is still judged.
func commandName(words []shellWord, at int) (string, int, []string, bool) {
	var out []string
	start := at
	at = skipAssignments(words, at)
	if at >= len(words) || (at > start && words[at].sep) {
		return "", at, out, true
	}
	name := filepath.Base(words[at].text)
	for commandWrappers.has(name) {
		tasksetList := false
		at = skipAssignments(words, at+1)
		for at < len(words) {
			text := words[at].text
			if text == "" || words[at].sep {
				break
			}
			if !strings.HasPrefix(text, "-") {
				break
			}
			if text == "--" {
				at++
				break
			}
			option := text
			eq := strings.IndexByte(text, '=')
			if eq >= 0 {
				option = text[:eq]
			}
			if name == "env" && envSplitStringOption(option) {
				return "", at, out, false
			}
			canonical := option
			isValue := false
			takesNext := false
			if strings.HasPrefix(option, "--") {
				var ok bool
				canonical, isValue, ok = resolveWrapperLong(name, option)
				if !ok {
					return "", at, out, false
				}
				if name == "sudo" && canonical == "--edit" {
					return "", at, out, false
				}
			} else {
				var ok bool
				takesNext, ok = wrapperShortParse(name, option)
				if !ok {
					return "", at, out, false
				}
				isValue = takesNext || (len(option) > 2 && wrapperShortValue(name, option))
				if name == "sudo" && strings.ContainsRune(option[1:], 'e') {
					return "", at, out, false
				}
			}
			if name == "taskset" && (canonical == "--cpu-list" || strings.HasPrefix(option, "-c")) {
				tasksetList = true
			}
			// time's -o writes a timing file even when its own command is
			// read-only, so the wrapper target must survive the skip below.
			if name == "time" && (canonical == "--output" || canonical == "--append" || strings.HasPrefix(option, "-o") || strings.HasPrefix(option, "-a")) {
				value := ""
				if strings.HasPrefix(option, "--") {
					if eq >= 0 {
						value = text[eq+1:]
					} else if at+1 < len(words) && !words[at+1].sep {
						value = words[at+1].text
					}
				} else if len(option) > 2 && !strings.HasPrefix(option, "--") {
					value = option[2:]
				} else if eq >= 0 {
					value = text[eq+1:]
				} else if at+1 < len(words) && !words[at+1].sep {
					value = words[at+1].text
				}
				if p := rawPath(value); p != "" {
					out = append(out, p)
				}
			}
			if eq < 0 && (takesNext || isValue && strings.HasPrefix(option, "--")) && at+1 < len(words) && !words[at+1].sep {
				at += 2
				continue
			}
			at++
		}
		at = skipAssignments(words, at)
		// timeout and chrt always take one positional operand; taskset omits its
		// mask when -c/--cpu-list already supplied the CPU list.
		needsOperand := name == "timeout" || name == "chrt" || (name == "taskset" && !tasksetList)
		if needsOperand && at < len(words) &&
			words[at].text != "" && !strings.HasPrefix(words[at].text, "-") && !words[at].sep {
			at++
			at = skipAssignments(words, at)
		}
		if at >= len(words) || words[at].text == "" || words[at].sep {
			return "", at, out, true
		}
		name = filepath.Base(words[at].text)
	}
	if name == "sudoedit" {
		return "", at, out, false
	}
	return name, at, out, true
}

func envSplitStringOption(option string) bool {
	if strings.HasPrefix(option, "--") {
		return len(option) >= 3 && strings.HasPrefix("--split-string", option)
	}
	return option == "-S" || strings.HasPrefix(option, "-S") || strings.Contains(option[1:], "S")
}

func skipAssignments(words []shellWord, at int) int {
	for at < len(words) && assignmentWord(words[at].text) {
		at++
	}
	return at
}

func assignmentWord(text string) bool {
	i := strings.IndexByte(text, '=')
	if i <= 0 {
		return false
	}
	// FOO+=bar appends but still assigns; FOO[1]=bar is a subscripted assign.
	// Both run before the command, so both must be skipped like FOO=bar.
	name := strings.TrimSuffix(text[:i], "+")
	if j := strings.IndexByte(name, '['); j >= 0 {
		if !strings.HasSuffix(name, "]") {
			return false
		}
		name = name[:j]
	}
	if name == "" {
		return false
	}
	for j := 0; j < len(name); j++ {
		c := name[j]
		switch {
		case c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9' && j > 0:
		default:
			return false
		}
	}
	return true
}

// optionSet is the data form of an option predicate. One lookup replaces a
// per-tool switch, so a new option is a table edit rather than another branch.
type optionSet map[string]bool

func opts(names ...string) optionSet {
	s := make(optionSet, len(names))
	for _, name := range names {
		s[name] = true
	}
	return s
}

func (s optionSet) has(option string) bool { return s[option] }

func stringKeySet(keys ...string) optionSet {
	s := make(optionSet, len(keys))
	for _, key := range keys {
		s[key] = true
	}
	return s
}

func lowerArgKey(key string) string { return strings.ToLower(key) }

func foldedKeySet(keys ...string) optionSet {
	s := make(optionSet, len(keys))
	for _, key := range keys {
		s[lowerArgKey(key)] = true
	}
	return s
}

func argValueFold(m map[string]any, key string) (any, bool, bool) {
	var value any
	found := false
	for k, v := range m {
		if lowerArgKey(k) != key {
			continue
		}
		if found {
			return nil, true, true
		}
		value, found = v, true
	}
	return value, found, false
}

func argValuesFold(m map[string]any, key string) []any {
	var out []any
	for k, v := range m {
		if lowerArgKey(k) == key {
			out = append(out, v)
		}
	}
	return out
}

func argStringFold(m map[string]any, key string) string {
	v, found, dup := argValueFold(m, lowerArgKey(key))
	if !found || dup {
		return ""
	}
	s, _ := v.(string)
	return s
}

var (
	// valueOpts: truncate/shred options consuming the next word.
	valueOpts        = opts("-s", "--size", "-n", "--iterations", "-r", "--reference")
	valueOption      = valueOpts.has
	patchValueOption = opts("-o", "--output", "-i", "--input", "-r", "--reject-file", "-D", "--debug",
		"-F", "--fuzz", "-p", "-B", "--prefix", "-Y", "--basename-prefix",
		"-z", "--suffix", "-g", "--get", "-b", "--backup", "-V", "--version-control",
		"-E", "--diff", "-T", "--file", "-d", "--directory", "--ifdef", "--quoting-style",
		"--reject-format", "--read-only").has
	patchOutputOpts = opts("-o", "--output", "-r", "--reject-file", "-B", "--prefix", "-Y", "--basename-prefix",
		"-z", "--suffix", "-b", "--backup", "-V", "--version-control",
		"-E", "--diff", "-T", "--file", "-d", "--directory")
	patchFlagOpts = opts("--dry-run", "--force", "--batch", "--forward", "--reverse",
		"--ignore-whitespace", "--normal", "--context", "--unified", "--ed", "--binary",
		"--text", "--merge", "--follow-symlinks", "--remove-empty-files", "--quiet",
		"--silent", "--verbose", "--version", "--help", "--no-backup-if-mismatch",
		"--posix", "--set-time", "--set-utc", "--global-reject-file")
	touchValueOpts   = opts("-d", "--date", "-r", "--reference", "-t")
	wrapperValueOpts = map[string]optionSet{
		"sudo":    opts("-u", "-U", "-g", "-C", "-R", "-h", "-p", "-r", "-t", "-T", "-D", "-a", "--user", "--other-user", "--group", "--close-from", "--prompt", "--chdir", "--chroot", "--host"),
		"env":     opts("-u", "-C", "--unset", "--chdir"),
		"nice":    opts("-n", "--adjustment"),
		"time":    opts("-o", "--output", "-a", "--append"),
		"exec":    opts("-a"),
		"doas":    opts("-u", "-C"),
		"stdbuf":  opts("-i", "-o", "-e", "--input", "--output", "--error"),
		"chrt":    opts("-T", "--sched-runtime", "--sched-period", "--sched-deadline"),
		"ionice":  opts("-c", "--class", "-n", "--classdata", "-p", "--pid"),
		"taskset": opts("-c", "--cpu-list"),
		"timeout": opts("-s", "--signal", "-k", "--kill-after"),
	}
	wrapperFlagOpts = map[string]optionSet{
		"sudo": opts("-A", "--askpass", "-b", "--background", "-E", "--preserve-env", "-e", "--edit",
			"-H", "--set-home", "-i", "--login", "-K", "--remove-timestamp", "-k", "--reset-timestamp",
			"-l", "--list", "-n", "--non-interactive", "-P", "--preserve-groups", "-S", "--stdin",
			"-s", "--shell", "-V", "--version", "-v", "--validate", "-B", "--bell", "--no-update"),
		"env":      opts("-i", "--ignore-environment", "-0", "--null", "-v", "--debug"),
		"command":  opts("-p", "-v", "-V"),
		"nice":     opts("--help", "--version"),
		"time":     opts("-p", "--portability", "-v", "--verbose", "--help", "--version"),
		"nohup":    opts("--help", "--version"),
		"exec":     opts("-c", "-l"),
		"doas":     opts("-L", "-n", "-s"),
		"busybox":  opts("--list", "--help", "--version"),
		"setsid":   opts("-c", "--ctty", "-f", "--fork", "-w", "--wait"),
		"unbuffer": opts("-p"),
		"stdbuf":   opts("--help", "--version"),
		"chrt": opts("-b", "--batch", "-d", "--deadline", "-f", "--fifo", "-i", "--idle",
			"-o", "--other", "-r", "--rr", "-a", "--all-tasks", "-m", "--max", "--help", "--version"),
		"ionice":  opts("-t", "--ignore", "-h", "--help", "-V", "--version"),
		"taskset": opts("-a", "--all-tasks", "--help", "--version"),
		"timeout": opts("-v", "--verbose", "--foreground", "--preserve-status", "--help", "--version"),
	}
)

// patchOutputOption reports options whose value names a file patch writes
// outside its operands. Such a destination cannot be licensed by reading the
// operands, so the caller fails closed.
func patchOutputOption(option string) bool {
	return patchOutputOpts.has(option) || strings.HasPrefix(option, "-o") && len(option) > 2
}

// wrapperValueOption reports whether a wrapper option consumes the next word.
func wrapperValueOption(wrapper, option string) bool {
	return wrapperValueOpts[wrapper].has(option)
}

func wrapperShortValue(wrapper, option string) bool {
	for i := 1; i < len(option); i++ {
		if wrapperValueOpts[wrapper].has("-" + string(option[i])) {
			return true
		}
	}
	return false
}

func wrapperShortParse(wrapper, option string) (bool, bool) {
	if !strings.HasPrefix(option, "-") || strings.HasPrefix(option, "--") || len(option) < 2 {
		return false, false
	}
	for i := 1; i < len(option); i++ {
		short := "-" + string(option[i])
		if wrapperValueOpts[wrapper].has(short) {
			return i == len(option)-1, true
		}
		if !wrapperFlagOpts[wrapper].has(short) {
			return false, false
		}
	}
	return false, true
}

func resolveWrapperLong(wrapper, option string) (string, bool, bool) {
	if !strings.HasPrefix(option, "--") {
		return "", false, false
	}
	values, flags := wrapperValueOpts[wrapper], wrapperFlagOpts[wrapper]
	if values.has(option) {
		return option, true, true
	}
	if flags.has(option) {
		return option, false, true
	}
	match := ""
	isValue := false
	matches := 0
	for candidate := range values {
		if strings.HasPrefix(candidate, "--") && strings.HasPrefix(candidate, option) {
			match, isValue, matches = candidate, true, matches+1
		}
	}
	for candidate := range flags {
		if strings.HasPrefix(candidate, "--") && strings.HasPrefix(candidate, option) {
			match, isValue, matches = candidate, false, matches+1
		}
	}
	if matches == 1 {
		return match, isValue, true
	}
	return "", false, false
}

// wrapperOutputTargets names files written by a wrapper's own options, not by
// the command it runs. `time -o FILE cmd` writes FILE even when cmd is a no-op,
// so hiding the option from commandName must not drop the target.
func wrapperOutputTargets(words []shellWord, at int) []string {
	var out []string
	at = skipAssignments(words, at)
	for at < len(words) {
		if filepath.Base(words[at].text) != "time" {
			break
		}
		at = skipAssignments(words, at+1)
		for at < len(words) && words[at].text != "" && strings.HasPrefix(words[at].text, "-") {
			text := words[at].text
			switch {
			case text == "-o" || text == "-a" || text == "--output":
				if at+1 >= len(words) {
					return nil
				}
				if p := rawPath(words[at+1].text); p != "" {
					out = append(out, p)
				}
				at += 2
			case strings.HasPrefix(text, "--output="):
				if p := rawPath(strings.TrimPrefix(text, "--output=")); p != "" {
					out = append(out, p)
				}
				at++
			case wrapperValueOption("time", optionName(text)) && !strings.Contains(text, "=") && at+1 < len(words):
				at += 2
			default:
				at++
			}
		}
		at = skipAssignments(words, at)
		if at >= len(words) || words[at].sep {
			break
		}
	}
	return out
}

func optionName(text string) string {
	if eq := strings.IndexByte(text, '='); eq >= 0 {
		return text[:eq]
	}
	return text
}

// writeExtractor names the files a command writes. A false result means the
// command writes through a path this guard cannot name, so the caller fails
// closed.
type writeExtractor func(name string, args []shellWord) ([]string, bool)

// fromArgs adapts an extractor that does not need the command name.
func fromArgs(fn func([]shellWord) ([]string, bool)) writeExtractor {
	return func(_ string, args []shellWord) ([]string, bool) { return fn(args) }
}

// operandTargets names every non-option operand. valueOpts lists options whose
// value is data, not a target; related tools share this walk.
func operandTargets(_ string, args []shellWord) ([]string, bool) {
	return operandTargetsSkipping(args, nil)
}

func operandTargetsSkipping(args []shellWord, valueOpts optionSet) ([]string, bool) {
	var out []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if !endOpts && (w == "" || strings.HasPrefix(w, "-")) {
			if valueOpts.has(optionName(w)) && !strings.Contains(w, "=") && i+1 < len(args) {
				i++
			}
			continue
		}
		if p := rawPath(w); p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

func touchTargets(_ string, args []shellWord) ([]string, bool) {
	return operandTargetsSkipping(args, touchValueOpts)
}

// rmTargets flags recursive removal as a directory destination so a touched
// directory path cannot license deleting its unread children.
func rmTargets(name string, args []shellWord) ([]string, bool) {
	recursive := false
	endOpts := false
	for _, w := range args {
		if !endOpts && w.text == "--" {
			endOpts = true
			continue
		}
		if endOpts || w.text == "" || w.text == "-" || !strings.HasPrefix(w.text, "-") {
			continue
		}
		opt := optionName(w.text)
		if matched, ok := resolveLongOption(opt, "--force", "--interactive", "--one-file-system",
			"--no-preserve-root", "--preserve-root", "--recursive", "--dir", "--verbose", "--help", "--version"); ok && matched == "--recursive" ||
			(len(opt) > 1 && opt[0] == '-' && opt[1] != '-' && strings.ContainsAny(opt[1:], "rR")) {
			recursive = true
		}
	}
	out, ok := operandTargetsSkipping(args, nil)
	if !ok {
		return nil, false
	}
	if name == "rm" && recursive {
		for i := range out {
			out[i] = directoryWritePrefix + out[i]
		}
	}
	return out, true
}

func copyValueOptions(name string) (string, []string) {
	values := []string{"--suffix", "--target-directory", "--no-preserve", "--sparse"}
	if name == "install" {
		return "Stgmo", append(values, "--group", "--mode", "--owner", "--strip-program")
	}
	return "St", values
}

// GNU cp/mv/install accept these optional arguments only when attached with =.
var copyLongOptionalValueOpts = opts("--preserve", "--reflink", "--update", "--context")

func copyLongOptionalValueOption(opt string) bool { return copyLongOptionalValueOpts.has(opt) }

var copyLongFlagOpts = map[string]optionSet{
	"cp": opts("--copy-contents", "--dereference", "--force", "--interactive", "--link",
		"--no-clobber", "--no-dereference", "--recursive", "--remove-destination",
		"--strip-trailing-slashes", "--symbolic-link", "--verbose", "--one-file-system",
		"--archive", "--attributes-only", "--debug", "--help", "--version", "--no-target-directory",
		"--parents", "--backup"),
	"mv": opts("--force", "--interactive", "--no-clobber", "--no-target-directory",
		"--strip-trailing-slashes", "--verbose", "--debug", "--help", "--version", "--backup"),
	"install": opts("--compare", "--directory", "--no-target-directory", "--preserve-timestamps",
		"--strip", "--verbose", "--debug", "--help", "--version", "--backup", "--context"),
}

func copyLongValueOption(name, opt string) bool {
	_, values := copyValueOptions(name)
	for _, v := range values {
		if opt == v {
			return true
		}
	}
	return false
}

func copyLongKnownOption(name, opt string) bool {
	return copyLongValueOption(name, opt) || copyLongOptionalValueOption(opt) || copyLongFlagOpts[name].has(opt)
}

func copyTargetsFailClosed(name string, args []shellWord) bool {
	valueShorts, _ := copyValueOptions(name)
	endOpts := false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if endOpts || w == "" || w == "-" || !strings.HasPrefix(w, "-") {
			continue
		}
		if strings.HasPrefix(w, "--") {
			opt, _, hasEq := strings.Cut(w, "=")
			if !copyLongKnownOption(name, opt) {
				return true
			}
			if name == "cp" && opt == "--parents" ||
				(name == "cp" || name == "mv" || name == "install") && opt == "--backup" {
				return true
			}
			if copyLongValueOption(name, opt) && !hasEq && i+1 < len(args) {
				i++
			}
			continue
		}
		letters := w[1:]
		for k := 0; k < len(letters); k++ {
			c := letters[k]
			if c == 'b' || name == "install" && (c == 'C' || c == 'D') {
				return true
			}
			if strings.IndexByte(valueShorts, c) >= 0 {
				if k+1 == len(letters) && i+1 < len(args) {
					i++
				}
				break
			}
		}
	}
	return false
}

// copyTargets judges cp/mv/install destinations and truncate/shred operands.
// Options that create derived or backup files name no path this guard can see,
// so they fail closed.
func installDirectoryMode(args []shellWord) bool {
	valueShorts, _ := copyValueOptions("install")
	endOpts := false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if endOpts || w == "" || w == "-" || !strings.HasPrefix(w, "-") {
			continue
		}
		if strings.HasPrefix(w, "--") {
			opt, _, hasEq := strings.Cut(w, "=")
			if len(opt) > 2 && strings.HasPrefix("--directory", opt) {
				return true
			}
			if copyLongValueOption("install", opt) && !hasEq && i+1 < len(args) {
				i++
			}
			continue
		}
		letters := w[1:]
		for k := 0; k < len(letters); k++ {
			c := letters[k]
			if c == 'd' {
				return true
			}
			if strings.IndexByte(valueShorts, c) >= 0 {
				if k+1 == len(letters) && i+1 < len(args) {
					i++
				}
				break
			}
		}
	}
	return false
}

func installDirectoryTargets(args []shellWord) ([]string, bool) {
	valueShorts, _ := copyValueOptions("install")
	endOpts := false
	var out []string
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if !endOpts && w == "-" {
			continue
		}
		if !endOpts && strings.HasPrefix(w, "-") {
			if strings.HasPrefix(w, "--") {
				opt, _, hasEq := strings.Cut(w, "=")
				if copyLongValueOption("install", opt) && !hasEq && i+1 < len(args) {
					i++
				}
				continue
			}
			letters := w[1:]
			for k := 0; k < len(letters); k++ {
				if strings.IndexByte(valueShorts, letters[k]) >= 0 {
					if k+1 == len(letters) && i+1 < len(args) {
						i++
					}
					break
				}
			}
			continue
		}
		if p := rawPath(w); p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

func copyTargets(name string, args []shellWord) ([]string, bool) {
	if copyTargetsFailClosed(name, args) {
		return nil, false
	}
	if name == "install" && installDirectoryMode(args) {
		return installDirectoryTargets(args)
	}
	var dirs []string
	rest := args
	if name == "cp" || name == "mv" || name == "install" {
		dirs, rest = splitTargetDirectory(name, args)
	}
	if len(dirs) > 0 {
		var out []string
		for _, dir := range dirs {
			if p := commandDestinationPath(dir); p != "" {
				out = append(out, p)
			}
		}
		return out, true
	}
	if name == "truncate" || name == "shred" {
		return operandTargetsSkipping(rest, valueOpts)
	}
	var operands []string
	endOpts := false
	for _, w := range rest {
		if !endOpts && w.text == "--" {
			endOpts = true
			continue
		}
		if !endOpts && (w.text == "" || strings.HasPrefix(w.text, "-")) {
			continue
		}
		operands = append(operands, w.text)
	}
	if len(operands) == 0 {
		return nil, true
	}
	last := operands[len(operands)-1]
	out := []string{}
	if p := commandDestinationPath(last); p != "" {
		out = append(out, p)
	}
	// mv removes its sources, so a source that was never read is a write too.
	if name == "mv" {
		for _, src := range operands[:len(operands)-1] {
			if p := rawPath(src); p != "" {
				out = append(out, p)
			}
		}
	}
	return out, true
}

// modeTargets handles chmod/chown/chgrp/chflags. The first operand is the mode
// or owner unless --reference makes the operands paths.
func resolveLongOption(option string, candidates ...string) (string, bool) {
	for _, candidate := range candidates {
		if option == candidate {
			return candidate, true
		}
	}
	match := ""
	matches := 0
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, option) {
			match, matches = candidate, matches+1
		}
	}
	if matches == 1 && len(option) > 2 {
		return match, true
	}
	return "", false
}

func symbolicMode(s string) bool {
	if s == "" || (s[0] != '-' && s[0] != '+' && s[0] != '=') {
		return false
	}
	for _, part := range strings.Split(s, ",") {
		if len(part) < 2 || (part[0] != '-' && part[0] != '+' && part[0] != '=') {
			return false
		}
		for _, r := range part[1:] {
			if !strings.ContainsRune("rwxXstugoa", r) {
				return false
			}
		}
	}
	return true
}

func modeTargets(_ string, args []shellWord) ([]string, bool) {
	mode, reference := false, false
	endOpts := false
	var out []string
	for j := 0; j < len(args); j++ {
		w := args[j].text
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if !endOpts && !mode && !reference && symbolicMode(w) {
			mode = true
			continue
		}
		if !endOpts && (w == "" || strings.HasPrefix(w, "-")) {
			opt := optionName(w)
			matched, ok := resolveLongOption(opt, "--reference", "--recursive", "--changes", "--silent",
				"--quiet", "--verbose", "--no-preserve-root", "--preserve-root", "--help", "--version")
			if ok && matched == "--recursive" || strings.HasPrefix(opt, "-") && !strings.HasPrefix(opt, "--") && strings.ContainsRune(opt[1:], 'R') {
				return nil, false
			}
			if opt == "-r" || (ok && matched == "--reference") {
				reference = true
				if !strings.Contains(w, "=") && j+1 < len(args) {
					j++
				}
				continue
			}
			if valueOption(w) && j+1 < len(args) {
				j++
			}
			continue
		}
		if !mode && !reference {
			mode = true
			continue
		}
		if p := rawPath(w); p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

func patchTargets(_ string, args []shellWord) ([]string, bool) {
	named := false
	dryRun := false
	endOpts := false
	var out []string
	for j := 0; j < len(args); j++ {
		w := args[j].text
		if w == "" {
			continue
		}
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(w, "-") {
			name := optionName(w)
			if patchOutputOption(name) {
				return nil, false
			}
			if strings.HasPrefix(w, "--") && !patchValueOption(name) && !patchFlagOpts.has(name) {
				return nil, false
			}
			if name == "--dry-run" {
				dryRun = true
			}
			if patchValueOption(name) && !strings.Contains(w, "=") && j+1 < len(args) {
				j++
			}
			continue
		}
		named = true
		if p := rawPath(w); p != "" {
			out = append(out, p)
		}
	}
	if !named {
		return nil, false
	}
	if dryRun {
		return nil, true
	}
	for _, p := range out {
		out = append(out, p+".orig", p+".rej", p+".rej.orig")
	}
	return out, true
}

func sortTargets(_ string, args []shellWord) ([]string, bool) {
	var out []string
	for j := 0; j < len(args); j++ {
		w := args[j].text
		if w == "--" {
			break
		}
		switch {
		case w == "-o" || w == "--output":
			if j+1 < len(args) {
				j++
				if p := rawPath(args[j].text); p != "" {
					out = append(out, p)
				}
			}
		case strings.HasPrefix(w, "--output="):
			if p := rawPath(strings.TrimPrefix(w, "--output=")); p != "" {
				out = append(out, p)
			}
		case strings.HasPrefix(w, "--"):
			opt, val, hasEq := strings.Cut(w, "=")
			if strings.HasPrefix("--compress-program", opt) && len(opt) > 2 {
				return nil, false
			}
			if !sortLongKnown(opt) {
				return nil, false
			}
			if opt == "--temporary-directory" {
				if !hasEq {
					if j+1 >= len(args) {
						return nil, false
					}
					j++
					val = args[j].text
				}
				if p := rawPath(val); p != "" {
					out = append(out, p)
				}
				continue
			}
			if sortLongValue.has(opt) && !hasEq {
				if j+1 >= len(args) {
					return nil, false
				}
				j++
			}
		case strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && len(w) > 1:
			letters := w[1:]
			for k := 0; k < len(letters); k++ {
				c := letters[k]
				if c == 'o' {
					value := letters[k+1:]
					if value == "" && j+1 < len(args) {
						j++
						value = args[j].text
					}
					if p := rawPath(value); p != "" {
						out = append(out, p)
					}
					break
				}
				if strings.IndexByte("ktST", c) >= 0 {
					if c == 'T' {
						value := letters[k+1:]
						if value == "" && j+1 < len(args) {
							j++
							value = args[j].text
						}
						if p := rawPath(value); p != "" {
							out = append(out, p)
						}
					} else if k+1 == len(letters) && j+1 < len(args) {
						j++
					}
					break
				}
			}
		}
	}
	return out, true
}

var (
	sortLongValue = opts("--key", "--field-separator", "--buffer-size", "--temporary-directory",
		"--files0-from", "--parallel", "--batch-size", "--compress-program", "--random-source",
		"--sort")
	sortLongFlag = opts("--reverse", "--unique", "--ignore-leading-blanks", "--ignore-case",
		"--dictionary-order", "--ignore-nonprinting", "--numeric-sort", "--general-numeric-sort",
		"--human-numeric-sort", "--month-sort", "--version-sort", "--random-sort", "--stable",
		"--zero-terminated", "--debug", "--help", "--version", "--merge", "--check")
)

func uniqTargets(args []shellWord) ([]string, bool) {
	valueOpts := opts("-f", "-s", "-w", "--skip-fields", "--skip-chars", "--check-chars")
	var operands []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(w, "-") && w != "-" {
			if valueOpts.has(optionName(w)) && !strings.Contains(w, "=") {
				if i+1 >= len(args) {
					return nil, false
				}
				i++
			}
			continue
		}
		operands = append(operands, w)
	}
	if len(operands) < 2 {
		return nil, true
	}
	p := rawPath(operands[len(operands)-1])
	if p == "" {
		return nil, false
	}
	return []string{p}, true
}

func sortLongKnown(opt string) bool {
	return sortLongValue.has(opt) || sortLongFlag.has(opt)
}

func findTargets(_ string, args []shellWord) ([]string, bool) {
	for _, w := range args {
		switch w.text {
		case "-exec", "-execdir", "-ok", "-okdir", "-delete",
			"-fprint", "-fprint0", "-fprintf", "-fls":
			return nil, false
		}
	}
	return nil, true
}

func ddTargets(_ string, args []shellWord) ([]string, bool) {
	var out []string
	for _, w := range args {
		if strings.HasPrefix(w.text, "of=") {
			if p := rawPath(strings.TrimPrefix(w.text, "of=")); p != "" {
				out = append(out, p)
			}
		}
	}
	return out, true
}

// inplaceForbidden covers perl/ruby: -i rewrites the input in place and its
// backup name is not always visible in the command.
func inplaceForbidden(_ string, args []shellWord) ([]string, bool) {
	for _, w := range args {
		if w.text == "-i" || strings.HasPrefix(w.text, "-i") && !strings.HasPrefix(w.text, "--") || shortClusterHas(w.text, 'i') {
			return nil, false
		}
	}
	return nil, true
}

func awkOnly(_ string, args []shellWord) ([]string, bool) {
	if awkInPlace(args) {
		return nil, false
	}
	return nil, true
}

func failClosed(_ string, _ []shellWord) ([]string, bool) { return nil, false }

// sqlite3 opens its first file operand as the database. Any statement can
// write it, so the file needs a read license; :memory: writes no file. The
// -readonly flag is judged as a write too, which over-blocks and never under.
func sqliteTargets(_ string, args []shellWord) ([]string, bool) {
	valueOpts := opts("-init", "-cmd", "-separator", "-nullvalue", "-mmap", "-vfs")
	db, sqlSeen := "", false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		if strings.HasPrefix(w, "-") {
			if valueOpts.has(optionName(w)) && !strings.Contains(w, "=") {
				i++
			}
			continue
		}
		if db == "" {
			if w == ":memory:" {
				db = w
			} else if p := rawPath(w); p != "" {
				db = p
			}
			continue
		}
		sqlSeen = true
	}
	// SQL from stdin can ATTACH or .output any path the command does not name,
	// so only inline SQL after the database operand is judged statically.
	if db == "" || !sqlSeen {
		return nil, false
	}
	if db == ":memory:" {
		return nil, true
	}
	return []string{db}, true
}

// commandWriteExtractors is the tool registry. Related tools share one
// extractor; a command absent from the table writes no file by itself.
var commandWriteExtractors = map[string]writeExtractor{
	"tee": operandTargets, "touch": touchTargets,
	"cp": copyTargets, "mv": copyTargets, "install": copyTargets,
	"truncate": copyTargets, "shred": copyTargets,
	"rm": rmTargets, "unlink": operandTargets, "rmdir": operandTargets,
	"mkdir": operandTargets, "ln": operandTargets, "link": operandTargets, "mkfifo": operandTargets,
	"perl": inplaceForbidden, "ruby": inplaceForbidden,
	"sort": sortTargets, "chmod": modeTargets, "chown": modeTargets,
	"chgrp": modeTargets, "chflags": modeTargets,
	"patch": patchTargets, "find": findTargets, "dd": ddTargets, "uniq": fromArgs(uniqTargets),
	"sed": fromArgs(sedInPlaceTargets), "curl": fromArgs(curlTargets), "wget": fromArgs(wgetTargets),
	"rsync": fromArgs(rsyncTargets), "tar": fromArgs(tarTargets), "unzip": fromArgs(unzipTargets),
	"openssl": fromArgs(opensslCommandTargets), "git": fromArgs(gitWriteTargets),
	"sqlite3": sqliteGuardedTargets,
	"gzip":    compressionTargets, "gunzip": compressionTargets, "bzip2": compressionTargets,
	"bunzip2": compressionTargets, "xz": compressionTargets, "unxz": compressionTargets, "zip": compressionTargets,
	"xargs": failClosed, "awk": awkOnly, "gawk": awkOnly, "eval": failClosed,
}

// writeExtractorFor resolves a GNU-prefixed binary (gsed, gcp, ginstall) to the
// name it mirrors. The exact lookup runs first so gzip and gawk keep their own
// extractors, and a name whose stripped form is no writer (git, go, grep) is
// still unknown.
func writeExtractorFor(name string) (writeExtractor, bool) {
	if extract, ok := commandWriteExtractors[name]; ok {
		return extract, true
	}
	if strings.HasPrefix(name, "g") {
		extract, ok := commandWriteExtractors[name[1:]]
		return extract, ok
	}
	return nil, false
}

var readOnlyCommands = stringKeySet(
	"echo", "printf", "cat", "head", "tail", "grep", "egrep", "fgrep",
	"wc", "ls", "stat", "file", "pwd", "true", "false", "test", "[", "id",
	"whoami", "date", "uname", "sleep", "seq", "cut", "tr", "comm", "diff", "cmp",
	"md5sum", "sha1sum", "sha256sum", "shasum", "cksum", "readlink", "realpath", "basename",
	"dirname", "which", "type", "ps", "df", "du", "lsof", "netstat", "ss", "ip", "ifconfig",
	"ping", "getent", "printenv", "sh", "bash", "zsh", "dash", "ksh", "fish", ".", "source",
	":", "break", "continue", "return", "shift", "set", "unset", "export", "local", "readonly",
	"read", "exit", "ulimit", "wait", "umask", "alias", "unalias", "hash",
)

// commandWriteTargets names files written by shell commands that carry no
// redirect. Only destinations are judged: a copy source is a read, not a write.
// Commands outside the explicit read-only allowlist fail closed because their
// side effects cannot be named statically.
func commandWriteTargets(cmd string) ([]string, bool) {
	return commandWriteTargetsWords(shellWords(cmd))
}

func commandWriteTargetsWords(words []shellWord) ([]string, bool) {
	var out []string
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
		name, at, wrapped, ok := commandName(words, i)
		if !ok {
			return nil, false
		}
		out = append(out, wrapped...)
		if at >= len(words) || words[at].text == "" {
			continue
		}
		i = at
		end := i + 1
		for end < len(words) && !words[end].sep {
			end++
		}
		args := words[i+1 : end]
		if shellRunnerCommands.has(name) {
			targets, ok := argvShellWriteTargets(args)
			if !ok {
				return nil, false
			}
			out = append(out, targets...)
			continue
		}
		if extract, ok := writeExtractorFor(name); ok {
			targets, ok := extract(name, args)
			if !ok {
				return nil, false
			}
			out = append(out, targets...)
			continue
		}
		if readOnlyCommands.has(name) || versionOnlyCommand(name, args) {
			continue
		}
		return nil, false
	}
	return out, true
}

var versionOnlyCommands = stringKeySet("python", "python3", "node", "nodejs", "perl", "ruby", "php", "deno", "bun")

func versionOnlyCommand(name string, args []shellWord) bool {
	if !versionOnlyCommands.has(name) || len(args) == 0 {
		return false
	}
	for _, arg := range args {
		switch arg.text {
		case "--version", "-V", "--help", "-h":
		default:
			return false
		}
	}
	return true
}

var shellControlKeywords = stringKeySet("if", "then", "elif", "else", "fi", "while", "until", "do", "done", "for", "select", "case", "esac", "in", "function", "coproc")

// compressionTargets names files rewritten by stream compressors. Compressors
// replace their file operands in place (or create a sibling archive), so each
// operand is a write. Stdout and list/test modes write no file; a mode whose
// operands cannot be named fails closed.
var compressorLongOpts = []string{
	"--stdout", "--to-stdout", "--list", "--test", "--decompress", "--uncompress",
	"--force", "--keep", "--best", "--fast", "--verbose", "--quiet", "--name", "--no-name",
	"--recursive", "--suffix", "--help", "--version", "--license", "--synchronous", "--rsyncable", "--extreme",
}

func compressionTargets(name string, args []shellWord) ([]string, bool) {
	if name == "zip" {
		return zipTargets(args)
	}
	suffix := ".gz"
	decompress := false
	switch name {
	case "gunzip":
		decompress = true
	case "bzip2", "bunzip2":
		suffix = ".bz2"
		decompress = name == "bunzip2"
	case "xz", "unxz":
		suffix = ".xz"
		decompress = name == "unxz"
	}
	readOnly := false
	endOptions := false
	var operands []string
	for _, w := range args {
		t := w.text
		if t == "" {
			continue
		}
		if !endOptions && t == "--" {
			endOptions = true
			continue
		}
		if !endOptions && t[0] == '-' {
			if t == "-" {
				continue
			}
			if strings.HasPrefix(t, "--") {
				matched, ok := resolveLongOption(optionName(t), compressorLongOpts...)
				if !ok {
					return nil, false
				}
				switch matched {
				case "--stdout", "--to-stdout", "--list", "--test", "--help", "--version", "--license":
					readOnly = true
				case "--decompress", "--uncompress":
					decompress = true
				case "--recursive", "--suffix":
					return nil, false
				}
				continue
			}
			for _, ch := range t[1:] {
				switch ch {
				case 'c', 'l', 't', 'h', 'V':
					readOnly = true
				case 'd':
					decompress = true
				case 'S', 'r':
					return nil, false
				case 'f', 'k', 'v', 'q', 'n', 'N', 'e', 's', 'a', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				default:
					return nil, false
				}
			}
			continue
		}
		operands = append(operands, t)
	}
	if readOnly {
		return nil, true
	}
	var out []string
	for _, operand := range operands {
		p := rawPath(operand)
		if p == "" {
			continue
		}
		out = append(out, p)
		if decompress {
			if !strings.HasSuffix(p, suffix) {
				return nil, false
			}
			out = append(out, strings.TrimSuffix(p, suffix))
		} else {
			out = append(out, p+suffix)
		}
	}
	return out, true
}

func zipTargets(args []shellWord) ([]string, bool) {
	readOnly := false
	move, stdinList := false, false
	for _, w := range args {
		t := w.text
		if t == "" {
			continue
		}
		if t == "-lf" || strings.HasPrefix(t, "-lf") {
			return nil, false
		}
		if strings.HasPrefix(t, "--") {
			if t == "--move" {
				move = true
			}
			continue
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			for _, ch := range t[1:] {
				if ch == 'm' {
					move = true
				}
				if ch == '@' {
					stdinList = true
				}
			}
		}
		switch optionName(t) {
		case "--list", "-l", "--test", "-t":
			readOnly = true
		}
	}
	if move && stdinList {
		return nil, false
	}
	if readOnly {
		var operands []shellWord
		for _, w := range args {
			if w.text != "" && !strings.HasPrefix(w.text, "-") {
				operands = append(operands, w)
			}
		}
		if len(operands) <= 1 {
			return nil, true
		}
		out := make([]string, 0, len(operands))
		for _, w := range operands {
			if p := rawPath(w.text); p != "" {
				out = append(out, p)
			}
		}
		return out, true
	}
	var out []string
	for _, w := range args {
		if w.text == "" || strings.HasPrefix(w.text, "-") {
			continue
		}
		if p := rawPath(w.text); p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

// gitWriteTargets judges path operands of git subcommands that overwrite the
// working tree and fails closed for subcommands whose written paths are carried
// inside a patch or a remote ref and cannot be named statically.
var (
	gitValueOption = opts("-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix",
		"--config-env", "--exec-path").has
	gitBoolOption = opts("--bare", "--no-optional-locks", "--no-replace-objects", "--literal-pathspecs",
		"--glob-pathspecs", "--noglob-pathspecs", "--icase-pathspecs", "--no-pager", "-p", "--paginate",
		"-P", "--no-advice", "--version", "--help", "--html-path", "--man-path", "--info-path").has
)

func gitOutputTargets(rest []shellWord) ([]string, bool) {
	var out []string
	for i := 0; i < len(rest); i++ {
		text := rest[i].text
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "--output=") {
			p := commandDestinationPath(strings.TrimPrefix(text, "--output="))
			if p == "" {
				return nil, false
			}
			out = append(out, p)
			continue
		}
		if strings.HasPrefix(text, "-o=") {
			p := commandDestinationPath(strings.TrimPrefix(text, "-o="))
			if p == "" {
				return nil, false
			}
			out = append(out, p)
			continue
		}
		if strings.HasPrefix(text, "-o") && len(text) > 2 {
			p := commandDestinationPath(strings.TrimPrefix(text, "-o"))
			if p == "" {
				return nil, false
			}
			out = append(out, p)
			continue
		}
		name := optionName(text)
		if name != "-o" && name != "--output" {
			continue
		}
		if i+1 >= len(rest) {
			return nil, false
		}
		p := commandDestinationPath(rest[i+1].text)
		if p == "" {
			return nil, false
		}
		out = append(out, p)
		i++
	}
	return out, true
}

// gitWriteTargets judges path operands of git subcommands that overwrite the
// working tree and fails closed for subcommands whose written paths are carried
// inside a patch or a remote ref and cannot be named statically.
// gitSubWrites reports whether a subcommand can change the worktree or index.
// A global -C, --git-dir or --work-tree hides that write from path parsing.
func gitSubWrites(sub string) bool {
	switch sub {
	case "status", "log", "show", "diff", "ls-files", "branch", "remote",
		"rev-parse", "cat-file", "describe", "blame", "grep":
		return false
	}
	return true
}

func gitWriteTargets(args []shellWord) ([]string, bool) {
	var globalPathOptions []string
	subIdx := -1
	for i := 0; i < len(args); i++ {
		text := args[i].text
		if text == "" || text == "--" {
			return nil, false
		}
		if !strings.HasPrefix(text, "-") {
			subIdx = i
			break
		}
		name := optionName(text)
		if name == "-c" || strings.HasPrefix(name, "-c") || strings.HasPrefix(name, "--config") {
			return nil, false
		}
		if name == "-C" || strings.HasPrefix(name, "-C") || name == "--git-dir" || name == "--work-tree" {
			globalPathOptions = append(globalPathOptions, text)
			if !strings.Contains(text, "=") && !(strings.HasPrefix(name, "-C") && len(name) > 2) {
				if i+1 >= len(args) {
					return nil, false
				}
				i++
			}
			continue
		}
		if gitValueOption(name) {
			if !strings.Contains(text, "=") {
				if i+1 >= len(args) {
					return nil, false
				}
				i++
			}
			continue
		}
		if gitBoolOption(name) || len(text) > 2 && (strings.HasPrefix(text, "-C") || strings.HasPrefix(text, "-c")) {
			continue
		}
		return nil, false
	}
	if subIdx < 0 {
		return nil, false
	}
	sub := args[subIdx].text
	if len(globalPathOptions) > 0 && (gitSubWrites(sub) || gitOutputSubs.has(sub)) {
		return nil, false
	}
	rest := args[subIdx+1:]
	sep := -1
	for i, word := range rest {
		if word.text == "--" {
			sep = i
			break
		}
	}
	switch sub {
	case "checkout", "restore":
		if sep < 0 || sep+1 >= len(rest) {
			return nil, false
		}
		var out []string
		for _, word := range rest[sep+1:] {
			if word.text == "" || strings.HasPrefix(word.text, "-") {
				return nil, false
			}
			p := commandDestinationPath(word.text)
			if p == "" {
				return nil, false
			}
			out = append(out, p)
		}
		return out, true
	case "clone":
		return gitCloneTargets(rest)
	case "bundle":
		if len(rest) < 2 || rest[0].text != "create" {
			return nil, false
		}
		p := commandDestinationPath(rest[1].text)
		if p == "" {
			return nil, false
		}
		return []string{p}, true
	}
	if gitOutputSubs.has(sub) {
		return gitOutputTargets(rest)
	}
	if gitFailClosedSubs.has(sub) {
		return nil, false
	}
	if gitReadOnlySubs.has(sub) {
		return nil, true
	}
	return nil, false
}

var (
	gitOutputSubs     = stringKeySet("archive", "diff", "show", "log")
	gitReadOnlySubs   = stringKeySet("status", "log", "show", "diff", "ls-files", "rev-parse", "cat-file", "describe", "blame", "grep", "show-ref", "for-each-ref", "ls-tree", "ls-remote", "merge-base", "rev-list", "name-rev", "var", "version", "help", "count-objects", "check-ignore", "diff-tree", "diff-index", "diff-files")
	gitFailClosedSubs = stringKeySet("clean", "config", "format-patch", "reset",
		"apply", "am", "stash", "merge", "merge-file", "rebase", "pull", "cherry-pick", "revert",
		"switch", "worktree", "submodule", "init", "update-index", "checkout-index", "sparse-checkout",
		"rm", "mv")
)

// awkInPlace reports whether awk/gawk rewrites its input files via -i inplace.
// gitCloneTargets judges the final operand, not the first one: clone options
// such as -b consume a value before the repository URL. Hidden writer options
// fail closed, and unmodeled options fail closed too.
func gitCloneTargets(rest []shellWord) ([]string, bool) {
	var operands []string
	for i := 0; i < len(rest); i++ {
		text := rest[i].text
		if text == "" {
			continue
		}
		if text == "--" {
			for _, word := range rest[i+1:] {
				if word.text != "" {
					operands = append(operands, word.text)
				}
			}
			break
		}
		if !strings.HasPrefix(text, "-") {
			operands = append(operands, text)
			continue
		}
		name := optionName(text)
		if name == "--separate-git-dir" || name == "--template" {
			return nil, false
		}
		hasValue := strings.IndexByte(text, '=') >= 0
		if gitValueOption(name) || gitCloneValueOption(name) {
			if !hasValue {
				if i+1 >= len(rest) {
					return nil, false
				}
				i++
			}
			continue
		}
		if gitBoolOption(name) || gitCloneBoolOption(name) {
			if hasValue {
				return nil, false
			}
			continue
		}
		return nil, false
	}
	if len(operands) < 2 {
		return nil, false
	}
	p := commandDestinationPath(operands[len(operands)-1])
	if p == "" {
		return nil, false
	}
	return []string{p}, true
}

var (
	gitCloneValueOption = opts("-b", "--branch", "-o", "--origin", "-u", "--upload-pack", "--depth",
		"--shallow-since", "--shallow-exclude", "--jobs", "-j", "--filter",
		"--server-option", "--config", "-c", "--file", "--bundle-uri",
		"--reference", "--reference-if-able").has
	gitCloneBoolOption = opts("--bare", "--mirror", "--no-checkout", "--single-branch",
		"--no-single-branch", "--no-tags", "--recurse-submodules", "--recursive",
		"--shallow-submodules", "--no-shallow-submodules", "--remote-submodules",
		"--no-remote-submodules", "--resolve-undo", "--no-resolve-undo",
		"--verbose", "-v", "--quiet", "-q", "--progress", "--no-progress",
		"--local", "--no-local", "--hardlinks", "--no-hardlinks", "--shared",
		"--reject-shallow", "--no-reject-shallow", "--sparse", "--no-sparse",
		"--ipv4", "--ipv6", "--also-filter-submodules", "--no-also-filter-submodules").has
)

func awkInPlace(args []shellWord) bool {
	for _, w := range args {
		t := w.text
		if t == "-i" || strings.HasPrefix(t, "--include") {
			return true
		}
		if strings.HasPrefix(t, "-i") && len(t) > 2 && strings.Contains(strings.ToLower(t[2:]), "inplace") {
			return true
		}
	}
	return false
}

var sedLongFlagOpts = opts("--quiet", "--silent", "--separate", "--sandbox", "--unbuffered",
	"--null-data", "--zero-terminated", "--follow-symlinks", "--posix", "--debug",
	"--help", "--version", "--binary", "--regexp-extended")

// sedInPlaceTargets names every file sed writes: the operands `sed -i`
// rewrites, and any file a `w` command in the script writes. The script operand
// is not a file, -e carries the script inline, and -f carries a script file
// whose contents this guard cannot read, so -f fails closed.
func sedInPlaceTargets(args []shellWord) ([]string, bool) {
	inPlace, scriptGiven, endOpts := false, false, false
	var operands, scripts []string
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			operands = append(operands, w)
			continue
		}
		switch {
		case w == "--in-place":
			inPlace = true
		case strings.HasPrefix(w, "--in-place="):
			if v := strings.TrimPrefix(w, "--in-place="); v != "" {
				return nil, false
			}
			inPlace = true
		case strings.HasPrefix(w, "--"):
			opt, val, hasEq := strings.Cut(w, "=")
			switch opt {
			case "--expression":
				scriptGiven = true
				if hasEq {
					scripts = append(scripts, val)
				} else {
					if i+1 >= len(args) {
						return nil, false
					}
					scripts = append(scripts, args[i+1].text)
					i++
				}
			case "--file":
				return nil, false
			case "--line-length":
				if !hasEq {
					if i+1 >= len(args) {
						return nil, false
					}
					i++
				}
			default:
				if !sedLongFlagOpts.has(opt) || hasEq {
					return nil, false
				}
			}
		case strings.HasPrefix(w, "-") && len(w) > 1:
			// Short options cluster, and -e/-f/-i take the rest of the word as
			// their argument: -ne s/a/b/, -e's/a/b/', -nf script, -i.bak.
			letters := w[1:]
			for k := 0; k < len(letters); k++ {
				switch letters[k] {
				case 'e':
					scriptGiven = true
					if k+1 < len(letters) {
						scripts = append(scripts, letters[k+1:])
					} else {
						if i+1 >= len(args) {
							return nil, false
						}
						scripts = append(scripts, args[i+1].text)
						i++
					}
					k = len(letters)
				case 'f':
					return nil, false
				case 'i':
					// A backup suffix would write an unlicensed path.
					if k+1 < len(letters) {
						return nil, false
					}
					inPlace = true
					k = len(letters)
				}
			}
		default:
			operands = append(operands, w)
		}
	}
	// Without -e the first operand is the script; only the rest are files.
	if !scriptGiven && len(operands) > 0 {
		scripts = append(scripts, operands[0])
		operands = operands[1:]
	}
	var out []string
	for _, script := range scripts {
		targets, ok := sedScriptWrites(script)
		if !ok {
			return nil, false
		}
		out = append(out, targets...)
	}
	if inPlace {
		for _, o := range operands {
			if p := rawPath(o); p != "" {
				out = append(out, p)
			}
		}
	}
	return out, true
}

// sedScriptWrites names the files a sed script writes. The w/W command and
// flag take a target that runs to the end of the line, so it may contain
// spaces. The e command and flag run shell text whose writes cannot be named.
// A script whose write target cannot be named fails closed.
func sedScriptWrites(script string) ([]string, bool) {
	var out []string
	for i := 0; i < len(script); {
		switch c := script[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '{' || c == '}':
			i++
		case c == 'w' || c == 'W':
			target, next, ok := sedWriteTarget(script, i+1)
			if !ok {
				return nil, false
			}
			if p := rawPath(target); p != "" {
				out = append(out, p)
			}
			i = next
		case c == 's' || c == 'y':
			// s<d>regexp<d>replacement<d>flags and y<d>source<d>dest<d>flags.
			if i+1 >= len(script) {
				return out, true
			}
			delim := script[i+1]
			j := i + 2
			for n := 0; n < 2 && j < len(script); n++ {
				for j < len(script) && script[j] != delim {
					if script[j] == '\\' {
						j++
					}
					j++
				}
				j++
			}
			end := j
			for end < len(script) && script[end] != '\n' && script[end] != ';' && script[end] != '}' {
				end++
			}
			for ; j < end; j++ {
				switch script[j] {
				case 'e':
					return nil, false
				case 'w', 'W':
					target, next, ok := sedWriteTarget(script, j+1)
					if !ok {
						return nil, false
					}
					if p := rawPath(target); p != "" {
						out = append(out, p)
					}
					j = next - 1
				}
			}
			i = end
		case c == 'e':
			return nil, false
		default:
			i++
		}
	}
	return out, true
}

func sedWriteTarget(script string, from int) (string, int, bool) {
	j := from
	for j < len(script) && (script[j] == ' ' || script[j] == '\t') {
		j++
	}
	end := strings.IndexByte(script[j:], '\n')
	if end < 0 {
		target := strings.TrimRight(script[j:], " \t")
		if target == "" {
			return "", len(script), false
		}
		return target, len(script), true
	}
	target := strings.TrimRight(script[j:j+end], " \t")
	if target == "" {
		return "", j + end, false
	}
	return target, j + end, true
}

// shortClusterHas reports whether a short-option cluster contains r. GNU sed
// accepts -i anywhere in the cluster (-Ei, -ri, -ni), so a prefix test misses it.
func shortClusterHas(w string, r byte) bool {
	if len(w) < 3 || w[0] != '-' || w[1] == '-' {
		return false
	}
	return strings.IndexByte(w[2:], r) >= 0
}

// curlWriterOpts are curl options whose value names a written file.
var curlWriterOpts = opts("-c", "--cookie-jar", "-D", "--dump-header", "--trace", "--trace-ascii",
	"--libcurl", "--hsts", "--etag-save", "--alt-svc", "--trace-config", "--stderr")

// curlTargets names files curl writes. -O derives the name from the URL at run
// time, so it cannot be named here and fails closed. -c/-D/--trace/-ascii/--libcurl
// write a file too; "-" is a stream, not a file.
func curlWriteOutRisk(format string) bool {
	low := strings.ToLower(strings.TrimSpace(format))
	return strings.Contains(low, "%output{") || strings.HasPrefix(low, "@")
}

func curlTargets(args []shellWord) ([]string, bool) {
	var out []string
	// names collects -o/--output arguments, which --output-dir relocates.
	var names []string
	outputDir := ""
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		switch {
		case w == "--output-dir" || strings.HasPrefix(w, "--output-dir="):
			if v := strings.TrimPrefix(w, "--output-dir="); v != w {
				outputDir = v
			} else if i+1 < len(args) {
				outputDir = args[i+1].text
				i++
			}
		case w == "-O" || w == "--remote-name" || strings.HasPrefix(w, "--remote-name-"):
			return nil, false
		case w == "--config" || strings.HasPrefix(w, "--config=") ||
			(w != "--" && strings.HasPrefix(w, "-K") && !strings.HasPrefix(w, "--")):
			return nil, false
		case w == "--write-out" || w == "-w":
			if i+1 >= len(args) || curlWriteOutRisk(args[i+1].text) {
				return nil, false
			}
			i++
			continue
		case strings.HasPrefix(w, "--write-out="):
			if curlWriteOutRisk(strings.TrimPrefix(w, "--write-out=")) {
				return nil, false
			}
			continue
		case strings.HasPrefix(w, "-w") && len(w) > 2 && !strings.HasPrefix(w, "--"):
			if curlWriteOutRisk(w[2:]) {
				return nil, false
			}
			continue
		case curlWriterOpts.has(w):
			if i+1 >= len(args) {
				return nil, false
			}
			if value := args[i+1].text; value != "-" {
				if p := rawPath(value); p != "" {
					out = append(out, p)
				}
			}
			i++
		case w == "-o" || w == "--output":
			if i+1 >= len(args) {
				return nil, false
			}
			names = append(names, args[i+1].text)
			i++
		case strings.HasPrefix(w, "--output="):
			names = append(names, strings.TrimPrefix(w, "--output="))
		case strings.HasPrefix(w, "--") && strings.Contains(w, "="):
			opt, value, _ := strings.Cut(w, "=")
			if curlWriterOpts.has(opt) && value != "-" {
				if p := rawPath(value); p != "" {
					out = append(out, p)
				}
			}
		case strings.HasPrefix(w, "-o") && len(w) > 2:
			names = append(names, w[2:])
		case strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && len(w) > 2:
			// Clustered shorts such as -sSo FILE, -fsSD FILE or -sc FILE hide
			// -o/-O and the -c/-D file writers. Other value options consume the
			// rest of the cluster so their values are not read as flags.
			cluster := w[1:]
			for k := 0; k < len(cluster); k++ {
				c := cluster[k]
				if c == 'O' || c == 'K' {
					return nil, false
				}
				if c == 'o' || c == 'c' || c == 'D' {
					value := cluster[k+1:]
					if value == "" {
						if i+1 >= len(args) {
							return nil, false
						}
						value = args[i+1].text
						i++
					}
					if c == 'o' {
						names = append(names, value)
					} else if value != "-" {
						if p := rawPath(value); p != "" {
							out = append(out, p)
						}
					}
					k = len(cluster)
					continue
				}
				if c == 'w' {
					value := cluster[k+1:]
					if value == "" {
						if i+1 >= len(args) {
							return nil, false
						}
						value = args[i+1].text
						i++
					}
					if curlWriteOutRisk(value) {
						return nil, false
					}
					break
				}
				if strings.IndexByte("AbCdeEFHmPrTuUwxXyYz", c) >= 0 {
					if k+1 == len(cluster) && i+1 < len(args) {
						i++
					}
					break
				}
			}
		}
	}
	// curl stores every --output name under --output-dir, wherever that option
	// appears on the command line.
	for _, name := range names {
		if name == "" || name == "-" {
			continue
		}
		if outputDir != "" {
			name = outputDir + "/" + name
		}
		if p := rawPath(name); p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

// tarTargets names the archive tar writes with -f/--file. List, compare and
// test modes write nothing; a create or an update writes only that archive.
// Extraction overwrites the member names the archive carries, which this guard
// cannot read, so it fails closed.
func tarTargets(args []shellWord) ([]string, bool) {
	if tarRunsCommand(args) {
		return nil, false
	}
	var out []string
	listing, extracting := false, false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		if strings.HasPrefix(w, "--") {
			opt, val, hasEq := strings.Cut(w, "=")
			switch opt {
			case "--list", "--diff", "--compare", "--test-label":
				if hasEq {
					return nil, false
				}
				listing = true
			case "--extract", "--get":
				if hasEq {
					return nil, false
				}
				extracting = true
			case "--file":
				if !hasEq {
					if i+1 >= len(args) {
						return nil, false
					}
					val = args[i+1].text
					i++
				}
				if p := rawPath(val); p != "" {
					out = append(out, p)
				}
			default:
				if opt == "--remove-files" {
					return nil, false
				}
				if tarLongOptionalValueOption(opt) {
					continue
				}
				if !tarLongFlagOption(opt) && !tarLongValueOption(opt) {
					return nil, false
				}
				if tarLongValueOption(opt) && !hasEq {
					if i+1 >= len(args) {
						return nil, false
					}
					i++
				}
			}
			continue
		}
		cluster := ""
		if strings.HasPrefix(w, "-") && len(w) >= 2 {
			cluster = w[1:]
		} else if i == 0 && tarModeCluster(w) {
			// tar accepts a dashless cluster only as its first argument; a later
			// operand such as "tmp" contains mode letters and must stay a path.
			cluster = w
		} else {
			continue
		}
		dashless := !strings.HasPrefix(w, "-")
		// The cluster ends where -f begins its archive name, so a letter that
		// appears inside the path cannot be read as a mode.
		for k, c := range cluster {
			switch c {
			case 't', 'd':
				listing = true
				extracting = true
			case 'x':
				extracting = true
			case 'f':
				letters := cluster
				if k+1 < len(letters) && !dashless {
					if p := rawPath(letters[k+1:]); p != "" {
						out = append(out, p)
					}
				} else if i+1 < len(args) {
					if p := rawPath(args[i+1].text); p != "" {
						out = append(out, p)
					}
					i++
				}
				goto nextArg
			}
		}
	nextArg:
	}
	return tarArchiveTargets(out, listing, extracting)
}

// tarRunsCommand reports whether tar options run an external command: -I,
// --use-compress-program, --to-command, and a checkpoint exec action.
func tarRunsCommand(args []shellWord) bool {
	endOpts := false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			continue
		}
		if strings.HasPrefix(w, "--") {
			opt, value, hasValue := strings.Cut(w, "=")
			switch opt {
			case "--use-compress-program", "--to-command":
				return true
			case "--checkpoint-action":
				if hasValue {
					if value == "exec" || strings.HasPrefix(value, "exec=") {
						return true
					}
				} else if i+1 < len(args) && strings.HasPrefix(args[i+1].text, "exec=") {
					return true
				}
			}
			if hasValue || tarLongOptionalValueOption(opt) {
				continue
			}
			if tarLongValueOption(opt) && i+1 < len(args) {
				i++
			}
			continue
		}
		cluster := ""
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			cluster = w[1:]
		} else if tarModeCluster(w) {
			cluster = w
		} else {
			continue
		}
		for k := 0; k < len(cluster); k++ {
			c := cluster[k]
			if c == 'I' {
				return true
			}
			if strings.IndexByte("fCbFTXKNHgLV", c) >= 0 {
				if k+1 == len(cluster) && i+1 < len(args) {
					i++
				}
				break
			}
		}
	}
	return false
}

var tarLongFlagOpts = opts("--create", "--append", "--update", "--catenate", "--concatenate",
	"--delete", "--verbose", "--gzip", "--gunzip", "--ungzip", "--bzip2", "--xz", "--lzma",
	"--lzip", "--lzop", "--zstd", "--compress", "--auto-compress", "--no-auto-compress",
	"--preserve-permissions", "--same-permissions", "--preserve-order", "--same-order",
	"--keep-old-files", "--skip-old-files", "--overwrite", "--overwrite-dir", "--remove-files",
	"--recursive-unlink", "--absolute-names", "--dereference", "--hard-dereference",
	"--one-file-system", "--ignore-failed-read", "--ignore-zeros", "--read-full-records",
	"--sparse", "--numeric-owner", "--same-owner", "--no-same-owner", "--same-group",
	"--no-same-permissions", "--touch", "--no-overwrite-dir", "--acls", "--xattrs",
	"--selinux", "--show-defaults", "--show-omitted-dirs", "--totals", "--checkpoint",
	"--check-links", "--utc", "--full-time", "--exclude-backups", "--exclude-caches",
	"--exclude-caches-all", "--exclude-caches-under", "--exclude-vcs", "--exclude-vcs-ignores",
	"--no-recursion", "--recursion", "--null", "--no-null", "--verbatim-files-from",
	"--no-verbatim-files-from", "--keep-directory-symlink", "--no-wildcards", "--wildcards",
	"--no-wildcards-match-slash", "--wildcards-match-slash", "--anchored", "--no-anchored",
	"--ignore-case", "--no-ignore-case", "--help", "--version", "--usage")

func tarLongValueOption(opt string) bool {
	switch opt {
	case "--file", "--directory", "--blocking-factor", "--use-compress-program", "--to-command",
		"--info-script", "--new-volume-script", "--tape-length", "--listed-incremental",
		"--files-from", "--exclude-from", "--exclude", "--exclude-tag", "--exclude-tag-all",
		"--exclude-tag-under", "--exclude-ignore", "--exclude-ignore-recursive", "--starting-file",
		"--newer", "--newer-mtime", "--after-date", "--label", "--format", "--checkpoint-action",
		"--warning", "--quoting-style", "--pax-option", "--strip-components", "--transform",
		"--xform", "--owner", "--group", "--mode", "--mtime", "--suffix",
		"--record-size", "--rsh-command", "--index-file":
		return true
	}
	return false
}

// GNU tar accepts these optional arguments only when attached with =.
var tarLongOptionalValueOpts = opts("--backup", "--atime-preserve")

func tarLongOptionalValueOption(opt string) bool { return tarLongOptionalValueOpts.has(opt) }

func tarLongFlagOption(opt string) bool { return tarLongFlagOpts.has(opt) }

// tarModeCluster reports whether a dashless word is a tar mode cluster rather
// than a path. Only words made entirely of tar mode/modifier letters qualify.
func tarModeCluster(w string) bool {
	if w == "" || len(w) < 2 {
		return false
	}
	for _, c := range w {
		switch c {
		case 'c', 'x', 't', 'd', 'f', 'v', 'z', 'j', 'J', 'a', 'p', 'k', 'h', 'o', 'O', 'r', 'u', 'w', 'm', 'S', 'P', 'C', 'b', 'R', 'g', 'G', 'K', 'B', 'N', 'T', 'l', 'A', 's', 'e', 'L', 'F', 'I', 'X', 'H', 'Y', 'Z':
		default:
			return false
		}
	}
	return true
}

// tarArchiveTargets keeps an archive name for a create or update, and refuses a
// mode whose written member names this guard cannot name.
func tarArchiveTargets(out []string, listing, extracting bool) ([]string, bool) {
	if listing {
		return nil, true
	}
	if extracting {
		return nil, false
	}
	return out, true
}

// unzipTargets judges unzip. List, test and pipe modes write nothing; an
// extraction writes member names carried inside the archive, which this guard
// cannot read, so it fails closed.
func unzipTargets(args []shellWord) ([]string, bool) {
	for _, w := range args {
		if opt := optionName(w.text); opt == "-d" || opt == "--dir" {
			return nil, false
		}
	}
	for _, w := range args {
		switch w.text {
		case "-l", "-t", "-p", "-c", "-v", "-Z", "--help":
			return nil, true
		}
	}
	return nil, false
}

var opensslOutfileOpts = opts("-out", "-keyout", "-writerand", "-sess_out", "-keylogfile", "-msgfile",
	"-reqout", "-respout", "-certsout", "-outpubkey", "-secret", "-CAserial")

// opensslCommandTargets names files an openssl subcommand writes through its
// outfile options; directory or unmodeled -out* options fail closed.
func opensslCommandTargets(args []shellWord) ([]string, bool) {
	if len(args) > 0 && args[0].text == "rehash" {
		return nil, false
	}
	var out []string
	add := func(target string) bool {
		p := rawPath(target)
		if p == "" {
			return false
		}
		out = append(out, p)
		return true
	}
	for i := 0; i < len(args); i++ {
		w := args[i].text
		opt, value, hasEq := strings.Cut(w, "=")
		if opt == "-outdir" || opt == "-CAcreateserial" {
			return nil, false
		}
		if opensslOutfileOpts.has(opt) || opensslOutfileOpts.has(w) {
			if hasEq {
				if !add(value) {
					return nil, false
				}
				continue
			}
			if i+1 >= len(args) || !add(args[i+1].text) {
				return nil, false
			}
			i++
			continue
		}
		if strings.HasPrefix(opt, "-out") {
			return nil, false
		}
	}
	return out, true
}

var (
	wgetLongValue = opts("--output-document", "--output-file", "--append-output",
		"--directory-prefix", "--input-file", "--base", "--tries", "--timeout", "--wait",
		"--quota", "--limit-rate", "--header", "--user", "--password", "--http-user",
		"--http-password", "--ftp-user", "--ftp-password", "--proxy-user", "--proxy-password",
		"--referer", "--user-agent", "--post-data", "--post-file", "--body-data", "--body-file",
		"--method", "--load-cookies", "--ca-certificate", "--certificate",
		"--private-key", "--ca-directory", "--bind-address", "--dns-timeout", "--connect-timeout",
		"--read-timeout", "--waitretry", "--level", "--accept", "--reject", "--domains",
		"--exclude-domains", "--follow-tags", "--ignore-tags", "--include-directories",
		"--exclude-directories", "--restrict-file-names", "--cut-dirs",
		"--default-page", "--progress", "--local-encoding", "--remote-encoding",
		"--secure-protocol", "--ciphers", "--warc-header",
		"--warc-max-size", "--warc-dedup", "--output-file", "--append-output")
	wgetLongFlag = opts("--quiet", "--verbose", "--no-verbose", "--background", "--continue",
		"--timestamping", "--no-clobber", "--server-response", "--spider", "--recursive",
		"--delete-after", "--convert-links", "--backup-converted", "--page-requisites",
		"--adjust-extension", "--mirror", "--no-parent", "--no-host-directories",
		"--protocol-directories", "--force-directories", "--no-directories", "--proxy",
		"--no-proxy", "--inet4-only", "--inet6-only", "--no-check-certificate",
		"--check-certificate", "--no-cache", "--no-cookies", "--keep-session-cookies",
		"--save-headers", "--content-disposition", "--trust-server-names",
		"--no-content-disposition", "--auth-no-challenge", "--retry-connrefused",
		"--ignore-length", "--help", "--version", "--no-hsts", "--hsts")
)

func wgetLongKnown(opt string) bool {
	return wgetLongValue.has(opt) || wgetLongFlag.has(opt)
}

// wgetTargets names files wget writes with -O/--output-document. A
// directory prefix changes where a relative document lands, so it is applied
// before the path is judged. Plain wget names the file from the URL and fails
// closed.
func wgetTargets(args []shellWord) ([]string, bool) {
	var namedTargets []string
	named := false
	prefix := ""
	add := func(target string) {
		if target != "" && target != "-" {
			namedTargets = append(namedTargets, target)
		}
	}
	var logTargets []string
	addLog := func(target string) {
		if p := rawPath(target); p != "" {
			logTargets = append(logTargets, p)
		}
	}
	addWarc := func(target string) {
		if target == "" || target == "-" {
			return
		}
		addLog(target)
		if !strings.HasSuffix(target, ".warc.gz") {
			addLog(target + ".warc.gz")
		}
	}
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		if w == "--" {
			break
		}
		switch {
		case w == "-e" || w == "--execute" || strings.HasPrefix(w, "--execute=") ||
			w == "--config" || strings.HasPrefix(w, "--config=") ||
			(strings.HasPrefix(w, "-e") && !strings.HasPrefix(w, "--")):
			return nil, false
		case w == "--save-cookies" || w == "--hsts-file" || w == "--warc-file":
			if i+1 >= len(args) {
				return nil, false
			}
			if w == "--warc-file" {
				addWarc(args[i+1].text)
			} else {
				addLog(args[i+1].text)
			}
			i++
		case strings.HasPrefix(w, "--save-cookies=") || strings.HasPrefix(w, "--hsts-file="):
			_, v, _ := strings.Cut(w, "=")
			addLog(v)
		case strings.HasPrefix(w, "--warc-file="):
			_, v, _ := strings.Cut(w, "=")
			addWarc(v)
		case w == "-O" || w == "--output-document":
			named = true
			if i+1 >= len(args) {
				return nil, false
			}
			add(args[i+1].text)
			i++
		case strings.HasPrefix(w, "--output-document="):
			named = true
			add(strings.TrimPrefix(w, "--output-document="))
		case w == "--output-file" || w == "--append-output":
			if i+1 >= len(args) {
				return nil, false
			}
			if v := args[i+1].text; v != "-" {
				addLog(v)
			}
			i++
		case strings.HasPrefix(w, "--output-file="):
			if v := strings.TrimPrefix(w, "--output-file="); v != "-" {
				addLog(v)
			}
		case strings.HasPrefix(w, "--append-output="):
			if v := strings.TrimPrefix(w, "--append-output="); v != "-" {
				addLog(v)
			}
		case strings.HasPrefix(w, "-O") && len(w) > 2 && !strings.HasPrefix(w, "--"):
			named = true
			add(w[2:])
		case w == "-P" || w == "--directory-prefix":
			if i+1 >= len(args) {
				return nil, false
			}
			prefix = args[i+1].text
			i++
		case strings.HasPrefix(w, "--directory-prefix="):
			prefix = strings.TrimPrefix(w, "--directory-prefix=")
		case strings.HasPrefix(w, "-P") && len(w) > 2 && !strings.HasPrefix(w, "--"):
			prefix = w[2:]
		case strings.HasPrefix(w, "--"):
			opt, _, hasEq := strings.Cut(w, "=")
			if !wgetLongKnown(opt) {
				return nil, false
			}
			if wgetLongValue.has(opt) && !hasEq {
				if i+1 >= len(args) {
					return nil, false
				}
				i++
			}
		case strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && len(w) > 1:
			// Clustered shorts such as -qO- or -qP DIR hide -O/-P and the -o/-a
			// log writers. Value options consume the rest of the cluster.
			cluster := w[1:]
			for k := 0; k < len(cluster); k++ {
				c := cluster[k]
				if c == 'e' {
					return nil, false
				}
				if c == 'O' || c == 'P' || c == 'o' || c == 'a' {
					value := cluster[k+1:]
					if value == "" {
						if i+1 >= len(args) {
							return nil, false
						}
						value = args[i+1].text
						i++
					}
					switch c {
					case 'O':
						named = true
						add(value)
					case 'P':
						prefix = value
					default:
						if value != "-" {
							addLog(value)
						}
					}
					k = len(cluster)
					continue
				}
				if strings.IndexByte("UtTwQlDARiBIX", c) >= 0 {
					if k+1 == len(cluster) && i+1 < len(args) {
						i++
					}
					break
				}
			}
		}
	}
	if !named {
		return nil, false
	}
	out := append([]string{}, logTargets...)
	for _, target := range namedTargets {
		if prefix != "" && !filepath.IsAbs(target) {
			target = filepath.Join(prefix, target)
		}
		if p := rawPath(target); p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

// rsyncTargets names what rsync writes: the last operand, its copy
// destination. A --delete run also removes files under that destination, so the
// directory is refused whole there. --remove-source-files deletes every source,
// so each source is a write as well.
type rsyncOptionKind uint8

const (
	rsyncFlag rsyncOptionKind = iota
	rsyncValue
	rsyncWrite
	rsyncRelativeWrite
	rsyncBackup
	rsyncRemoveSource
	rsyncReadBatch
)

// rsyncLongOptions is exact: an unknown or abbreviated long option fails
// closed, since rsync accepts prefixes and an unparsed value shifts operands.
var rsyncLongOptions = map[string]rsyncOptionKind{
	"--verbose": rsyncFlag, "--quiet": rsyncFlag, "--archive": rsyncFlag,
	"--recursive": rsyncFlag, "--relative": rsyncFlag, "--no-relative": rsyncFlag,
	"--no-implied-dirs": rsyncFlag, "--update": rsyncFlag, "--inplace": rsyncFlag,
	"--append": rsyncFlag, "--append-verify": rsyncFlag, "--dirs": rsyncFlag,
	"--old-dirs": rsyncFlag, "--old-d": rsyncFlag, "--mkpath": rsyncFlag,
	"--links": rsyncFlag, "--copy-links": rsyncFlag, "--copy-unsafe-links": rsyncFlag,
	"--safe-links": rsyncFlag, "--munge-links": rsyncFlag, "--copy-dirlinks": rsyncFlag,
	"--keep-dirlinks": rsyncFlag, "--hard-links": rsyncFlag, "--perms": rsyncFlag,
	"--executability": rsyncFlag, "--acls": rsyncFlag, "--xattrs": rsyncFlag,
	"--owner": rsyncFlag, "--group": rsyncFlag, "--devices": rsyncFlag,
	"--specials": rsyncFlag, "--times": rsyncFlag, "--atimes": rsyncFlag,
	"--crtimes": rsyncFlag, "--omit-dir-times": rsyncFlag, "--omit-link-times": rsyncFlag,
	"--super": rsyncFlag, "--fake-super": rsyncFlag, "--sparse": rsyncFlag,
	"--preallocate": rsyncFlag, "--dry-run": rsyncFlag, "--whole-file": rsyncFlag,
	"--one-file-system": rsyncFlag, "--existing": rsyncFlag, "--ignore-non-existing": rsyncFlag,
	"--ignore-existing": rsyncFlag, "--del": rsyncFlag, "--delete": rsyncFlag,
	"--delete-before": rsyncFlag, "--delete-during": rsyncFlag, "--delete-delay": rsyncFlag,
	"--delete-after": rsyncFlag, "--delete-excluded": rsyncFlag, "--ignore-missing-args": rsyncFlag,
	"--delete-missing-args": rsyncFlag, "--ignore-errors": rsyncFlag, "--force": rsyncFlag,
	"--partial": rsyncFlag, "--delay-updates": rsyncFlag, "--prune-empty-dirs": rsyncFlag,
	"--numeric-ids": rsyncFlag, "--fuzzy": rsyncFlag, "--compress": rsyncFlag,
	"--cvs-exclude": rsyncFlag, "--from0": rsyncFlag, "--old-args": rsyncFlag,
	"--secluded-args": rsyncFlag, "--protect-args": rsyncFlag, "--trust-sender": rsyncFlag,
	"--list-only": rsyncFlag, "--ipv4": rsyncFlag, "--ipv6": rsyncFlag,
	"--version": rsyncFlag, "--help": rsyncFlag, "--daemon": rsyncFlag,
	"--no-detach": rsyncFlag, "--inetd": rsyncFlag, "--8-bit-output": rsyncFlag,
	"--human-readable": rsyncFlag, "--progress": rsyncFlag, "--itemize-changes": rsyncFlag,
	"--stats": rsyncFlag, "--fsync": rsyncFlag, "--open-noatime": rsyncFlag,
	"--write-devices": rsyncFlag, "--msgs2stderr": rsyncFlag, "--no-motd": rsyncFlag,
	"--checksum": rsyncFlag, "--no-whole-file": rsyncFlag, "--no-perms": rsyncFlag,
	"--no-owner": rsyncFlag, "--no-group": rsyncFlag, "--no-times": rsyncFlag,
	"--no-links": rsyncFlag, "--no-compress": rsyncFlag, "--no-inplace": rsyncFlag,
	"--no-sparse": rsyncFlag, "--no-checksum": rsyncFlag, "--no-recursive": rsyncFlag,
	"--no-archive": rsyncFlag, "--backup": rsyncBackup,
	"--remove-source-files": rsyncRemoveSource, "--remove-sent-files": rsyncRemoveSource,
	"--log-file": rsyncWrite, "--write-batch": rsyncWrite, "--only-write-batch": rsyncWrite,
	"--partial-dir": rsyncRelativeWrite, "--temp-dir": rsyncRelativeWrite,
	"--backup-dir": rsyncRelativeWrite,
	"--suffix":     rsyncValue, "--chmod": rsyncValue, "--chown": rsyncValue,
	"--usermap": rsyncValue, "--groupmap": rsyncValue, "--block-size": rsyncValue,
	"--rsh": rsyncBackup, "--rsync-path": rsyncBackup, "--filter": rsyncValue,
	"--exclude": rsyncValue, "--exclude-from": rsyncValue, "--include": rsyncValue,
	"--include-from": rsyncValue, "--files-from": rsyncValue, "--password-file": rsyncValue,
	"--early-input": rsyncValue, "--log-file-format": rsyncValue, "--compare-dest": rsyncValue,
	"--copy-dest": rsyncValue, "--link-dest": rsyncValue, "--timeout": rsyncValue,
	"--contimeout": rsyncValue, "--bwlimit": rsyncValue, "--port": rsyncValue,
	"--sockopts": rsyncValue, "--address": rsyncValue, "--out-format": rsyncValue,
	"--outbuf": rsyncValue, "--max-size": rsyncValue, "--min-size": rsyncValue,
	"--max-delete": rsyncValue, "--max-alloc": rsyncValue, "--modify-window": rsyncValue,
	"--compress-choice": rsyncValue, "--compress-level": rsyncValue, "--skip-compress": rsyncValue,
	"--checksum-choice": rsyncValue, "--checksum-seed": rsyncValue, "--protocol": rsyncValue,
	"--iconv": rsyncValue, "--read-batch": rsyncReadBatch, "--config": rsyncValue,
	"--dparam": rsyncValue, "--info": rsyncValue, "--debug": rsyncValue,
	"--stderr": rsyncValue, "--stop-after": rsyncValue, "--stop-at": rsyncValue,
	"--copy-as": rsyncValue,
}

func rsyncTargets(args []shellWord) ([]string, bool) {
	var operands, writeTargets []string
	removeSources, readBatch := false, false
	endOpts := false
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "" {
			continue
		}
		if !endOpts && w == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(w, "--") {
			opt, val, hasEq := strings.Cut(w, "=")
			kind, ok := rsyncLongOptions[opt]
			if !ok || kind == rsyncBackup {
				return nil, false
			}
			if kind == rsyncFlag || kind == rsyncRemoveSource {
				if hasEq && !(kind == rsyncRemoveSource && val == "false") {
					return nil, false
				}
				if kind == rsyncRemoveSource && (!hasEq || val != "false") {
					removeSources = true
				}
				continue
			}
			if kind == rsyncWrite || kind == rsyncRelativeWrite || kind == rsyncReadBatch {
				if !hasEq {
					if i+1 >= len(args) {
						return nil, false
					}
					val = args[i+1].text
					i++
				}
				if kind == rsyncReadBatch {
					if strings.TrimSpace(val) == "" {
						return nil, false
					}
					readBatch = true
					continue
				}
				if kind == rsyncRelativeWrite && !filepath.IsAbs(strings.TrimSpace(val)) {
					return nil, false
				}
				p := rawPath(val)
				if p == "" {
					return nil, false
				}
				writeTargets = append(writeTargets, p)
				continue
			}
			if !hasEq {
				if i+1 >= len(args) {
					return nil, false
				}
				i++
			}
			continue
		}
		if !endOpts && strings.HasPrefix(w, "-") && w != "-" {
			letters := w[1:]
			for k := 0; k < len(letters); k++ {
				c := letters[k]
				if c == 'b' || c == 'e' {
					return nil, false
				}
				if strings.IndexByte("efTBM", c) < 0 {
					continue
				}
				val := letters[k+1:]
				if val == "" {
					if i+1 >= len(args) {
						return nil, false
					}
					val = args[i+1].text
					i++
				}
				if c == 'T' {
					if !filepath.IsAbs(strings.TrimSpace(val)) {
						return nil, false
					}
					p := rawPath(val)
					if p == "" {
						return nil, false
					}
					writeTargets = append(writeTargets, p)
				}
				break
			}
			continue
		}
		operands = append(operands, w)
	}
	out := append([]string{}, writeTargets...)
	if readBatch {
		if len(operands) == 0 {
			return nil, false
		}
		p := commandDestinationPath(operands[len(operands)-1])
		if p == "" {
			return nil, false
		}
		return append(out, p), true
	}
	if len(operands) >= 2 {
		if p := commandDestinationPath(operands[len(operands)-1]); p != "" {
			out = append(out, p)
		}
		if removeSources {
			for _, src := range operands[:len(operands)-1] {
				if p := rawPath(src); p != "" {
					out = append(out, p)
				}
			}
		}
	}
	return out, true
}

// splitTargetDirectory separates cp/mv/install's explicit destination option
// from the source operands, so the source is not mistaken for the write target.
func splitTargetDirectory(name string, args []shellWord) ([]string, []shellWord) {
	valueShorts, longValues := copyValueOptions(name)
	var dirs []string
	var rest []shellWord
	endOpts := false
	for i := 0; i < len(args); i++ {
		text := args[i].text
		if text == "" {
			continue
		}
		if !endOpts && text == "--" {
			endOpts = true
			rest = append(rest, args[i])
			continue
		}
		if endOpts {
			rest = append(rest, args[i])
			continue
		}
		switch {
		case strings.HasPrefix(text, "--"):
			opt, val, hasEq := strings.Cut(text, "=")
			if opt == "--target-directory" {
				if !hasEq {
					if i+1 >= len(args) {
						rest = append(rest, args[i])
						continue
					}
					val = args[i+1].text
					i++
				}
				if p := rawPath(val); p != "" {
					dirs = append(dirs, p)
				}
				continue
			}
			takesValue := false
			for _, lv := range longValues {
				if opt == lv {
					takesValue = true
					break
				}
			}
			if takesValue {
				if !hasEq && i+1 < len(args) {
					i++
				}
				continue
			}
			rest = append(rest, args[i])
		case text == "-t":
			if i+1 < len(args) {
				if p := rawPath(args[i+1].text); p != "" {
					dirs = append(dirs, p)
				}
				i++
			}
		case strings.HasPrefix(text, "-t="):
			if p := rawPath(strings.TrimPrefix(text, "-t=")); p != "" {
				dirs = append(dirs, p)
			}
		case strings.HasPrefix(text, "-t") && len(text) > 2:
			if p := rawPath(text[2:]); p != "" {
				dirs = append(dirs, p)
			}
		case strings.HasPrefix(text, "-") && !strings.HasPrefix(text, "--") && len(text) == 2:
			if strings.IndexByte(valueShorts, text[1]) >= 0 && text[1] != 't' && i+1 < len(args) {
				i++
				continue
			}
			rest = append(rest, args[i])
		case strings.HasPrefix(text, "-") && !strings.HasPrefix(text, "--") && len(text) > 2:
			// GNU short options cluster, e.g. `cp -avt DIR SRC` or
			// `install -ctDIR SRC`; `-t` still names the destination. Letters
			// taking a value consume the rest of the cluster, so the `t` in
			// `-S.t` is a suffix, not a target directory option.
			letters := text[1:]
			found := false
			for k := 0; k < len(letters); k++ {
				c := letters[k]
				if c == 't' {
					suffix := letters[k+1:]
					if strings.HasPrefix(suffix, "=") {
						suffix = suffix[1:]
					}
					if suffix == "" {
						if i+1 < len(args) {
							if p := rawPath(args[i+1].text); p != "" {
								dirs = append(dirs, p)
							}
							i++
						}
					} else if p := rawPath(suffix); p != "" {
						dirs = append(dirs, p)
					}
					found = true
					break
				}
				if strings.IndexByte(valueShorts, c) >= 0 {
					if k+1 == len(letters) && i+1 < len(args) {
						i++
					}
					found = true
					break
				}
			}
			if !found {
				rest = append(rest, args[i])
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

func doubleQuoteEscape(c byte) bool {
	return c == '$' || c == '`' || c == '"' || c == '\\' || c == '\n'
}

// shellWords splits a command body on unquoted whitespace and shell
// separators. `sep` marks the first word of each command, so an argument that
// merely spells "tee" is not mistaken for the command itself.
func shellWords(cmd string) []shellWord {
	var out []shellWord
	var b strings.Builder
	single, double, escaped := false, false, false
	sep := true
	afterRedir := false
	redirSep := true
	flush := func() {
		if b.Len() == 0 {
			return
		}
		if afterRedir {
			b.Reset()
			afterRedir = false
			sep = redirSep
			return
		}
		out = append(out, shellWord{text: b.String(), sep: sep})
		b.Reset()
		sep = false
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if escaped {
			b.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && !single && !double && i+1 < len(cmd) && cmd[i+1] == '\n' {
			i++
			continue
		}
		if c == '\\' && !single {
			if double {
				if i+1 >= len(cmd) || !doubleQuoteEscape(cmd[i+1]) {
					b.WriteByte(c)
					continue
				}
				if cmd[i+1] == '\n' {
					i++
					continue
				}
			}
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
			if c == ' ' || c == '\t' {
				flush()
				continue
			}
			if c == '\n' || c == '\r' {
				flush()
				sep = true
				continue
			}
			if c == '<' || c == '>' {
				keepSep := sep
				if b.Len() > 0 {
					text := b.String()
					digits := true
					for j := 0; j < len(text); j++ {
						if text[j] < '0' || text[j] > '9' {
							digits = false
							break
						}
					}
					if digits {
						b.Reset()
					} else {
						flush()
						keepSep = false
					}
				}
				if i+1 < len(cmd) && (cmd[i+1] == c || cmd[i+1] == '&' || cmd[i+1] == '|' || (c == '<' && cmd[i+1] == '>')) {
					i++
				}
				afterRedir = true
				redirSep = keepSep
				sep = false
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
			// A subshell or group starts a command of its own; '!' negates one.
			// Without this, "( tee /tmp/x )" hides the writer behind the "(".
			if c == '(' || c == '{' || (c == '!' && b.Len() == 0) {
				flush()
				sep = true
				continue
			}
			if c == ')' || c == '}' {
				flush()
				sep = true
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

// hasVerb matches a tool against a verb family after segmenting snake/kebab
// and camelCase names. One matcher serves every classifier.
func hasVerb(tool string, verbs []string) bool {
	for _, seg := range toolSegments(tool) {
		for _, v := range verbs {
			if seg == v {
				return true
			}
		}
	}
	return false
}

var editorVerbs = []string{"editor"}

func isWriteTool(tool string) bool { return hasVerb(tool, writeVerbs) }

// readVerbs name the tools whose path arguments are observations of a file.
// A tool with no read verb cannot license a write merely by naming a path.
var readVerbs = []string{
	"read", "get", "grep", "search", "list", "view", "inspect", "stat", "cat",
	"status",
}

func isReadTool(tool string) bool {
	return !isWriteTool(tool) && !isCommandTool(tool) && !isEditorTool(tool) && hasVerb(tool, readVerbs)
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

func isEditorTool(tool string) bool  { return hasVerb(tool, editorVerbs) }
func isCommandTool(tool string) bool { return hasVerb(tool, commandVerbs) }

// rawPathReject refuses ~user paths the shell expands to another account's home.
func rawPathReject(p string) string {
	if strings.HasPrefix(p, "~") && p != "~" && !strings.HasPrefix(p, "~/") {
		return ""
	}
	return p
}

// shellGuardExpansion fails closed on unquoted globs and ~user tilde expansion,
// which resolve to files the guard cannot name statically.
func shellGuardExpansion(body string) bool {
	single, double, escaped := false, false, false
	wordStart := true
	for i := 0; i < len(body); i++ {
		c := body[i]
		if escaped {
			escaped = false
			continue
		}
		if single {
			if c == '\'' {
				single = false
				wordStart = false
			}
			continue
		}
		if double {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				double = false
				wordStart = false
			}
			continue
		}
		if c == '\\' {
			escaped = true
			wordStart = false
			continue
		}
		if c == '\'' {
			single = true
			wordStart = false
			continue
		}
		if c == '"' {
			double = true
			wordStart = false
			continue
		}
		switch c {
		case ' ', '\t', '\n', ';', '|', '&', '(', ')', '>', '<', '=', ':':
			wordStart = true
			continue
		case '*', '?', '[':
			return true
		case '~':
			if wordStart && i+1 < len(body) {
				n := body[i+1]
				if n != '/' && n != ' ' && n != '\t' && n != '\n' && n != ';' && n != '&' && n != '|' && n != ')' {
					return true
				}
			}
		}
		wordStart = false
	}
	return false
}

func sqliteGuardedTargets(cmd string, args []shellWord) ([]string, bool) {
	for _, w := range args {
		opt := optionName(w.text)
		if opt == "-init" || opt == "--init" || opt == "-cmd" || opt == "--cmd" {
			return nil, false
		}
		if sqliteInlineWrite(w.text) {
			return nil, false
		}
	}
	return sqliteTargets(cmd, args)
}

var sqliteReadOnlyDots = stringKeySet(
	".changes", ".databases", ".dbinfo", ".dump", ".echo", ".eqp",
	".exit", ".explain", ".fullschema", ".headers", ".help", ".indexes", ".indexinfo",
	".limit", ".lint", ".mode", ".nullvalue", ".parameter", ".print", ".prompt",
	".quit", ".schema", ".separator", ".sha3sum", ".show", ".stats", ".tables",
	".timer", ".vars", ".version", ".width",
)

func stripSQLComments(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		if c == '\'' || c == '"' || c == '`' {
			quote := c
			b.WriteByte(c)
			i++
			for i < len(s) {
				b.WriteByte(s[i])
				if s[i] == quote {
					if i+1 < len(s) && s[i+1] == quote {
						b.WriteByte(s[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		if c == '[' {
			b.WriteByte(c)
			i++
			for i < len(s) {
				b.WriteByte(s[i])
				if s[i] == ']' {
					i++
					break
				}
				i++
			}
			continue
		}
		if c == '-' && i+1 < len(s) && s[i+1] == '-' {
			b.WriteByte(' ')
			i += 2
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			b.WriteByte(' ')
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				b.WriteString(s[i+2:])
				break
			}
			i += end + 4
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func sqliteInlineWrite(arg string) bool {
	low := strings.ToLower(strings.TrimSpace(stripSQLComments(arg)))
	for _, line := range strings.Split(low, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, ".") {
			continue
		}
		token := line
		if end := strings.IndexAny(token, " \t\n\r;"); end >= 0 {
			token = token[:end]
		}
		if !sqliteReadOnlyDots.has(token) {
			return true
		}
	}
	words := strings.FieldsFunc(low, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_')
	})
	for _, w := range words {
		switch w {
		case "vacuum", "attach", "create", "insert", "update", "delete", "drop", "alter", "replace",
			"writefile", "load_extension":
			return true
		}
	}
	return strings.Contains(low, "edit(") || strings.Contains(low, "edit (")
}

// argvControlRejects rejects unquoted shell operators embedded in one argv
// element: a client that shell-evaluates the array would otherwise split it.
func argvControlRejects(words []shellWord) bool {
	script := argvShellScriptIndex(words)
	for i, w := range words {
		if i != script && argvShellControlSyntax(w.text) {
			return true
		}
	}
	return false
}

// argvShellControlSyntax rejects unquoted shell operators embedded in one argv
// element: a client that shell-evaluates the array would otherwise split it.
func argvShellControlSyntax(text string) bool {
	single, double, escaped := false, false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if escaped {
			escaped = false
			continue
		}
		if single {
			if c == '\'' {
				single = false
			}
			continue
		}
		if double {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				double = false
			}
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '\'' {
			single = true
			continue
		}
		if c == '"' {
			double = true
			continue
		}
		switch c {
		case '\n', '\r', ';', '&', '|', '<', '>', '(', ')', '{', '}', '`', '$':
			return true
		}
	}
	return false
}

// argvShellScriptIndex names the inline script argument of a shell runner in
// argv form; the shell parser judges that one, while bare arguments do not.
func argvShellScriptIndex(words []shellWord) int {
	name, at, _, ok := commandName(words, 0)
	if !ok || !shellRunnerCommands.has(name) {
		return -1
	}
	for i := at + 1; i < len(words); i++ {
		t := words[i].text
		if t == "" {
			continue
		}
		if t == "--command" {
			if i+1 < len(words) {
				return i + 1
			}
			return -1
		}
		if strings.HasPrefix(t, "--") {
			switch t {
			case "--help", "--version":
				return -1
			case "--rcfile", "--init-file":
				i++
			}
			continue
		}
		if strings.HasPrefix(t, "-") && t != "-" {
			if strings.ContainsRune(t[1:], 'c') {
				if i+1 < len(words) {
					return i + 1
				}
				return -1
			}
			if t == "-o" || t == "+o" {
				i++
			}
			continue
		}
		return -1
	}
	return -1
}
