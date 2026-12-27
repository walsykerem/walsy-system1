// Package verifykit holds the pure helpers shared by the verification CLIs.
// It never calls System One and never writes to the repository.
package verifykit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Claim is one finalgate acceptance claim. ID keeps the K prefix used in the
// transcript; fingerprints use the digits only, as they always have.
type Claim struct {
	ID   string
	Text string
}

var claimLine = regexp.MustCompile(`(?m)^\t\{"K([0-9]+)",\s*("(?:\\.|[^"\\])*")\},?$`)

// ParseClaims reads the exact claim literal lines from finalgate source. A
// malformed line fails closed instead of being silently dropped from the pin.
func ParseClaims(src string) ([]Claim, error) {
	var claims []Claim
	seen := map[string]bool{}
	for _, line := range strings.Split(src, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), `{"K`) {
			continue
		}
		hit := claimLine.FindStringSubmatch(line)
		if hit == nil {
			return nil, fmt.Errorf("malformed final gate claim line: %q", strings.TrimSpace(line))
		}
		id := "K" + hit[1]
		if seen[id] {
			return nil, fmt.Errorf("duplicate final gate claim %s", id)
		}
		seen[id] = true
		text, err := strconv.Unquote(hit[2])
		if err != nil {
			return nil, fmt.Errorf("cannot read claim K%s text: %w", hit[1], err)
		}
		claims = append(claims, Claim{ID: id, Text: text})
	}
	if len(claims) == 0 {
		return nil, errors.New("no final gate claim list in scripts/finalgate/main.go")
	}
	return claims, nil
}

// ReadClaims parses the claim list from a finalgate main.go path.
func ReadClaims(path string) ([]Claim, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the final gate claims: %w", err)
	}
	return ParseClaims(string(raw))
}

// ClaimIDs returns the digit-only ids in numeric order.
func ClaimIDs(claims []Claim) []string {
	ids := make([]string, 0, len(claims))
	for _, c := range claims {
		ids = append(ids, stringsTrimK(c.ID))
	}
	sort.Slice(ids, func(i, j int) bool {
		a, _ := strconv.Atoi(ids[i])
		b, _ := strconv.Atoi(ids[j])
		return a < b
	})
	return ids
}

// FingerprintClaims hashes the exact claim text in numeric id order. Changing
// one word changes the hash, so an old score cannot be reused for new text.
func FingerprintClaims(claims []Claim) string {
	ids := ClaimIDs(claims)
	texts := make(map[string]string, len(claims))
	for _, c := range claims {
		texts[stringsTrimK(c.ID)] = c.Text
	}
	h := sha256.New()
	for _, id := range ids {
		fmt.Fprintf(h, "%s\x00%s\n", id, texts[id])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// FingerprintSource parses and fingerprints source text in one step.
func FingerprintSource(src string) (string, error) {
	claims, err := ParseClaims(src)
	if err != nil {
		return "", err
	}
	return FingerprintClaims(claims), nil
}

func stringsTrimK(id string) string {
	if len(id) > 0 && id[0] == 'K' {
		return id[1:]
	}
	return id
}
