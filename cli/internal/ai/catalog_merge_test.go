package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildModelList_VerifiedOnly(t *testing.T) {
	setupHome(t)
	ctx := context.Background()
	result, err := BuildModelList(ctx, MergedListOptions{
		Config: DefaultAIConfig(),
	})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	if len(result.Verified) == 0 {
		t.Fatal("expected verified models from catalog")
	}
	if len(result.Unverified) != 0 {
		t.Errorf("expected no unverified models without --discover, got %d", len(result.Unverified))
	}
}

func TestMergedModelListJSONIncludesWarnings(t *testing.T) {
	data, err := json.Marshal(MergedModelList{
		Verified: []ModelInfo{{ID: "m", Provider: "gemini", Type: "generation"}},
		Warnings: []string{"gemini discovery failed: bad key"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), `"warnings"`) {
		t.Fatalf("warnings missing from JSON: %s", data)
	}
}

func TestBuildModelList_ActiveMarking(t *testing.T) {
	setupHome(t)
	ctx := context.Background()
	cfg := DefaultAIConfig()
	result, err := BuildModelList(ctx, MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}

	var activeCount int
	for _, m := range result.Verified {
		if m.Active {
			activeCount++
			if m.Provider != cfg.Provider {
				t.Errorf("active model %s has provider %s, expected %s", m.ID, m.Provider, cfg.Provider)
			}
			if m.ID != cfg.EmbeddingModel && m.ID != cfg.GenerationModel {
				t.Errorf("active model %s doesn't match config embedding=%s or generation=%s",
					m.ID, cfg.EmbeddingModel, cfg.GenerationModel)
			}
		}
	}
	if activeCount != 2 {
		t.Errorf("expected 2 active models (embed + gen), got %d", activeCount)
	}
}

func TestBuildModelList_DerivedPickerFields(t *testing.T) {
	setupHome(t)
	result, err := BuildModelList(context.Background(), MergedListOptions{
		Config:                   DefaultAIConfig(),
		IncludeDisabledProviders: true,
	})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	for _, m := range result.Verified {
		if m.Vendor == "" {
			t.Fatalf("%s missing Vendor", m.ID)
		}
		if m.VendorDisplay == "" {
			t.Fatalf("%s missing VendorDisplay", m.ID)
		}
		if m.VersionSortKey == "" {
			t.Fatalf("%s missing VersionSortKey", m.ID)
		}
		if !m.Compatible {
			t.Fatalf("builtin model %s should be compatible: %s", m.ID, m.CompatibilityReason)
		}
	}
}

func TestCatalogCompatibility_RemovedProvidersIncompatible(t *testing.T) {
	for _, p := range []string{"bedrock", "openrouter", "ollama"} {
		ok, reason := catalogCompatibility(ModelInfo{ID: "m", Provider: p, Type: "generation"})
		if ok {
			t.Errorf("provider %q should be incompatible", p)
		}
		if reason == "" {
			t.Errorf("provider %q should include compatibility reason", p)
		}
	}
	for _, p := range []string{"gemini", "llama-local"} {
		ok, reason := catalogCompatibility(ModelInfo{ID: "m", Provider: p, Type: "generation"})
		if !ok {
			t.Errorf("provider %q should be compatible, got reason %q", p, reason)
		}
	}
}

func TestBuildModelList_Sorting(t *testing.T) {
	setupHome(t)
	ctx := context.Background()
	result, err := BuildModelList(ctx, MergedListOptions{
		Config:                   DefaultAIConfig(),
		IncludeDisabledProviders: true,
	})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}

	for i := 1; i < len(result.Verified); i++ {
		a, b := result.Verified[i-1], result.Verified[i]
		if a.Provider > b.Provider {
			t.Errorf("sort violation: %s/%s before %s/%s (provider order)",
				a.Provider, a.ID, b.Provider, b.ID)
		}
		if a.Provider == b.Provider {
			if a.Type == "generation" && b.Type == "embedding" {
				t.Errorf("sort violation: %s/%s (generation) before %s/%s (embedding)",
					a.Provider, a.ID, b.Provider, b.ID)
			}
			if a.Type == b.Type {
				if a.Provider == "gemini" {
					if geminiModelNewer(b, a) {
						t.Errorf("sort violation: %s/%s (%s) before newer %s/%s (%s)",
							a.Provider, a.ID, a.ReleaseDate, b.Provider, b.ID, b.ReleaseDate)
					}
				} else if a.ID > b.ID {
					t.Errorf("sort violation: %s/%s before %s/%s (id order)",
						a.Provider, a.ID, b.Provider, b.ID)
				}
			}
		}
	}
}

