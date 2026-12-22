package ai

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apresai/2ndbrain/internal/llama"
)

// TestProbeResult holds the result of a model test.
type TestProbeResult struct {
	ModelID  string `json:"model_id"`
	Provider string `json:"provider"`
	Type     string `json:"type"` // "embedding" or "generation"
	OK       bool   `json:"ok"`
	Detail   string `json:"detail,omitempty"` // response snippet or error
	Latency  string `json:"latency"`
	// Code classifies a failure into the stable TestErrorCode vocabulary.
	Code TestErrorCode `json:"code,omitempty"`
	// Remediation is a user-actionable fix hint matching Code.
	Remediation string `json:"remediation,omitempty"`
	// Strategy is the model's invoke strategy when declared.
	Strategy string `json:"invoke_strategy,omitempty"`
}

// Route returns the (provider, model_id) key for this probe result.
func (r TestProbeResult) Route() RouteKey {
	return RouteKey{Provider: r.Provider, ID: r.ModelID}
}

// TestProbeModel creates a temporary provider for the given model and runs
// a quick smoke test (embed or generate).
func TestProbeModel(ctx context.Context, cfg AIConfig, modelID, provider, modelType, vaultRoot string) (*TestProbeResult, error) {
	return TestProbeModelInfo(ctx, cfg, ModelInfo{ID: modelID, Provider: provider, Type: modelType}, vaultRoot)
}

// TestProbeModelInfo runs a smoke probe for m using its provider and type.
func TestProbeModelInfo(ctx context.Context, cfg AIConfig, m ModelInfo, vaultRoot string) (*TestProbeResult, error) {
	provider := m.Provider
	if provider == "" {
		provider = InferProvider(m.ID)
	}
	if provider == "" {
		return nil, fmt.Errorf("cannot infer provider for %q; use --provider", m.ID)
	}
	if IsRemovedProvider(provider) {
		return nil, fmt.Errorf("%s", removedProviderMessage("provider", provider))
	}

	modelType := m.Type
	if modelType == "" {
		modelType = InferModelType(m.ID)
	}

	strategy := m.InvokeStrategy
	ctx, cancel := context.WithTimeout(ctx, ProbeDeadline(provider, strategy, modelType))
	defer cancel()

	result := &TestProbeResult{
		ModelID:  m.ID,
		Provider: provider,
		Type:     modelType,
		Strategy: strategy,
	}

	start := time.Now()
	var err error

	switch modelType {
	case "embedding":
		var embedDetail string
		embedDetail, err = probeEmbedding(ctx, cfg, provider, m.ID, vaultRoot)
		if err == nil {
			result.Detail = embedDetail
		}
	case "rerank":
		err = fmt.Errorf("rerank models aren't testable via `2nb models test` yet")
	default:
		var snippet string
		snippet, err = probeGeneration(ctx, cfg, provider, m.ID)
		if err == nil {
			result.Detail = snippet
		}
	}

	result.Latency = time.Since(start).Round(time.Millisecond).String()

	if err != nil {
		result.OK = false
		result.Detail = err.Error()
		result.Code = ClassifyProbeError(provider, err)
		result.Remediation = RemediationFor(result.Code, provider, result.Strategy)
	} else {
		result.OK = true
	}

	return result, nil
}

const probeEmbeddingText = "test embedding probe"

func resolveProbeDimensions(cfg AIConfig, provider, modelID, vaultRoot string) (probeDim int, strictExpectedDim int) {
	defDim := EmbeddingDimensionsFor(vaultRoot, provider, modelID)
	supported := SupportedDimensionsFor(vaultRoot, provider, modelID)
	validWidth := func(d int) bool {
		return d == defDim || slices.Contains(supported, d)
	}

	if cfg.Dimensions > 0 && cfg.EffectiveEmbeddingProvider() == provider && cfg.EmbeddingModel == modelID {
		probeDim = cfg.Dimensions
		if defDim > 0 && validWidth(cfg.Dimensions) {
			strictExpectedDim = cfg.Dimensions
		}
		return probeDim, strictExpectedDim
	}

	if cfg.Dimensions > 0 && validWidth(cfg.Dimensions) {
		probeDim = cfg.Dimensions
	} else {
		probeDim = defDim
	}
	if probeDim > 0 {
		strictExpectedDim = probeDim
	}
	return probeDim, strictExpectedDim
}

func validateEmbeddingProbeVector(modelID string, vecs [][]float32, strictExpectedDim int) (string, error) {
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		return "", fmt.Errorf("got empty embedding vector")
	}
	vec := vecs[0]
	if strictExpectedDim > 0 && len(vec) != strictExpectedDim {
		return "", fmt.Errorf("embedding dimension mismatch from %s: got %dd, expected %dd", modelID, len(vec), strictExpectedDim)
	}
	var sum float64
	for i, v := range vec {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", fmt.Errorf("embedding from %s contains a non-finite value at index %d", modelID, i)
		}
		sum += f * f
	}
	norm := math.Sqrt(sum)
	if norm <= 1e-6 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return "", fmt.Errorf("embedding from %s has zero/degenerate L2 norm", modelID)
	}
	return fmt.Sprintf("dims=%d, L2=%.2f", len(vec), norm), nil
}

