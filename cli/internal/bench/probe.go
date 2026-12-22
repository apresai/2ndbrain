package bench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/apresai/2ndbrain/internal/ai"
	"github.com/apresai/2ndbrain/internal/search"
)

// ProbeOpts carries the dependencies each probe needs.
type ProbeOpts struct {
	Ctx       context.Context
	AICfg     ai.AIConfig
	Provider  string
	ModelID   string
	ModelType string // "embedding" or "generation"
	SearchDB  *sql.DB
	VaultRoot string
}

// ProbeResult is the outcome of a single probe execution.
type ProbeResult struct {
	Probe         string  `json:"probe"`
	LatencyMs     int64   `json:"latency_ms"`
	OK            bool    `json:"ok"`
	Skipped       bool    `json:"skipped,omitempty"`
	Detail        string  `json:"detail,omitempty"`
	QualityScore  float64 `json:"quality_score,omitempty"`
	VaultDocCount int     `json:"vault_doc_count,omitempty"`
}

const (
	embedText   = "The quick brown fox jumps over the lazy dog. This is a benchmark embedding probe for 2ndbrain knowledge base."
	genPrompt   = "Summarize the purpose of a personal knowledge base in exactly two sentences."
	searchQuery = "knowledge management best practices"
	ragQuestion = "What are the main topics covered in this knowledge base?"
)

// RunAll runs the appropriate probes based on model type.
func RunAll(opts ProbeOpts) []ProbeResult {
	if opts.ModelType == "embedding" {
		return []ProbeResult{RunEmbed(opts), RunRetrievalQuality(opts)}
	}
	return []ProbeResult{
		RunGenerate(opts),
		RunSearch(opts),
		RunRAG(opts),
	}
}

// RunRetrievalQuality benchmarks the current vault's semantic retrieval
// quality against resolved wikilinks. It does not call an AI provider; it
// scores the embeddings already stored in the index.
func RunRetrievalQuality(opts ProbeOpts) ProbeResult {
	start := time.Now()
	if opts.SearchDB == nil {
		return ProbeResult{Probe: "retrieval", OK: false, Detail: "no search database"}
	}
	result, err := RetrievalQualityProbe(opts.SearchDB)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		if errors.Is(err, ErrTooFewLinks) {
			return ProbeResult{
				Probe:         "retrieval",
				LatencyMs:     ms,
				OK:            false,
				Skipped:       true,
				Detail:        fmt.Sprintf("not enough linked docs: need at least %d resolved wikilinks, found %d usable pairs", MinLinksForRetrievalProbe, result.PairsUsed),
				VaultDocCount: result.Documents,
			}
		}
		return ProbeResult{Probe: "retrieval", LatencyMs: ms, OK: false, Detail: err.Error()}
	}
	return ProbeResult{
		Probe:         "retrieval",
		LatencyMs:     ms,
		OK:            true,
		Detail:        fmt.Sprintf("mrr@%d=%.3f recall@%d=%.3f pairs=%d", result.K, result.ScoreMRR, result.K, result.ScoreRecallAtK, result.PairsUsed),
		QualityScore:  result.ScoreMRR,
		VaultDocCount: result.Documents,
	}
}

// RunEmbed benchmarks embedding latency.
func RunEmbed(opts ProbeOpts) ProbeResult {
	start := time.Now()
	var dims int

	err := func() error {
		switch opts.Provider {
		case "gemini":
			e, err := ai.NewGeminiEmbedder(opts.Ctx, opts.AICfg.Gemini, opts.ModelID, opts.AICfg.Dimensions)
			if err != nil {
				return err
			}
			vecs, err := e.Embed(opts.Ctx, []string{embedText})
			if err != nil {
				return err
			}
			if len(vecs) == 0 || len(vecs[0]) == 0 {
				return fmt.Errorf("empty embedding")
			}
			dims = len(vecs[0])
			return nil

		case "llama-local":
			e := ai.NewLlamaEmbedder(opts.ModelID, opts.AICfg.Dimensions, opts.AICfg.ResolveTaskPreset(), opts.AICfg.Llama.EmbedEndpoint)
			vecs, err := e.Embed(opts.Ctx, []string{embedText})
			if err != nil {
				return err
			}
			if len(vecs) == 0 || len(vecs[0]) == 0 {
				return fmt.Errorf("empty embedding")
			}
			dims = len(vecs[0])
			return nil

		default:
			if ai.IsRemovedProvider(opts.Provider) {
				return fmt.Errorf("provider %q has been removed; switch to gemini or llama-local via `2nb ai setup` or `2nb config set ai.provider=gemini`", opts.Provider)
			}
			return fmt.Errorf("unknown provider %q", opts.Provider)
		}
	}()

	ms := time.Since(start).Milliseconds()
	if err != nil {
		return ProbeResult{Probe: "embed", LatencyMs: ms, OK: false, Detail: err.Error()}
	}
	return ProbeResult{Probe: "embed", LatencyMs: ms, OK: true, Detail: fmt.Sprintf("dims=%d", dims)}
}

