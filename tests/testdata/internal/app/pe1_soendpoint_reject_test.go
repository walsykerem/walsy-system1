package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// SOEndpointRejectReason is the boundary the release and final gates call on a
// WALSY_SO_ENDPOINT override before they ever attach a key. Every branch is
// pinned to its literal operator-facing message, and each verdict must match
// the internal boundary the dashboard renders, so the exported wrapper cannot
// drift away from what the UI shows for the same base.
func TestPE1SOEndpointRejectReasonBranches(t *testing.T) {
	cases := []struct {
		name string
		base string
		want string
	}{
		{"empty", "", "NEEDS A FULL URL WITH https:// AND A HOST"},
		{"host-less path", "api.example.com/v1", "NEEDS A FULL URL WITH https:// AND A HOST"},
		{"scheme only", "https://", "NEEDS A FULL URL WITH https:// AND A HOST"},
		{"unparsable host", "http://[::1/v1", "NEEDS A FULL URL WITH https:// AND A HOST"},
		{"credentials in url", "https://user:pw@api.example.com/v1", "CREDENTIALS BELONG IN THE KEY FIELD, NOT THE URL"},
		{"https accepted", "https://api.example.com/v1/systemone", ""},
		{"https uppercase accepted", "HTTPS://API.EXAMPLE.COM/v1/systemone", ""},
		{"http localhost accepted", "http://localhost:11434/v1/systemone", ""},
		{"http loopback ipv4 accepted", "http://127.0.0.1:8788/v1/systemone", ""},
		{"http loopback ipv6 accepted", "http://[::1]:9000/v1/systemone", ""},
		{"http remote refused", "http://remote.example.com/v1", "PLAIN HTTP ONLY FOR 127.0.0.1 OR localhost, USE https:// HERE"},
		{"http private ip refused", "http://192.168.1.9:11434/v1", "PLAIN HTTP ONLY FOR 127.0.0.1 OR localhost, USE https:// HERE"},
		{"ftp scheme refused", "ftp://api.example.com/v1", "SCHEME MUST BE http OR https"},
		{"ws scheme refused", "ws://api.example.com/v1", "SCHEME MUST BE http OR https"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SOEndpointRejectReason(tc.base); got != tc.want {
				t.Fatalf("SOEndpointRejectReason(%q) = %q, want %q", tc.base, got, tc.want)
			}
			// The dashboard and the core gate read baseRejectReason directly;
			// the exported wrapper must speak with the same voice.
			if got := baseRejectReason(tc.base); got != tc.want {
				t.Fatalf("baseRejectReason(%q) = %q, want %q (wrapper drift)", tc.base, got, tc.want)
			}
			if got := validProviderBase(tc.base); got != (tc.want == "") {
				t.Fatalf("validProviderBase(%q) = %v, want %v", tc.base, got, tc.want == "")
			}
		})
	}
}

// The gate accepts a keyless override only when the base passes the boundary
// AND is loopback; a remote base with a clean reason is still refused. This is
// the exact decision scripts/releasegate and scripts/finalgate make.
func TestPE1SOEndpointGateDecisionForOverrides(t *testing.T) {
	acceptsOverride := func(base string) bool {
		return SOEndpointRejectReason(base) == "" && SOEndpointIsLoopback(base)
	}
	cases := []struct {
		base string
		want bool
	}{
		{"http://127.0.0.1:8788/v1/systemone", true},
		{"http://localhost:11434/v1/systemone", true},
		{"https://127.0.0.1/v1/systemone", true},
		{"https://remote.example.com/v1/systemone", false}, // clean reason but remote: keyless verdict could be forged
		{"http://remote.example.com/v1/systemone", false},  // refused by the reason before loopback is even read
		{"https://api.example.com/v1/systemone", false},    // remote
		{"http://[::1]:9000/v1/systemone", true},           // loopback ipv6
		{"ftp://127.0.0.1/v1/systemone", false},            // loopback host, bad scheme
	}
	for _, tc := range cases {
		if got := acceptsOverride(tc.base); got != tc.want {
			t.Fatalf("gate accept(%q) = %v, want %v (reason %q loopback %v)",
				tc.base, got, tc.want, SOEndpointRejectReason(tc.base), SOEndpointIsLoopback(tc.base))
		}
	}
}

