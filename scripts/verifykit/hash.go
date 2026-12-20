package verifykit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"walsy-system1/internal/app"
)

// SHA256Hex hashes bytes with the one digest the evidence pins use.
func SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ManifestDigest reads target.file_sha256 from a walsy-system1 digest manifest.
func ManifestDigest(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	fields, err := app.StrictSOObject(raw, nil)
	if err != nil {
		return "", err
	}
	targetRaw, ok := fields["target"]
	if !ok {
		return "", errors.New("binary manifest has no target.file_sha256")
	}
	target, err := app.StrictSOObject(targetRaw, nil)
	if err != nil {
		return "", err
	}
	digestRaw, ok := target["file_sha256"]
	if !ok {
		return "", errors.New("binary manifest has no target.file_sha256")
	}
	var digest string
	if err := json.Unmarshal(digestRaw, &digest); err != nil {
		return "", errors.New("binary manifest has no target.file_sha256")
	}
	if digest == "" {
		return "", errors.New("binary manifest has no target.file_sha256")
	}
	b, err := hex.DecodeString(digest)
	if err != nil || len(b) != 32 || len(digest) != 64 || digest != strings.ToLower(digest) {
		return "", fmt.Errorf("binary manifest target.file_sha256 %q is not 64 lowercase hex", digest)
	}
	return digest, nil
}

// AppInputDigest binds the app test transcripts to the production and test
// inputs in this checkout. Any source change invalidates them until rerun.
func AppInputDigest(root string) (string, error) {
	type digestEntry struct {
		label string
		path  string
	}
	entries := make([]digestEntry, 0, 256)
	_, gitErr := os.Stat(filepath.Join(root, ".git"))
	realCheckout := gitErr == nil
	extra := []struct {
		rel      string
		required bool
	}{
		{"version.go", true},
		{"go.mod", true},
		{"go.sum", false},
		{"decision_items.json.sha256.sig", false},
	}
	for _, item := range extra {
		path := filepath.Join(root, filepath.FromSlash(item.rel))
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if realCheckout && item.required {
					return "", fmt.Errorf("missing core input %s", item.rel)
				}
				continue
			}
			return "", err
		}
		entries = append(entries, digestEntry{item.rel, path})
	}
	for _, rel := range []string{"internal/app/web/index.html", "internal/app/web/style.css", "internal/app/decision_items.json"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			if errors.Is(err, os.ErrNotExist) && !realCheckout {
				continue
			}
			return "", fmt.Errorf("missing core input %s", rel)
		}
	}
	var appFiles int
	for _, relRoot := range []string{"internal", "cmd", "scripts", "tests/testdata"} {
		dir := filepath.Join(root, filepath.FromSlash(relRoot))
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				if relSlash == "scripts/finalgate/evidence" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(relSlash, "internal/app/") && strings.HasSuffix(relSlash, ".go") {
				appFiles++
			}
			entries = append(entries, digestEntry{relSlash, path})
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	if appFiles == 0 {
		return "", errors.New("internal/app has no Go source files")
	}
	// Production and test inputs that can change verify.sh or app test results
	// all bind the transcripts: app code, cmd, script packages, test mirrors and
	// module pins. Evidence outputs are excluded to avoid a self-referential hash.
	sort.Slice(entries, func(i, j int) bool { return entries[i].label < entries[j].label })
	h := sha256.New()
	for _, entry := range entries {
		raw, err := os.ReadFile(entry.path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", entry.label, len(raw))
		h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
