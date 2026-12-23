package app

import "testing"

// R10-1: combo probes record under "provider/model", so V2 must read that same
// slot instead of the bare provider, and a provider name with a space must
// still be tracked at all.
func TestComboModelBreakerReachesV2(t *testing.T) {
	resetRouterForTest(t)
	provider := "Combo Health Provider"
	dead := providerBreakerKey(provider, "model-a")
	for i := 0; i < 40; i++ {
		routerRecord(dead, false, 0)
	}
	if !routerBreakerOpenReadOnly(dead) {
		t.Fatalf("breaker for %q not open", dead)
	}
	items := []Candidate{
		{ID: "model:dead", Kind: CandidateModel, Provider: provider, Model: "model-a", Available: true},
		{ID: "model:live", Kind: CandidateModel, Provider: provider, Model: "model-b", Available: true},
	}
	healthy, reasons := FilterHealthy(items)
	if len(healthy) != 1 || healthy[0].ID != "model:live" {
		t.Fatalf("healthy = %v", healthy)
	}
	if len(reasons) != 1 || reasons[0] != "model:dead:unavailable" {
		t.Fatalf("reasons = %v", reasons)
	}
}
