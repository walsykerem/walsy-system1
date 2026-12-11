package verifykit

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"walsy-system1/internal/app"
)

// ConfigValueFrom reads one key=value line from a config file without
// following symlinks. Missing, unreadable and malformed config yields "".
func ConfigValueFrom(path, key string) string {
	b, err := app.ReadStateFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		name, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && name == key {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// ConfigValueInHome reads key from <home>/.walsy-system1/config.txt.
func ConfigValueInHome(home, key string) string {
	if home == "" {
		return ""
	}
	return ConfigValueFrom(filepath.Join(home, ".walsy-system1", "config.txt"), key)
}

// RedactKeys replaces every known secret spelling in s. Callers pass the
// environment and config values they already own.
func RedactKeys(s string, keys ...string) string {
	for _, k := range keys {
		if k == "" {
			continue
		}
		s = strings.ReplaceAll(s, k, "[REDACTED]")
		if q := strconv.Quote(k); len(q) > 2 {
			s = strings.ReplaceAll(s, q[1:len(q)-1], "[REDACTED]")
		}
		s = strings.ReplaceAll(s, base64.StdEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		s = strings.ReplaceAll(s, base64.RawStdEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		s = strings.ReplaceAll(s, base64.URLEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		s = strings.ReplaceAll(s, base64.RawURLEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		s = RedactKeyEcho(s, k)
		s = RedactBrokenKey(s, k)
	}
	return s
}

// RedactKeyEcho removes a JSON-escaped echo of k from s. Each character may be
// raw or \uXXXX, with / also allowed as \/.
func RedactKeyEcho(s, k string) string {
	if k == "" {
		return s
	}
	var b strings.Builder
	b.WriteString("(?i)")
	for _, r := range k {
		lit := regexp.QuoteMeta(string(r))
		esc := fmt.Sprintf("\\\\u%04x", r)
		if r == '/' {
			b.WriteString("(?:" + lit + "|" + esc + "|\\\\/)")
		} else {
			b.WriteString("(?:" + lit + "|" + esc + ")")
		}
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return s
	}
	return re.ReplaceAllString(s, "[REDACTED]")
}

// RedactBrokenKey removes k from s even with whitespace interleaved in it.
func RedactBrokenKey(s, k string) string {
	if k == "" {
		return s
	}
	isWS := func(c byte) bool { return c == ' ' || c == '\n' || c == '\r' || c == '\t' }
	for {
		found := -1
		for i := 0; i < len(s) && found < 0; i++ {
			j, m := i, 0
			for j < len(s) && m < len(k) {
				if isWS(s[j]) {
					j++
					continue
				}
				if s[j] != k[m] {
					break
				}
				j++
				m++
			}
			if m == len(k) {
				found = i
				end, mm := i, 0
				for end < len(s) && mm < len(k) {
					if isWS(s[end]) {
						end++
						continue
					}
					end++
					mm++
				}
				s = s[:i] + "[REDACTED]" + s[end:]
				break
			}
		}
		if found < 0 {
			return s
		}
	}
}
