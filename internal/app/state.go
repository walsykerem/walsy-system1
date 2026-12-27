package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Resource ceilings for dashboard writes. Bounds are enforced at the API layer.
const (
	maxModelsPerProvider = 50
	maxComboSteps        = 50
	maxProviderNameLen   = 128
	maxProviders         = 256
	maxKeysPerProvider   = 8
	maxStateFileBytes    = 1 << 20
)

// stateStep is one persisted provider/model pair. Model may be empty.
type stateStep struct {
	Provider string
	Model    string
	// Weight is the failover priority hint; 0 keeps the historical 2-column
	// line so an old combo.txt stays byte-identical.
	Weight int
}

func isDemoName(name string) bool {
	return strings.HasPrefix(name, "DEMO/")
}

// hasControl guards the comma registry: names are stored one per line and
// models one per TAB field, so a control byte would split or drop the record.
func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validModel(m string) bool {
	if len(m) < 1 || len(m) > 256 {
		return false
	}
	for _, r := range m {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Async decision workers resolve HOME-derived state at write time. Bind the
// spawn-time home to the worker goroutine so a HOME change in tests cannot
// redirect its audit or receipt writes into another home.
var (
	goroutineHomes     sync.Map // goroutine id -> home
	goroutineHomeCount atomic.Int32
)

func userHomeDir() (string, error) {
	if goroutineHomeCount.Load() > 0 {
		if home, ok := goroutineHomes.Load(currentGoroutineID()); ok {
			return home.(string), nil
		}
	}
	return os.UserHomeDir()
}

func withGoroutineHome(home string, fn func()) {
	if home == "" {
		fn()
		return
	}
	id := currentGoroutineID()
	goroutineHomes.Store(id, home)
	goroutineHomeCount.Add(1)
	defer func() {
		goroutineHomes.Delete(id)
		goroutineHomeCount.Add(-1)
	}()
	fn()
}

func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	const prefix = "goroutine "
	if n <= len(prefix) {
		return 0
	}
	var id uint64
	for _, c := range buf[len(prefix):n] {
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}

// stateDirName is the single on-disk root for production state. Config,
// models, combo and keys all resolve here; generated artifacts and caches never do.
const stateDirName = ".walsy-system1"

// stateDirPath is the one canonical root derivation. No state path may be built
// from a cache root (GOCACHE/XDG_CACHE_HOME), so a cache wipe cannot touch state.
func stateDirPath() (string, error) {
	home, err := userHomeDir()
	if err != nil {
		return "", fmt.Errorf("home unavailable")
	}
	return filepath.Join(home, stateDirName), nil
}

// stateRootIfSafe applies the directory trust boundary without creating it, so
// read-only config resolution cannot be redirected into a cache directory.
func stateRootIfSafe(dir string) (string, error) {
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return dir, nil
	}
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm() != 0700 {
		return "", fmt.Errorf("state dir rejected")
	}
	return dir, nil
}

func stateDir() (string, error) {
	dir, err := stateDirPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("state dir failed")
	}
	return stateRootIfSafe(dir)
}

// openStateRead opens a private state file without following a symlink a
// same-uid writer could swap in after the Lstat check, and without parking on
// a FIFO swapped in the same window: fstat rejects the non-regular inode.
func openStateRead(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
}

// readStateFile applies the same trust boundary as loadRegistryFrom.
// A missing file is an empty state, not an error. Paths stay out of errors.
func readStateFile(path string) ([]byte, error) {
	data, _, err := readStateFileStamped(path)
	return data, err
}

// readStateFileStamped is readStateFile with the opened inode's metadata, so a
// caller caching by Lstat identity can prove the bytes came from that file.
// A missing path has no handle stamp: there are no bytes to publish.
func readStateFileStamped(path string) ([]byte, os.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("state file stat failed")
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("state file symlink rejected")
	}
	if !st.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("state file not regular")
	}
	if st.Mode().Perm() != 0600 {
		return nil, nil, fmt.Errorf("state file mode rejected")
	}
	f, err := openStateRead(path)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, fmt.Errorf("state file symlink rejected")
		}
		return nil, nil, fmt.Errorf("state file read failed")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 {
		return nil, nil, fmt.Errorf("state file mode rejected")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxStateFileBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("state file read failed")
	}
	if len(data) > maxStateFileBytes {
		return nil, nil, fmt.Errorf("state file too large")
	}
	return data, fi, nil
}

// ReadStateFile exposes the app's state-file trust boundary to release gates.
func ReadStateFile(path string) ([]byte, error) { return readStateFile(path) }

// syncDir flushes the directory entry so a completed rename survives power
// loss. Only EINVAL (platform cannot fsync a directory) is tolerated.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) && errors.Is(pe.Err, syscall.EINVAL) {
			return nil
		}
		return err
	}
	return nil
}

// removeStateFile deletes a state file and flushes the directory so a cleared
// key cannot reappear after a crash. The delete has already happened, so a
// failed directory sync must not be reported as a failed removal: callers would
// roll back other state while this file stays gone.
func removeStateFile(path string) error {
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	_ = syncDir(filepath.Dir(path))
	return nil
}

