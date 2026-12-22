package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"
)

func findCatalogModel(models []ModelInfo, id string) (ModelInfo, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return ModelInfo{}, false
}

func TestWorkingSet_VerifiedTierIsNotEvidence(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()
	const unprobedID = "gemini-4-neon"

	result, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	m, ok := findCatalogModel(result.Verified, unprobedID)
	if !ok {
		t.Fatalf("builtin catalog no longer ships %s", unprobedID)
	}
	if m.Tier != TierVerified {
		t.Fatalf("%s tier = %q, want verified", unprobedID, m.Tier)
	}
	if m.Working {
		t.Errorf("%s is verified but never probed; it must NOT be in the working set", unprobedID)
	}
}

func TestWorkingSet_PassingProbeAdmits(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()
	const passID = "gemini-4-neon"
	const failID = "gemini-4-carbon"
	now := time.Now().UTC().Format(time.RFC3339)

	mustSave := func(entry ModelInfo) {
		t.Helper()
		if err := SaveUserCatalogEntry(ScopeGlobal, "", entry); err != nil {
			t.Fatalf("save %s: %v", entry.ID, err)
		}
	}
	mustSave(ModelInfo{
		ID: passID, Provider: "gemini", Type: "generation",
		Tier: TierUserVerified, TestedAt: now, TestLatencyMs: 420,
	})
	mustSave(ModelInfo{
		ID: failID, Provider: "gemini", Type: "generation",
		Tier: TierVerified, TestedAt: now,
		TestError: "403 access denied", TestErrorCode: string(TestErrAccessDenied),
	})

	result, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	pass, ok := findCatalogModel(result.Verified, passID)
	if !ok {
		t.Fatalf("%s missing from merged catalog", passID)
	}
	if !pass.Working {
		t.Errorf("%s has a passing probe on record but is not in the working set: %+v", passID, pass)
	}
	fail, ok := findCatalogModel(result.Verified, failID)
	if !ok {
		t.Fatalf("%s missing from merged catalog", failID)
	}
	if fail.Working {
		t.Errorf("%s last probe FAILED (%s); it must not be in the working set", failID, fail.TestErrorCode)
	}
}

func TestWorkingSet_ActiveModelsAlwaysIncluded(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()

	result, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	for _, id := range []string{cfg.EmbeddingModel, cfg.GenerationModel} {
		m, ok := findCatalogModel(result.Verified, id)
		if !ok {
			t.Fatalf("active model %s missing from merged catalog", id)
		}
		if m.TestedAt != "" {
			t.Fatalf("active model %s is unexpectedly probed", id)
		}
		if !m.Working {
			t.Errorf("active %s model %s must be in the working set even untested", m.Type, id)
		}
	}
	working := 0
	for _, m := range result.Verified {
		if m.Working {
			working++
		}
	}
	if working != 2 {
		t.Errorf("untested vault should have exactly the 2 active models working, got %d", working)
	}
}

func TestWorkingSet_DisabledAndIncompatibleExcluded(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()
	now := time.Now().UTC().Format(time.RFC3339)
	passing := ModelInfo{
		ID: "gemini-4-neon", Provider: "gemini",
		Type: "generation", TestedAt: now, Compatible: true,
	}

	tests := []struct {
		name    string
		mutate  func(*ModelInfo)
		working bool
	}{
		{name: "passing probe", mutate: func(*ModelInfo) {}, working: true},
		{name: "explicitly disabled", mutate: func(m *ModelInfo) { m.Enabled = Ptr(false) }},
		{name: "explicitly enabled", mutate: func(m *ModelInfo) { m.Enabled = Ptr(true) }, working: true},
		{name: "enabled unset", mutate: func(m *ModelInfo) { m.Enabled = nil }, working: true},
		{name: "incompatible", mutate: func(m *ModelInfo) { m.Compatible = false }},
		{name: "never probed", mutate: func(m *ModelInfo) { m.TestedAt = "" }},
		{name: "untested active is working", mutate: func(m *ModelInfo) { m.TestedAt = ""; m.Active = true }, working: true},
		{name: "active failed probe is not working", mutate: func(m *ModelInfo) {
			m.Active = true
			m.TestError = "403 access denied"
			m.TestErrorCode = string(TestErrAccessDenied)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := passing
			tc.mutate(&m)
			if got := catalogWorking(m, cfg); got != tc.working {
				t.Errorf("catalogWorking = %v, want %v for %+v", got, tc.working, m)
			}
		})
	}
}

func TestKnownVendorSlugs_StaticVocabularyWithoutCatalogRows(t *testing.T) {
	geminiKnown := KnownVendorSlugs("gemini", nil)
	if !geminiKnown["google"] {
		t.Errorf("gemini known vendors missing google: %v", geminiKnown)
	}
	llamaKnown := KnownVendorSlugs("llama-local", nil)
	if !llamaKnown["google"] || !llamaKnown["baai"] {
		t.Errorf("llama-local known vendors missing google/baai: %v", llamaKnown)
	}
	if other := KnownVendorSlugs("unknown", nil); len(other) != 0 {
		t.Errorf("unknown provider known vendors should be empty, got %v", other)
	}
}

func TestWorkingSet_JSONIncludesFalseWorking(t *testing.T) {
	setupHome(t)
	body, err := json.Marshal(ModelInfo{ID: "gemini-4-neon", Working: false})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Contains(body, []byte(`"working":false`)) {
		t.Errorf("non-working row must emit working:false, got %s", body)
	}
	trueBody, err := json.Marshal(ModelInfo{ID: "gemini-4-hydrogen", Working: true})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Contains(trueBody, []byte(`"working":true`)) {
		t.Errorf("working row must emit working:true, got %s", trueBody)
	}
}

func TestWorkingSet_ActiveFailedProbeIsNotWorking(t *testing.T) {
	setupHome(t)
	cfg := DefaultAIConfig()
	now := time.Now().UTC().Format(time.RFC3339)
	if err := SaveUserCatalogEntry(ScopeGlobal, "", ModelInfo{
		ID: cfg.GenerationModel, Provider: "gemini", Type: "generation",
		TestedAt: now, TestError: "403 access denied",
		TestErrorCode: string(TestErrAccessDenied),
	}); err != nil {
		t.Fatalf("save failed probe on active: %v", err)
	}

	result, err := BuildModelList(context.Background(), MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	m, ok := findCatalogModel(result.Verified, cfg.GenerationModel)
	if !ok {
		t.Fatalf("active generation model %s missing from the full list", cfg.GenerationModel)
	}
	if m.Working {
		t.Errorf("active + access_denied must not be working: %+v", m)
	}
	if m.TestErrorCode != string(TestErrAccessDenied) {
		t.Errorf("test_error_code = %q, want %s", m.TestErrorCode, TestErrAccessDenied)
	}
}
