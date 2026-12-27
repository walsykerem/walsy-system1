package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type gapMainRoundTrip func(*http.Request) (*http.Response, error)

func gapMainMetadataWant(t *testing.T) (int, string) {
	t.Helper()
	names, err := filepath.Glob("internal/app/*_test.go")
	if err != nil || len(names) == 0 {
		t.Fatalf("cannot list app tests: %v", err)
	}
	n := 0
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "func Test") {
				n++
			}
		}
	}
	raw, err := os.ReadFile("walsy-system1.digest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Target struct {
			FileSHA256 string `json:"file_sha256"`
		} `json:"target"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	return n, manifest.Target.FileSHA256
}

func (f gapMainRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// gapMainStdout runs fn with os.Stdout captured so the verdict text is asserted.
func gapMainStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() {
		os.Stdout = old
		_ = r.Close()
	}()
	fn()
	_ = w.Close()
	os.Stdout = old
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// main returns on the all-done path, so it runs in-process: every claim must
// resolve (proved first, so a drift can never fall through to os.Exit), and the
// endpoint is stubbed at the transport so no network is touched.
func TestGapScriptMain(t *testing.T) {
	t.Chdir("../..")
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	for _, c := range claims {
		if err := resolve(c); err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = gapMainRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.95}}}`)),
		}, nil
	})
	out := gapMainStdout(t, func() {
		if code := finalgateMain(0.8); code != 0 {
			t.Fatalf("COMPLETE exit code = %d, want 0", code)
		}
	})
	for _, want := range []string{
		"AGGREGATE",
		fmt.Sprintf("mean over %d closed claims", len(claims)),
		fmt.Sprintf("VERDICT COMPLETE %d/%d", len(claims), len(claims)),
		"min 0.9500",
		"open 0",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("finalgate output omits %q:\n%s", want, out)
		}
	}
	n, digest := gapMainMetadataWant(t)
	for _, want := range []string{
		currentRunMarker,
		fmt.Sprintf("app test functions: %d", n),
		"artifact digest: " + digest,
		"CLAIMTEXT " + claimTextFingerprint(claims),
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("finalgate output omits current-run metadata %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "CLAIMTEXT ") > strings.Index(out, "AGGREGATE ") {
		t.Fatalf("claim fingerprint must precede scores:\n%s", out)
	}
}

// A validated keyless SO override is an intentional mock transport: the API
// key is neither required nor sent, matching ask() and releasegate.
func TestGapScriptMainKeylessOverrideAccepted(t *testing.T) {
	t.Chdir("../..")
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_ENDPOINT", "http://127.0.0.1:8790/v1/systemone")
	for _, c := range claims {
		if err := resolve(c); err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	sawRequest, sawKey := false, false
	http.DefaultTransport = gapMainRoundTrip(func(r *http.Request) (*http.Response, error) {
		sawRequest = r.URL.String() == "http://127.0.0.1:8790/v1/systemone"
		sawKey = r.Header.Get("x-api-key") != ""
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.95}}}`)),
		}, nil
	})
	out := gapMainStdout(t, func() {
		if code := finalgateMain(0.8); code != 0 {
			t.Fatalf("keyless override exit code = %d, want 0", code)
		}
	})
	if !sawRequest || sawKey {
		t.Fatalf("keyless override: request=%v x-api-key=%v", sawRequest, sawKey)
	}
	if strings.Contains(out, "no API key") || !strings.Contains(out, "VERDICT COMPLETE") {
		t.Fatalf("keyless override output:\n%s", out)
	}
}

// One high-confidence "missing" answer must stay OPEN and must not inflate the
// aggregate: only done+high-confidence claims are closed evidence.
func TestGapScriptMainMissingDoesNotInflateAggregate(t *testing.T) {
	t.Chdir("../..")
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	var calls atomic.Int32
	http.DefaultTransport = gapMainRoundTrip(func(*http.Request) (*http.Response, error) {
		choice := "done"
		if calls.Add(1) == 1 {
			choice = "missing"
		}
		body := fmt.Sprintf(`{"model":"clef","answers":{"claim":{"type":"choice","choice":%q,"confidence":0.95}}}`, choice)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	code := 0
	out := gapMainStdout(t, func() { code = finalgateMain(0.8) })
	if code != 1 {
		t.Fatalf("INCOMPLETE exit code = %d, want 1", code)
	}
	for _, want := range []string{
		fmt.Sprintf("mean over %d closed claims", len(claims)-1),
		fmt.Sprintf("VERDICT INCOMPLETE %d/%d", len(claims)-1, len(claims)),
		"K1   missing 0.9500 OPEN",
		"min 0.0000",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("finalgate output omits %q:\n%s", want, out)
		}
	}
}

// The per-claim threshold is the flag, not a literal: a run gated at 0.99 must
// leave 0.95 answers OPEN even though their label is done.
func TestGapScriptMainThresholdComesFromFlag(t *testing.T) {
	t.Chdir("../..")
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = gapMainRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.95}}}`)),
		}, nil
	})
	code := 0
	out := gapMainStdout(t, func() { code = finalgateMain(0.99) })
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 below the 0.99 threshold", code)
	}
	if !strings.Contains(out, fmt.Sprintf("VERDICT INCOMPLETE 0/%d", len(claims))) {
		t.Fatalf("0.95 answers closed a 0.99 run:\n%s", out)
	}
	// A threshold outside (0,1] must be refused, not treated as "accept all".
	for _, bad := range []float64{0, -1, 1.5} {
		exit, text := 0, ""
		text = gapMainStdout(t, func() { exit = finalgateMain(bad) })
		if exit != 2 || !strings.Contains(text, "outside (0,1]") {
			t.Fatalf("threshold %v: exit %d, output %q, want exit 2", bad, exit, text)
		}
	}
}

func TestGapScriptMainRedactsSOChoiceAtSink(t *testing.T) {
	t.Chdir("../..")
	const sentinel = "finalgate-choice-sentinel-do-not-echo"
	t.Setenv("EVREN_API_KEY", sentinel)
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	for _, conf := range []float64{0.95, 0.5} {
		c := conf
		http.DefaultTransport = gapMainRoundTrip(func(*http.Request) (*http.Response, error) {
			body := fmt.Sprintf(`{"model":"clef","answers":{"claim":{"type":"choice","choice":%q,"confidence":%v}}}`, sentinel, c)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		})
		out := gapMainStdout(t, func() { _ = finalgateMain(0.8) })
		if strings.Contains(out, sentinel) {
			t.Fatalf("choice leaked at confidence %v:\n%s", c, out)
		}
		if !strings.Contains(out, "invalid claim answer") {
			t.Fatalf("unknown choice was accepted at confidence %v:\n%s", c, out)
		}
	}
}