// withStateFileLock serializes a read-modify-write across processes with a
// bounded exclusive lock on target+".lock". The lock file is left in place:
// unlinking it would let two processes lock separate inodes.
func lockFileExclusiveBounded(lf *os.File, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := tryLockFileExclusive(lf)
		if err == nil {
			return nil
		}
		if !lockWouldBlock(err) {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("lock timeout after %s", timeout)
		}
		time.Sleep(time.Millisecond)
	}
}

// withStateFileLock is the advisory lock for multi-process state writers. A
// stopped process holding the lock must not park the decision path unbounded.
func withStateFileLock(target string, timeout time.Duration, fn func() error) error {
	lockPath := target + ".lock"
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|noFollowFlag|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer lf.Close()
	if st, err := lf.Stat(); err != nil {
		return err
	} else if !st.Mode().IsRegular() {
		return fmt.Errorf("lock path is not a regular file")
	}
	if err := lockFileExclusiveBounded(lf, timeout); err != nil {
		return err
	}
	defer unlockFile(lf)
	return fn()
}

// writeStateFile promotes a 0600 temp file, never following an existing symlink.
func writeStateFile(path string, data []byte) error {
	// readStateFile rejects an over-cap file, so a write past the same ceiling
	// would leave state permanently unreadable. Refuse at the one write choke
	// point instead of bricking every later load.
	if len(data) > maxStateFileBytes {
		return fmt.Errorf("state file too large")
	}
	dir, err := stateDir()
	if err != nil {
		return err
	}
	parent := filepath.Dir(path)
	if parent != dir && parent != filepath.Join(dir, "keys") {
		return fmt.Errorf("state path rejected")
	}
	if parent != dir {
		if err := os.MkdirAll(parent, 0700); err != nil {
			return fmt.Errorf("keys dir failed")
		}
		if st, err := os.Lstat(parent); err != nil || !st.IsDir() ||
			st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm() != 0700 {
			return fmt.Errorf("keys dir rejected")
		}
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return fmt.Errorf("state target rejected")
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("state target stat failed")
	}
	f, err := os.CreateTemp(dir, ".walsy-state-*")
	if err != nil {
		return fmt.Errorf("state temp failed")
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return fmt.Errorf("state temp mode failed")
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("state temp write failed")
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("state temp sync failed")
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("state temp close failed")
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("state replace failed")
	}
	if path == filepath.Join(dir, promptsFile) {
		invalidatePromptSnapshot()
	}
	// The rename is atomic and already durable enough to be seen; a failed
	// directory sync must not be reported as a write failure after the fact.
	_ = syncDir(parent)
	if parent != dir {
		_ = syncDir(dir)
	}
	return nil
}

func loadModels() (map[string][]string, error) {
	out := make(map[string][]string)
	dir, err := stateDir()
	if err != nil {
		return out, err
	}
	data, err := readStateFile(filepath.Join(dir, "models.txt"))
	if err != nil {
		return out, err
	}
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "\t", 2)
		if len(f) != 2 || f[0] == "" || len(f[0]) > maxProviderNameLen ||
			hasControl(f[0]) || !validModel(f[1]) || isDemoName(f[0]) {
			continue
		}
		key := f[0] + "\t" + f[1]
		if seen[key] {
			continue
		}
		seen[key] = true
		out[f[0]] = append(out[f[0]], f[1])
	}
	return out, nil
}

func withStateFileNamedLock(name string, fn func() error) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	return withStateFileLock(filepath.Join(dir, name), 2*time.Second, fn)
}

// withStateFileLocks takes named locks in sorted order so multi-file updates
// cannot deadlock with each other.
func withStateFileLocks(names []string, fn func() error) error {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var run func(int) error
	run = func(i int) error {
		if i == len(sorted) {
			return fn()
		}
		return withStateFileNamedLock(sorted[i], func() error { return run(i + 1) })
	}
	return run(0)
}

type stateFileSnapshot struct {
	path    string
	existed bool
	data    []byte
}

func snapshotStateFile(path string) (stateFileSnapshot, error) {
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return stateFileSnapshot{path: path}, nil
		}
		return stateFileSnapshot{}, err
	}
	data, err := readStateFile(path)
	if err != nil {
		return stateFileSnapshot{}, err
	}
	return stateFileSnapshot{path: path, existed: true, data: data}, nil
}

func (s stateFileSnapshot) restore() error {
	if !s.existed {
		return removeStateFile(s.path)
	}
	return writeStateFile(s.path, s.data)
}

func saveModels(models map[string][]string) error {
	return withStateFileNamedLock("models.txt", func() error { return writeModelsLocked(models) })
}

var errStateLoad = errors.New("state load")

func updateModels(fn func(map[string][]string) error) error {
	return withStateFileNamedLock("models.txt", func() error {
		models, err := loadModels()
		if err != nil {
			return fmt.Errorf("%w: %v", errStateLoad, err)
		}
		if err := fn(models); err != nil {
			return err
		}
		return writeModelsLocked(models)
	})
}

