package app

import "testing"

func TestSOModeRuntimeDowngradeDeniedAfterStartup(t *testing.T) {
	gapStateHome(t)
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("WALSY_SO_APPROVER", "ops")
	if err := soModeStartupError(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_SO_MODE", "advisory")
	if got := soMode(); got != soModeEnforcing {
		t.Fatalf("soMode() = %q, want enforcing", got)
	}
}

func TestRouterV2RuntimeOffDeniedAfterStartup(t *testing.T) {
	gapStateHome(t)
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv("WALSY_ROUTER_V2", "on")
	if err := soModeStartupError(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_V2", "off")
	if !routerV2Enabled() {
		t.Fatal("routerV2Enabled() = false after startup latch")
	}
}
