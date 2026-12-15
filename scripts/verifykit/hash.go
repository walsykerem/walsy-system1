package verifykit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