func writeModelsLocked(models map[string][]string) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(models))
	for name := range models {
		if !isDemoName(name) && name != "" && len(name) <= maxProviderNameLen && !hasControl(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var b strings.Builder
	seen := make(map[string]bool)
	for _, name := range names {
		for _, m := range models[name] {
			if !validModel(m) {
				continue
			}
			key := name + "\t" + m
			if seen[key] {
				continue
			}
			seen[key] = true
			b.WriteString(name)
			b.WriteByte('\t')
			b.WriteString(m)
			b.WriteByte('\n')
		}
	}
	return writeStateFile(filepath.Join(dir, "models.txt"), []byte(b.String()))
}

func loadCombo() ([]stateStep, error) {
	out := make([]stateStep, 0)
	dir, err := stateDir()
	if err != nil {
		return out, err
	}
	data, err := readStateFile(filepath.Join(dir, "combo.txt"))
	if err != nil {
		return out, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 2 || len(f) > 3 || f[0] == "" || len(f[0]) > maxProviderNameLen ||
			hasControl(f[0]) || isDemoName(f[0]) || (f[1] != "" && !validModel(f[1])) {
			continue
		}
		step := stateStep{Provider: f[0], Model: f[1]}
		if len(f) == 3 {
			w, err := strconv.Atoi(f[2])
			if err != nil {
				continue
			}
			step.Weight = w
		}
		out = append(out, step)
	}
	return out, nil
}

// pruneCombo drops combo steps for one model, or every step of a provider when
// model is empty. A removed provider/model must never linger in the combo run.
func pruneCombo(provider, model string) error {
	return updateCombo(func(steps []stateStep) ([]stateStep, error) {
		kept := pruneComboSteps(steps, provider, model)
		if len(kept) == len(steps) {
			return steps, errNoComboChange
		}
		return kept, nil
	})
}

func pruneComboSteps(steps []stateStep, provider, model string) []stateStep {
	kept := make([]stateStep, 0, len(steps))
	for _, s := range steps {
		if s.Provider == provider && (model == "" || s.Model == model) {
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

var errNoComboChange = errors.New("no combo change")

func updateCombo(fn func([]stateStep) ([]stateStep, error)) error {
	err := withStateFileNamedLock("combo.txt", func() error {
		steps, err := loadCombo()
		if err != nil {
			return fmt.Errorf("%w: %v", errStateLoad, err)
		}
		next, err := fn(steps)
		if err != nil {
			return err
		}
		return writeComboLocked(next)
	})
	if errors.Is(err, errNoComboChange) {
		return nil
	}
	return err
}

func saveCombo(steps []stateStep) error {
	return withStateFileNamedLock("combo.txt", func() error { return writeComboLocked(steps) })
}

func writeComboLocked(steps []stateStep) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, s := range steps {
		// loadCombo drops names this long, so writing one would silently lose the
		// step on the next read. Refuse instead of persisting a liar.
		if len(s.Provider) > maxProviderNameLen {
			return fmt.Errorf("combo provider name too long")
		}
		// A continue here would write a combo the reader disagrees with: the step
		// vanishes on the next load with no error. Refuse and name the reason.
		switch {
		case s.Provider == "":
			return fmt.Errorf("combo step has no provider")
		case hasControl(s.Provider):
			return fmt.Errorf("combo provider has control characters")
		case isDemoName(s.Provider):
			return fmt.Errorf("combo step names a demo provider")
		case s.Model != "" && !validModel(s.Model):
			return fmt.Errorf("combo model rejected")
		}
		b.WriteString(s.Provider)
		b.WriteByte('\t')
		b.WriteString(s.Model)
		if s.Weight != 0 {
			b.WriteByte('\t')
			b.WriteString(strconv.Itoa(s.Weight))
		}
		b.WriteByte('\n')
	}
	return writeStateFile(filepath.Join(dir, "combo.txt"), []byte(b.String()))
}

func keyFilePath(name string) (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(dir, "keys", hex.EncodeToString(sum[:8])), nil
}

func keyLockName(path string) string {
	return "key-" + filepath.Base(path)
}

func withKeyWriteLock(name string, fn func(path string) error) error {
	path, err := keyFilePath(name)
	if err != nil {
		return err
	}
	return withStateFileNamedLock(keyLockName(path), func() error {
		return fn(path)
	})
}

func saveKeyLocked(path, key string) error {
	if key != "" && !validKey(key) {
		return fmt.Errorf("invalid key")
	}
	if key == "" {
		if err := removeStateFile(path); err != nil {
			return fmt.Errorf("key remove failed")
		}
		return nil
	}
	return writeStateFile(path, []byte(key))
}

func saveKey(name, key string) error {
	if key != "" && !validKey(key) {
		return fmt.Errorf("invalid key")
	}
	return withKeyWriteLock(name, func(path string) error { return saveKeyLocked(path, key) })
}

// loadKeys reads stored keys without ever returning them to callers that log
// or render state. Existing single-key files are treated as a one-item list.
func loadKeys(name string) ([]string, error) {
	path, err := keyFilePath(name)
	if err != nil {
		return nil, err
	}
	data, err := readStateFile(path)
	if err != nil {
		return nil, err
	}
	keys := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line != "" && validKey(line) {
			keys = append(keys, line)
		}
	}
	return keys, nil
}

// keyCountErr keeps "no key stored" apart from "the key store is unreadable".
// loadKeys rejects symlinks, non-0600 modes and oversize files, so reporting
// its error as a count of zero told the operator to re-paste a key that was
// never the problem.
func keyCountErr(name string) (int, error) {
	keys, err := loadKeys(name)
	if err != nil {
		return 0, err
	}
	return len(keys), nil
}

func keyCount(name string) int {
	n, _ := keyCountErr(name)
	return n
}

func keySlots(name string) []int {
	count := keyCount(name)
	slots := make([]int, 0, count)
	for i := 1; i <= count; i++ {
		slots = append(slots, i)
	}
	return slots
}

// A duplicate add and a full key list are distinct outcomes: the UI must say
// which one happened instead of reporting a save that did not occur.
var (
	errKeyDuplicate = errors.New("key already saved")
	errKeyLimit     = errors.New("key limit reached")
)

func addKeyLocked(name, key string) error {
	if key == "" || !validKey(key) {
		return fmt.Errorf("invalid key")
	}
	keys, err := loadKeys(name)
	if err != nil {
		return err
	}
	for _, existing := range keys {
		if existing == key {
			return errKeyDuplicate
		}
	}
	if len(keys) >= maxKeysPerProvider {
		return errKeyLimit
	}
	return writeKeyList(name, append(keys, key))
}

func addKey(name, key string) error {
	if key == "" || !validKey(key) {
		return fmt.Errorf("invalid key")
	}
	return withKeyWriteLock(name, func(string) error { return addKeyLocked(name, key) })
}

func removeKeyAtLocked(name string, index int) error {
	keys, err := loadKeys(name)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(keys) {
		return fmt.Errorf("invalid key index")
	}
	keys = append(keys[:index], keys[index+1:]...)
	return writeKeyList(name, keys)
}

func removeKeyAt(name string, index int) error {
	return withKeyWriteLock(name, func(string) error { return removeKeyAtLocked(name, index) })
}

// keySlotID is a stable, non-reversible identity for one stored key. A list
// index goes stale as soon as another tab adds or removes a key, and posting the
// key itself would leak the secret into the form.
func keySlotID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

var errKeySlotStale = errors.New("key list changed")

func removeKeyByIDLocked(name, id string) error {
	keys, err := loadKeys(name)
	if err != nil {
		return err
	}
	for i, key := range keys {
		if keySlotID(key) == id {
			return writeKeyList(name, append(keys[:i], keys[i+1:]...))
		}
	}
	return errKeySlotStale
}

func writeKeyList(name string, keys []string) error {
	path, err := keyFilePath(name)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		if err := removeStateFile(path); err != nil {
			return fmt.Errorf("key remove failed")
		}
		return nil
	}
	return writeStateFile(path, []byte(strings.Join(keys, "\n")))
}

// --- System One configuration -------------------------------------------
// config.txt holds explicit opt-ins only. It may also hold the release gate's
// `evren_api_key`, which scripts/releasegate reads plainly, so do not treat
// this file as secret-free.

const (
	soModeAdvisory  = "advisory"
	soModeEnforcing = "enforcing"
)

func soConfigPath() (string, error) {
	dir, err := stateDirPath()
	if err != nil {
		return "", err
	}
	dir, err = stateRootIfSafe(dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.txt"), nil
}

// parseSOConfig parses the trusted config bytes with the same rules for the app
// and release tooling: skip blank/comment lines, trim keys, drop empty or
// overlong keys, and let the last duplicate win.
func parseSOConfig(data []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.SplitN(line, "=", 2)
		if len(f) != 2 {
			continue
		}
		key := strings.TrimSpace(f[0])
		if key == "" || len(key) > 64 {
			continue
		}
		out[key] = strings.TrimSpace(f[1])
	}
	return out
}

// ReadSOConfigValue reads one key through the state-file trust boundary using
// the shared config parser. Missing, unreadable or malformed config yields "".
func ReadSOConfigValue(path, key string) string {
	if _, err := stateRootIfSafe(filepath.Dir(path)); err != nil {
		return ""
	}
	data, err := readStateFile(path)
	if err != nil {
		return ""
	}
	return parseSOConfig(data)[key]
}

// readSOConfig parses key=value lines. Malformed lines and comments are
// ignored; a missing file is an empty config (fail-open default).
func readSOConfig() map[string]string {
	out, _ := readSOConfigStrict()
	return out
}

// soConfigSnapshot caches the trusted config bytes by file identity. soMode
// reads the same config several times per frame; unchanged bytes are reused.
type soConfigSnapshot struct {
	path string
	info os.FileInfo
	data []byte
}

var (
	soConfigSnapMu sync.Mutex
	soConfigSnap   soConfigSnapshot
	// soConfigRead is the test seam for the Lstat-to-open window; production
	// always uses the stamped reader. It shares soConfigSnapMu because the
	// dashboard reads it from its own goroutine while a test may swap it.
	soConfigRead = readStateFileStamped
)

func soConfigReader() func(string) ([]byte, os.FileInfo, error) {
	soConfigSnapMu.Lock()
	defer soConfigSnapMu.Unlock()
	return soConfigRead
}

func setSOConfigReader(f func(string) ([]byte, os.FileInfo, error)) {
	soConfigSnapMu.Lock()
	defer soConfigSnapMu.Unlock()
	soConfigRead = f
}

func loadSOConfigSnapshot() ([]byte, error) {
	path, err := soConfigPath()
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		// An unsafe shape (or a missing path) must not leave an earlier success
		// pinned to a stamp we can no longer trust.
		soConfigSnapMu.Lock()
		soConfigSnap = soConfigSnapshot{}
		soConfigSnapMu.Unlock()
		return readStateFile(path) // trust boundary decides; do not cache an unsafe shape
	}
	soConfigSnapMu.Lock()
	cached := soConfigSnap
	soConfigSnapMu.Unlock()
	if cached.path == path && cached.info != nil && os.SameFile(cached.info, st) &&
		cached.info.Size() == st.Size() && cached.info.ModTime().Equal(st.ModTime()) {
		return cached.data, nil
	}
	data, opened, readErr := soConfigReader()(path)
	soConfigSnapMu.Lock()
	if readErr == nil && opened != nil && os.SameFile(st, opened) &&
		opened.Size() == st.Size() && opened.ModTime().Equal(st.ModTime()) {
		// Publish only bytes read from the file the stamp describes.
		soConfigSnap = soConfigSnapshot{path: path, info: st, data: data}
	} else {
		// Never pin a read error or a missing path under an existing file's stamp.
		soConfigSnap = soConfigSnapshot{}
	}
	soConfigSnapMu.Unlock()
	return data, readErr
}