func TestIsActiveModel(t *testing.T) {
	cfg := DefaultAIConfig()

	tests := []struct {
		name   string
		model  ModelInfo
		expect bool
	}{
		{
			name:   "matching embed",
			model:  ModelInfo{Provider: cfg.Provider, Type: "embedding", ID: cfg.EmbeddingModel},
			expect: true,
		},
		{
			name:   "matching gen",
			model:  ModelInfo{Provider: cfg.Provider, Type: "generation", ID: cfg.GenerationModel},
			expect: true,
		},
		{
			name:   "wrong provider",
			model:  ModelInfo{Provider: "llama-local", Type: "generation", ID: cfg.GenerationModel},
			expect: false,
		},
		{
			name:   "wrong model",
			model:  ModelInfo{Provider: "gemini", Type: "generation", ID: "some-other-model"},
			expect: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isActiveModel(tt.model, cfg)
			if got != tt.expect {
				t.Errorf("isActiveModel(%s/%s) = %v, want %v", tt.model.Provider, tt.model.ID, got, tt.expect)
			}
		})
	}
}

func TestSortModels(t *testing.T) {
	models := []ModelInfo{
		{Provider: "llama-local", Type: "generation", ID: "gemma4-e2b"},
		{Provider: "gemini", Type: "generation", ID: "z-model", ReleaseDate: "2026-01-01"},
		{Provider: "gemini", Type: "embedding", ID: "a-embed"},
		{Provider: "gemini", Type: "generation", ID: "a-model", ReleaseDate: "2026-10-01"},
		{Provider: "llama-local", Type: "embedding", ID: "embeddinggemma-2"},
	}
	sortModels(models)

	expected := []string{
		"gemini/embedding/a-embed",
		"gemini/generation/a-model",
		"gemini/generation/z-model",
		"llama-local/embedding/embeddinggemma-2",
		"llama-local/generation/gemma4-e2b",
	}
	for i, m := range models {
		got := m.Provider + "/" + m.Type + "/" + m.ID
		if got != expected[i] {
			t.Errorf("position %d: got %s, want %s", i, got, expected[i])
		}
	}
}

func TestBuildModelList_EnabledOnly_FiltersDisabled(t *testing.T) {
	setupHome(t)

	builtin := BuiltinCatalog()
	if len(builtin) == 0 {
		t.Skip("no builtin catalog entries")
	}
	target := builtin[0]
	disabled := false
	entry := ModelInfo{
		ID:       target.ID,
		Provider: target.Provider,
		Tier:     TierUserVerified,
		Enabled:  &disabled,
	}
	if err := SaveUserCatalogEntry(ScopeGlobal, "", entry); err != nil {
		t.Fatalf("save: %v", err)
	}

	ctx := context.Background()
	result, err := BuildModelList(ctx, MergedListOptions{
		Config:      DefaultAIConfig(),
		EnabledOnly: true,
	})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}

	for _, m := range result.Verified {
		if m.Provider == target.Provider && m.ID == target.ID {
			t.Errorf("disabled model %s/%s appeared in EnabledOnly list", target.Provider, target.ID)
		}
	}
	if len(result.Verified) == 0 {
		t.Error("all models were filtered; nil-Enabled entries should survive EnabledOnly")
	}
	foundNil := false
	for _, m := range result.Verified {
		if m.Enabled == nil {
			foundNil = true
			break
		}
	}
	if !foundNil {
		t.Error("expected at least one nil-Enabled entry to survive EnabledOnly filter")
	}
}

