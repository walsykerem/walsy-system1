package app

import "testing"

func TestLoop14MainEnvKeyScopedToBakedEndpointPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "loop14-env-key")
	t.Setenv("WALSY_SO_APPROVER", "loop14-approver")

	if got := soAPIKeyFor("https://evren-llmapi.ssyz.org.tr/other"); got != "" {
		t.Fatalf("env key sent outside baked path: %q", got)
	}
	if got := soAPIKeyFor("https://evren-llmapi.ssyz.org.tr/v1/systemone?target=other"); got != "" {
		t.Fatalf("env key sent with altered query: %q", got)
	}
	if got := soAPIKeyFor("https://evren-llmapi.ssyz.org.tr/v1/systemone"); got != "loop14-env-key" {
		t.Fatalf("baked endpoint key = %q, want env key", got)
	}
}