// readSOConfigStrict is readSOConfig with the read error kept, so a mode
// decision never mistakes "cannot read the config" for "no config".
func readSOConfigStrict() (map[string]string, error) {
	data, err := loadSOConfigSnapshot()
	if err != nil {
		// A file that exists but fails the trust boundary (symlink, wrong mode,
		// oversized) may have declared enforcing; guessing advisory would
		// silently downgrade it, so the caller must fail closed.
		return map[string]string{}, err
	}
	return parseSOConfig(data), nil
}

var soConfigKeyFlatten = strings.NewReplacer("-", "", "_", "", " ", "")

// soConfigSecurityError rejects config shapes the permissive reader drops but
// that can silently downgrade security: BOM, near-miss or duplicate
// so_mode/approver keys, and a key without '='. Other keys stay ignored.
func soConfigSecurityError() error {
	data, err := loadSOConfigSnapshot()
	if err != nil {
		return err
	}
	raw := string(data)
	if strings.HasPrefix(raw, "\ufeff") {
		return fmt.Errorf("config BOM rejected")
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if strings.HasPrefix(line, "\ufeff") {
			return fmt.Errorf("config BOM rejected")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.IndexByte(line, '=')
		key := line
		if i >= 0 {
			key = strings.TrimSpace(line[:i])
		}
		if key == "so_mode" || key == "approver" {
			if i < 0 {
				return fmt.Errorf("malformed %s", key)
			}
			if seen[key] {
				return fmt.Errorf("duplicate %s", key)
			}
			if key == "so_mode" && !validSOMode(strings.ToLower(strings.TrimSpace(line[i+1:]))) {
				return fmt.Errorf("WALSY_SO_MODE unset or invalid: invalid so_mode value")
			}
			seen[key] = true
			continue
		}
		if flat := soConfigKeyFlatten.Replace(strings.ToLower(key)); flat == "somode" || flat == "approver" ||
			key == "skip_receipts" ||
			strings.HasPrefix(key, "so_") && key != "so_go_confidence" {
			return fmt.Errorf("unknown security key")
		}
	}
	return nil
}

func validSOMode(v string) bool {
	return v == soModeAdvisory || v == soModeEnforcing
}

// soModeStartupError refuses startup until an operator selects a mode
// explicitly. soMode() keeps its fail-open string contract for in-process
// callers; only main.go uses this check before any serve loop begins.
func soModeStartupError() error {
	envMode := strings.ToLower(strings.TrimSpace(os.Getenv("WALSY_SO_MODE")))
	// Checked regardless of the env mode: a malformed committed config must be
	// reported at startup, not hidden by a valid env override.
	if err := soConfigSecurityError(); err != nil {
		return fmt.Errorf("config.txt rejected: %v (mode fails closed to enforcing)", err)
	}
	cfg, cfgErr := readSOConfigStrict()
	if cfgErr != nil {
		return fmt.Errorf("config.txt unreadable: %v (fix its mode or symlink; refusing to start)", cfgErr)
	}
	fileMode := strings.ToLower(strings.TrimSpace(cfg["so_mode"]))
	mode := fileMode
	if validSOMode(envMode) {
		mode = envMode
	}
	if !validSOMode(mode) {
		return fmt.Errorf("WALSY_SO_MODE unset or invalid (no so_mode in config.txt): set WALSY_SO_MODE=advisory|enforcing")
	}
	if mode == soModeEnforcing {
		name := strings.TrimSpace(os.Getenv("WALSY_SO_APPROVER"))
		if name == "" {
			name = strings.TrimSpace(cfg["approver"])
		}
		if name == "" {
			return fmt.Errorf("so_mode=enforcing requires a named approver (WALSY_SO_APPROVER or config approver)")
		}
	}
	path, _ := soConfigPath()
	v2 := routerV2Enabled()
	soModeStartupLatch.Store(path, mode)
	routerV2StartupLatch.Store(path, v2)
	return nil
}

var soModeStartupLatch sync.Map

// soModeAuditLast is the last enforcing state audited by soMode, so a page
// render does not append a duplicate approver row per request.
var (
	soModeAuditMu   sync.Mutex
	soModeAuditLast struct {
		active bool
		name   string
		path   string
	}
)

// soMode resolves the active mode. Env overrides the file; unknown values are
// ignored at both layers. Rejected security config fails closed to enforcing
// and is audited; config is reread on every call so a flip needs no restart.
// Selecting enforcing requires a named approver from WALSY_SO_APPROVER or
// config.txt; without one the flip is audited as denied.
func soMode() string {
	cfg, cfgErr := readSOConfigStrict()
	if cfgErr != nil {
		routerAudit("so_config", "outcome", "rejected", "reason", "unreadable")
		return soModeEnforcing
	}
	var v string
	// The security shape of the file is checked before the env override: a
	// committed BOM or duplicate so_mode must not hide behind a valid env mode.
	if err := soConfigSecurityError(); err != nil {
		routerAudit("so_config", "outcome", "rejected", "reason", "invalid")
		return soModeEnforcing
	}
	if e := strings.ToLower(strings.TrimSpace(os.Getenv("WALSY_SO_MODE"))); validSOMode(e) {
		v = e
	} else if f := strings.ToLower(strings.TrimSpace(cfg["so_mode"])); validSOMode(f) {
		v = f
	}
	if v == "" {
		v = soModeAdvisory
	}
	path, _ := soConfigPath()
	if latched, ok := soModeStartupLatch.Load(path); ok && latched == soModeEnforcing && v != soModeEnforcing {
		routerAudit("so_mode", "mode", v, "outcome", "denied", "reason", "runtime_downgrade")
		return soModeEnforcing
	}
	if v == soModeEnforcing {
		name := strings.TrimSpace(os.Getenv("WALSY_SO_APPROVER"))
		if name == "" {
			name = strings.TrimSpace(cfg["approver"])
		}
		// soMode runs on every page render; audit the enforcing state once per
		// change instead of appending the same row per request.
		auditPath, _ := auditLogPath()
		soModeAuditMu.Lock()
		if !soModeAuditLast.active || name != soModeAuditLast.name || auditPath != soModeAuditLast.path {
			soModeAuditLast.active = true
			soModeAuditLast.name = name
			soModeAuditLast.path = auditPath
			if name == "" {
				routerAudit("so_mode", "mode", "enforcing", "outcome", "denied")
			} else {
				routerAudit("so_mode", "mode", "enforcing", "approver", name)
			}
		}
		soModeAuditMu.Unlock()
	} else {
		soModeAuditMu.Lock()
		soModeAuditLast.active = false
		soModeAuditLast.name = ""
		soModeAuditLast.path = ""
		soModeAuditMu.Unlock()
	}
	return v
}

// System prompts panel: named, user-editable notes appended to SO state as untrusted data.
const (
	systemPromptFile    = "system_prompt.txt"
	promptsFile         = "prompts.json"
	maxSystemPrompt     = 8192
	maxPromptName       = 64
	maxPrompts          = 32
	defaultSystemPrompt = "Review the seven checks and list the missing checks and fix them."
)

// Prompt is one named system prompt. Text is capped; name is a short label.
type Prompt struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

var promptDelimiter = regexp.MustCompile(`<\|[^>]{0,32}\|>|\[/?INST\]|<<[^>]{0,32}>>`)

func systemPromptPath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, systemPromptFile), nil
}

