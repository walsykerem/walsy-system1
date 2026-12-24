package app

import "testing"

// R17-3: a configured budget that cannot be a budget must not mean unlimited.
func TestSoTokenCapRejectsInvalidBudget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cases := []struct {
		env  string
		want int64
	}{
		{"", 0},
		{"0", 0},
		{"1234", 1234},
		{"-5", 1},
		{"lots", 1},
		{"99999999999", 1 << 30},
	}
	for _, tc := range cases {
		t.Setenv("WALSY_ROUTER_TOKEN_BUDGET", tc.env)
		if got := soTokenCap(); got != tc.want {
			t.Errorf("soTokenCap() with %q = %d, want %d", tc.env, got, tc.want)
		}
	}
}
