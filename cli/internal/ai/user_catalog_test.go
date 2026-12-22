package ai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func setupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	return home
}

func TestSaveAndLoad_GlobalRoundTrip(t *testing.T) {
	setupHome(t)

	entry := ModelInfo{
		ID:         "gemini-custom-embed",
		Name:       "Gemini Custom Embed",
		Provider:   "gemini",
		Type:       "embedding",
		Dimensions: 768,
		PriceIn:    0.15,
		Tier:       TierUserVerified,
		TestedAt:   "2026-04-17T10:00:00Z",
	}

	if err := SaveUserCatalogEntry(ScopeGlobal, "", entry); err != nil {
		t.Fatalf("save: %v", err)
	}

	models := LoadUserCatalog("")
	if len(models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(models))
	}
	got := models[0]
	if got.ID != entry.ID || got.Provider != entry.Provider {
		t.Fatalf("mismatch: %+v", got)
	}
	if got.Tier != TierUserVerified {
		t.Fatalf("expected user_verified tier, got %q", got.Tier)
	}
	if got.PriceSource != "user" {
		t.Fatalf("expected price_source=user (derived), got %q", got.PriceSource)
	}
	if !got.PriceOverride {
		t.Fatal("expected non-zero user price to infer price_override=true")
	}
}

func TestSaveAndLoad_ReplacesExisting(t *testing.T) {
	setupHome(t)

	original := ModelInfo{ID: "foo", Provider: "gemini", Type: "generation", PriceIn: 1.0}
	updated := ModelInfo{ID: "foo", Provider: "gemini", Type: "generation", PriceIn: 2.0}

	if err := SaveUserCatalogEntry(ScopeGlobal, "", original); err != nil {
		t.Fatalf("save 1: %v", err)
	}
	if err := SaveUserCatalogEntry(ScopeGlobal, "", updated); err != nil {
		t.Fatalf("save 2: %v", err)
	}

	models := LoadUserCatalog("")
	if len(models) != 1 {
		t.Fatalf("expected single entry after in-place replace, got %d", len(models))
	}
	if models[0].PriceIn != 2.0 {
		t.Fatalf("expected updated price 2.0, got %v", models[0].PriceIn)
	}
}

func TestSaveUserCatalogEntry_ConcurrentWritesPreserveEntries(t *testing.T) {
	setupHome(t)

	const total = 24
	var wg sync.WaitGroup
	errs := make(chan error, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{
				ID:       "concurrent-" + string(rune('a'+i)),
				Provider: "gemini",
				Type:     "generation",
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("save failed: %v", err)
		}
	}

	models := LoadUserCatalog("")
	if len(models) != total {
		t.Fatalf("loaded %d models, want %d: %+v", len(models), total, models)
	}
	seen := make(map[string]bool, total)
	for _, m := range models {
		seen[m.ID] = true
	}
	for i := 0; i < total; i++ {
		id := "concurrent-" + string(rune('a'+i))
		if !seen[id] {
			t.Fatalf("missing concurrently saved model %q", id)
		}
	}
}

func TestSaveUserCatalogEntry_CorruptCatalogQuarantineFailureDoesNotOverwrite(t *testing.T) {
	home := setupHome(t)
	path := filepath.Join(home, ".config", "2nb", userCatalogFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	corrupt := []byte("models: [\n")
	if err := os.WriteFile(path, corrupt, 0o644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if err := os.Mkdir(path+".bak", 0o755); err != nil {
		t.Fatalf("mkdir bak blocker: %v", err)
	}

	err := SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{ID: "new", Provider: "gemini", Type: "generation"})
	if err == nil {
		t.Fatal("expected save to fail when corrupt catalog cannot be quarantined")
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("catalog should remain readable after failed save: %v", readErr)
	}
	if string(after) != string(corrupt) {
		t.Fatalf("corrupt catalog was overwritten after quarantine failure\nbefore: %q\nafter: %q", corrupt, after)
	}
}

func TestLoadUserCatalog_MissingFilesAreNotErrors(t *testing.T) {
	setupHome(t)
	models := LoadUserCatalog("")
	if models != nil && len(models) != 0 {
		t.Fatalf("expected empty slice when no catalog files exist, got %+v", models)
	}
}

func TestLoadUserCatalog_CorruptFileIsQuarantined(t *testing.T) {
	home := setupHome(t)
	path := filepath.Join(home, ".config", "2nb", userCatalogFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte("::: not valid yaml :::"), 0o644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}

	models := LoadUserCatalog("")
	if len(models) != 0 {
		t.Fatalf("expected empty slice from corrupt file, got %+v", models)
	}
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Fatalf("expected .bak quarantine file, got: %v", err)
	}
}