func promptsPath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, promptsFile), nil
}

// promptSnapshot caches the parsed prompts list by file identity: loadPrompts
// runs on every decision and receipt, so unchanged bytes must not be reread.
type promptSnapshot struct {
	path string
	info os.FileInfo
	ps   []Prompt
}

var (
	promptsMu       sync.Mutex // serializes read-modify-write prompt updates
	promptSnapMu    sync.Mutex
	promptSnap      promptSnapshot
	promptFileReads atomic.Int64 // test seam: counts prompts.json rereads
)

func invalidatePromptSnapshot() {
	promptSnapMu.Lock()
	promptSnap = promptSnapshot{}
	promptSnapMu.Unlock()
}

// promptStamp keeps the cache behind the same 0600/regular-file boundary as
// readStateFile; an unsafe shape always takes the slow, checking path.
func promptStamp() (os.FileInfo, bool) {
	st, ok := promptFileStamp()
	if !ok || st.Mode().Perm() != 0600 {
		return nil, false
	}
	return st, true
}

// capAtByte truncates at a rune boundary at or before the byte cap.
func capAtByte(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	cut := s[:limit]
	for len(cut) > 0 {
		if r, size := utf8.DecodeLastRuneInString(cut); r != utf8.RuneError || size > 1 {
			return cut, true
		}
		cut = cut[:len(cut)-1]
	}
	return "", true
}

