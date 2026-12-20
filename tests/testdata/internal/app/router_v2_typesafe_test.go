package app

import "testing"

func TestTypeSafeProviderAppended(t *testing.T) {
	last := bakedProviders[len(bakedProviders)-1]
	if last.Name != "TypeSafe" {
		t.Fatalf("last provider = %q, want TypeSafe", last.Name)
	}
	if last.Base != "https://api.typesafe.ai/v1/systemone" {
		t.Fatalf("TypeSafe base = %q", last.Base)
	}
	if last.KeyEnv != "TYPESAFE_API_KEY" {
		t.Fatalf("TypeSafe key env = %q", last.KeyEnv)
	}
	for i := 0; i < len(bakedProviders)-1; i++ {
		if bakedProviders[i].Name == "TypeSafe" {
			t.Fatal("TypeSafe inserted before the end")
		}
	}
	if bakedProviders[len(bakedProviders)-2].Name != "OpenCode Go" {
		t.Fatal("existing provider order changed")
	}
}

func TestTypeSafeModelPin(t *testing.T) {
	if got := providerModel("TypeSafe", ""); got != "jev-1.16.0" {
		t.Fatalf("providerModel = %q", got)
	}
	if got := providerModel("TypeSafe", "jev-9"); got != "jev-9" {
		t.Fatalf("explicit model = %q", got)
	}
	if got := comboModel(ComboStep{Name: "TypeSafe"}); got != "jev-1.16.0" {
		t.Fatalf("comboModel = %q", got)
	}
	if got := comboModel(ComboStep{Name: "TypeSafe", Model: "typesafe/jev-1.14"}); got != "typesafe/jev-1.14" {
		t.Fatalf("step model = %q", got)
	}
}

func TestProviderOrderUnchanged(t *testing.T) {
	want := []string{"OpenRouter", "Ollama Cloud", "v1m System One", "Evren System One",
		"Command Code", "Nace Drex", "Ollama Local", "Flide Local", "Cloudflare Clef", "OpenCode Zen", "OpenCode Go"}
	for i, name := range want {
		if bakedProviders[i].Name != name {
			t.Fatalf("slot %d = %q, want %q", i, bakedProviders[i].Name, name)
		}
	}
}
