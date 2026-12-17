package verifykit

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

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
		alts := []string{regexp.QuoteMeta(string(r))}
		if r > 0xFFFF {
			r1, r2 := utf16.EncodeRune(r)
			alts = append(alts, fmt.Sprintf("\\\\u%04x\\\\u%04x", r1, r2))
		} else {
			alts = append(alts, fmt.Sprintf("\\\\u%04x", r))
		}
		switch r {
		case '"':
			alts = append(alts, regexp.QuoteMeta(`\"`))
		case '\\':
			alts = append(alts, regexp.QuoteMeta(`\\`))
		case '/':
			alts = append(alts, regexp.QuoteMeta(`\/`))
		case '\b':
			alts = append(alts, regexp.QuoteMeta(`\b`))
		case '\f':
			alts = append(alts, regexp.QuoteMeta(`\f`))
		case '\n':
			alts = append(alts, regexp.QuoteMeta(`\n`))
		case '\r':
			alts = append(alts, regexp.QuoteMeta(`\r`))
		case '\t':
			alts = append(alts, regexp.QuoteMeta(`\t`))
		}
		b.WriteString("(?:")
		b.WriteString(strings.Join(alts, "|"))
		b.WriteString(")")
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
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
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
			b.WriteString(s[last:i])
			b.WriteString("[REDACTED]")
			last = j
			i = j
			continue
		}
		i++
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}