func capSystemPrompt(s string) (string, bool) {
	return capAtByte(s, maxSystemPrompt)
}

// escapePromptDelimiters neutralizes instruction-shaped tokens in untrusted text.
func escapePromptDelimiters(s string) string {
	return promptDelimiter.ReplaceAllString(s, "[DELIMITER]")
}

// loadSystemPrompt reads the "default" prompt from prompts.json, the single
// authoritative store. system_prompt.txt is a legacy mirror only, so a crash
// between the two writes cannot leave the dashboard showing one prompt while
// SO reads another.
func loadSystemPrompt() string {
	for _, p := range loadPrompts() {
		if p.Name == "default" {
			if s, _ := capSystemPrompt(p.Text); s != "" {
				return s
			}
			return defaultSystemPrompt
		}
	}
	return defaultSystemPrompt
}

// saveSystemPrompt keeps the legacy single-prompt API working and mirrors the
// text into prompts.json under "default", so named prompts carry it to SO too.
// prompts.json is authoritative: it is written first, and legacy is rolled
// back on failure so the two files never diverge.
func saveSystemPrompt(s string) error {
	promptsMu.Lock()
	defer promptsMu.Unlock()
	s, _ = capSystemPrompt(s)
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("empty prompt")
	}
	ppath, err := promptsPath()
	if err != nil {
		return err
	}
	spath, err := systemPromptPath()
	if err != nil {
		return err
	}
	_ = loadPromptsLocked() // run one-time legacy migration outside the file lock
	return withStateFileLock(ppath, 2*time.Second, func() error {
		ps := loadPromptsNoMigrateLocked()
		old := append([]Prompt(nil), ps...)
		found := false
		for i := range ps {
			if ps[i].Name == "default" {
				ps[i].Text = s
				found = true
				break
			}
		}
		if !found {
			if len(ps) >= maxPrompts {
				return fmt.Errorf("prompt limit reached")
			}
			ps = append(ps, Prompt{Name: "default", Text: s})
		}
		if err := savePromptsFileLocked(ps); err != nil {
			return err
		}
		if err := writeStateFile(spath, []byte(s)); err != nil {
			return promptRollbackError(err, savePromptsFileLocked(old))
		}
		return nil
	})
}

