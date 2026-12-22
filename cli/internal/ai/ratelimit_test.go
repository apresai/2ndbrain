package ai

import "testing"

func TestProviderEmbedConcurrencyDefault(t *testing.T) {
	tests := map[string]int{"gemini": 4, "llama-local": 2, "unknown": 4, "": 4}
	for provider, want := range tests {
		if got := ProviderEmbedConcurrencyDefault(provider); got != want {
			t.Errorf("ProviderEmbedConcurrencyDefault(%q) = %d, want %d", provider, got, want)
		}
	}
}

func TestResolveEmbedConcurrency(t *testing.T) {
	if got := (AIConfig{}).ResolveEmbedConcurrency("gemini"); got != 4 {
		t.Errorf("unset gemini = %d, want 4 (default)", got)
	}
	if got := (AIConfig{EmbedConcurrency: 12}).ResolveEmbedConcurrency("gemini"); got != 12 {
		t.Errorf("configured = %d, want 12", got)
	}
	if got := (AIConfig{EmbedConcurrency: -5}).ResolveEmbedConcurrency("llama-local"); got != 2 {
		t.Errorf("negative llama-local = %d, want 2 (default)", got)
	}
}
