package cli

import (
	"context"
	"testing"

	"github.com/apresai/2ndbrain/internal/ai"
)

// TestLive_ModelsDiscoverAndAddGemini_CredGated drives the real discover flow
// against live Google Gemini when credentials are configured.
func TestLive_ModelsDiscoverAndAddGemini_CredGated(t *testing.T) {
	cfg := ai.DefaultAIConfig()
	if !ai.CheckGeminiCredentials(context.Background(), cfg.Gemini) {
		t.Skip("Gemini credentials not configured; skipping live discovery test")
	}
	_, root := newContractVault(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	report := discoverJSON(t, root, "--provider", "gemini")
	if !report.FirstRun {
		t.Fatal("cold baseline must report first_run")
	}
	if len(report.Models) == 0 {
		t.Fatalf("live Gemini discovery returned no models (sources: %+v)", report.Sources)
	}
}
