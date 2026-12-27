package app

import (
	"bufio"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// validKey is the field shape check used by the sheet handler, where "" means
// keep/clear. Storage boundaries (addKey, saveKey) reject empty separately.
// loadKeys splits on "\n", so separators must never get in.
func validKey(k string) bool {
	if len(k) > 4096 || (k != "" && strings.TrimSpace(k) == "") || strings.ContainsAny(k, "\r\n") {
		return false
	}
	for _, r := range k {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// keyStateFillers are exact polite/article tokens folded out of decision state
// before keying. Meaning-bearing words are never dropped.
var keyStateFillers = map[string]bool{
	"please": true, "kindly": true, "just": true, "simply": true,
	"the": true, "a": true, "an": true,
}

// foldKeyState drops only exact polite/filler tokens from state text so a
// rephrased request reuses its cell. A demonstrative (this/that) selects its
// referent, so it stays in the key.
func foldKeyState(obj map[string]any) {
	// "request" is decision content too (buildState's fallback, route.go:357),
	// so it folds like "state" or a padded rephrase misses its own cell.
	for _, field := range [2]string{"state", "request"} {
		if s, ok := obj[field].(string); ok {
			words := strings.Fields(s)
			out := words[:0]
			for i := 0; i < len(words); i++ {
				// "this same" is one redundant collocation: drop the pair without
				// erasing which referent a lone "this"/"that" names.
				if i+1 < len(words) && strings.EqualFold(words[i], "this") && strings.EqualFold(words[i+1], "same") {
					i++
					continue
				}
				if !keyStateFillers[strings.ToLower(words[i])] {
					out = append(out, words[i])
				}
			}
			obj[field] = strings.Join(out, " ")
		}
	}
	if params, ok := obj["params"].(map[string]any); ok {
		foldKeyState(params)
	}
}

// droppedKeys are normalized key names removed recursively, before assembly.
// Includes MRTR input_required server content (systemPrompt/message) and every
// raw secret/conf field. normKey is defined in cache.go.
var droppedKeys = map[string]bool{
	"systemprompt": true, "usersystemprompt": true, "usersystemprompts": true, "message": true, "messages": true,
	"tooloutput": true, "toolresult": true, "toolcallid": true,
	"token": true, "tokens": true, "apikey": true, "authorization": true,
	"auth": true, "header": true, "headers": true, "env": true,
	"conf": true, "confidence": true, "cost": true, "key": true,
	"secret": true, "password": true, "email": true, "phone": true,
	"ssn": true, "pii": true,
}

// dropKey reports whether a key name is server-sourced or secret-shaped. The
// key is folded first so Cyrillic/Greek/fullwidth lookalikes cannot smuggle a
// credential field past the dropped-key set.
func dropKey(k string) bool { return droppedKeys[normKey(foldKey(k))] }

// homoglyphs maps the Cyrillic, Greek and Latin-script lookalikes used to spell
// credential key names to their ASCII letter. Only key tokens are folded, so
// ordinary non-ASCII prose is never rewritten.
var homoglyphs = map[rune]rune{
	'\u0430': 'a', '\u0432': 'b', '\u0435': 'e', '\u0451': 'e', '\u043a': 'k', '\u043c': 'm', '\u043d': 'h',
	'\u043e': 'o', '\u0440': 'p', '\u0441': 'c', '\u0442': 't', '\u0443': 'y', '\u0445': 'x', '\u0455': 's',
	'\u0456': 'i', '\u0458': 'j', '\u0501': 'd', '\u0261': 'g', '\u04cf': 'l', '\u043f': 'n', '\u0433': 'r',
	'\u0475': 'v', '\u0461': 'w',
	'\u0410': 'a', '\u0412': 'b', '\u0415': 'e', '\u0401': 'e', '\u041a': 'k', '\u041c': 'm', '\u041d': 'h',
	'\u041e': 'o', '\u0420': 'p', '\u0421': 'c', '\u0422': 't', '\u0423': 'y', '\u0425': 'x', '\u0405': 's',
	'\u0406': 'i', '\u0408': 'j', '\u04c0': 'l',
	'\u03b1': 'a', '\u03b2': 'b', '\u03b5': 'e', '\u03b7': 'n', '\u03b9': 'i', '\u03ba': 'k', '\u03bd': 'v',
	'\u03bf': 'o', '\u03c1': 'p', '\u03c3': 'o', '\u03c4': 't', '\u03c5': 'u', '\u03c7': 'x', '\u03b3': 'y',
	'\u03c9': 'w', '\u03c2': 's', '\u03b8': 'o',
	'\u0391': 'a', '\u0392': 'b', '\u0395': 'e', '\u0397': 'n', '\u0399': 'i', '\u039a': 'k', '\u039d': 'v',
	'\u039f': 'o', '\u03a1': 'p', '\u03a3': 'o', '\u03a4': 't', '\u03a5': 'u', '\u03a7': 'x', '\u0393': 'y',
	'\u03a9': 'w',
	'\u0131': 'i', '\u217c': 'l', '\u01c0': 'l', '\u01c3': 'i',
}

// forbiddenRune marks runes that must not survive the scrub boundary: C0/C1
// controls (whitespace excepted), DEL, zero-width and bidi-override marks.
// shortcut: only the known confusable ranges are covered, not all Unicode Cf;
// extend the switch if a new evasion family appears.
func forbiddenRune(r rune) bool {
	if unicode.IsControl(r) && !unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '\u200b', '\u200c', '\u200d', '\ufeff', '\u200e', '\u200f':
		return true
	}
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// stripInvisibles removes the forbidden runes from state text. Whitespace is
// kept so strings.Fields still splits tokens, and real letters are untouched.
func stripInvisibles(s string) string {
	if !strings.ContainsFunc(s, forbiddenRune) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !forbiddenRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func foldKeyRune(r rune) (rune, bool) {
	if forbiddenRune(r) {
		return 0, false
	}
	if r >= 0xFF01 && r <= 0xFF5E {
		r -= 0xFEE0
	} else if unicode.IsSpace(r) {
		r = ' '
	}
	if a, ok := homoglyphs[r]; ok {
		r = a
	}
	return r, true
}

// foldKey strips invisibles and folds fullwidth ASCII plus the homoglyph map so
// credential key names compare as ASCII.
func foldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if fr, ok := foldKeyRune(r); ok {
			b.WriteRune(fr)
		}
	}
	return b.String()
}

// redactSecretAssignments finds credentials on a folded copy so lookalike and
// zero-width keys match, then replaces the exact original byte spans.
func redactSecretAssignments(s string) string {
	var folded strings.Builder
	folded.Grow(len(s))
	starts, ends := make([]int, 0, len(s)), make([]int, 0, len(s))
	for i, r := range s {
		fr, ok := foldKeyRune(r)
		if !ok {
			continue
		}
		start := folded.Len()
		folded.WriteRune(fr)
		for j := start; j < folded.Len(); j++ {
			starts = append(starts, i)
			ends = append(ends, i+utf8.RuneLen(r))
		}
	}
	matches := diffSecretAssign.FindAllStringIndex(folded.String(), -1)
	if len(matches) == 0 {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	last := 0
	for _, m := range matches {
		out.WriteString(s[last:starts[m[0]]])
		out.WriteString(credentialWithheld)
		last = ends[m[1]-1]
	}
	out.WriteString(s[last:])
	return out.String()
}

// cleanUser removes server-sourced and secret keys at every depth. It runs
// before any field is combined into the state envelope.
func cleanUser(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if dropKey(k) {
				continue
			}
			out[k] = cleanUser(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = cleanUser(e)
		}
		return out
	case string:
		return stripInvisibles(x)
	default:
		return v
	}
}

var diffSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN[ A-Z]*PRIVATE KEY-----`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), // JWT bearer token
	regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{12,}`),                   // prefixed client secret / key
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`),                                  // Anthropic API key
	regexp.MustCompile(`\bsk-proj-[A-Za-z0-9_-]{20,}`),                                 // OpenAI project key
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),                                   // GitLab personal access token
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),                                    // Google API key
	regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`),                                      // npm access token
	regexp.MustCompile(`\bxapp-[0-9]-[A-Za-z0-9-]{10,}`),                               // Slack app-level token
	regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}`),                 // SendGrid API key
}

// diffSecretAssign matches a credential key assigned a quoted or bare literal.
// An auth scheme prefix (Bearer/Basic/...) is skipped so the literal after it
// is judged, not the short scheme word.
var diffSecretAssign = regexp.MustCompile(`(?i)\\?["']?(password|passwd|pwd|secret|api[_-]?key|secret[_-]?key|access[_-]?token|auth[_-]?token|client[_-]?secret|private[_-]?key|proxy[_-]?authorization|authorization|set[_-]?cookie|cookie|token|aws_secret_access_key|aws_access_key_id)\b\\?["']?\s*[:=]\s*(?:(?:bearer|basic|token|digest|negotiate)\s+)?("([^"]*)"|'([^']*)'|([^\s,;#]{6,}))`)

// credentialWithheld is the only replacement written to outbound text; the
// raw shape never survives, and no secret is echoed.
const credentialWithheld = "[withheld: credential]"

func unclosedQuote(tok string) byte {
	if len(tok) < 1 || (tok[0] != '"' && tok[0] != '\'') {
		return 0
	}
	if strings.IndexByte(tok[1:], tok[0]) >= 0 {
		return 0
	}
	return tok[0]
}

func isAssignOp(tok string) bool {
	return tok == "=" || tok == ":"
}

// scrubText handles non-JSON user text: strips secrets and auth tokens, then redacts credential spans.
// shortcut: the scan is per frame, so a credential split across two frames is
// not redacted. Upgrade when a transport starts writing multi-frame payloads to
// one log line.
func scrubText(s string) string {
	s = stripInvisibles(s)
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	skip := 0 // 1: next token, 2: comma-continued Digest parameters
	var skipQuote byte
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		word := strings.ToLower(strings.Trim(f, ":,;\"'"))
		if skipQuote != 0 {
			if strings.IndexByte(f, skipQuote) >= 0 {
				skipQuote = 0
			}
			continue
		}
		if skip == 2 {
			if !strings.HasSuffix(f, ",") {
				skip = 0
			}
			continue
		}
		if skip == 1 {
			skip = 0
			if q := unclosedQuote(f); q != 0 {
				skipQuote = q
				continue
			}
			if n := schemeSkips[strings.ToLower(strings.Trim(f, ":,;\"'"))]; n > 0 {
				skip = n
			}
			continue
		}
		if dropKey(strings.Trim(f, ":,;\"'")) && i+1 < len(fields) && isAssignOp(fields[i+1]) {
			i++
			if i+1 >= len(fields) {
				continue
			}
			i++
			val := fields[i]
			if q := unclosedQuote(val); q != 0 {
				skipQuote = q
			} else if w := strings.ToLower(strings.Trim(val, ":,;\"'")); w == "" || schemeSkips[w] > 0 {
				skip = 1
			}
			continue
		}
		if k := strings.IndexByte(f, '='); k >= 0 {
			key := strings.ToLower(strings.Trim(f[:k], ":,;\"'"))
			if dropKey(key) || key == "bearer" || key == "basic" || key == "token" || key == "digest" || key == "negotiate" {
				rhs := f[k+1:]
				if q := unclosedQuote(rhs); q != 0 {
					skipQuote = q
				} else if w := strings.ToLower(strings.Trim(rhs, ":,;\"'")); w == "" || schemeSkips[w] > 0 {
					skip = 1
				}
				continue
			}
		}
		if n := schemeSkips[word]; n > 0 {
			if i+1 < len(fields) && isAssignOp(fields[i+1]) {
				i += 2
				if i >= len(fields) {
					continue
				}
				val := fields[i]
				if q := unclosedQuote(val); q != 0 {
					skipQuote = q
				} else if w := strings.ToLower(strings.Trim(val, ":,;\"'")); w == "" || schemeSkips[w] > 0 {
					skip = 1
				}
				continue
			}
			skip = n
			continue
		}
		if strings.HasSuffix(f, ":") && dropKey(strings.Trim(strings.TrimSuffix(f, ":"), "\"'")) {
			skip = 1
			continue
		}
		out = append(out, f)
	}
	joined := strings.Join(out, " ")
	// Redact every credential assignment independently; scrubUntrustedField
	// relies on this for its second pass to be idempotent.
	joined = redactSecretAssignments(joined)
	for _, re := range diffSecretPatterns {
		joined = re.ReplaceAllString(joined, credentialWithheld)
	}
	return joined
}

var diffPromptAssign = regexp.MustCompile(`(?i)\\?["']?\b(?:user[_-]?)?system[_-]?prompts?\b\\?["']?\s*[:=]\s*(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\r\n,;}{]+)`)

// stripPromptAssignments removes prompt fields from malformed request text
// before the fallback state carries that text into the decision envelope.
// Escaped JSON key spellings are decoded for the scan so "\u0073ystem\u005fprompt"
// cannot hide the field from the regex.
func stripPromptAssignments(s string) string {
	return diffPromptAssign.ReplaceAllString(decodeJSONEscapes(s), credentialWithheld)
}

func decodeJSONEscapes(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			i++
			continue
		}
		switch s[i+1] {
		case 'u':
			if i+6 <= len(s) && isHex4(s[i+2:i+6]) {
				r := rune(hex4(s[i+2 : i+6]))
				b.WriteRune(r)
				i += 6
				continue
			}
		case '"', '\\', '/':
			b.WriteByte(s[i+1])
			i += 2
			continue
		case 'b':
			b.WriteByte('\b')
			i += 2
			continue
		case 'f':
			b.WriteByte('\f')
			i += 2
			continue
		case 'n':
			b.WriteByte('\n')
			i += 2
			continue
		case 'r':
			b.WriteByte('\r')
			i += 2
			continue
		case 't':
			b.WriteByte('\t')
			i += 2
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isHex4(s string) bool {
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune("0123456789abcdefABCDEF", rune(s[i])) {
			return false
		}
	}
	return len(s) == 4
}

func hex4(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		n <<= 4
		switch {
		case c >= '0' && c <= '9':
			n |= int(c - '0')
		case c >= 'a' && c <= 'f':
			n |= int(c-'a') + 10
		default:
			n |= int(c-'A') + 10
		}
	}
	return n
}

// scrubUntrustedField also removes quoted/JSON-shaped credential assignments
// that scrubText's token pass cannot see, before trust-boundary text goes out.
func scrubUntrustedField(s string) string {
	s = redactSecretAssignments(scrubText(s))
	for _, re := range diffSecretPatterns {
		s = re.ReplaceAllString(s, credentialWithheld)
	}
	return s
}

func readBoundedRegular(f *os.File, max int) ([]byte, error) {
	return io.ReadAll(io.LimitReader(f, int64(max+1)))
}

// errReceiptLineTooLarge rejects one oversized line in a streamed segment
// before it is buffered. ReadBytes would keep the whole line in memory.
var schemeSkips = map[string]int{"bearer": 1, "basic": 1, "token": 1, "digest": 2, "negotiate": 1}

var errReceiptLineTooLarge = errors.New("receipt line exceeds the size cap")

// readBoundedReceiptLine streams one line, refusing an oversized line before
// ReadBytes could grow an unbounded buffer for it.
func readBoundedReceiptLine(br *bufio.Reader) ([]byte, error) {
	line := make([]byte, 0, 4096)
	for {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxReceiptLineBytes {
			return nil, errReceiptLineTooLarge
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, err
	}
}
