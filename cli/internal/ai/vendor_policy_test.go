package ai

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadPoliciesNoWarn(t *testing.T, vaultRoot string) []ScopedVendorPolicy {
	t.Helper()
	policies, warnings := LoadVendorPolicies(vaultRoot)
	if len(warnings) != 0 {
		t.Fatalf("unexpected policy load warnings: %v", warnings)
	}
	return policies
}

func mustSavePolicy(t *testing.T, scope UserCatalogScope, vaultRoot string, p VendorPolicy) {
	t.Helper()
	if err := SaveVendorPolicy(scope, vaultRoot, p); err != nil {
		t.Fatalf("save policy: %v", err)
	}
}

func findPolicy(policies []ScopedVendorPolicy, provider string) (ScopedVendorPolicy, bool) {
	for _, p := range policies {
		if p.Provider == provider {
			return p, true
		}
	}
	return ScopedVendorPolicy{}, false
}

func TestVendorPolicy_SaveLoadClear_RoundTrip(t *testing.T) {
	setupHome(t)
	vaultRoot := t.TempDir()

	mustSavePolicy(t, ScopeGlobal, "", VendorPolicy{
		Provider: "gemini", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"},
	})
	mustSavePolicy(t, ScopeGlobal, "", VendorPolicy{
		Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"baai"},
	})
	mustSavePolicy(t, ScopeVault, vaultRoot, VendorPolicy{
		Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"Google", " baai ", "google"},
	})

	policies, _ := LoadVendorPolicies(vaultRoot)
	if len(policies) != 2 {
		t.Fatalf("expected 2 merged policies, got %d: %+v", len(policies), policies)
	}
	local, ok := findPolicy(policies, "llama-local")
	if !ok {
		t.Fatal("llama-local policy missing")
	}
	if local.Scope != ScopeVault {
		t.Errorf("llama-local provenance = %q, want vault", local.Scope)
	}
	if got := strings.Join(local.Vendors, ","); got != "baai,google" {
		t.Errorf("llama-local vendors = %q, want baai,google", got)
	}
	gem, ok := findPolicy(policies, "gemini")
	if !ok || gem.Scope != ScopeGlobal {
		t.Errorf("gemini policy = %+v ok=%v, want global scope", gem, ok)
	}

	removed, err := ClearVendorPolicy(ScopeVault, vaultRoot, "llama-local")
	if err != nil || !removed {
		t.Fatalf("clear vault llama-local: removed=%v err=%v", removed, err)
	}
	local, ok = findPolicy(loadPoliciesNoWarn(t, vaultRoot), "llama-local")
	if !ok || local.Scope != ScopeGlobal || strings.Join(local.Vendors, ",") != "baai" {
		t.Fatalf("after vault clear expected global baai policy, got %+v ok=%v", local, ok)
	}

	if removed, err := ClearVendorPolicy(ScopeGlobal, "", "llama-local"); err != nil || !removed {
		t.Fatalf("clear global llama-local: removed=%v err=%v", removed, err)
	}
	if _, ok := findPolicy(loadPoliciesNoWarn(t, vaultRoot), "llama-local"); ok {
		t.Fatal("llama-local policy should be gone after clearing both scopes")
	}
	if removed, err := ClearVendorPolicy(ScopeGlobal, "", "llama-local"); err != nil || removed {
		t.Fatalf("second clear should be a no-op: removed=%v err=%v", removed, err)
	}
}

func TestVendorPolicy_SaveValidates(t *testing.T) {
	setupHome(t)
	cases := []VendorPolicy{
		{Provider: "", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"}},
		{Provider: "gemini", Mode: "block_only", Vendors: []string{"google"}},
		{Provider: "gemini", Mode: VendorPolicyModeEnableOnly, Vendors: nil},
		{Provider: "gemini", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"  ", ""}},
	}
	for _, p := range cases {
		if err := SaveVendorPolicy(ScopeGlobal, "", p); err == nil {
			t.Errorf("expected validation error for %+v", p)
		}
	}
}