func TestVaultCatalogOverridesGlobal(t *testing.T) {
	setupHome(t)
	vaultRoot := t.TempDir()

	global := ModelInfo{
		ID: "m1", Provider: "gemini", Type: "generation",
		Name: "Global Name", PriceIn: 1.0,
	}
	perVault := ModelInfo{
		ID: "m1", Provider: "gemini", Type: "generation",
		Name: "Vault Name", PriceIn: 5.0,
	}

	if err := SaveUserCatalogEntry(ScopeGlobal, "", global); err != nil {
		t.Fatalf("save global: %v", err)
	}
	if err := SaveUserCatalogEntry(ScopeVault, vaultRoot, perVault); err != nil {
		t.Fatalf("save vault: %v", err)
	}

	models := LoadUserCatalog(vaultRoot)
	if len(models) != 1 {
		t.Fatalf("expected single merged entry, got %d: %+v", len(models), models)
	}
	if models[0].Name != "Vault Name" || models[0].PriceIn != 5.0 {
		t.Fatalf("vault should override global, got %+v", models[0])
	}
}

func TestOverlay_AppendsNewEntries(t *testing.T) {
	base := []ModelInfo{{ID: "a", Provider: "gemini"}}
	top := []ModelInfo{{ID: "b", Provider: "gemini"}}
	out := overlay(base, top, true)
	if len(out) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(out))
	}
}

func TestOverlay_PreservesTierElevation(t *testing.T) {
	base := []ModelInfo{{ID: "x", Provider: "gemini", Tier: TierVerified}}
	top := []ModelInfo{{ID: "x", Provider: "gemini", Tier: TierUserVerified, PriceIn: 42}}
	out := overlay(base, top, true)
	if out[0].Tier != TierVerified {
		t.Fatalf("expected TierVerified preserved, got %q", out[0].Tier)
	}
	if out[0].PriceIn != 42 {
		t.Fatalf("expected overlay price applied, got %v", out[0].PriceIn)
	}
}

