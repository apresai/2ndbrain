package ai

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddingDimensionsFor(t *testing.T) {
	setupHome(t)
	def := DefaultAIConfig()

	if got := EmbeddingDimensionsFor("", def.Provider, def.EmbeddingModel); got != def.Dimensions {
		t.Errorf("EmbeddingDimensionsFor(default embed) = %d, want %d", got, def.Dimensions)
	}
	if got := EmbeddingDimensionsFor("", "gemini", "does-not-exist"); got != 0 {
		t.Errorf("EmbeddingDimensionsFor(unknown) = %d, want 0", got)
	}
	if got := EmbeddingDimensionsFor("", "", ""); got != 0 {
		t.Errorf("EmbeddingDimensionsFor(empty) = %d, want 0", got)
	}
}

func TestEmbeddingDimensionsFor_UserCatalogOverride(t *testing.T) {
	setupHome(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".2ndbrain"), 0o755); err != nil {
		t.Fatal(err)
	}

	const customID = "custom-embed-v1"
	if err := SaveUserCatalogEntry(ScopeVault, root, ModelInfo{
		ID: customID, Provider: "gemini", Type: "embedding", Dimensions: 384,
	}); err != nil {
		t.Fatalf("SaveUserCatalogEntry: %v", err)
	}

	if got := EmbeddingDimensionsFor(root, "gemini", customID); got != 384 {
		t.Errorf("EmbeddingDimensionsFor(user entry) = %d, want 384", got)
	}
	if p, ok := catalogProviderFor(root, "embedding", customID); !ok || p != "gemini" {
		t.Errorf("catalogProviderFor(user entry) = (%q, %v), want (gemini, true)", p, ok)
	}
}

func TestAIConfig_Validate(t *testing.T) {
	if issues := DefaultAIConfig().Validate(""); len(issues) != 0 {
		t.Errorf("default config Validate() = %v, want no issues", issues)
	}

	// GOOGLE_API_KEY must be rejected even when configured via api_key_env.
	badKeyEnv := DefaultAIConfig()
	badKeyEnv.Gemini.APIKeyEnv = "GOOGLE_API_KEY"
	if issues := badKeyEnv.Validate(""); len(issues) == 0 || !strings.Contains(strings.Join(issues, "\n"), "GOOGLE_API_KEY") {
		t.Errorf("Validate() with GOOGLE_API_KEY api_key_env = %v, want GOOGLE_API_KEY error", issues)
	}

	// Orphaned slot: provider switched to llama-local while the embedding model
	// still belongs to gemini.
	cfg := DefaultAIConfig()
	cfg.Provider = "llama-local"
	issues := cfg.Validate("")
	if len(issues) == 0 {
		t.Fatal("Validate() with mismatched embedding provider = no issues, want at least one")
	}
	if joined := strings.Join(issues, " "); !strings.Contains(joined, "embedding") {
		t.Errorf("Validate() issues = %v, want one mentioning the embedding slot", issues)
	}

	// Unknown models (in no catalog) must not be flagged.
	cfg2 := DefaultAIConfig()
	cfg2.EmbeddingModel = "totally-custom-model"
	cfg2.GenerationModel = "totally-custom-gen"
	if issues := cfg2.Validate(""); len(issues) != 0 {
		t.Errorf("Validate() with unknown models = %v, want no issues", issues)
	}

	// Mixed provider combo: llama-local EmbeddingGemma + cloud Gemini 4 Hydrogen.
	mixedOK := DefaultAIConfig()
	mixedOK.EmbeddingProvider = "llama-local"
	mixedOK.EmbeddingModel = "embeddinggemma-2"
	mixedOK.GenerationProvider = "gemini"
	mixedOK.GenerationModel = "gemini-4-hydrogen"
	if issues := mixedOK.Validate(""); len(issues) != 0 {
		t.Errorf("Validate() on valid local-embed + gemini-gen combo = %v, want 0 issues", issues)
	}

	// Mismatched per-slot override.
	mixedBad := DefaultAIConfig()
	mixedBad.EmbeddingProvider = "gemini"
	mixedBad.EmbeddingModel = "embeddinggemma-2"
	badIssues := mixedBad.Validate("")
	if len(badIssues) == 0 || !strings.Contains(strings.Join(badIssues, " "), "ai.embedding_provider") {
		t.Errorf("Validate() with mismatched ai.embedding_provider = %v, want issue naming ai.embedding_provider", badIssues)
	}

	// Removed legacy providers return an actionable migration error.
	for _, removed := range []string{"bedrock", "openrouter", "ollama"} {
		legacy := DefaultAIConfig()
		legacy.Provider = removed
		legacyIssues := legacy.Validate("")
		joined := strings.Join(legacyIssues, " ")
		if !strings.Contains(joined, removed) || !strings.Contains(joined, "2nb ai setup") || !strings.Contains(joined, "2nb config set ai.provider=gemini") {
			t.Errorf("Validate() for removed provider %q = %v, want migration guidance", removed, legacyIssues)
		}
	}
}

func TestSetProviderDisabled(t *testing.T) {
	cfg := DefaultAIConfig()
	cfg.SetProviderDisabled("llama-local", false)
	if cfg.Llama.Disabled {
		t.Error("SetProviderDisabled(llama-local, false) did not clear the flag")
	}
	cfg.SetProviderDisabled("gemini", true)
	if !cfg.Gemini.Disabled {
		t.Error("SetProviderDisabled(gemini, true) did not set the flag")
	}
	// Unknown provider is a no-op (must not panic).
	cfg.SetProviderDisabled("nope", true)
}

func TestIsKnownProvider(t *testing.T) {
	for _, p := range KnownProviders {
		if !IsKnownProvider(p) {
			t.Errorf("IsKnownProvider(%q) = false, want true", p)
		}
	}
	for _, removed := range []string{"bedrock", "openrouter", "ollama", "gemni"} {
		if IsKnownProvider(removed) {
			t.Errorf("IsKnownProvider(%q) = true, want false", removed)
		}
	}
}
