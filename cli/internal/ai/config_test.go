package ai

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultAIConfig(t *testing.T) {
	cfg := DefaultAIConfig()

	if cfg.Provider != "gemini" {
		t.Errorf("default provider = %q, want gemini", cfg.Provider)
	}
	if cfg.Dimensions != 768 {
		t.Errorf("default dimensions = %d, want 768", cfg.Dimensions)
	}
	if cfg.Gemini.Project != "" {
		t.Errorf("default project = %q, want empty (BYOK)", cfg.Gemini.Project)
	}
	if cfg.Gemini.Location != "us-central1" {
		t.Errorf("default location = %q, want us-central1", cfg.Gemini.Location)
	}
	if cfg.EmbeddingModel != "gemini-embedding-2" {
		t.Errorf("default embedding model = %q, want gemini-embedding-2", cfg.EmbeddingModel)
	}
	if cfg.GenerationModel != "gemini-4-hydrogen" {
		t.Errorf("default generation model = %q, want gemini-4-hydrogen", cfg.GenerationModel)
	}
	if cfg.SimilarityThreshold != 0 {
		t.Errorf("default SimilarityThreshold = %v, want 0", cfg.SimilarityThreshold)
	}
	if DefaultRerankModel != "bge-reranker-v2-m3" {
		t.Errorf("DefaultRerankModel = %q, want bge-reranker-v2-m3", DefaultRerankModel)
	}
}

func TestResolveSimilarityThreshold(t *testing.T) {
	setupHome(t)
	tests := []struct {
		name       string
		cfg        AIConfig
		want       float64
		wantSource ResolvedThresholdSource
	}{
		{
			name:       "vault config overrides everything",
			cfg:        AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2", SimilarityThreshold: 0.42},
			want:       0.42,
			wantSource: ThresholdSourceVaultConfig,
		},
		{
			name:       "gemini-embedding-2 catalog recommendation when config unset",
			cfg:        AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2"},
			want:       0.60,
			wantSource: ThresholdSourceModel,
		},
		{
			name:       "default when model not in catalog",
			cfg:        AIConfig{Provider: "llama-local", EmbeddingModel: "some-custom-model"},
			want:       DefaultSimilarityThreshold,
			wantSource: ThresholdSourceDefault,
		},
		{
			name:       "embeddinggemma-2 uses its 0.60 recommendation",
			cfg:        AIConfig{Provider: "llama-local", EmbeddingModel: "embeddinggemma-2"},
			want:       0.60,
			wantSource: ThresholdSourceModel,
		},
		{
			name:       "legacy embeddinggemma-300m uses its 0.35 recommendation",
			cfg:        AIConfig{Provider: "llama-local", EmbeddingModel: "embeddinggemma-300m"},
			want:       0.35,
			wantSource: ThresholdSourceModel,
		},
		{
			name:       "empty config falls back to default",
			cfg:        AIConfig{},
			want:       DefaultSimilarityThreshold,
			wantSource: ThresholdSourceDefault,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, source := tt.cfg.ResolveSimilarityThresholdFull("")
			if got != tt.want || source != tt.wantSource {
				t.Errorf("ResolveSimilarityThresholdFull(\"\") = (%v, %q), want (%v, %q)", got, source, tt.want, tt.wantSource)
			}
		})
	}
}

func TestRecommendedSimilarityThresholdFor(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		modelID  string
		want     float64
	}{
		{"gemini-embedding-2 recommendation", "gemini", "gemini-embedding-2", 0.60},
		{"gemini-embedding-001 recommendation", "gemini", "gemini-embedding-001", 0.60},
		{"embeddinggemma-2 asymmetric default", "llama-local", "embeddinggemma-2", 0.60},
		{"legacy embeddinggemma-300m keeps its threshold", "llama-local", "embeddinggemma-300m", 0.35},
		{"unknown model returns zero", "gemini", "nonexistent-model", 0},
		{"empty provider returns zero", "", "gemini-embedding-2", 0},
		{"empty model returns zero", "gemini", "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RecommendedSimilarityThresholdFor(tt.provider, tt.modelID)
			if got != tt.want {
				t.Errorf("RecommendedSimilarityThresholdFor(%q, %q) = %v, want %v", tt.provider, tt.modelID, got, tt.want)
			}
		})
	}
}

