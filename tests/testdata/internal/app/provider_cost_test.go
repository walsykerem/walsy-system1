package app

import "testing"

// A hand-edited loopback slot marker must survive a provider re-save: the form
// has no cost field, so replacing the line must not drop it. Later duplicate
// lines win on load, so the last cost is the one that must be carried over.
func TestSaveCustomProviderKeepsSlotCostMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := writeRegistryLines([]provider{
		{Name: "SLOT-P", Base: "https://slot.example/v1", KeyEnv: "K", Cost: 2},
		{Name: "SLOT-P", Base: "https://slot.example/v1", KeyEnv: "K", Cost: 3},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := saveCustomProvider("SLOT-P", "https://moved.example/v1", "K"); err != nil {
		t.Fatalf("save: %v", err)
	}
	list, err := loadRegistry()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, p := range list {
		if p.Name != "SLOT-P" {
			continue
		}
		if p.Base != "https://moved.example/v1" {
			t.Fatalf("base not replaced: %+v", p)
		}
		if p.Cost != 3 {
			t.Fatalf("cost marker dropped: %+v", p)
		}
		return
	}
	t.Fatal("line missing after save")
}