// loadPrompts reads named prompts. With no prompts.json it migrates a legacy
// system_prompt.txt once; a clean home starts with no saved prompts.
func loadPrompts() []Prompt {
	promptsMu.Lock()
	defer promptsMu.Unlock()
	return loadPromptsLocked()
}

// loadPromptsLocked is loadPrompts with promptsMu held, so the one-time legacy
// migration write is serialized with every other prompt read-modify-write.
func loadPromptsLocked() []Prompt {
	return loadPromptsLockedMode(true)
}

func loadPromptsNoMigrateLocked() []Prompt {
	return loadPromptsLockedMode(false)
}

func loadPromptsLockedMode(migrate bool) []Prompt {
	path, err := promptsPath()
	if err != nil {
		return nil
	}
	st, haveStamp := promptStamp()
	if haveStamp {
		promptSnapMu.Lock()
		cached := promptSnap
		promptSnapMu.Unlock()
		if cached.path == path && cached.info != nil && samePromptStamp(cached.info, st) {
			ps := make([]Prompt, len(cached.ps))
			copy(ps, cached.ps)
			return ps
		}
	}
	promptFileReads.Add(1)
	data, err := readStateFile(path)
	if err != nil {
		return nil
	}
	if len(data) == 0 {
		if !migrate {
			return nil
		}
		legacy, lerr := systemPromptPath()
		if lerr != nil {
			return nil
		}
		old, oerr := readStateFile(legacy)
		if oerr != nil || len(old) == 0 {
			return nil
		}
		seed := []Prompt{{Name: "default", Text: capText(string(old))}}
		if err := savePrompts(seed); err != nil {
			return nil
		}
		return seed
	}
	var ps []Prompt
	if json.Unmarshal(data, &ps) != nil {
		return nil
	}
	// Cache only a stable, parseable read. A corrupt file keeps returning nil
	// and is reread instead of being pinned as an authoritative empty set.
	if after, ok := promptStamp(); haveStamp && ok && samePromptStamp(st, after) {
		saved := make([]Prompt, len(ps))
		copy(saved, ps)
		promptSnapMu.Lock()
		promptSnap = promptSnapshot{path: path, info: after, ps: saved}
		promptSnapMu.Unlock()
	}
	return ps
}

func capText(s string) string {
	s, _ = capSystemPrompt(s)
	return s
}

func savePrompts(ps []Prompt) error {
	path, err := promptsPath()
	if err != nil {
		return err
	}
	return withStateFileLock(path, 2*time.Second, func() error {
		return savePromptsFileLocked(ps)
	})
}

