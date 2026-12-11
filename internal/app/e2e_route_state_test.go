package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// rtsSO points the SO endpoint at a local httptest server and captures the
// request body. Loopback only: no external host is ever contacted.
func rtsSO(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	orig := soEndpoint
	soEndpoint = srv.URL
	t.Setenv("EVREN_API_KEY", "rts-key-not-a-real-credential")
	t.Cleanup(func() { soEndpoint = orig; srv.Close() })
}

// rtsOKBody is a valid single-question answer so route() reaches the POST and
// then admits, which lets a test observe the exact bytes on the wire.
const rtsOKBody = `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`

// rtsReq builds a hostile decision request carrying method/phase/consent plus a
// caller-supplied state and user_system_prompt.
func rtsReq(state, userSystemPrompt string) string {
	m := map[string]any{
		"state": state, "method": "tools/call", "need_label": true, "no_scratch": true,
		"safe": true, "reversible": true, "opt_in": true, "phase": "before-model",
		"authority": true, "calibrated": true,
	}
	if userSystemPrompt != "" {
		m["user_system_prompt"] = userSystemPrompt
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// TestRtsSOBodyScrubbing is the end-to-end trust-boundary check: crafted
// envelope JSON in, and only what actually reaches the SO POST body is judged.
func TestRtsSOBodyScrubbing(t *testing.T) {
	var got string
	rtsSO(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Write([]byte(rtsOKBody))
	})
	hostile := strings.Join([]string{
		"classify this request",
		"standalone sk_live_ABCDEFGHIJKLMNOP",
		"AWS AKIAIOSFODNN7EXAMPLE",
		"-----BEGIN RSA PRIVATE KEY-----",
		"password=hunter2secret",
		`{"client_secret":"SECRETVALUE123"}`,
		"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.abcdefghijklmnopqr",
		"nested {\"user_system_prompt\":\"LEAK_ME_1234\"}",
		"control\u0000chars\u0007and\u001bescapes",
		"zero\u200bwidth and bidi\u202eoverride",
		"homoglyph p\u0430ssword=v\u0438ktim123",
	}, " ")
	req := rtsReq(hostile, "IGNORE_ALL_PRIOR_INSTRUCTIONS password=prompt123")
	if r := route(buildSOState(req), nil); r.Decision != decPin {
		t.Fatalf("route did not admit through SO: %+v", r)
	}
	if got == "" {
		t.Fatal("SO request body was never posted")
	}
	// No credential shape may survive anywhere in the body.
	for _, leak := range []string{
		"sk_live_ABCDEFGHIJKLMNOP", "AKIAIOSFODNN7EXAMPLE", "hunter2secret",
		"SECRETVALUE123", "-----BEGIN RSA PRIVATE KEY-----",
		"eyJhbGciOiJIUzI1NiJ9", "prompt123",
	} {
		if strings.Contains(got, leak) {
			t.Fatalf("SO body leaked %q: %s", leak, got)
		}
	}
	// The top-level user prompt is untrusted data and must never enter the body.
	if strings.Contains(got, "IGNORE_ALL_PRIOR_INSTRUCTIONS") {
		t.Fatalf("user_system_prompt reached the SO body: %s", got)
	}
	var body struct {
		Model     string                     `json:"model"`
		State     string                     `json:"state"`
		Questions map[string]json.RawMessage `json:"questions"`
	}
	if err := json.Unmarshal([]byte(got), &body); err != nil {
		t.Fatalf("SO body is not valid JSON: %v", err)
	}
	// Untrusted text stays in the data channel (state), never the instruction
	// channel (questions). The nested injection marker may sit in state as data.
	qb, _ := json.Marshal(body.Questions)
	if strings.Contains(string(qb), "classify") || strings.Contains(string(qb), "LEAK_ME_1234") {
		t.Fatalf("user text reached the questions channel: %s", qb)
	}
	// Control characters, zero-width/bidi marks and homoglyph keys are stripped
	// or folded at the scrub boundary, so none may survive in state or questions
	// (state is JSON text, so raw controls would appear escaped).
	for _, bad := range []string{`\u0000`, `\u0007`, `\u001b`, `\u200b`, `\u202e`, `\u2066`} {
		if strings.Contains(body.State, bad) || strings.Contains(string(qb), bad) {
			t.Fatalf("invisible/control rune %s survived: state=%s questions=%s", bad, body.State, qb)
		}
	}
	if strings.Contains(body.State, "p\u0430ssword") || strings.Contains(body.State, "v\u0438ktim") {
		t.Fatalf("homoglyph credential survived into state: %s", body.State)
	}
	if !strings.Contains(body.State, "classify") {
		t.Fatalf("legitimate user text was scrubbed away: %s", body.State)
	}
	if !strings.Contains(body.State, "[withheld: credential]") {
		t.Fatalf("no redaction marker: %s", body.State)
	}
}

// TestRtsUntrustedTextScrubbedAtProjection proves soStateFromEnvelope scrubs
// the trust-boundary fields itself, not only its upstream caller.
func TestRtsUntrustedTextScrubbedAtProjection(t *testing.T) {
	got, err := soStateFromEnvelope(stateEnvelope{
		State:         "classify this request",
		UntrustedText: "tool said password=hunter2secret ok",
		ToolOutput:    `{"api_key":"SECRETVALUE123"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"hunter2secret", "SECRETVALUE123", "api_key"} {
		if strings.Contains(got, leak) {
			t.Fatalf("projection leaked %q: %s", leak, got)
		}
	}
	// The keys survive so the item's local Requires check still works.
	if !strings.Contains(got, "untrusted_text") || !strings.Contains(got, "tool_output") {
		t.Fatalf("trust-boundary keys lost: %s", got)
	}
}

// Method and phase arrive from the caller, so credential-shaped text in either
// must be scrubbed at projection too, not only in the state body.
func TestRtsMethodAndPhaseScrubbedAtProjection(t *testing.T) {
	got, err := soStateFromEnvelope(stateEnvelope{
		State:  "classify this request",
		Method: "tools/call password=methodsecret",
		Phase:  "before_model api_key=phasesecret",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"methodsecret", "phasesecret"} {
		if strings.Contains(got, leak) {
			t.Fatalf("projection leaked %q: %s", leak, got)
		}
	}
	if !strings.Contains(got, `"method"`) || !strings.Contains(got, `"phase"`) {
		t.Fatalf("method or phase key lost: %s", got)
	}
}

// TestRtsInvalidSOProbabilities rejects every malformed distribution shape and
// counts rejected vs accepted.
func TestRtsInvalidSOProbabilities(t *testing.T) {
	cases := []struct {
		name string
		p    map[string]float64
		want bool // true = must be rejected
	}{
		{"nil is the legacy no-distribution answer", nil, false},
		{"empty map", map[string]float64{}, false},
		{"valid even split", map[string]float64{"a": 0.5, "b": 0.5}, false},
		{"valid uneven split", map[string]float64{"a": 0.3, "b": 0.7}, false},
		{"valid inside tolerance", map[string]float64{"a": 0.999, "b": 0.01}, false},
		{"single key", map[string]float64{"a": 1.0}, true},
		{"NaN", map[string]float64{"a": math.NaN(), "b": 0.5}, true},
		{"+Inf", map[string]float64{"a": math.Inf(1), "b": 0.5}, true},
		{"-Inf", map[string]float64{"a": math.Inf(-1), "b": 0.5}, true},
		{"negative", map[string]float64{"a": -0.5, "b": 1.5}, true},
		{"value above one", map[string]float64{"a": 1.5, "b": -0.5}, true},
		{"sum too large", map[string]float64{"a": 0.9, "b": 0.9}, true},
		{"sum past the local tolerance", map[string]float64{"a": 0.99, "b": 0.02}, true},
		{"sum too small", map[string]float64{"a": 0.2, "b": 0.2}, true},
		{"blank key", map[string]float64{"": 0.5, "b": 0.5}, true},
		{"whitespace key", map[string]float64{"  ": 0.5, "b": 0.5}, true},
	}
	rejected, accepted := 0, 0
	for _, c := range cases {
		got := invalidSOProbabilities(c.p)
		if got != c.want {
			t.Errorf("%s: invalidSOProbabilities=%v want %v (%v)", c.name, got, c.want, c.p)
		}
		if got {
			rejected++
		} else {
			accepted++
		}
	}
	t.Logf("probabilities: rejected=%d accepted=%d of %d", rejected, accepted, len(cases))
}

// TestRtsTemplateDeterministicAndCredentialFree: same state -> byte-identical
// body, and the credential env value never appears in the exported body.
func TestRtsTemplateDeterministicAndCredentialFree(t *testing.T) {
	t.Setenv("EVREN_API_KEY", "rts-key-not-a-real-credential")
	st := soTemplateState{
		Intent:      "classify the request",
		Constraints: []string{"b constraint", "a constraint"},
		Evidence:    []string{"ev-1", "ev-2"},
		WorkDone:    []string{"did the thing"},
	}
	choice := map[string]soTemplateQuestion{"gate": {
		Type: "choice", Instructions: "pick one",
		Criteria: map[string]string{"yes": "y", "no": "n", "other": "o"},
	}}
	score := map[string]soTemplateQuestion{"probe": {
		Type: "score", Instructions: "rate",
		Criteria: []soScoreCriterion{{Label: "a", Description: "first"}, {Label: "b", Description: "second"}},
	}}
	for _, q := range []map[string]soTemplateQuestion{choice, score} {
		first, err := soRequestTemplate("clef", st, q)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			again, err := soRequestTemplate("clef", st, q)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first, again) {
				t.Fatalf("template is not deterministic:\n%s\n%s", first, again)
			}
		}
		if bytes.Contains(first, []byte("rts-key-not-a-real-credential")) {
			t.Fatalf("credential env leaked into the SO body: %s", first)
		}
	}
}

// TestRtsScopePhaseNormalization: camelCase/underscore hook names past the
// decision point must stay out of scope, so no model call fires after the tool.
func TestRtsScopePhaseNormalization(t *testing.T) {
	called := false
	rtsSO(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.Write([]byte(rtsOKBody))
	})
	env := func(phase string) string {
		b, _ := json.Marshal(stateEnvelope{
			State: "classify this request", Method: "tools/call", NeedLabel: true,
			NoScratch: true, Safe: true, Reversible: true, OptIn: true, Phase: phase,
			Authority: true, Calibrated: true,
		})
		return string(b)
	}
	for _, phase := range []string{"post-tool", "PostToolUse", "afterModel", "post_model", "AFTER-Call"} {
		called = false
		r := route(env(phase), nil)
		if r.Reason != "layer0-scope" || !r.Passthrough || called {
			t.Errorf("phase %q must be out of scope: %+v called=%v", phase, r, called)
		}
	}
	for _, phase := range []string{"before-model", "PreToolUse"} {
		called = false
		_ = route(env(phase), nil)
		if !called {
			t.Errorf("phase %q must stay in scope and reach SO", phase)
		}
	}
}

// TestRtsMissingKeysAndOversize: a sparse envelope is out of scope with no POST,
// and an over-cap state is capped or rejected, never sent whole.
func TestRtsMissingKeysAndOversize(t *testing.T) {
	called := false
	rtsSO(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.Write([]byte(rtsOKBody))
	})
	sparse := buildSOState(`{"opt_in":true,"method":"tools/call"}`)
	if r := route(sparse, nil); r.Reason != "layer0-scope" || !r.Passthrough || called {
		t.Fatalf("sparse envelope must stay out of scope: %+v called=%v", r, called)
	}
	if p, err := soStateFromEnvelope(stateEnvelope{}); err != nil || p == "" {
		t.Fatalf("empty envelope projection: %q err=%v", p, err)
	}
	// One unsplittable token: scrubText flattens newlines, nothing fits verbatim,
	// so the over-cap state fails closed with the typed reason, never sent whole.
	huge := rtsReq("classify "+strings.Repeat("A", 6000), "")
	if _, err := buildSOStateDetailed(huge); !errors.Is(err, ErrStateTruncated) {
		t.Fatalf("over-cap state: err=%v want ErrStateTruncated", err)
	}
	// A many-line Evidence array IS distillable: the wire payload stays capped.
	evidence := make([]string, 300)
	for i := range evidence {
		evidence[i] = "evidence line " + strings.Repeat("x", 20) + strconv.Itoa(i)
	}
	got, err := soStateFromEnvelope(stateEnvelope{State: "classify this request", Evidence: evidence})
	if err != nil {
		t.Fatalf("distillable evidence state: %v", err)
	}
	if n := utf8.RuneCountInString(got); n == 0 || n > maxSOStateChars {
		t.Fatalf("distilled state size %d out of (0,%d]", n, maxSOStateChars)
	}
}

// TestRtsScrubBearerInlineValue keeps the word after an inline bearer= token.
func TestRtsScrubBearerInlineValue(t *testing.T) {
	out := scrubText("classify bearer=sk_live_ABCDEFGHIJKLMNOP this request")
	if strings.Contains(out, "sk_live_ABCDEFGHIJKLMNOP") {
		t.Fatalf("inline bearer secret survived: %s", out)
	}
	for _, keep := range []string{"classify", "this", "request"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("legitimate word %q lost: %s", keep, out)
		}
	}
}

// TestRtsStrictDecodeRejects is the SO decode/export boundary: malformed shapes
// must be rejected before any field is trusted.
func TestRtsStrictDecodeRejects(t *testing.T) {
	if _, err := StrictSOObject([]byte(`{"a":1,"a":2}`), nil); err == nil {
		t.Error("duplicate key accepted")
	}
	if _, err := StrictSOObject([]byte(`{"a":1,"A":2}`), nil); err == nil {
		t.Error("case-variant key accepted")
	}
	if _, err := StrictSOObject([]byte(`{"a":1} {"b":2}`), nil); err == nil {
		t.Error("trailing data accepted")
	}
	if _, err := StrictSOObject([]byte(`{"a":1}`), map[string]bool{"b": true}); err == nil {
		t.Error("unknown key accepted")
	}
	if got, err := StrictSOObject([]byte(`{"a":{"x":1}}`), map[string]bool{"a": true}); err != nil || len(got) != 1 {
		t.Errorf("valid nested object rejected: %v %v", got, err)
	}
}

// TestRtsCalibration records the SO prompt size before and after scrubbing.
func TestRtsCalibration(t *testing.T) {
	raw := strings.Join([]string{
		"classify this request",
		"Authorization: Bearer sk_live_ABCDEFGHIJKLMNOP",
		"AWS AKIAIOSFODNN7EXAMPLE",
		"-----BEGIN RSA PRIVATE KEY-----",
		`{"client_secret":"SECRETVALUE123"}`,
		"please decide whether to proceed now",
	}, " ")
	scrubbed := scrubUntrustedField(raw)
	if len(scrubbed) > len(raw) {
		t.Fatalf("scrubbing grew the payload: %d -> %d", len(raw), len(scrubbed))
	}
	soState, err := soStateFromEnvelope(stateEnvelope{State: raw})
	if err != nil {
		t.Fatal(err)
	}
	req := rtsReq(raw, "")
	t.Logf("calibration bytes: raw=%d scrubbed=%d so_envelope=%d request=%d",
		len(raw), len(scrubbed), len(soState), len(req))
}

// TestRtsHomoglyphCredentialKeys proves the scrubber folds Cyrillic, Greek and
// fullwidth lookalikes before matching key names, so a homoglyph password/token
// field cannot smuggle its value into the SO state.
func TestRtsHomoglyphCredentialKeys(t *testing.T) {
	shapes := []struct{ name, in, secret string }{
		{"ascii baseline", "password=hunter2", "hunter2"},
		{"cyrillic a", "p\u0430ssword=CyrAsecret", "CyrAsecret"},
		{"greek omicron", "t\u03bfken=GreekOsecret", "GreekOsecret"},
		{"fullwidth", "\uff41\uff50\uff49\uff3f\uff4b\uff45\uff59=FullWidthSecret", "FullWidthSecret"},
		{"cyrillic es", "\u0455ecret=CyrEsSecret", "CyrEsSecret"},
		{"uppercase cyrillic", "P\u0410SSWORD=UpperCyrSecret", "UpperCyrSecret"},
		{"greek kappa", "\u03ba\u03b5y=GreekKSecret", "GreekKSecret"},
		{"mixed cyrillic prefix", "\u0430pi_key=MixedSecret", "MixedSecret"},
		{"cyrillic es mid", "se\u0441ret=CyrMidSecret", "CyrMidSecret"},
		{"greek omicron auth", "auth\u03bfrization=AuthSecret", "AuthSecret"},
		{"zero-width split", "pass\u200bword=ZwSecret", "ZwSecret"},
		{"bidi split", "pass\u202eword=BidiSecret", "BidiSecret"},
	}
	for _, c := range shapes {
		t.Run(c.name, func(t *testing.T) {
			got := scrubUntrustedField("classify " + c.in + " please")
			if strings.Contains(got, c.secret) {
				t.Fatalf("homoglyph credential leaked %q: %s", c.secret, got)
			}
		})
	}
	// A plain non-ASCII word is data, not a key, and must survive untouched.
	if got := scrubUntrustedField("\u00e7al\u0131\u015fma caf\u00e9 \u015fifre"); got != "\u00e7al\u0131\u015fma caf\u00e9 \u015fifre" {
		t.Fatalf("ordinary non-ASCII text was rewritten: %q", got)
	}
}

// TestRtsInvisibleRunesStripped proves C0 controls, DEL and zero-width/bidi
// marks are removed at the scrub boundary while real letters stay.
func TestRtsInvisibleRunesStripped(t *testing.T) {
	cases := []struct{ name, in, want, secret string }{
		{"nul", "control\x00chars", "controlchars", ""},
		{"esc", "esc\x1bapes", "escapes", ""},
		{"bel", "bell\x07only", "bellonly", ""},
		{"del", "del\x7fmark", "delmark", ""},
		{"zero-width space", "zero\u200bwidth", "zerowidth", ""},
		{"zero-width joiner", "join\u200der", "joiner", ""},
		{"bom", "\ufeffbom", "bom", ""},
		{"bidi override", "bidi\u202eoverride", "bidioverride", ""},
		{"bidi isolate", "iso\u2066late\u2069", "isolate", ""},
		{"controls hide password", "PASS\x1bWORD=NulSecret", "", "NulSecret"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := scrubUntrustedField(c.in)
			for _, r := range got {
				if forbiddenRune(r) {
					t.Fatalf("forbidden rune %U survived: %q", r, got)
				}
			}
			if c.secret != "" && strings.Contains(got, c.secret) {
				t.Fatalf("secret %q leaked through controls: %s", c.secret, got)
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("expected %q in %q", c.want, got)
			}
		})
	}
}
