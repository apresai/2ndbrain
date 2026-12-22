package ai

import (
	"strings"
	"testing"
)

func TestBuiltinCatalog_NoDuplicates(t *testing.T) {
	catalog := BuiltinCatalog()
	seen := map[string]bool{}
	for _, m := range catalog {
		key := m.Provider + "\x00" + m.ID
		if seen[key] {
			t.Errorf("duplicate model: provider=%s id=%s", m.Provider, m.ID)
		}
		seen[key] = true
	}
}

func TestBuiltinCatalog_RequiredFields(t *testing.T) {
	for _, m := range BuiltinCatalog() {
		if m.ID == "" {
			t.Error("model with empty ID")
		}
		if m.Name == "" {
			t.Errorf("model %s has empty Name", m.ID)
		}
		if m.Provider == "" {
			t.Errorf("model %s has empty Provider", m.ID)
		}
		if m.Type != "embedding" && m.Type != "generation" && m.Type != "rerank" {
			t.Errorf("model %s has invalid Type: %q", m.ID, m.Type)
		}
		if m.Tier != TierVerified {
			t.Errorf("model %s in catalog should be TierVerified, got %q", m.ID, m.Tier)
		}
		if m.ConfigHint == "" {
			t.Errorf("model %s has empty ConfigHint", m.ID)
		}
		if !IsKnownProvider(m.Provider) {
			t.Errorf("model %s uses unsupported provider %q", m.ID, m.Provider)
		}
	}
}

func TestBuiltinCatalog_EmbeddingDimensions(t *testing.T) {
	for _, m := range BuiltinCatalog() {
		if m.Type == "embedding" && m.Dimensions == 0 {
			t.Errorf("embedding model %s has zero dimensions", m.ID)
		}
	}
}

func TestBuiltinCatalog_AllProvidersPresent(t *testing.T) {
	providers := map[string]bool{}
	for _, m := range BuiltinCatalog() {
		providers[m.Provider] = true
	}
	for _, p := range KnownProviders {
		if !providers[p] {
			t.Errorf("no models for provider %s in catalog", p)
		}
	}
	for _, removed := range []string{"bedrock", "openrouter", "ollama"} {
		if providers[removed] {
			t.Errorf("removed provider %s must not appear in builtin catalog", removed)
		}
	}
}

func TestBuiltinCatalog_NoDuplicateIDs(t *testing.T) {
	catalog := BuiltinCatalog()
	seen := make(map[string]bool, len(catalog))
	for _, m := range catalog {
		k := catalogKey(m.Provider, m.ID)
		if seen[k] {
			t.Errorf("duplicate builtin catalog entry: %s/%s", m.Provider, m.ID)
		}
		seen[k] = true
	}
	if !seen[catalogKey("gemini", "gemini-embedding-2")] {
		t.Error("expected gemini-embedding-2 in the builtin catalog")
	}
}

func TestBuiltinCatalog_RerankModels(t *testing.T) {
	var bge bool
	for _, m := range BuiltinCatalog() {
		if m.Type != "rerank" {
			continue
		}
		if m.ID == "bge-reranker-v2-m3" && m.Provider == llamaProviderName {
			bge = true
		}
	}
	if !bge {
		t.Error("BuiltinCatalog is missing the local bge reranker (bge-reranker-v2-m3 / llama-local)")
	}
}

func TestConfigHint_Rerank(t *testing.T) {
	h := configHint(llamaProviderName, "rerank", "bge-reranker-v2-m3")
	if !strings.Contains(h, "ai.rerank.model") || !strings.Contains(h, "ai.rerank.enabled") {
		t.Errorf("rerank config hint = %q, want it to set ai.rerank.model + ai.rerank.enabled", h)
	}
}

func TestBuiltinCatalog_RecommendedCoverage(t *testing.T) {
	type key struct{ provider, typ string }
	got := map[key]bool{}
	for _, m := range BuiltinCatalog() {
		if m.Recommended {
			got[key{m.Provider, m.Type}] = true
		}
	}
	for _, p := range KnownProviders {
		for _, typ := range []string{"embedding", "generation"} {
			if !got[key{p, typ}] {
				t.Errorf("provider %s has no recommended %s model", p, typ)
			}
		}
	}
}