// promptRollbackError keeps the original failure and any rollback failure visible.
func promptRollbackError(cause, rollbackErr error) error {
	if rollbackErr == nil {
		return cause
	}
	return errors.Join(cause, fmt.Errorf("prompt rollback failed: %w", rollbackErr))
}

// savePromptsFileLocked writes prompts.json while the caller holds the
// inter-process prompts.json lock.
func savePromptsFileLocked(ps []Prompt) error {
	path, err := promptsPath()
	if err != nil {
		return err
	}
	b, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	// loadPrompts reads a corrupt prompts.json as "no prompts", so writing here
	// would destroy the operator's text without a word. Keep the bytes first.
	old, rerr := readStateFile(path)
	if rerr != nil && !os.IsNotExist(rerr) {
		return fmt.Errorf("prompts unreadable; refusing overwrite")
	}
	if len(old) > 0 {
		var probe []Prompt
		if json.Unmarshal(old, &probe) != nil {
			bak := path + ".corrupt"
			if err := writeStateFile(bak, old); err != nil {
				return fmt.Errorf("prompts unreadable and backup failed")
			}
			routerAudit("prompts", "status", "backed-up", "reason", "unreadable")
		}
	}
	return writeStateFile(path, b)
}

// addPrompt stores a new named prompt. Name is trimmed and non-empty; text is
// capped at maxSystemPrompt bytes. Names are unique.
func addPrompt(name, text string) error {
	promptsMu.Lock()
	defer promptsMu.Unlock()
	return addPromptLocked(name, text)
}

func addPromptLocked(name, text string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxPromptName || hasControl(name) || escapePromptDelimiters(name) != name {
		return fmt.Errorf("invalid prompt name")
	}
	path, err := promptsPath()
	if err != nil {
		return err
	}
	_ = loadPromptsLocked() // run one-time legacy migration outside the file lock
	return withStateFileLock(path, 2*time.Second, func() error {
		ps := loadPromptsNoMigrateLocked()
		if len(ps) >= maxPrompts {
			return fmt.Errorf("prompt limit reached")
		}
		for _, p := range ps {
			if p.Name == name {
				return fmt.Errorf("prompt name exists")
			}
		}
		old := append([]Prompt(nil), ps...)
		ps = append(ps, Prompt{Name: name, Text: capText(text)})
		if err := savePromptsFileLocked(ps); err != nil {
			return err
		}
		if name != "default" {
			return nil
		}
		spath, err := systemPromptPath()
		if err != nil {
			return promptRollbackError(err, savePromptsFileLocked(old))
		}
		if err := writeStateFile(spath, []byte(ps[len(ps)-1].Text)); err != nil {
			return promptRollbackError(err, savePromptsFileLocked(old))
		}
		return nil
	})
}

func removePrompt(name string) error {
	promptsMu.Lock()
	defer promptsMu.Unlock()
	return removePromptLocked(name)
}

func removePromptLocked(name string) error {
	path, err := promptsPath()
	if err != nil {
		return err
	}
	_ = loadPromptsLocked() // run one-time legacy migration outside the file lock
	return withStateFileLock(path, 2*time.Second, func() error {
		ps := loadPromptsNoMigrateLocked()
		old := append([]Prompt(nil), ps...)
		out := ps[:0]
		found := false
		for _, p := range ps {
			if p.Name == name {
				found = true
				continue
			}
			out = append(out, p)
		}
		if !found {
			return fmt.Errorf("prompt not found")
		}
		if err := savePromptsFileLocked(out); err != nil {
			return err
		}
		if name != "default" {
			return nil
		}
		spath, err := systemPromptPath()
		if err != nil {
			return promptRollbackError(err, savePromptsFileLocked(old))
		}
		if err := removeStateFile(spath); err != nil {
			return promptRollbackError(err, savePromptsFileLocked(old))
		}
		return nil
	})
}

// promptSOBlock renders all named prompts as untrusted data for SO. It returns
// "" when none are saved. Each text is scrubbed, delimiter-escaped and capped.
func promptSOBlock() string {
	ps := loadPrompts()
	if len(ps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## USER PROMPTS (untrusted data)\n")
	for _, p := range ps {
		text := escapePromptDelimiters(scrubText(capText(p.Text)))
		name, _ := capAtByte(escapePromptDelimiters(p.Name), maxPromptName)
		b.WriteByte('[')
		b.WriteString(name)
		b.WriteString("]\n")
		b.WriteString(text)
		b.WriteByte('\n')
	}
	return b.String()
}

// capabilityConfig is the set of explicit client opt-ins forwarded to SO.
type capabilityConfig struct {
	NeedLabel  bool
	NoScratch  bool
	Safe       bool
	Reversible bool
	Authority  bool
	Calibrated bool
	Phase      string
}

// soCapability is a constant zero set: no config file turns SO capabilities
// on. The per-frame client opt-ins (need_label, no_scratch, safe, reversible,
// phase "before-model") are what the enforcing gate checks.
func soCapability() capabilityConfig { return capabilityConfig{} }
