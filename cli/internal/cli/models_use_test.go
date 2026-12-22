package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apresai/2ndbrain/internal/ai"
)

func TestModelsUse_BuiltinAndClampXHigh(t *testing.T) {
	_, root := newContractVault(t)

	// Switch to gemini-4-neon with xhigh thinking.
	raw, err := runCLIArgs(t, root, "models", "use", "gemini-4-neon", "--thinking", "xhigh", "--json", "--porcelain")
	if err != nil {
		t.Fatalf("models use gemini-4-neon: %v (out=%s)", err, raw)
	}
	var res ModelsUseResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal ModelsUseResult: %v (raw=%s)", err, raw)
	}
	if res.Provider != "gemini" || res.Slot != "generation" || res.Model != "gemini-4-neon" || res.ReasoningEffort != "xhigh" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Switching to gemini-4-carbon must auto-clamp xhigh to high.
	raw2, err := runCLIArgs(t, root, "models", "use", "gemini-4-carbon", "--json", "--porcelain")
	if err != nil {
		t.Fatalf("models use gemini-4-carbon: %v (out=%s)", err, raw2)
	}
	var res2 ModelsUseResult
	if err := json.Unmarshal([]byte(raw2), &res2); err != nil {
		t.Fatalf("unmarshal res2: %v (raw=%s)", err, raw2)
	}
	if res2.Model != "gemini-4-carbon" || res2.ReasoningEffort != "high" {
		t.Fatalf("expected auto-clamp to high on carbon, got %+v", res2)
	}
	if !strings.Contains(res2.Note, "xhigh") {
		t.Errorf("expected note explaining xhigh clamp, got %q", res2.Note)
	}

	// Switching to gemini-helium allows minimal thinking.
	raw3, err := runCLIArgs(t, root, "models", "use", "gemini-helium", "--thinking", "minimal", "--json", "--porcelain")
	if err != nil {
		t.Fatalf("models use gemini-helium: %v (out=%s)", err, raw3)
	}
	var res3 ModelsUseResult
	if err := json.Unmarshal([]byte(raw3), &res3); err != nil {
		t.Fatalf("unmarshal res3: %v (raw=%s)", err, raw3)
	}
	if res3.Model != "gemini-helium" || res3.ReasoningEffort != "minimal" {
		t.Fatalf("expected minimal on gemini-helium, got %+v", res3)
	}
}

func TestModelsUse_DiscoveredModelPersisted(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("GEMINI_API_KEY", "test-key-for-cache-only")
	t.Setenv("2NB_DOCTOR_PROBE_GEMINI_MODE", "apikey")

	discDir := filepath.Join(cache, "2nb", "discovery")
	if err := os.MkdirAll(discDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(struct {
		Version int            `json:"version"`
		Region  string         `json:"region"`
		Models  []ai.ModelInfo `json:"models"`
	}{
		Version: ai.DiscoveryCacheVersion,
		Region:  "api",
		Models: []ai.ModelInfo{
			{
				ID:          "gemini-4-lithium",
				Name:        "Gemini 4 Lithium",
				Provider:    "gemini",
				Type:        "generation",
				ContextLen:  1048576,
				Tier:        ai.TierUnverified,
				ReleaseDate: "2027-01-10",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(discDir, "gemini-api.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	_, root := newContractVault(t)
	raw, err := runCLIArgs(t, root, "models", "use", "gemini-4-lithium", "--json", "--porcelain")
	if err != nil {
		t.Fatalf("models use gemini-4-lithium: %v (out=%s)", err, raw)
	}
	var res ModelsUseResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !res.DiscoveredAdded || res.Model != "gemini-4-lithium" || res.Provider != "gemini" {
		t.Fatalf("expected discovered model to be saved and selected, got %+v", res)
	}

	entry, ok := ai.UserCatalogEntry(ai.ScopeVault, root, ai.RouteKey{Provider: "gemini", ID: "gemini-4-lithium"})
	if !ok {
		t.Fatal("gemini-4-lithium was not persisted to vault user catalog")
	}
	if entry.ReleaseDate != "2027-01-10" || entry.ContextLen != 1048576 {
		t.Errorf("persisted entry metadata mismatch: %+v", entry)
	}
}
