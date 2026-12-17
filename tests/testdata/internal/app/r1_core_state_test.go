package app

import (
	"testing"
)

func TestR1CoreSOModeAuditTracksEachAuditFile(t *testing.T) {
	routerReset()
	t.Cleanup(routerReset)
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	t.Setenv("WALSY_SO_APPROVER", "r1owner")

	hasModeRow := func() bool {
		rows, err := auditLogRowsTail(50)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Event == "so_mode" {
				return true
			}
		}
		return false
	}

	t.Setenv("HOME", t.TempDir())
	if got := soMode(); got != soModeEnforcing {
		t.Fatalf("soMode() = %q, want enforcing", got)
	}
	if !hasModeRow() {
		t.Fatal("first home has no so_mode audit row")
	}

	t.Setenv("HOME", t.TempDir())
	if got := soMode(); got != soModeEnforcing {
		t.Fatalf("soMode() in second home = %q, want enforcing", got)
	}
	if !hasModeRow() {
		t.Fatal("second home with same approver did not get its own so_mode audit row")
	}
}