func TestLoadUserCatalog_LayersOnBuiltinKeepsTier(t *testing.T) {
	setupHome(t)

	builtin := BuiltinCatalog()
	if len(builtin) == 0 {
		t.Skip("no builtin catalog available")
	}
	target := builtin[0]

	override := ModelInfo{
		ID: target.ID, Provider: target.Provider, Type: target.Type,
		PriceIn: 999.0, Notes: "user override",
	}
	if err := SaveUserCatalogEntry(ScopeGlobal, "", override); err != nil {
		t.Fatalf("save: %v", err)
	}

	merged := overlay(builtin, LoadUserCatalog(""), true)
	var found *ModelInfo
	for i := range merged {
		if merged[i].Provider == target.Provider && merged[i].ID == target.ID {
			found = &merged[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("target entry missing after overlay")
	}
	if found.Tier != TierVerified {
		t.Fatalf("builtin TierVerified should not be demoted, got %q", found.Tier)
	}
	if found.PriceIn != 999.0 {
		t.Fatalf("expected user price override, got %v", found.PriceIn)
	}
	if found.Notes != "user override" {
		t.Fatalf("expected user notes, got %q", found.Notes)
	}
}

func TestOverlay_ExplicitZeroPriceWinsWhenPriceSourceSet(t *testing.T) {
	base := []ModelInfo{{ID: "pricey", Provider: "gemini", PriceIn: 10.0, PriceSource: "builtin"}}
	top := []ModelInfo{{ID: "pricey", Provider: "gemini", PriceIn: 0, PriceSource: "user", PriceOverride: true, Tier: TierUserVerified}}
	out := overlay(base, top, true)
	if out[0].PriceIn != 0 {
		t.Fatalf("explicit zero-price override should win, got %v", out[0].PriceIn)
	}
	if out[0].PriceSource != "user" {
		t.Fatalf("expected price_source=user, got %q", out[0].PriceSource)
	}
	if !out[0].PriceOverride {
		t.Fatal("expected price_override=true to be preserved")
	}
}

func TestOverlay_LegacyZeroPriceUserEntryDoesNotOverride(t *testing.T) {
	base := []ModelInfo{{ID: "pricey", Provider: "gemini", PriceIn: 10.0, PriceSource: "builtin"}}
	top := []ModelInfo{{ID: "pricey", Provider: "gemini", PriceIn: 0, PriceSource: "user", Tier: TierUserVerified}}
	out := overlay(base, top, true)
	if out[0].PriceIn != 10.0 {
		t.Fatalf("legacy zero-price user entry should not wipe builtin price, got %v", out[0].PriceIn)
	}
	if out[0].PriceSource != "builtin" {
		t.Fatalf("expected builtin price_source to survive, got %q", out[0].PriceSource)
	}
}

func TestLoadUserCatalog_LegacyZeroPriceUserEntryIsRecovered(t *testing.T) {
	setupHome(t)
	entry := ModelInfo{
		ID:          "gemini-custom",
		Provider:    "gemini",
		Type:        "generation",
		PriceSource: "user",
		Tier:        TierUserVerified,
	}
	if err := SaveUserCatalogEntry(ScopeGlobal, "", entry); err != nil {
		t.Fatalf("save: %v", err)
	}

	models := LoadUserCatalog("")
	if len(models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(models))
	}
	if models[0].PriceSource != "" {
		t.Fatalf("legacy zero-price user entry should load as unpriced, got %q", models[0].PriceSource)
	}
	if models[0].PriceOverride {
		t.Fatal("legacy zero-price user entry should not infer price_override")
	}
}

func TestRemoveUserCatalogEntry(t *testing.T) {
	setupHome(t)
	_ = SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{ID: "keep", Provider: "gemini"})
	_ = SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{ID: "drop", Provider: "gemini"})

	n, err := RemoveUserCatalogEntry(ScopeGlobal, "", RouteKey{Provider: "gemini", ID: "drop"})
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if n != 1 {
		t.Fatalf("removed %d, want 1", n)
	}
	models := LoadUserCatalog("")
	if len(models) != 1 || models[0].ID != "keep" {
		t.Fatalf("expected only 'keep' to remain, got %+v", models)
	}
}

func TestRemoveUserCatalogEntry_MissingFileIsNoOp(t *testing.T) {
	setupHome(t)
	n, err := RemoveUserCatalogEntry(ScopeGlobal, "", RouteKey{Provider: "gemini", ID: "nope"})
	if err != nil {
		t.Fatalf("expected no error for missing file, got: %v", err)
	}
	if n != 0 {
		t.Fatalf("removed %d from a missing file, want 0", n)
	}
}

func TestRemoveUserCatalogEntry_AbsentEntryPreservesFile(t *testing.T) {
	setupHome(t)
	_ = SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{ID: "stays", Provider: "gemini"})

	before, err := os.ReadFile(globalCatalogPath())
	if err != nil {
		t.Fatalf("read before: %v", err)
	}
	n, err := RemoveUserCatalogEntry(ScopeGlobal, "", RouteKey{Provider: "gemini", ID: "never-existed"})
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if n != 0 {
		t.Fatalf("removed %d for an absent id, want 0", n)
	}
	after, err := os.ReadFile(globalCatalogPath())
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if string(before) != string(after) {
		t.Fatalf("file mutated on no-op remove\nbefore: %s\nafter: %s", before, after)
	}
}

