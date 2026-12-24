package eval

import (
	"context"
	"os"
	"sort"
	"testing"

	"github.com/apresai/2ndbrain/internal/ai"
	"github.com/apresai/2ndbrain/internal/vault"
)

// candidateGenerators are the answer-side models compared head to head. None of
// them is a jury model (below), so no model grades its own answer.
var candidateGenerators = []struct{ name, id string }{
	{"hydrogen", "gemini-4-hydrogen"},
	{"helium", "gemini-helium"},
	{"neon", "gemini-4-neon"},
}

// genJury is a fixed judge panel disjoint from candidateGenerators.
var genJury = []struct{ name, id string }{
	{"carbon", "gemini-4-carbon"},
}

// TestGenModelSweep holds retrieval constant and varies only the answer
// generator across Gemini 4 models. Gated:
//
//	env 2NB_EVAL_VAULT=/path EVAL_N=30 \
//	  go test ./internal/eval/ -run GenModelSweep -v -count=1 -timeout 3600s
func TestGenModelSweep(t *testing.T) {
	vpath := os.Getenv("2NB_EVAL_VAULT")
	if vpath == "" {
		t.Skip("set 2NB_EVAL_VAULT to a Gemini-embedded vault to run the generation-model sweep")
	}
	v, err := vault.Open(vpath)
	if err != nil {
		t.Skipf("open vault %q: %v", vpath, err)
	}
	defer v.DB.Close()
	cfg := v.Config.AI
	if cfg.Provider != "gemini" {
		t.Skipf("eval needs a gemini vault, got provider %q", cfg.Provider)
	}
	ctx := context.Background()
	if err := ai.InitGemini(ctx, ai.DefaultRegistry, cfg.Gemini, cfg); err != nil {
		t.Skipf("gemini init (creds?): %v", err)
	}
	emb, err := ai.DefaultRegistry.Embedder("gemini")
	if err != nil || !emb.Available(ctx) {
		t.Skip("gemini embedder not available")
	}
	gen0, err := ai.DefaultRegistry.Generator("gemini")
	if err != nil {
		t.Skipf("no generator for QA gen: %v", err)
	}

	n := envInt("EVAL_N", 24)
	qa, err := LoadOrGenerateQASet(ctx, v, gen0, n, 0, qaCachePath())
	if err != nil {
		t.Fatalf("QA set: %v", err)
	}

	// Hold retrieval at the current shipped config; build the corpus once.
	current := SweepConfig{Name: "current", QueryPurpose: ai.PurposeQuery, BM25Weight: 1, VectorWeight: 1, Threshold: 0.25}
	corp, err := loadCorpus(ctx, v, emb, qa, []string{ai.PurposeQuery})
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	judges := buildNamedJudges(ctx, t, cfg, genJury)
	if len(judges) == 0 {
		t.Skip("no judge models reachable")
	}
	t.Logf("QA=%d  retrieval=current(GEN 1:1 t0.25)  judges=%v", len(qa), judgeNames(judges))
	t.Logf("=== GENERATION-MODEL SWEEP (answer quality, retrieval held constant) ===")

	type row struct {
		name string
		mean float64
		n    int
	}
	var rows []row
	for _, cg := range candidateGenerators {
		g, err := ai.NewGeminiGenerator(ctx, cfg.Gemini, cg.id)
		if err != nil {
			t.Logf("generator %s unavailable: %v", cg.name, err)
			continue
		}
		var sum float64
		var count int
		for i, item := range qa {
			ans, _, err := GenerateAnswer(ctx, v, corp, g, current, i, item.Question)
			if err != nil {
				continue
			}
			sc := ScoreAnswer(ctx, judges, item.Question, ans, item.SourceTitle, item.SourceBody)
			if sc.NJudges == 0 {
				continue
			}
			sum += sc.Composite
			count++
		}
		r := row{name: cg.name, n: count}
		if count > 0 {
			r.mean = sum / float64(count)
		}
		rows = append(rows, r)
		t.Logf("  %-12s answer-jury=%.3f (n=%d)", cg.name, r.mean, r.n)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].mean > rows[j].mean })
	if len(rows) > 0 {
		t.Logf("=== BEST GENERATOR: %s  answer-jury=%.3f/5 ===", rows[0].name, rows[0].mean)
	}
}

// buildNamedJudges constructs and probes a specific judge list.
func buildNamedJudges(ctx context.Context, t *testing.T, cfg ai.AIConfig, models []struct{ name, id string }) []Judge {
	var judges []Judge
	for _, jm := range models {
		g, err := ai.NewGeminiGenerator(ctx, cfg.Gemini, jm.id)
		if err != nil {
			t.Logf("judge %s unavailable: %v", jm.name, err)
			continue
		}
		if _, err := g.Generate(ctx, "Reply with the digit 3.", ai.GenOpts{MaxTokens: 4, Temperature: ai.Ptr(0.0)}); err != nil {
			t.Logf("judge %s probe failed: %v", jm.name, err)
			continue
		}
		judges = append(judges, Judge{Name: jm.name, Gen: g})
	}
	return judges
}
