package verifykit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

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
	var manifest struct {
		Target struct {
			FileSHA256 string `json:"file_sha256"`
		} `json:"target"`
	}
	if _, err := app.StrictSOObject(raw, nil); err != nil {
		return "", err
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return "", err
	}
	if manifest.Target.FileSHA256 == "" {
		return "", errors.New("binary manifest has no target.file_sha256")
	}
	return manifest.Target.FileSHA256, nil
}