func TestResolveSimilarityThresholdFull_UserCatalogOverride(t *testing.T) {
	setupHome(t)
	vault := t.TempDir()
	dot := filepath.Join(vault, dotDirName)
	if err := os.MkdirAll(dot, 0o755); err != nil {
		t.Fatal(err)
	}

	entry := ModelInfo{
		ID:                             "gemini-embedding-2",
		Provider:                       "gemini",
		Type:                           "embedding",
		Tier:                           TierUserVerified,
		RecommendedSimilarityThreshold: 0.72,
		ThresholdSource:                ThresholdSourceUser,
	}
	if err := SaveUserCatalogEntry(ScopeVault, vault, entry); err != nil {
		t.Fatalf("save calibration: %v", err)
	}

	cfg := AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2"}
	got, source := cfg.ResolveSimilarityThresholdFull(vault)
	if got != 0.72 {
		t.Errorf("threshold = %v, want 0.72", got)
	}
	if source != ThresholdSourceUserCalibration {
		t.Errorf("source = %q, want %q", source, ThresholdSourceUserCalibration)
	}

	cfg.SimilarityThreshold = 0.50
	got, source = cfg.ResolveSimilarityThresholdFull(vault)
	if got != 0.50 || source != ThresholdSourceVaultConfig {
		t.Errorf("vault config should beat user catalog: got (%v, %q), want (0.50, %q)", got, source, ThresholdSourceVaultConfig)
	}

	cfg2 := AIConfig{Provider: "llama-local", EmbeddingModel: "embeddinggemma-300m"}
	got, source = cfg2.ResolveSimilarityThresholdFull(vault)
	if got != 0.35 || source != ThresholdSourceModel {
		t.Errorf("other model should use builtin recommendation: got (%v, %q), want (0.35, %q)", got, source, ThresholdSourceModel)
	}

	cfg3 := AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2"}
	got, source = cfg3.ResolveSimilarityThresholdFull("")
	if got != 0.60 || source != ThresholdSourceModel {
		t.Errorf("empty vaultRoot should skip user catalog: got (%v, %q), want (0.60, %q)", got, source, ThresholdSourceModel)
	}
}

func writeVaultCatalogYAML(t *testing.T, vaultRoot, body string) {
	t.Helper()
	dir := filepath.Join(vaultRoot, dotDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveSimilarityThresholdFull_OnlyAStampIsACalibration(t *testing.T) {
	setupHome(t)
	const id = "gemini-embedding-2"
	cfg := AIConfig{Provider: "gemini", EmbeddingModel: id}

	cases := []struct {
		name       string
		row        string
		want       float64
		wantSource ResolvedThresholdSource
	}{
		{
			name:       "unstamped mirror of the builtin reads as the model recommendation",
			row:        "    recommended_similarity_threshold: 0.60\n",
			want:       0.60,
			wantSource: ThresholdSourceModel,
		},
		{
			name:       "unstamped value that differs from the builtin is ignored",
			row:        "    recommended_similarity_threshold: 0.4\n",
			want:       0.60,
			wantSource: ThresholdSourceModel,
		},
		{
			name:       "stamped value equal to the builtin is still a calibration",
			row:        "    recommended_similarity_threshold: 0.60\n    threshold_source: user\n",
			want:       0.60,
			wantSource: ThresholdSourceUserCalibration,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vaultRoot := t.TempDir()
			writeVaultCatalogYAML(t, vaultRoot, "version: 1\nmodels:\n"+
				"  - id: "+id+"\n"+
				"    provider: gemini\n"+
				"    type: embedding\n"+
				tc.row)

			got, source := cfg.ResolveSimilarityThresholdFull(vaultRoot)
			if got != tc.want || source != tc.wantSource {
				t.Errorf("ResolveSimilarityThresholdFull = (%v, %q), want (%v, %q)",
					got, source, tc.want, tc.wantSource)
			}
		})
	}
}

func TestIsUserThreshold(t *testing.T) {
	const id = "gemini-embedding-2"
	cases := []struct {
		name string
		m    ModelInfo
		want bool
	}{
		{"zero threshold is never the user's", ModelInfo{Provider: "gemini", ID: id}, false},
		{"stamped is the user's", ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.60, ThresholdSource: ThresholdSourceUser}, true},
		{"unstamped mirror is not", ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.60}, false},
		{"unstamped different value is not either", ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.4}, false},
		{"an unstamped row for a model with no builtin recommendation is not the user's either", ModelInfo{Provider: "gemini", ID: "not-in-any-catalog", RecommendedSimilarityThreshold: 0.25}, false},
		{"stamped is the user's whatever the model", ModelInfo{Provider: "gemini", ID: "not-in-any-catalog", RecommendedSimilarityThreshold: 0.25, ThresholdSource: ThresholdSourceUser}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsUserThreshold(tc.m); got != tc.want {
				t.Errorf("IsUserThreshold = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMergeFields_ThresholdSourceMovesWithTheValue(t *testing.T) {
	const id = "gemini-embedding-2"
	base := ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.60}
	top := ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.4, ThresholdSource: ThresholdSourceUser}
	if out := mergeFields(base, top, true); out.ThresholdSource != ThresholdSourceUser {
		t.Errorf("overlay stamp lost: ThresholdSource = %q, want %q", out.ThresholdSource, ThresholdSourceUser)
	}

	// Between user scopes, an unstamped overlay replaces both fields.
	stamped := ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.4, ThresholdSource: ThresholdSourceUser}
	plain := ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.60}
	out := mergeFields(stamped, plain, false)
	if out.RecommendedSimilarityThreshold != 0.60 || out.ThresholdSource != "" {
		t.Errorf("an unstamped user overlay must replace both fields: got (%v, %q), want (0.60, \"\")",
			out.RecommendedSimilarityThreshold, out.ThresholdSource)
	}

	// Over the builtin catalog, an unstamped user row must not override the builtin threshold.
	unstamped := ModelInfo{Provider: "gemini", ID: id, RecommendedSimilarityThreshold: 0.91}
	outBuiltin := mergeFields(base, unstamped, true)
	if outBuiltin.RecommendedSimilarityThreshold != 0.60 || outBuiltin.ThresholdSource != "" {
		t.Errorf("an unstamped row overrode the builtin threshold: got (%v, %q), want (0.60, \"\")",
			outBuiltin.RecommendedSimilarityThreshold, outBuiltin.ThresholdSource)
	}
}