func TestXDGConfigHomeOverride(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	entry := ModelInfo{ID: "xdg-test", Provider: "gemini", Type: "generation"}
	if err := SaveUserCatalogEntry(ScopeGlobal, "", entry); err != nil {
		t.Fatalf("save: %v", err)
	}
	want := filepath.Join(xdg, "2nb", userCatalogFileName)
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("expected file at %s, got: %v", want, err)
	}
}

func TestLoadUserCatalog_OldYamlWithoutNewFields(t *testing.T) {
	home := setupHome(t)
	path := filepath.Join(home, ".config", "2nb", userCatalogFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	oldYAML := []byte(`version: 1
models:
  - id: legacy.model
    provider: gemini
    type: generation
    name: Legacy Model
    context_length: 8192
    tested_at: "2026-01-15T10:00:00Z"
`)
	if err := os.WriteFile(path, oldYAML, 0o644); err != nil {
		t.Fatalf("write old yaml: %v", err)
	}

	models := LoadUserCatalog("")
	if len(models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(models))
	}
	m := models[0]
	if m.ID != "legacy.model" || m.ContextLen != 8192 || m.TestedAt != "2026-01-15T10:00:00Z" {
		t.Fatalf("legacy fields lost in round-trip: %+v", m)
	}
	if m.InvokeStrategy != "" {
		t.Errorf("InvokeStrategy should be empty for legacy yaml, got %q", m.InvokeStrategy)
	}
	if m.TestLatencyMs != 0 || m.TestError != "" {
		t.Errorf("new test fields should be zero, got latency=%d err=%q", m.TestLatencyMs, m.TestError)
	}
	if m.Benchmark != nil {
		t.Errorf("Benchmark should be nil for legacy yaml, got %+v", m.Benchmark)
	}
	if m.Enabled != nil {
		t.Errorf("Enabled should be nil for legacy yaml, got %v", *m.Enabled)
	}
}

func TestSaveAndLoad_NewFieldsRoundTrip(t *testing.T) {
	setupHome(t)

	disabled := false
	entry := ModelInfo{
		ID:             "gemma4-e2b",
		Provider:       "llama-local",
		Type:           "generation",
		InvokeStrategy: StrategyLlamaChat,
		Endpoint:       "http://127.0.0.1:8080",
		TestedAt:       "2026-04-24T12:00:00Z",
		TestLatencyMs:  420,
		Benchmark: &BenchmarkSummary{
			RanAt:         "2026-04-24T12:05:00Z",
			AvgLatencyMs:  380,
			QualityScore:  0.72,
			VaultDocCount: 42,
		},
		Enabled: &disabled,
	}

	if err := SaveUserCatalogEntry(ScopeGlobal, "", entry); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded := LoadUserCatalog("")
	if len(loaded) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(loaded))
	}
	m := loaded[0]
	if m.InvokeStrategy != StrategyLlamaChat {
		t.Errorf("InvokeStrategy: got %q", m.InvokeStrategy)
	}
	if m.Endpoint != "http://127.0.0.1:8080" {
		t.Errorf("Endpoint: got %q", m.Endpoint)
	}
	if m.TestLatencyMs != 420 {
		t.Errorf("TestLatencyMs: got %d", m.TestLatencyMs)
	}
	if m.Benchmark == nil || m.Benchmark.QualityScore != 0.72 || m.Benchmark.VaultDocCount != 42 {
		t.Errorf("Benchmark fields: got %+v", m.Benchmark)
	}
	if m.Enabled == nil || *m.Enabled != false {
		t.Errorf("Enabled: got %v", m.Enabled)
	}

	plain, err := json.Marshal(ModelInfo{ID: "plain", Provider: "gemini", Type: "generation"})
	if err != nil {
		t.Fatalf("json marshal plain: %v", err)
	}
	if strings.Contains(string(plain), `"endpoint"`) {
		t.Errorf("empty Endpoint should be omitted from json, got %s", plain)
	}
}

