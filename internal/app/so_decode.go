package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// strictObject decodes a JSON object at a trust boundary: size-capped, exactly
// one document, no duplicate or case-variant keys at any depth, and an optional
// top-level allowlist. Unknown top-level keys are rejected rather than silently
// last-wins, so a new endpoint field cannot slip through the parser unnoticed.
// allowlist nil means allow every key (still duplicate-checked).
func strictObject(raw []byte, maxBytes int, allowlist map[string]bool) (map[string]json.RawMessage, error) {
	if maxBytes > 0 && len(raw) > maxBytes {
		return nil, errors.New("too large")
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("invalid UTF-8")
	}
	out, err := strictFields(raw, allowlist)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// strictFields parses one object and validates every nested value.
func strictFields(raw []byte, allowlist map[string]bool) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("not an object")
	}
	out := make(map[string]json.RawMessage)
	seen := make(map[string]struct{})
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := kt.(string)
		if !ok {
			return nil, errors.New("bad key")
		}
		folded := foldAlias(key)
		if _, dup := seen[folded]; dup {
			return nil, errors.New("duplicate key")
		}
		seen[folded] = struct{}{}
		if allowlist != nil && !allowlist[key] {
			return nil, errors.New("unknown key")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if err := strictValue(v); err != nil {
			return nil, err
		}
		out[key] = v
	}
	if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errors.New("unterminated object")
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data")
	}
	return out, nil
}

// strictValue validates nested objects/arrays for duplicate keys. Scalars are
// already validated by encoding/json's decoder.
func strictValue(raw []byte) error {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return errors.New("empty value")
	}
	if t[0] != '{' && t[0] != '[' {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(t))
	dec.UseNumber()
	if err := strictNested(dec, 1); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

// maxStrictJSONDepth bounds recursion in strictNested. Legitimate SO answers and
// MCP frames nest a handful of levels; the cap only stops a hostile body from
// overflowing the stack before any auth or origin decision runs.
const maxStrictJSONDepth = 64

// strictNested walks one JSON value from the token stream so nested objects
// are checked once instead of reparsing each level.
func strictNested(dec *json.Decoder, depth int) error {
	if depth > maxStrictJSONDepth {
		return errors.New("json nesting too deep")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch delim, ok := tok.(json.Delim); {
	case ok && delim == '{':
		seen := make(map[string]struct{})
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := kt.(string)
			if !ok {
				return errors.New("bad key")
			}
			folded := foldAlias(key)
			if _, dup := seen[folded]; dup {
				return errors.New("duplicate key")
			}
			seen[folded] = struct{}{}
			if err := strictNested(dec, depth+1); err != nil {
				return err
			}
		}
		if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
			return errors.New("unterminated object")
		}
	case ok && delim == '[':
		for dec.More() {
			if err := strictNested(dec, depth+1); err != nil {
				return err
			}
		}
		if tok, err = dec.Token(); err != nil || tok != json.Delim(']') {
			return errors.New("unterminated array")
		}
	case ok:
		return errors.New("bad value")
	}
	return nil
}