func TestMergeFields_OverlaysThreshold(t *testing.T) {
	base := ModelInfo{
		Provider:                       "gemini",
		ID:                             "gemini-embedding-2",
		Type:                           "embedding",
		RecommendedSimilarityThreshold: 0.60,
	}
	top := ModelInfo{
		Provider:                       "gemini",
		ID:                             "gemini-embedding-2",
		RecommendedSimilarityThreshold: 0.72,
		ThresholdSource:                ThresholdSourceUser,
	}
	out := mergeFields(base, top, true)
	if out.RecommendedSimilarityThreshold != 0.72 || out.ThresholdSource != ThresholdSourceUser {
		t.Errorf("merged threshold = (%v, %q), want (0.72, %q)", out.RecommendedSimilarityThreshold, out.ThresholdSource, ThresholdSourceUser)
	}

	top2 := ModelInfo{Provider: "gemini", ID: "gemini-embedding-2"}
	out2 := mergeFields(base, top2, true)
	if out2.RecommendedSimilarityThreshold != 0.60 {
		t.Errorf("zero overlay should not wipe base threshold: got %v, want 0.60", out2.RecommendedSimilarityThreshold)
	}
}

func TestEnvVarName(t *testing.T) {
	tests := []struct {
		provider string
		want     string
	}{
		{"gemini", "GEMINI_API_KEY"},
		{"custom", "CUSTOM_API_KEY"},
	}
	for _, tt := range tests {
		got := envVarName(tt.provider)
		if got != tt.want {
			t.Errorf("envVarName(%q) = %q, want %q", tt.provider, got, tt.want)
		}
	}
}

func TestUserThresholdRow_PerScopeOnRawRows(t *testing.T) {
	const id = "gemini-embedding-2"
	cfg := AIConfig{Provider: "gemini", EmbeddingModel: id}

	t.Run("an unstamped vault mirror does not hide a stamped global calibration", func(t *testing.T) {
		setupHome(t)
		vaultRoot := t.TempDir()
		if err := SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{
			ID: id, Provider: "gemini", Type: "embedding",
			RecommendedSimilarityThreshold: 0.55, ThresholdSource: ThresholdSourceUser,
		}); err != nil {
			t.Fatalf("seed global: %v", err)
		}
		writeVaultCatalogYAML(t, vaultRoot, "version: 1\nmodels:\n"+
			"  - id: "+id+"\n    provider: gemini\n    type: embedding\n"+
			"    recommended_similarity_threshold: 0.60\n")

		got, source := cfg.ResolveSimilarityThresholdFull(vaultRoot)
		if got != 0.55 || source != ThresholdSourceUserCalibration {
			t.Errorf("ResolveSimilarityThresholdFull = (%v, %q), want (0.55, %q)", got, source, ThresholdSourceUserCalibration)
		}
		row, scope, ok := UserThresholdRow(vaultRoot, "gemini", id)
		if !ok || scope != ScopeGlobal || row.RecommendedSimilarityThreshold != 0.55 {
			t.Errorf("UserThresholdRow = (%v, %q, %v), want the stamped global 0.55", row.RecommendedSimilarityThreshold, scope, ok)
		}
	})

	t.Run("a stamped vault value still beats a stamped global one", func(t *testing.T) {
		setupHome(t)
		vaultRoot := t.TempDir()
		if err := SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{
			ID: id, Provider: "gemini", Type: "embedding",
			RecommendedSimilarityThreshold: 0.55, ThresholdSource: ThresholdSourceUser,
		}); err != nil {
			t.Fatalf("seed global: %v", err)
		}
		if err := SaveUserCatalogEntry(ScopeVault, vaultRoot, ModelInfo{
			ID: id, Provider: "gemini", Type: "embedding",
			RecommendedSimilarityThreshold: 0.42, ThresholdSource: ThresholdSourceUser,
		}); err != nil {
			t.Fatalf("seed vault: %v", err)
		}

		got, source := cfg.ResolveSimilarityThresholdFull(vaultRoot)
		if got != 0.42 || source != ThresholdSourceUserCalibration {
			t.Errorf("ResolveSimilarityThresholdFull = (%v, %q), want (0.42, %q)", got, source, ThresholdSourceUserCalibration)
		}
		if _, scope, _ := UserThresholdRow(vaultRoot, "gemini", id); scope != ScopeVault {
			t.Errorf("scope = %q, want %q", scope, ScopeVault)
		}
	})
}