func TestVendorPolicy_CorruptFileIsQuarantined(t *testing.T) {
	setupHome(t)
	path := globalVendorPolicyPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{{{ not yaml"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, warnings := LoadVendorPolicies("")
	if len(got) != 0 {
		t.Fatalf("corrupt file should load as empty, got %+v", got)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "unreadable") {
		t.Fatalf("corrupt file must be surfaced as a warning, got %v", warnings)
	}
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Fatalf("corrupt file should be quarantined to .bak: %v", err)
	}
}

func TestVendorPolicy_SaveAndClearRefuseCorruptFile(t *testing.T) {
	setupHome(t)
	path := globalVendorPolicyPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := []byte("{{{ not yaml")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	err := SaveVendorPolicy(ScopeGlobal, "", VendorPolicy{
		Provider: "gemini", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"},
	})
	if err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("SaveVendorPolicy on a corrupt file must refuse with malformed error, got %v", err)
	}
	if _, err := ClearVendorPolicy(ScopeGlobal, "", "gemini"); err == nil {
		t.Fatal("ClearVendorPolicy on a corrupt file must refuse")
	}
	data, rerr := os.ReadFile(path)
	if rerr != nil || string(data) != string(raw) {
		t.Fatalf("corrupt file must be left untouched by refused writes, got %q err=%v", data, rerr)
	}
}

func TestApplyVendorPolicy_Precedence(t *testing.T) {
	policies := []ScopedVendorPolicy{{
		VendorPolicy: VendorPolicy{Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"}},
		Scope:        ScopeVault,
	}}
	models := []ModelInfo{
		{ID: "embeddinggemma-2", Provider: "llama-local", Type: "embedding", Enabled: Ptr(false)},
		{ID: "bge-reranker-v2-m3", Provider: "llama-local", Type: "rerank", Enabled: Ptr(true)},
		{ID: "gemma4-e2b", Provider: "llama-local", Type: "generation"},
		{ID: "bge-reranker-v2-m3", Provider: "llama-local", Type: "rerank"},
		{ID: "gemini-4-hydrogen", Provider: "gemini", Type: "generation"},
	}

	warnings := applyVendorPolicy(models, policies, nil)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	if models[0].Enabled == nil || *models[0].Enabled {
		t.Error("explicit Enabled=false must survive an enable_only policy for its vendor")
	}
	if models[1].Enabled == nil || !*models[1].Enabled {
		t.Error("explicit Enabled=true must survive a policy that excludes its vendor")
	}
	if models[2].Enabled == nil || !*models[2].Enabled {
		t.Error("nil-Enabled google model should flip to enabled")
	}
	if models[3].Enabled == nil || *models[3].Enabled {
		t.Error("nil-Enabled baai model should flip to disabled")
	}
	if models[4].Enabled != nil {
		t.Error("model on a provider without a policy must keep its nil tri-state")
	}
}

func TestApplyVendorPolicy_ActiveGuard(t *testing.T) {
	cfg := DefaultAIConfig()
	cfg.Provider = "llama-local"
	cfg.GenerationModel = "gemma4-e2b"
	cfg.EmbeddingModel = "embeddinggemma-2"
	policies := []ScopedVendorPolicy{{
		VendorPolicy: VendorPolicy{Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"baai"}},
		Scope:        ScopeVault,
	}}
	models := []ModelInfo{
		{ID: cfg.GenerationModel, Provider: "llama-local", Type: "generation", Active: true},
		{ID: cfg.EmbeddingModel, Provider: "llama-local", Type: "embedding"},
		{ID: "gemma4-e4b", Provider: "llama-local", Type: "generation"},
	}

	warnings := applyVendorPolicy(models, policies, VendorPolicyActiveGuard(cfg))
	if models[0].Enabled == nil || !*models[0].Enabled {
		t.Error("active generation model must never be policy-disabled")
	}
	if models[1].Enabled == nil || !*models[1].Enabled {
		t.Error("active embedding model must never be policy-disabled")
	}
	if models[2].Enabled == nil || *models[2].Enabled {
		t.Error("non-active excluded-vendor model should be disabled")
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 active-model warnings, got %d: %v", len(warnings), warnings)
	}
	for _, w := range warnings {
		if !strings.Contains(w, "stays enabled") {
			t.Errorf("warning should explain the model stays enabled: %q", w)
		}
	}
}

func TestApplyVendorPolicy_RerankGuard(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()
	cfg.Rerank.Enabled = true
	policies := []ScopedVendorPolicy{{
		VendorPolicy: VendorPolicy{Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"}},
		Scope:        ScopeVault,
	}}
	models := []ModelInfo{
		{ID: cfg.ResolveRerankModel(), Provider: "llama-local", Type: "rerank"},
	}
	warnings := applyVendorPolicy(models, policies, VendorPolicyActiveGuard(cfg))
	if models[0].Enabled == nil || !*models[0].Enabled {
		t.Error("active rerank model must never be policy-disabled while rerank is enabled")
	}
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning, got %v", warnings)
	}
}

func TestApplyVendorPolicy_DiscoveredEntriesDisabled(t *testing.T) {
	policies := []ScopedVendorPolicy{{
		VendorPolicy: VendorPolicy{Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"}},
		Scope:        ScopeVault,
	}}
	discovered := []ModelInfo{
		{ID: "bge-reranker-v2-m3", Provider: "llama-local", Type: "rerank", Tier: TierUnverified},
		{ID: "gemma4-e2b", Provider: "llama-local", Type: "generation", Tier: TierUnverified},
	}
	if warnings := applyVendorPolicy(discovered, policies, nil); len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if discovered[0].Enabled == nil || *discovered[0].Enabled {
		t.Error("discovered baai model should arrive pre-disabled")
	}
	if discovered[1].Enabled == nil || !*discovered[1].Enabled {
		t.Error("discovered google model should arrive enabled")
	}
}

func TestApplyVendorPolicy_UnknownModeIgnoredWithWarning(t *testing.T) {
	policies := []ScopedVendorPolicy{{
		VendorPolicy: VendorPolicy{Provider: "gemini", Mode: "future_mode", Vendors: []string{"google"}},
		Scope:        ScopeVault,
	}}
	models := []ModelInfo{{ID: "gemini-4-hydrogen", Provider: "gemini", Type: "generation"}}
	warnings := applyVendorPolicy(models, policies, nil)
	if models[0].Enabled != nil {
		t.Error("unknown-mode policy must not touch any model")
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "unsupported mode") {
		t.Fatalf("expected one unsupported-mode warning, got %v", warnings)
	}
}

func TestBuildModelList_VendorPolicy_EndToEnd(t *testing.T) {
	setupHome(t)
	vaultRoot := t.TempDir()
	mustSavePolicy(t, ScopeVault, vaultRoot, VendorPolicy{
		Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"},
	})

	cfg := DefaultAIConfig()
	cfg.Provider = "llama-local"
	cfg.Llama.Disabled = false
	cfg.GenerationModel = "gemma4-e2b"
	cfg.EmbeddingModel = "embeddinggemma-2"
	cfg.Rerank.Enabled = true
	result, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg, VaultRoot: vaultRoot})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}

	byID := map[string]ModelInfo{}
	for _, m := range result.Verified {
		if m.Provider == "llama-local" {
			byID[m.ID] = m
		}
	}
	if m := byID["gemma4-e2b"]; m.Enabled == nil || !*m.Enabled {
		t.Errorf("gemma4-e2b (google) should be policy-enabled, got %v", m.Enabled)
	}
	if m := byID["bge-reranker-v2-m3"]; m.Enabled == nil || !*m.Enabled {
		t.Errorf("active rerank model must stay enabled, got %v", m.Enabled)
	}
}