func probeEmbedding(ctx context.Context, cfg AIConfig, provider, modelID, vaultRoot string) (string, error) {
	probeDim, strictDim := resolveProbeDimensions(cfg, provider, modelID, vaultRoot)
	texts := []string{probeEmbeddingText}

	switch provider {
	case "gemini":
		e, err := NewGeminiEmbedder(ctx, cfg.Gemini, modelID, probeDim)
		if err != nil {
			return "", err
		}
		vecs, err := e.Embed(ctx, texts)
		if err != nil {
			return "", err
		}
		return validateEmbeddingProbeVector(modelID, vecs, strictDim)

	case "llama-local":
		if cfg.Llama.EmbedEndpoint == "" && modelID != "" && !llama.RoleCanStart(llama.RoleEmbed, modelID) {
			return "", fmt.Errorf("local model %q not available for embedding (download weights or specify valid model id)", modelID)
		}
		e := NewLlamaEmbedder(modelID, probeDim, cfg.ResolveTaskPreset(), cfg.Llama.EmbedEndpoint)
		vecs, err := e.Embed(ctx, texts)
		if err != nil {
			return "", err
		}
		return validateEmbeddingProbeVector(modelID, vecs, strictDim)

	default:
		return "", fmt.Errorf("unknown provider %q", provider)
	}
}

func truncateProbeRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "..."
}

func validateGenerationProbeResponse(modelID, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("empty response from %s", modelID)
	}
	cleaned := strings.Join(strings.Fields(trimmed), " ")
	if !strings.Contains(cleaned, "4") && !strings.Contains(strings.ToLower(cleaned), "four") {
		return "", fmt.Errorf("unexpected response from %s (expected 4, got %q)", modelID, truncateProbeRunes(cleaned, 80))
	}
	return truncateProbeRunes(cleaned, 80), nil
}

const probeGenMaxTokens = 1024

func probeGeneration(ctx context.Context, cfg AIConfig, provider, modelID string) (string, error) {
	text, err := probeGenerationRaw(ctx, cfg, provider, modelID)
	if err != nil {
		return "", err
	}
	return validateGenerationProbeResponse(modelID, text)
}

func probeGenerationRaw(ctx context.Context, cfg AIConfig, provider, modelID string) (string, error) {
	prompt := "What is 2+2? Reply with just the number."
	opts := GenOpts{MaxTokens: probeGenMaxTokens, SystemPrompt: "You are a helpful assistant. Be concise.", ReasoningEffort: "none"}
	if provider == "gemini" && cfg.EffectiveGenerationProvider() == "gemini" && modelID == cfg.GenerationModel && strings.TrimSpace(cfg.ReasoningEffort) != "" {
		opts.ReasoningEffort = cfg.ReasoningEffort
	}

	switch provider {
	case "gemini":
		g, err := NewGeminiGenerator(ctx, cfg.Gemini, modelID)
		if err != nil {
			return "", err
		}
		return g.Generate(ctx, prompt, opts)

	case "llama-local":
		if cfg.Llama.GenEndpoint == "" && modelID != "" && !llama.RoleCanStart(llama.RoleGen, modelID) {
			return "", fmt.Errorf("local model %q not available for generation (download weights or specify valid model id)", modelID)
		}
		g := NewLlamaGenerator(modelID, cfg.Llama.GenEndpoint)
		return g.Generate(ctx, prompt, opts)

	default:
		return "", fmt.Errorf("unknown provider %q", provider)
	}
}

// InferProvider guesses the provider from model ID patterns for the supported
// providers (gemini and llama-local). Returns "" when unrecognized.
func InferProvider(modelID string) string {
	if strings.HasPrefix(modelID, "gemini-") ||
		strings.HasPrefix(modelID, "gemini/") ||
		strings.HasPrefix(modelID, "gemma-4-") {
		return "gemini"
	}
	if strings.HasPrefix(modelID, "embeddinggemma-") ||
		strings.HasPrefix(modelID, "gemma4-") ||
		strings.HasPrefix(modelID, "bge-reranker-") {
		return "llama-local"
	}
	return ""
}

// InferModelType guesses embedding vs generation vs rerank from model ID.
func InferModelType(modelID string) string {
	lower := strings.ToLower(modelID)
	if strings.Contains(lower, "rerank") {
		return "rerank"
	}
	if strings.Contains(lower, "embed") {
		return "embedding"
	}
	return "generation"
}
