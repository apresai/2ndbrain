package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildModelList_VerifiedOnly(t *testing.T) {
	setupHome(t) // the ai package has no TestMain: without this the test reads the developer's real ~/.config/2nb/models.yaml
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
		Verified: []ModelInfo{{ID: "m", Provider: "bedrock", Type: "generation"}},
		Warnings: []string{"openrouter discovery failed: bad key"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), `"warnings"`) {
		t.Fatalf("warnings missing from JSON: %s", data)
	}
}

func TestBuildModelList_ActiveMarking(t *testing.T) {
	setupHome(t) // the ai package has no TestMain: without this the test reads the developer's real ~/.config/2nb/models.yaml
	ctx := context.Background()
	cfg := DefaultAIConfig() // bedrock, haiku, nova embed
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
	result, err := BuildModelList(context.Background(), MergedListOptions{Config: DefaultAIConfig()})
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

func TestCatalogCompatibility_BedrockUnsupportedReason(t *testing.T) {
	ok, reason := catalogCompatibility(ModelInfo{
		ID:       "amazon.nova-canvas-v1:0",
		Provider: "bedrock",
		Type:     "generation",
	})
	if ok {
		t.Fatal("nova canvas should be incompatible with text generation")
	}
	if reason == "" {
		t.Fatal("expected compatibility reason")
	}
}

// TestCatalogCompatibility_MantleStrategy verifies the mantle gate: a model
// resolved to the bedrock-mantle Responses plane is compatible iff it is a
// generation model, and never falls through to the classic-Bedrock allowlist
// (which would reject the openai./xai. IDs it can't know about).
func TestCatalogCompatibility_MantleStrategy(t *testing.T) {
	ok, reason := catalogCompatibility(ModelInfo{
		ID:             "openai.gpt-5.5",
		Provider:       "bedrock",
		Type:           "generation",
		InvokeStrategy: StrategyBedrockMantleResponses,
	})
	if !ok {
		t.Errorf("mantle generation model should be compatible, got reason %q", reason)
	}

	for _, typ := range []string{"embedding", "rerank"} {
		ok, reason := catalogCompatibility(ModelInfo{
			ID:             "xai.grok-4.3",
			Provider:       "bedrock",
			Type:           typ,
			InvokeStrategy: StrategyBedrockMantleResponses,
		})
		if ok {
			t.Errorf("mantle %s model should be incompatible", typ)
			continue
		}
		if reason != "mantle models are generation-only in 2nb" {
			t.Errorf("mantle %s reason = %q", typ, reason)
		}
	}

	// Classic models are unaffected: the allowlist still decides.
	if ok, _ := catalogCompatibility(ModelInfo{
		ID:       "us.anthropic.claude-haiku-4-5-20251001-v1:0",
		Provider: "bedrock",
		Type:     "generation",
	}); !ok {
		t.Error("classic supported model should stay compatible")
	}
	if ok, _ := catalogCompatibility(ModelInfo{
		ID:       "amazon.nova-canvas-v1:0",
		Provider: "bedrock",
		Type:     "generation",
	}); ok {
		t.Error("classic unsupported model should stay incompatible")
	}
}

func TestBuildModelList_Sorting(t *testing.T) {
	setupHome(t) // the ai package has no TestMain: without this the test reads the developer's real ~/.config/2nb/models.yaml
	ctx := context.Background()
	result, err := BuildModelList(ctx, MergedListOptions{
		Config: DefaultAIConfig(),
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
			model:  ModelInfo{Provider: "ollama", Type: "generation", ID: cfg.GenerationModel},
			expect: false,
		},
		{
			name:   "wrong model",
			model:  ModelInfo{Provider: "bedrock", Type: "generation", ID: "some-other-model"},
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
		{Provider: "ollama", Type: "generation", ID: "gemma3:4b"},
		{Provider: "bedrock", Type: "generation", ID: "z-model"},
		{Provider: "bedrock", Type: "embedding", ID: "a-embed"},
		{Provider: "bedrock", Type: "generation", ID: "a-model"},
		{Provider: "ollama", Type: "embedding", ID: "nomic"},
	}
	sortModels(models)

	expected := []string{
		"bedrock/embedding/a-embed",
		"bedrock/generation/a-model",
		"bedrock/generation/z-model",
		"ollama/embedding/nomic",
		"ollama/generation/gemma3:4b",
	}
	for i, m := range models {
		got := m.Provider + "/" + m.Type + "/" + m.ID
		if got != expected[i] {
			t.Errorf("position %d: got %s, want %s", i, got, expected[i])
		}
	}
}

// TestBuildModelList_EnabledOnly_FiltersDisabled verifies that when EnabledOnly
// is true, entries whose Enabled field is explicitly false are excluded, while
// nil-Enabled entries (the default for untouched builtins) remain present.
func TestBuildModelList_EnabledOnly_FiltersDisabled(t *testing.T) {
	setupHome(t)

	// Pick the first builtin model and disable it in the user catalog.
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

	// The disabled entry must be absent.
	for _, m := range result.Verified {
		if m.Provider == target.Provider && m.ID == target.ID {
			t.Errorf("disabled model %s/%s appeared in EnabledOnly list", target.Provider, target.ID)
		}
	}

	// Other builtin models (nil Enabled) must remain.
	if len(result.Verified) == 0 {
		t.Error("all models were filtered — nil-Enabled entries should survive EnabledOnly")
	}
	// Verify at least one nil-Enabled builtin is present.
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

// TestBuildModelList_EnabledOnly_False_IncludesAll verifies that when
// EnabledOnly is false (the default), disabled models are still returned.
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
		EnabledOnly: false, // default — all models included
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

// TestBuildModelList_DropsDisabledProvider verifies that a provider-level
// disable silences every model from that provider, regardless of tier
// or the per-model Enabled flag.
func TestBuildModelList_DropsDisabledProvider(t *testing.T) {
	setupHome(t) // the ai package has no TestMain: without this the test reads the developer's real ~/.config/2nb/models.yaml
	cfg := AIConfig{
		Provider: "bedrock",
		Bedrock:  BedrockConfig{Disabled: true},
	}
	got, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	for _, m := range got.Verified {
		if m.Provider == "bedrock" {
			t.Errorf("bedrock entry %s leaked through disabled-provider filter", m.ID)
		}
	}
	// Non-disabled providers should still surface entries.
	hasOther := false
	for _, m := range got.Verified {
		if m.Provider != "bedrock" {
			hasOther = true
			break
		}
	}
	if !hasOther {
		t.Error("no non-bedrock entries surfaced — disabled filter may have dropped everything")
	}
}

// TestProviderDisabled_UnknownNameIsFalse tripwires the switch so adding
// a new provider requires touching ProviderDisabled.
func TestProviderDisabled_UnknownNameIsFalse(t *testing.T) {
	cfg := AIConfig{}
	if cfg.ProviderDisabled("made-up") {
		t.Error("unknown provider should default to enabled (false)")
	}
}

// TestProviderDisabled_EachProviderToggles verifies each slot maps right.
func TestProviderDisabled_EachProviderToggles(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*AIConfig)
	}{
		{"bedrock", func(c *AIConfig) { c.Bedrock.Disabled = true }},
		{"openrouter", func(c *AIConfig) { c.OpenRouter.Disabled = true }},
		{"ollama", func(c *AIConfig) { c.Ollama.Disabled = true }},
	}
	for _, tc := range cases {
		cfg := AIConfig{}
		tc.apply(&cfg)
		if !cfg.ProviderDisabled(tc.name) {
			t.Errorf("ProviderDisabled(%q) = false after setting disabled=true", tc.name)
		}
		for _, other := range []string{"bedrock", "openrouter", "ollama"} {
			if other == tc.name {
				continue
			}
			if cfg.ProviderDisabled(other) {
				t.Errorf("setting %q disabled leaked into %q", tc.name, other)
			}
		}
	}
}

// TestAdoptRoutingHints pins the shared fill-only-empty rule used by both the
// discovery merge graft and the CLI probe save path.
func TestAdoptRoutingHints(t *testing.T) {
	mantle := ModelInfo{ID: "xai.grok-4.6", Provider: "bedrock",
		InvokeStrategy: StrategyBedrockMantleResponses, Region: "us-west-2",
		Endpoint: "https://bedrock-mantle.us-west-2.api.aws", ContextLen: 500000}

	t.Run("empty entry adopts strategy, endpoint, contextlen, and mantle region", func(t *testing.T) {
		entry := ModelInfo{ID: "xai.grok-4.6", Provider: "bedrock"}
		AdoptRoutingHints(&entry, mantle)
		if entry.InvokeStrategy != StrategyBedrockMantleResponses || entry.Region != "us-west-2" ||
			entry.Endpoint != mantle.Endpoint || entry.ContextLen != 500000 {
			t.Fatalf("hints not adopted: %+v", entry)
		}
	})

	t.Run("authored fields are never overwritten", func(t *testing.T) {
		entry := ModelInfo{ID: "x", Provider: "bedrock",
			InvokeStrategy: StrategyBedrockConverse, Region: "eu-west-1", ContextLen: 8192}
		AdoptRoutingHints(&entry, mantle)
		if entry.InvokeStrategy != StrategyBedrockConverse || entry.Region != "eu-west-1" || entry.ContextLen != 8192 {
			t.Fatalf("authored fields clobbered: %+v", entry)
		}
	})

	// This subtest used to assert the OPPOSITE: that a classic region was
	// never adopted, because region was a mutable pin owned by
	// persistProbedRegion. Under route identity region is part of the key, and
	// that rule meant a classic per-region route could not be persisted at
	// all — `discover --add` printed `x@classic/us-east-2` and stored
	// `x@classic`, so the three-region classic sweep produced rows the user
	// catalog could never hold.
	t.Run("a classic region is adopted, because region is identity", func(t *testing.T) {
		entry := ModelInfo{ID: "x", Provider: "bedrock"}
		classic := ModelInfo{ID: "x", Provider: "bedrock", Plane: PlaneClassic, Region: "us-east-2"}
		AdoptRoutingHints(&entry, classic)
		if entry.Region != "us-east-2" || entry.Plane != PlaneClassic {
			t.Fatalf("classic route not adopted, so it could never be persisted: %+v", entry)
		}
	})

	t.Run("authored mantle strategy with empty region adopts the region", func(t *testing.T) {
		entry := ModelInfo{ID: "x", Provider: "bedrock", InvokeStrategy: StrategyBedrockMantleResponses}
		AdoptRoutingHints(&entry, mantle)
		if entry.Region != "us-west-2" {
			t.Fatalf("mantle region not adopted onto authored mantle entry: %+v", entry)
		}
	})
}

// TestMergeDiscoveredStrippedRowIsSupersededNotGrafted pins the route-era cure
// for the 2026-08-21 live incident.
//
// Before routes, a user row whose routing had been stripped by a pre-0.19.0
// save clobber SHADOWED its own cure: it matched the discovered row on
// (provider, id), so the discovery result was folded into the broken row and
// the hints had to be grafted back onto it. That graft was delicate, and until
// it ran the row probed a mantle-only id over classic Converse.
//
// With route identity the fix is structural rather than delicate: the
// discovered mantle endpoint is a DIFFERENT route from the region-less
// template, so it arrives as its own fully-routed row and cannot be shadowed.
// The stale template then retires via dropSupersededUnpinned. Nothing has to
// be repaired in place.
func TestMergeDiscoveredStrippedRowIsSupersededNotGrafted(t *testing.T) {
	stripped := ModelInfo{ID: "xai.grok-4.6", Provider: "bedrock", Type: "generation", Tier: TierUserVerified}
	authored := ModelInfo{ID: "openai.gpt-5.5", Provider: "bedrock", Type: "generation", Plane: PlaneMantle,
		InvokeStrategy: StrategyBedrockMantleResponses, Region: "us-east-2"}
	catalog := []ModelInfo{stripped, authored}

	discovered := []ModelInfo{
		// The real mantle endpoint for the stripped id.
		{ID: "xai.grok-4.6", Provider: "bedrock", Type: "generation", Plane: PlaneMantle,
			InvokeStrategy: StrategyBedrockMantleResponses, Region: "us-west-2"},
		// A different region of an authored route: also its own row, and it
		// must not disturb the authored one.
		{ID: "openai.gpt-5.5", Provider: "bedrock", Type: "generation", Plane: PlaneMantle,
			InvokeStrategy: StrategyBedrockMantleResponses, Region: "us-west-2"},
	}

	unverified := mergeDiscovered(catalog, discovered)

	// Both discovered endpoints are new ROUTES, so both surface.
	if len(unverified) != 2 {
		t.Fatalf("unverified = %+v, want both discovered routes", unverified)
	}
	for _, m := range unverified {
		if m.Plane != PlaneMantle || m.Region == "" {
			t.Errorf("discovered row lost its route: %+v", m.Route())
		}
	}
	// The authored route keeps its own region: a sibling region's listing
	// must never repoint it.
	if catalog[1].Region != "us-east-2" {
		t.Fatalf("authored route was clobbered by a sibling region: %+v", catalog[1])
	}
	// The stripped template is retired by the concrete route, so it can no
	// longer shadow it.
	pinned := pinnedRoutePlanes(catalog, unverified)
	kept := dropSupersededUnpinned(catalog, pinned)
	for _, m := range kept {
		if m.ID == "xai.grok-4.6" && m.Region == "" {
			t.Errorf("region-less template survived alongside its concrete route: %+v", m)
		}
	}
}