// RunGenerate benchmarks generation latency.
func RunGenerate(opts ProbeOpts) ProbeResult {
	start := time.Now()
	// ReasoningEffort "none" for the same reason the models-test smoke probe
	// sets it: this probe measures generation latency, and reasoning models
	// left at their default spend budget on thinking tokens before emitting text.
	genOpts := ai.GenOpts{MaxTokens: ai.BenchGenMaxTokens, SystemPrompt: "You are a helpful assistant. Be concise.", ReasoningEffort: "none"}

	resp, err := func() (string, error) {
		switch opts.Provider {
		case "gemini":
			g, err := ai.NewGeminiGenerator(opts.Ctx, opts.AICfg.Gemini, opts.ModelID)
			if err != nil {
				return "", err
			}
			return g.Generate(opts.Ctx, genPrompt, genOpts)

		case "llama-local":
			g := ai.NewLlamaGenerator(opts.ModelID, opts.AICfg.Llama.GenEndpoint)
			return g.Generate(opts.Ctx, genPrompt, genOpts)

		default:
			if ai.IsRemovedProvider(opts.Provider) {
				return "", fmt.Errorf("provider %q has been removed; switch to gemini or llama-local via `2nb ai setup` or `2nb config set ai.provider=gemini`", opts.Provider)
			}
			return "", fmt.Errorf("unknown provider %q", opts.Provider)
		}
	}()

	ms := time.Since(start).Milliseconds()
	if err != nil {
		return ProbeResult{Probe: "generate", LatencyMs: ms, OK: false, Detail: err.Error()}
	}
	detail := resp
	if len(detail) > 120 {
		detail = detail[:120] + "..."
	}
	return ProbeResult{Probe: "generate", LatencyMs: ms, OK: true, Detail: detail}
}

// RunSearch benchmarks BM25 search latency on the vault.
func RunSearch(opts ProbeOpts) ProbeResult {
	if opts.SearchDB == nil {
		return ProbeResult{Probe: "search", OK: false, Detail: "no search database"}
	}
	engine := search.NewEngine(opts.SearchDB)
	start := time.Now()
	results, err := engine.Search(search.Options{Query: searchQuery, Limit: 10})
	ms := time.Since(start).Milliseconds()

	if err != nil {
		return ProbeResult{Probe: "search", LatencyMs: ms, OK: false, Detail: err.Error()}
	}
	return ProbeResult{Probe: "search", LatencyMs: ms, OK: true, Detail: fmt.Sprintf("results=%d", len(results))}
}

// RunRAG benchmarks the full RAG pipeline: search → read files → generate answer.
func RunRAG(opts ProbeOpts) ProbeResult {
	if opts.SearchDB == nil {
		return ProbeResult{Probe: "rag", OK: false, Detail: "no search database"}
	}

	start := time.Now()

	// Search
	engine := search.NewEngine(opts.SearchDB)
	results, err := engine.Search(search.Options{Query: ragQuestion, Limit: 5})
	if err != nil {
		return ProbeResult{Probe: "rag", LatencyMs: time.Since(start).Milliseconds(), OK: false, Detail: err.Error()}
	}
	if len(results) == 0 {
		return ProbeResult{Probe: "rag", LatencyMs: time.Since(start).Milliseconds(), OK: false, Detail: "vault empty, cannot run RAG probe"}
	}

	// Read files and build chunks (mirrors ask.go)
	var chunks []ai.RAGChunk
	seen := make(map[string]bool)
	for _, r := range results {
		if r.Path == "" || seen[r.Path] {
			continue
		}
		seen[r.Path] = true
		content, err := os.ReadFile(filepath.Join(opts.VaultRoot, r.Path))
		if err != nil {
			return ProbeResult{Probe: "rag", LatencyMs: time.Since(start).Milliseconds(), OK: false, Detail: fmt.Sprintf("read context %s: %v", r.Path, err)}
		}
		runes := []rune(string(content))
		if len(runes) > 2000 {
			runes = runes[:2000]
		}
		text := string(runes)
		if len(runes) == 2000 {
			text += "..."
		}
		chunks = append(chunks, ai.RAGChunk{Title: r.Title, Path: r.Path, Content: text})
	}
	if len(chunks) == 0 {
		return ProbeResult{Probe: "rag", LatencyMs: time.Since(start).Milliseconds(), OK: false, Detail: "no readable context sources"}
	}

	// Generate
	var generator ai.GenerationProvider
	switch opts.Provider {
	case "gemini":
		g, err := ai.NewGeminiGenerator(opts.Ctx, opts.AICfg.Gemini, opts.ModelID)
		if err != nil {
			return ProbeResult{Probe: "rag", LatencyMs: time.Since(start).Milliseconds(), OK: false, Detail: err.Error()}
		}
		generator = g
	case "llama-local":
		generator = ai.NewLlamaGenerator(opts.ModelID, opts.AICfg.Llama.GenEndpoint)
	default:
		if ai.IsRemovedProvider(opts.Provider) {
			return ProbeResult{Probe: "rag", LatencyMs: time.Since(start).Milliseconds(), OK: false, Detail: fmt.Sprintf("provider %q has been removed; switch to gemini or llama-local via `2nb ai setup` or `2nb config set ai.provider=gemini`", opts.Provider)}
		}
		return ProbeResult{Probe: "rag", LatencyMs: time.Since(start).Milliseconds(), OK: false, Detail: fmt.Sprintf("unknown provider %q", opts.Provider)}
	}

	// Effort "none" for the same latency-measurement rationale as
	// RunGenerate: production ask keeps the user's configured reasoning depth;
	// only the bench pins it off.
	result, err := ai.RAG(opts.Ctx, generator, ragQuestion, chunks, ai.WithReasoningEffort("none"))
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return ProbeResult{Probe: "rag", LatencyMs: ms, OK: false, Detail: err.Error()}
	}

	detail := result.Answer
	if len(detail) > 120 {
		detail = detail[:120] + "..."
	}
	detail += fmt.Sprintf(" [%d sources]", len(result.Sources))
	return ProbeResult{Probe: "rag", LatencyMs: ms, OK: true, Detail: detail}
}