func TestMergeFields_NewFieldsOverlay(t *testing.T) {
	base := ModelInfo{
		ID: "m", Provider: "llama-local", Type: "generation",
		InvokeStrategy: StrategyLlamaChat,
		Endpoint:       "http://127.0.0.1:8080",
		TestedAt:       "2026-01-01T00:00:00Z",
		TestLatencyMs:  1000,
	}
	trueVal := true
	top := ModelInfo{
		ID: "m", Provider: "llama-local",
		InvokeStrategy: StrategyLlamaEmbeddings,
		Endpoint:       "http://127.0.0.1:9090",
		TestedAt:       "2026-04-24T00:00:00Z",
		TestLatencyMs:  200,
		Benchmark: &BenchmarkSummary{
			AvgLatencyMs: 180,
			QualityScore: 0.8,
		},
		Enabled: &trueVal,
	}

	out := mergeFields(base, top, true)
	if out.InvokeStrategy != StrategyLlamaEmbeddings {
		t.Errorf("strategy: got %q", out.InvokeStrategy)
	}
	if out.Endpoint != "http://127.0.0.1:9090" {
		t.Errorf("endpoint: got %q", out.Endpoint)
	}
	if out.TestedAt != "2026-04-24T00:00:00Z" || out.TestLatencyMs != 200 {
		t.Errorf("test fields didn't move as a unit: %+v", out)
	}
	if out.Benchmark == nil || out.Benchmark.QualityScore != 0.8 {
		t.Errorf("benchmark: %+v", out.Benchmark)
	}
	if out.Enabled == nil || !*out.Enabled {
		t.Errorf("enabled: %v", out.Enabled)
	}

	noop := ModelInfo{ID: "m", Provider: "llama-local"}
	out2 := mergeFields(base, noop, true)
	if out2.InvokeStrategy != StrategyLlamaChat || out2.Endpoint != "http://127.0.0.1:8080" {
		t.Errorf("empty overlay wiped base fields: %+v", out2)
	}
	if out2.TestLatencyMs != 1000 {
		t.Errorf("empty overlay wiped base latency: got %d", out2.TestLatencyMs)
	}
}

func TestMergeFields_TestErrorCodeMovesWithTestedAt(t *testing.T) {
	base := ModelInfo{ID: "m", Provider: "gemini", Type: "generation"}
	failed := ModelInfo{
		ID: "m", Provider: "gemini",
		TestedAt:      "2026-07-01T00:00:00Z",
		TestError:     "permission denied",
		TestErrorCode: string(TestErrAccessDenied),
	}
	out := mergeFields(base, failed, true)
	if out.TestErrorCode != string(TestErrAccessDenied) {
		t.Errorf("failing overlay didn't carry code: %+v", out)
	}

	passed := ModelInfo{
		ID: "m", Provider: "gemini",
		TestedAt:      "2026-07-02T00:00:00Z",
		TestLatencyMs: 300,
	}
	out2 := mergeFields(out, passed, true)
	if out2.TestError != "" || out2.TestErrorCode != "" {
		t.Errorf("passing overlay didn't clear stale failure: error=%q code=%q", out2.TestError, out2.TestErrorCode)
	}
	if out2.TestedAt != "2026-07-02T00:00:00Z" {
		t.Errorf("TestedAt not updated: %q", out2.TestedAt)
	}
}

