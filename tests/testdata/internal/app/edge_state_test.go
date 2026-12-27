package app

import (
	"os"
	"path/filepath"
	"testing"
)

func edgeStateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, routerDir), 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestEdgeStateRejectsProviderControlChars(t *testing.T) {
	home := edgeStateHome(t)
	comboPath := filepath.Join(home, routerDir, "combo.txt")
	modelsPath := filepath.Join(home, routerDir, "models.txt")

	if err := saveCombo([]stateStep{{Provider: "Good", Model: "m1"}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(comboPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"Bad\tProvider", "Bad\nProvider", "Bad\rProvider"} {
		if err := saveCombo([]stateStep{{Provider: bad, Model: "m1"}}); err == nil {
			t.Fatalf("saveCombo accepted control-containing provider %q", bad)
		}
	}
	after, err := os.ReadFile(comboPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("rejected combo write changed stored file: %q -> %q", before, after)
	}

	if err := saveModels(map[string][]string{
		"Good":     {"m1"},
		"Bad\tSrv": {"m2"},
		"Bad\nSrv": {"m3"},
		"Bad\rSrv": {"m4"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := loadModels()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got["Good"]) != 1 || got["Good"][0] != "m1" {
		t.Fatalf("control-containing model providers persisted: %v", got)
	}
	raw, err := os.ReadFile(modelsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "Good\tm1\n" {
		t.Fatalf("models.txt = %q, want only clean provider row", raw)
	}
}

func TestEdgeStateComboLoaderDropsMalformedColumns(t *testing.T) {
	home := edgeStateHome(t)
	comboPath := filepath.Join(home, routerDir, "combo.txt")
	data := "Good\tkeep\t2\nGood\textra\tcol\textra\nGood\tbadweight\tnotint\nGood\temptyweight\t\n"
	if err := os.WriteFile(comboPath, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	steps, err := loadCombo()
	if err != nil {
		t.Fatal(err)
	}
	want := []stateStep{{Provider: "Good", Model: "keep", Weight: 2}}
	if len(steps) != 1 || steps[0] != want[0] {
		t.Fatalf("loadCombo() = %+v, want %+v", steps, want)
	}
}