func TestBuildModelList_VendorPolicy_ExplicitOverrideWins(t *testing.T) {
	setupHome(t)
	vaultRoot := t.TempDir()
	mustSavePolicy(t, ScopeVault, vaultRoot, VendorPolicy{
		Provider: "llama-local", Mode: VendorPolicyModeEnableOnly, Vendors: []string{"google"},
	})
	if err := SaveUserCatalogEntry(ScopeVault, vaultRoot, ModelInfo{
		ID: "bge-reranker-v2-m3", Provider: "llama-local", Tier: TierUserVerified, Enabled: Ptr(true),
	}); err != nil {
		t.Fatalf("save override: %v", err)
	}

	cfg := DefaultAIConfig()
	cfg.Llama.Disabled = false
	result, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg, VaultRoot: vaultRoot, EnabledOnly: true})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	found := false
	for _, m := range result.Verified {
		if m.Provider == "llama-local" && m.ID == "bge-reranker-v2-m3" {
			found = true
		}
	}
	if !found {
		t.Error("explicitly enabled bge-reranker-v2-m3 must survive a google-only policy")
	}
}

func TestModelEnabledOverrides_And_Clear(t *testing.T) {
	setupHome(t)
	vaultRoot := t.TempDir()

	entries := []ModelInfo{
		{ID: "gemma4-e4b", Provider: "llama-local", Tier: TierUserVerified, Enabled: Ptr(false), TestedAt: "2026-07-01T00:00:00Z"},
		{ID: "gemma4-e2b", Provider: "llama-local", Tier: TierUserVerified, Enabled: Ptr(true)},
		{ID: "bge-reranker-v2-m3", Provider: "llama-local", Tier: TierUserVerified},
		{ID: "gemini-4-carbon", Provider: "gemini", Tier: TierUserVerified, Enabled: Ptr(false)},
	}
	for _, e := range entries {
		if err := SaveUserCatalogEntry(ScopeVault, vaultRoot, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}

	overrides, err := ModelEnabledOverrides(ScopeVault, vaultRoot, "llama-local")
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	if len(overrides) != 2 {
		t.Fatalf("expected 2 llama-local overrides, got %v", overrides)
	}
	if v, ok := overrides["gemma4-e4b"]; !ok || v {
		t.Errorf("gemma4-e4b override = %v/%v, want false", v, ok)
	}

	cleared, err := ClearModelEnabledOverrides(ScopeVault, vaultRoot, "llama-local")
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if strings.Join(cleared, ",") != "gemma4-e2b,gemma4-e4b" {
		t.Fatalf("cleared = %v", cleared)
	}

	after, err := ModelEnabledOverrides(ScopeVault, vaultRoot, "llama-local")
	if err != nil || len(after) != 0 {
		t.Fatalf("expected no llama-local overrides after clear, got %v (err=%v)", after, err)
	}
	keptTested := false
	for _, m := range LoadUserCatalog(vaultRoot) {
		if m.ID == "gemma4-e4b" && m.TestedAt != "" {
			keptTested = true
		}
	}
	if !keptTested {
		t.Error("clearing overrides must keep the entry's other fields (tested_at)")
	}
	gemOverrides, _ := ModelEnabledOverrides(ScopeVault, vaultRoot, "gemini")
	if len(gemOverrides) != 1 {
		t.Errorf("gemini override should be untouched, got %v", gemOverrides)
	}
	if cleared, err := ClearModelEnabledOverrides(ScopeVault, vaultRoot, "llama-local"); err != nil || cleared != nil {
		t.Fatalf("second clear should be a no-op: %v err=%v", cleared, err)
	}
}

func TestKnownVendorSlugs_UnionsCatalogAndStaticVocabulary(t *testing.T) {
	gemKnown := KnownVendorSlugs("gemini", BuiltinCatalog())
	if !gemKnown["google"] {
		t.Errorf("expected google in known gemini vendor slugs: %v", gemKnown)
	}
	llamaKnown := KnownVendorSlugs("llama-local", BuiltinCatalog())
	for _, want := range []string{"google", "baai"} {
		if !llamaKnown[want] {
			t.Errorf("expected %q in known llama-local vendor slugs: %v", want, llamaKnown)
		}
	}
	if other := KnownVendorSlugs("unknown", BuiltinCatalog()); len(other) != 0 {
		t.Errorf("unknown provider should have no slugs, got %v", other)
	}
}