func TestMergeFields_CurationBelongsToTheBuiltin(t *testing.T) {
	base := ModelInfo{ID: "m", Provider: "gemini", Type: "generation", Recommended: true, ConfigHint: "builtin hint"}
	top := ModelInfo{ID: "m", Provider: "gemini", TestedAt: "2026-07-01T00:00:00Z"}
	if out := mergeFields(base, top, true); !out.Recommended {
		t.Error("user overlay without recommended demoted a builtin recommendation")
	}

	base2 := ModelInfo{ID: "m2", Provider: "gemini", Type: "generation"}
	top2 := ModelInfo{ID: "m2", Provider: "gemini", Recommended: true, ConfigHint: "stale mirror"}
	out := mergeFields(base2, top2, true)
	if out.Recommended {
		t.Error("an unstamped user row promoted a model the builtin catalog does not recommend")
	}
	if out.ConfigHint != "" {
		t.Errorf("a user row overrode the builtin ConfigHint: got %q", out.ConfigHint)
	}

	if out := mergeFields(base2, top2, false); !out.Recommended || out.ConfigHint != "stale mirror" {
		t.Errorf("vault-over-global overlay lost the vault row's curation: %+v", out)
	}
}

func TestMergeFields_ModelFactsNeedTheStamp(t *testing.T) {
	builtin := ModelInfo{
		ID: "gemini-embedding-2", Provider: "gemini", Type: "embedding",
		Name: "Google Gemini Embedding 2", Dimensions: 768, ContextLen: 8192,
	}
	unstamped := ModelInfo{
		ID: builtin.ID, Provider: "gemini",
		Name: "Gemini (stale copy)", Dimensions: 384, ContextLen: 2048,
	}
	out := mergeFields(builtin, unstamped, true)
	if out.ContextLen != 8192 || out.Dimensions != 768 || out.Name != "Google Gemini Embedding 2" {
		t.Errorf("unstamped facts won over builtin: %+v", out)
	}
	if len(out.AuthoredFacts) != 0 {
		t.Errorf("an ignored overlay left provenance behind: got %v", out.AuthoredFacts)
	}

	stamped := unstamped
	stamped.AuthoredFacts = []string{FactContextLen, FactDimensions, FactName}
	out = mergeFields(builtin, stamped, true)
	if out.ContextLen != 2048 || out.Dimensions != 384 || out.Name != "Gemini (stale copy)" {
		t.Errorf("a stamped user row did not override the builtin facts: %+v", out)
	}
	for _, fact := range AuthoredFactNames() {
		if !HasAuthoredFact(out, fact) {
			t.Errorf("provenance for %q did not travel with the facts: got %v", fact, out.AuthoredFacts)
		}
	}

	out = mergeFields(builtin, unstamped, false)
	if out.ContextLen != 2048 {
		t.Errorf("vault-over-global overlay dropped the vault context_length: got %d", out.ContextLen)
	}
}

func TestSaveUserCatalogEntry_PassAfterFailClearsCode(t *testing.T) {
	setupHome(t)
	root := t.TempDir()
	failEntry := ModelInfo{
		ID: "m1", Provider: "gemini", Type: "generation",
		Tier:          TierUnverified,
		TestedAt:      "2026-07-01T00:00:00Z",
		TestError:     "permission denied",
		TestErrorCode: string(TestErrAccessDenied),
	}
	if err := SaveUserCatalogEntry(ScopeVault, root, failEntry); err != nil {
		t.Fatalf("save fail entry: %v", err)
	}

	passEntry := ModelInfo{
		ID: "m1", Provider: "gemini", Type: "generation",
		Tier:          TierUserVerified,
		TestedAt:      "2026-07-02T00:00:00Z",
		TestLatencyMs: 250,
	}
	if err := SaveUserCatalogEntry(ScopeVault, root, passEntry); err != nil {
		t.Fatalf("save pass entry: %v", err)
	}

	models := LoadUserCatalog(root)
	var got *ModelInfo
	for i := range models {
		if models[i].ID == "m1" {
			got = &models[i]
			break
		}
	}
	if got == nil {
		t.Fatal("entry m1 not found after save")
	}
	if got.TestError != "" || got.TestErrorCode != "" {
		t.Errorf("stale failure survived a passing save: error=%q code=%q", got.TestError, got.TestErrorCode)
	}
	if got.Tier != TierUserVerified {
		t.Errorf("tier not promoted: %q", got.Tier)
	}
}