// SOEndpointIsLoopback decides whether an override may run keyless. Only real
// loopback hosts answer true; look-alikes and empty input stay false, matching
// the internal isLoopbackBase the rest of the package uses.
func TestPE1SOEndpointIsLoopbackBranches(t *testing.T) {
	cases := []struct {
		base string
		want bool
	}{
		{"http://127.0.0.1:8788/v1/systemone", true},
		{"http://localhost:11434/v1/systemone", true},
		{"http://LOCALHOST:11434/v1/systemone", true},
		{"http://[::1]:9000/v1/systemone", true},
		{"https://127.0.0.1/v1/systemone", true},
		{"https://example.com/v1/systemone", false},
		{"http://remote.example.com/v1", false},
		{"http://127.0.0.1.evil.com/v1", false},
		{"api.example.com/v1", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := SOEndpointIsLoopback(tc.base); got != tc.want {
			t.Fatalf("SOEndpointIsLoopback(%q) = %v, want %v", tc.base, got, tc.want)
		}
		if got := isLoopbackBase(tc.base); got != tc.want {
			t.Fatalf("isLoopbackBase(%q) = %v, want %v (wrapper drift)", tc.base, got, tc.want)
		}
	}
}

// Every baked base must name a live /systemone decision path and pass the base
// boundary, so a future edit cannot silently point a slot at a 404 or a
// plaintext remote host. Remote codes are recorded live probes (401/400 = path
// exists and refuses the request; 404 would be the wrong path).
func TestPE1BakedProviderBasesAreLiveSystemOnePaths(t *testing.T) {
	// 2026-12 live probe of each remote base: POST <base> -> status.
	probed := map[string]int{
		"https://openrouter.ai/api/v1/systemone":                  401,
		"https://ollama.com/v1/systemone":                         401,
		"https://v1m.ir/v1/systemone":                             401,
		"https://evren-llmapi.ssyz.org.tr/v1/systemone":           401,
		"https://api.commandcode.ai/provider/v1/systemone":        401,
		"https://console.nace.ai/v1/systemone":                    401,
		"https://opencode.ai/zen/v1/systemone":                    400,
		"https://opencode.ai/inference/go/systemone/v1/systemone": 401,
	}
	const cloudflareDoc = "https://api.cloudflare.com/client/v4/accounts/YOUR_ACCOUNT_ID/ai/run/@cf/cloudflare/clef"

	if len(bakedProviders) == 0 {
		t.Fatal("baked registry is empty")
	}
	seen := make(map[string]bool, len(bakedProviders))
	for _, p := range bakedProviders {
		if seen[p.Name] {
			t.Fatalf("baked name %q listed twice", p.Name)
		}
		seen[p.Name] = true
		if reason := SOEndpointRejectReason(p.Base); reason != "" {
			t.Fatalf("%s base %q rejected: %s", p.Name, p.Base, reason)
		}
		switch {
		case p.Base == cloudflareDoc:
			// documented Cloudflare Clef run form
		case strings.HasSuffix(p.Base, "/v1/systemone"):
			// canonical System One decision path
		default:
			t.Fatalf("%s base %q is neither /v1/systemone nor the Cloudflare form", p.Name, p.Base)
		}
		if code, ok := probed[p.Base]; ok {
			if code != 401 && code != 400 {
				t.Fatalf("%s base %q probed %d, want 401/400 (live path)", p.Name, p.Base, code)
			}
			if SOEndpointIsLoopback(p.Base) {
				t.Fatalf("%s base %q probed live but classed loopback", p.Name, p.Base)
			}
		} else if p.Base != cloudflareDoc && !SOEndpointIsLoopback(p.Base) {
			// Cloudflare reaches System One through its own documented run URL,
			// not /v1/systemone; every other remote base must carry a probe.
			t.Fatalf("%s remote base %q has no recorded live probe", p.Name, p.Base)
		}
	}
}

// The dashboard must render a real add-provider control that posts to the same
// /ui/providers route the add flow is tested against, and that route must
// accept what the form submits.
func TestPE1DashboardRendersAddProviderControl(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := NewDashboardHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, dashRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("home: status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`action="/ui/providers"`,
		`name="name"`,
		`name="base"`,
		`name="keyEnv"`,
		"ADD PROVIDER",
		"SAVE PROVIDER",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("home document missing add-provider control %q", want)
		}
	}

	// Drive the rendered control's route through the real mux with the fields
	// the form declares.
	const base = "https://pe1.example.com/v1/systemone"
	saved := postFormTest(t, h, "/ui/providers", addProviderForm("PE1 RENDERED", base, "PE1_RENDERED_KEY"))
	if saved.Code != http.StatusSeeOther || !strings.Contains(saved.Header().Get("Location"), "msg=PROVIDER+SAVED") {
		t.Fatalf("add from rendered control: status = %d location = %q", saved.Code, saved.Header().Get("Location"))
	}

	home := httptest.NewRecorder()
	h.ServeHTTP(home, dashRequest(http.MethodGet, "/", nil))
	if !strings.Contains(home.Body.String(), "PE1 RENDERED") {
		t.Fatal("provider added through the rendered control is not listed")
	}
}
