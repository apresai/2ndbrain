package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/apresai/2ndbrain/internal/ai"
)

// discoverReportView decodes the `models discover --json` envelope in tests.
type discoverReportView struct {
	Sources []struct {
		Source string `json:"source"`
		Region string `json:"region"`
		Exists bool   `json:"exists"`
		Stale  bool   `json:"stale"`
	} `json:"sources"`
	Models []struct {
		ID             string `json:"id"`
		Provider       string `json:"provider"`
		InvokeStrategy string `json:"invoke_strategy"`
	} `json:"models"`
	New []struct {
		ID string `json:"id"`
	} `json:"new"`
	Gone     []string `json:"gone"`
	FirstRun bool     `json:"first_run"`
	Added    []string `json:"added"`
}

func discoverJSON(t *testing.T, root string, extra ...string) discoverReportView {
	t.Helper()
	args := append([]string{"models", "discover"}, extra...)
	args = append(args, "--json", "--porcelain")
	got, err := runCLIArgs(t, root, args...)
	if err != nil {
		t.Fatalf("models discover: %v (out=%s)", err, truncate(got, 500))
	}
	var report discoverReportView
	if err := json.Unmarshal(got, &report); err != nil {
		t.Fatalf("report parse: %v (body=%s)", err, truncate(got, 500))
	}
	return report
}

// TestContract_ModelsDiscoverValidateRequiresAdd ensures --validate without --add fails fast.
func TestContract_ModelsDiscoverValidateRequiresAdd(t *testing.T) {
	_, root := newContractVault(t)
	_, err := runCLIArgs(t, root, "models", "discover", "--validate")
	if err == nil || !strings.Contains(err.Error(), "--add") {
		t.Fatalf("expected --validate without --add to fail with --add hint, got: %v", err)
	}
}

// TestDiscoverMatchAddID pins the --add resolution rules for gemini and llama-local.
func TestDiscoverMatchAddID(t *testing.T) {
	pool := []ai.ModelInfo{
		{ID: "foo", Provider: "gemini"},
		{ID: "foo", Provider: "llama-local"},
		{ID: "bar", Provider: "gemini"},
	}
	if got := discoverMatchAddID(pool, "bar"); len(got) != 1 || got[0].Provider != "gemini" {
		t.Fatalf("unique bare id must resolve: %+v", got)
	}
	if got := discoverMatchAddID(pool, "foo"); len(got) != 2 {
		t.Fatalf("cross-provider bare id must return both matches for refusal: %+v", got)
	}
	if got := discoverMatchAddID(pool, "llama-local|foo"); len(got) != 1 || got[0].Provider != "llama-local" {
		t.Fatalf("qualified id must resolve exactly its provider's row: %+v", got)
	}
	if got := discoverMatchAddID(pool, "bedrock|foo"); len(got) != 0 {
		t.Fatalf("removed provider row must not match: %+v", got)
	}
}

// TestDiscoverBaselineSavable_UnrelatedWarningsDoNotBlock pins the seen-baseline save gate.
func TestDiscoverBaselineSavable_UnrelatedWarningsDoNotBlock(t *testing.T) {
	unrelated := []string{
		`vendor policy (gemini): active generation model gemini-4-hydrogen stays enabled although vendor "google" is not in the enable-only list`,
		"vendor policy file /x/models-policy.yaml was unreadable and is inactive (a malformed file is quarantined to /x/models-policy.yaml.bak); re-apply it with `2nb models policy set`",
	}
	failed := ai.FailedDiscoveryProviders(unrelated)
	if len(failed) != 0 {
		t.Fatalf("unrelated warnings misclassified as discovery failures: %v", failed)
	}
	if !discoverBaselineSavable(true, nil, failed) {
		t.Fatal("first-run empty pool with only unrelated warnings must seed the baseline")
	}

	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	seen, err := ai.LoadDiscoverySeen()
	if err != nil || seen != nil {
		t.Fatalf("fresh cache dir must have no baseline, got (%+v, %v)", seen, err)
	}
	if err := ai.SaveDiscoverySeen(ai.NextSeenKeys(nil, seen, failed)); err != nil {
		t.Fatalf("save: %v", err)
	}
	seeded, err := ai.LoadDiscoverySeen()
	if err != nil || seeded == nil {
		t.Fatalf("baseline did not seed: (%+v, %v)", seeded, err)
	}
	if d := ai.DiffAgainstSeen(nil, nil, seeded, nil); d.FirstRun {
		t.Fatal("a seeded baseline must end first-run mode")
	}
}

// TestContract_ModelsDiscoverOfflineEnvelope asserts the command stays
// decodable and exits 0 with no credentials configured.
func TestContract_ModelsDiscoverOfflineEnvelope(t *testing.T) {
	_, root := newContractVault(t)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	got, err := runCLIArgs(t, root, "models", "discover", "--json", "--porcelain")
	if err != nil {
		t.Fatalf("models discover offline: %v (out=%s)", err, truncate(got, 500))
	}
	var report discoverReportView
	if err := json.Unmarshal(got, &report); err != nil {
		t.Fatalf("report parse: %v (body=%s)", err, truncate(got, 500))
	}
	if !report.FirstRun {
		t.Fatal("no baseline exists, so even an empty listing reports first_run")
	}
	for _, key := range []string{`"models": [`, `"new": [`, `"gone": [`} {
		if !strings.Contains(string(got), key) {
			t.Fatalf("envelope missing %s: %s", key, truncate(got, 500))
		}
	}
}