func TestKnownInvokeStrategies_AllAccounted(t *testing.T) {
	got := KnownInvokeStrategies()
	if len(got) != 3 {
		t.Errorf("KnownInvokeStrategies returned %d entries; want 3", len(got))
	}
	for _, s := range got {
		if !IsKnownInvokeStrategy(s) {
			t.Errorf("%q is in KnownInvokeStrategies but IsKnownInvokeStrategy rejects it", s)
		}
	}
	if IsKnownInvokeStrategy("") || IsKnownInvokeStrategy("made_up_strategy") {
		t.Error("IsKnownInvokeStrategy should reject empty and unknown values")
	}
}

func TestMergeFields_AuthoredGlobalFactSurvivesAnUnstampedVaultRow(t *testing.T) {
	const id = "gemini-embedding-2"
	global := ModelInfo{
		ID: id, Provider: "gemini", Type: "embedding",
		ContextLen: 4096, AuthoredFacts: []string{FactContextLen},
	}
	vault := ModelInfo{ID: id, Provider: "gemini", ContextLen: 2048}

	merged := mergeFields(global, vault, false)
	if merged.ContextLen != 4096 {
		t.Errorf("an unlisted vault value overwrote the authored global one: got %d, want 4096", merged.ContextLen)
	}
	if !HasAuthoredFact(merged, FactContextLen) {
		t.Errorf("the global row's provenance was lost in the user-user merge: %v", merged.AuthoredFacts)
	}

	var builtin ModelInfo
	for _, m := range BuiltinCatalog() {
		if m.Provider == "gemini" && m.ID == id {
			builtin = m
		}
	}
	if got := mergeFields(builtin, merged, true).ContextLen; got != 4096 {
		t.Errorf("after the builtin overlay the authored value is %d, want 4096", got)
	}

	vaultAuthored := ModelInfo{
		ID: id, Provider: "gemini",
		ContextLen: 2048, AuthoredFacts: []string{FactContextLen},
	}
	if got := mergeFields(global, vaultAuthored, false).ContextLen; got != 2048 {
		t.Errorf("an authored vault value did not beat an authored global one: got %d, want 2048", got)
	}

	g2 := ModelInfo{ID: "made.up.model", Provider: "gemini", Type: "generation", ContextLen: 4096}
	v2 := ModelInfo{ID: "made.up.model", Provider: "gemini", ContextLen: 2048}
	if got := mergeFields(g2, v2, false).ContextLen; got != 2048 {
		t.Errorf("vault-over-global regressed for an unlisted, unowned fact: got %d, want 2048", got)
	}
}

func TestMergeFields_ProvenanceIsPerFact(t *testing.T) {
	const id = "gemini-embedding-2"
	var builtin ModelInfo
	for _, m := range BuiltinCatalog() {
		if m.Provider == "gemini" && m.ID == id {
			builtin = m
		}
	}
	if builtin.Name == "" || builtin.ContextLen == 0 {
		t.Fatalf("the builtin %s row no longer carries the facts this test watches", id)
	}

	top := ModelInfo{
		ID: id, Provider: "gemini",
		Name: "Gemini (stale copy)", Dimensions: 384, ContextLen: 2048,
		AuthoredFacts: []string{FactContextLen},
	}
	out := mergeFields(builtin, top, true)
	if out.ContextLen != 2048 {
		t.Errorf("the authored context length was ignored: got %d, want 2048", out.ContextLen)
	}
	if out.Name != builtin.Name {
		t.Errorf("an unlisted name won on the strength of a listed context length: got %q, want %q", out.Name, builtin.Name)
	}
	if out.Dimensions != builtin.Dimensions {
		t.Errorf("unlisted dimensions won: got %d, want %d", out.Dimensions, builtin.Dimensions)
	}
	if HasAuthoredFact(out, FactName) || HasAuthoredFact(out, FactDimensions) {
		t.Errorf("provenance was granted to facts the user never typed: %v", out.AuthoredFacts)
	}
	if !HasAuthoredFact(out, FactContextLen) {
		t.Errorf("the typed fact lost its provenance: %v", out.AuthoredFacts)
	}
}