func TestResolveTaskPreset(t *testing.T) {
	tests := []struct {
		name string
		cfg  AIConfig
		want string
	}{
		{"empty defaults to search", AIConfig{}, "search"},
		{"whitespace defaults to search", AIConfig{TaskPreset: "   "}, "search"},
		{"explicit search", AIConfig{TaskPreset: "search"}, "search"},
		{"code", AIConfig{TaskPreset: "code"}, "code"},
		{"qa", AIConfig{TaskPreset: "qa"}, "qa"},
		{"none", AIConfig{TaskPreset: "none"}, "none"},
		{"symmetric normalizes to none", AIConfig{TaskPreset: "symmetric"}, "none"},
		{"uppercase code", AIConfig{TaskPreset: "CODE"}, "code"},
		{"whitespace trimmed", AIConfig{TaskPreset: "  qa  "}, "qa"},
		{"unrecognized defaults to search", AIConfig{TaskPreset: "invalid-preset"}, "search"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.ResolveTaskPreset(); got != tt.want {
				t.Errorf("ResolveTaskPreset() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsValidTaskPreset(t *testing.T) {
	tests := []struct {
		val  string
		want bool
	}{
		{"search", true},
		{"code", true},
		{"qa", true},
		{"none", true},
		{"symmetric", true},
		{"SEARCH", true},
		{"  code  ", true},
		{"", false},
		{"   ", false},
		{"invalid", false},
		{"123", false},
	}
	for _, tt := range tests {
		if got := IsValidTaskPreset(tt.val); got != tt.want {
			t.Errorf("IsValidTaskPreset(%q) = %v, want %v", tt.val, got, tt.want)
		}
	}
}

func TestAIConfig_MixedProviders(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()
	if cfg.IsMixedProviders() {
		t.Fatal("default config should not report mixed providers")
	}
	if cfg.EffectiveEmbeddingProvider() != "gemini" || cfg.EffectiveGenerationProvider() != "gemini" {
		t.Fatalf("unexpected default effective providers: embed=%q gen=%q", cfg.EffectiveEmbeddingProvider(), cfg.EffectiveGenerationProvider())
	}
	if got := cfg.ActiveProviders(); len(got) != 1 || got[0] != "gemini" {
		t.Fatalf("default ActiveProviders() = %v, want [gemini]", got)
	}

	cfg.EmbeddingProvider = "llama-local"
	cfg.EmbeddingModel = "embeddinggemma-2"
	cfg.GenerationProvider = "gemini"
	cfg.GenerationModel = "gemini-4-hydrogen"

	if !cfg.IsMixedProviders() {
		t.Fatal("expected IsMixedProviders() = true when embed=llama-local and gen=gemini")
	}
	if cfg.EffectiveEmbeddingProvider() != "llama-local" {
		t.Errorf("EffectiveEmbeddingProvider() = %q, want llama-local", cfg.EffectiveEmbeddingProvider())
	}
	if cfg.EffectiveGenerationProvider() != "gemini" {
		t.Errorf("EffectiveGenerationProvider() = %q, want gemini", cfg.EffectiveGenerationProvider())
	}

	active := cfg.ActiveProviders()
	if len(active) != 2 || active[0] != "llama-local" || active[1] != "gemini" {
		t.Errorf("ActiveProviders() = %v, want [llama-local gemini]", active)
	}

	gotThresh, src := cfg.ResolveSimilarityThresholdFull("")
	if gotThresh != 0.60 || src != ThresholdSourceModel {
		t.Errorf("mixed ResolveSimilarityThresholdFull = (%v, %q), want (0.60, %q)", gotThresh, src, ThresholdSourceModel)
	}
}