func TestBuildModelList_EnabledOnly_False_IncludesAll(t *testing.T) {
	setupHome(t)

	builtin := BuiltinCatalog()
	if len(builtin) == 0 {
		t.Skip("no builtin catalog entries")
	}
	target := builtin[0]
	disabled := false
	entry := ModelInfo{
		ID:       target.ID,
		Provider: target.Provider,
		Tier:     TierUserVerified,
		Enabled:  &disabled,
	}
	if err := SaveUserCatalogEntry(ScopeGlobal, "", entry); err != nil {
		t.Fatalf("save: %v", err)
	}

	ctx := context.Background()
	result, err := BuildModelList(ctx, MergedListOptions{
		Config:      DefaultAIConfig(),
		EnabledOnly: false,
	})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}

	found := false
	for _, m := range result.Verified {
		if m.Provider == target.Provider && m.ID == target.ID {
			found = true
			if m.Enabled == nil || *m.Enabled != false {
				t.Errorf("expected Enabled=false on the entry, got %v", m.Enabled)
			}
			break
		}
	}
	if !found {
		t.Errorf("disabled model %s/%s should appear when EnabledOnly=false", target.Provider, target.ID)
	}
}

func TestBuildModelList_DropsDisabledProvider(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()
	cfg.Gemini.Disabled = true
	cfg.Llama.Disabled = false
	got, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	for _, m := range got.Verified {
		if m.Provider == "gemini" {
			t.Errorf("gemini entry %s leaked through disabled-provider filter", m.ID)
		}
	}
	hasOther := false
	for _, m := range got.Verified {
		if m.Provider == "llama-local" {
			hasOther = true
			break
		}
	}
	if !hasOther {
		t.Error("no llama-local entries surfaced")
	}
}

func TestProviderDisabled_UnknownNameIsFalse(t *testing.T) {
	cfg := AIConfig{}
	if cfg.ProviderDisabled("made-up") {
		t.Error("unknown provider should default to enabled (false)")
	}
}

func TestProviderDisabled_EachProviderToggles(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*AIConfig)
	}{
		{"gemini", func(c *AIConfig) { c.Gemini.Disabled = true }},
		{"llama-local", func(c *AIConfig) { c.Llama.Disabled = true }},
	}
	for _, tc := range cases {
		cfg := AIConfig{}
		tc.apply(&cfg)
		if !cfg.ProviderDisabled(tc.name) {
			t.Errorf("ProviderDisabled(%q) = false after setting disabled=true", tc.name)
		}
		for _, other := range []string{"gemini", "llama-local"} {
			if other == tc.name {
				continue
			}
			if cfg.ProviderDisabled(other) {
				t.Errorf("setting %q disabled leaked into %q", tc.name, other)
			}
		}
	}
}

func TestAdoptRoutingHints(t *testing.T) {
	source := ModelInfo{
		ID: "custom-model", Provider: "llama-local",
		InvokeStrategy: StrategyLlamaChat,
		Endpoint:       "http://127.0.0.1:8080",
		ContextLen:     32768,
	}

	t.Run("empty entry adopts strategy, endpoint, and contextlen", func(t *testing.T) {
		entry := ModelInfo{ID: "custom-model", Provider: "llama-local"}
		AdoptRoutingHints(&entry, source)
		if entry.InvokeStrategy != StrategyLlamaChat || entry.Endpoint != source.Endpoint || entry.ContextLen != 32768 {
			t.Fatalf("hints not adopted: %+v", entry)
		}
	})

	t.Run("authored fields are never overwritten", func(t *testing.T) {
		entry := ModelInfo{
			ID: "custom-model", Provider: "llama-local",
			InvokeStrategy: StrategyLlamaEmbeddings, Endpoint: "http://127.0.0.1:9000", ContextLen: 8192,
		}
		AdoptRoutingHints(&entry, source)
		if entry.InvokeStrategy != StrategyLlamaEmbeddings || entry.Endpoint != "http://127.0.0.1:9000" || entry.ContextLen != 8192 {
			t.Fatalf("authored fields clobbered: %+v", entry)
		}
	})
}
