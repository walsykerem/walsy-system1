package verifykit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var citedFileRe = regexp.MustCompile(`(?:/)?[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*\.(?:go|json|txt|sh|md)(?::[0-9]+(?:-[0-9]+)?)?`)

// CitedDigest hashes the claim text's cited files, so a claim transcript that
// passed against old cited content cannot be reused after those files change.
func CitedDigest(root string, claims []Claim) (string, error) {
	seen := map[string]bool{}
	for _, c := range claims {
		for _, tok := range citedFileRe.FindAllString(c.Text, -1) {
			if strings.HasPrefix(tok, "/") {
				continue
			}
			path := tok
			if i := strings.LastIndex(tok, ":"); i >= 0 {
				path = tok[:i]
			}
			clean := filepath.Clean(filepath.FromSlash(path))
			if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
				return "", fmt.Errorf("cited file %s escapes repository root", path)
			}
			if !strings.Contains(path, "/") {
				if _, err := os.Stat(filepath.Join(root, clean)); err != nil {
					continue
				}
			}
			seen[path] = true
		}
	}
	paths := make([]string, 0, len(seen))
	for path := range seen {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, rel := range paths {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "", fmt.Errorf("cited file %s: %w", rel, err)
		}
		fmt.Fprintf(h, "%s\x00", rel)
		h.Write(raw)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
