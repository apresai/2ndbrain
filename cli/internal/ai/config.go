package ai

import (
	"fmt"
	"math"
	"strings"
)

// AIConfig holds AI provider configuration from vault config.yaml.
type AIConfig struct {
	Provider           string `yaml:"provider" json:"provider"` // gemini, llama-local
	EmbeddingProvider  string `yaml:"embedding_provider,omitempty" json:"embedding_provider,omitempty"`
	GenerationProvider string `yaml:"generation_provider,omitempty" json:"generation_provider,omitempty"`
	EmbeddingModel     string `yaml:"embedding_model" json:"embedding_model"`
	GenerationModel    string `yaml:"generation_model" json:"generation_model"`
	Dimensions         int    `yaml:"dimensions" json:"dimensions"`
	// TaskPreset specifies the query instruction prefix preset for EmbeddingGemma:
	// "search", "code", "qa", or "none". Empty resolves to DefaultTaskPreset ("search").
	TaskPreset string `yaml:"task_preset,omitempty" json:"task_preset,omitempty"`
	// SimilarityThreshold is the minimum cosine similarity for a vector
	// search hit to be included in results. Below this, results are
	// treated as noise and dropped from the RRF merge so they don't pad
	// the output with low-quality neighbors. Default: 0.20.
	SimilarityThreshold float64 `yaml:"similarity_threshold" json:"similarity_threshold"`
	// BM25Weight / VectorWeight bias the hybrid-search RRF fusion toward keyword
	// or semantic recall. Each defaults to 1.0 (equal-weight RRF) when unset;
	// raise VectorWeight to favor the semantic channel. Resolved via
	// ResolveHybridWeights.
	BM25Weight   float64 `yaml:"bm25_weight,omitempty" json:"bm25_weight,omitempty"`
	VectorWeight float64 `yaml:"vector_weight,omitempty" json:"vector_weight,omitempty"`
	// RAGContextBudgetRunes / RAGNoteBudgetRunes bound how much retrieved note
	// text `ask` feeds the generator (parent-document context). Runes approx chars
	// (tokens approx runes/4). Each defaults when unset; resolved via
	// ResolveRAGContextBudget / ResolveRAGNoteBudget.
	RAGContextBudgetRunes int `yaml:"rag_context_budget,omitempty" json:"rag_context_budget,omitempty"`
	RAGNoteBudgetRunes    int `yaml:"rag_note_budget,omitempty" json:"rag_note_budget,omitempty"`
	// EmbedConcurrency caps simultaneous in-flight embedding requests during a
	// bulk embed / re-embed. 0 (unset) resolves to ProviderEmbedConcurrencyDefault
	// for the active provider; resolved via ResolveEmbedConcurrency.
	EmbedConcurrency int `yaml:"embed_concurrency,omitempty" json:"embed_concurrency,omitempty"`
	// ReasoningEffort is the thinking depth a reasoning-capable generation model
	// spends on a production request: "none", "minimal", "low", "medium",
	// "high", or "xhigh" (minimal on Gemini Helium; xhigh on Hydrogen, Helium,
	// and Neon; capped at "high" on Carbon/Argon).
	// Empty (the default) lets the model apply its own default. Read by Gemini.
	// Resolved via ResolveReasoningEffort.
	ReasoningEffort string       `yaml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
	Gemini          GeminiConfig `yaml:"gemini,omitempty" json:"gemini,omitempty"`
	// Rerank configures the optional cross-encoder rerank stage (default OFF);
	// resolved via RerankEnabled / ResolveRerankModel / ResolveRerankCandidateDocs.
	Rerank RerankConfig `yaml:"rerank,omitempty" json:"rerank,omitempty"`
	Llama  LlamaConfig  `yaml:"llama,omitempty" json:"llama,omitempty"`
}

// GeminiConfig holds settings for Google Cloud Vertex AI and Gemini API.
type GeminiConfig struct {
	Project     string `yaml:"project,omitempty" json:"project,omitempty"`
	Location    string `yaml:"location,omitempty" json:"location,omitempty"`
	APIKeyEnv   string `yaml:"api_key_env,omitempty" json:"api_key_env,omitempty"`
	UseVertexAI bool   `yaml:"use_vertex_ai,omitempty" json:"use_vertex_ai,omitempty"`
	AppLabel    string `yaml:"app_label,omitempty" json:"app_label,omitempty"`
	Disabled    bool   `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

// RerankConfig configures the optional local cross-encoder rerank stage that
// reorders hybrid-search candidates by cross-encoder relevance. Default OFF.
type RerankConfig struct {
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Provider optionally overrides ai.provider for reranking.
	Provider string `yaml:"provider,omitempty" json:"provider,omitempty"`
	// Model is the rerank model id; empty resolves to DefaultRerankModel.
	Model string `yaml:"model,omitempty" json:"model,omitempty"`
	// CandidateDocs is the over-fetch pool size; <=0 resolves to
	// DefaultRerankCandidateDocs.
	CandidateDocs int `yaml:"candidate_docs,omitempty" json:"candidate_docs,omitempty"`
}

// SetGenerationModel sets the generation model id.
func (c *AIConfig) SetGenerationModel(id string) {
	c.GenerationModel = id
}

// SetEmbeddingModel sets the embedding model id.
func (c *AIConfig) SetEmbeddingModel(id string) {
	c.EmbeddingModel = id
}

// SetRerankModel sets the rerank model id.
func (c *AIConfig) SetRerankModel(id string) {
	c.Rerank.Model = id
}

// EffectiveEmbeddingProvider returns the provider governing the embedding slot
// (ai.embedding_provider when set, otherwise ai.provider).
func (c AIConfig) EffectiveEmbeddingProvider() string {
	if c.EmbeddingProvider != "" {
		return c.EmbeddingProvider
	}
	return c.Provider
}

// EffectiveGenerationProvider returns the provider governing the generation slot
// (ai.generation_provider when set, otherwise ai.provider).
func (c AIConfig) EffectiveGenerationProvider() string {
	if c.GenerationProvider != "" {
		return c.GenerationProvider
	}
	return c.Provider
}

// EffectiveRerankProvider returns the provider governing the rerank slot
// (ai.rerank.provider when set, otherwise ai.provider).
func (c AIConfig) EffectiveRerankProvider() string {
	if c.Rerank.Provider != "" {
		return c.Rerank.Provider
	}
	return c.Provider
}

// IsMixedProviders reports whether embedding and generation resolve to distinct
// non-empty providers (e.g., local llama-local embeddings + cloud gemini generation).
func (c AIConfig) IsMixedProviders() bool {
	ep, gp := c.EffectiveEmbeddingProvider(), c.EffectiveGenerationProvider()
	return ep != "" && gp != "" && ep != gp
}

// ActiveProviders returns the deduplicated list of non-empty providers needed
// by the active embedding, generation, and (when enabled) rerank slots.
func (c AIConfig) ActiveProviders() []string {
	seen := make(map[string]bool, 3)
	var out []string
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	add(c.EffectiveEmbeddingProvider())
	add(c.EffectiveGenerationProvider())
	if c.RerankEnabled() {
		add(c.EffectiveRerankProvider())
	}
	if len(out) == 0 && c.Provider != "" {
		out = append(out, c.Provider)
	}
	return out
}

// GenerationRoute, EmbeddingRoute, and RerankRoute return the (provider, id)
// route key for each slot.
func (c AIConfig) GenerationRoute() RouteKey {
	return RouteKey{Provider: c.EffectiveGenerationProvider(), ID: c.GenerationModel}
}

func (c AIConfig) EmbeddingRoute() RouteKey {
	return RouteKey{Provider: c.EffectiveEmbeddingProvider(), ID: c.EmbeddingModel}
}

func (c AIConfig) RerankRoute() RouteKey {
	return RouteKey{Provider: c.EffectiveRerankProvider(), ID: c.ResolveRerankModel()}
}

// RerankEnabled reports whether the rerank stage is on.
func (c AIConfig) RerankEnabled() bool { return c.Rerank.Enabled }

// ResolveRerankModel returns the configured rerank model or the default.
func (c AIConfig) ResolveRerankModel() string {
	if c.Rerank.Model != "" {
		return c.Rerank.Model
	}
	return DefaultRerankModel
}

// ResolveRerankCandidateDocs returns the over-fetch pool size or the default.
func (c AIConfig) ResolveRerankCandidateDocs() int {
	if c.Rerank.CandidateDocs > 0 {
		return c.Rerank.CandidateDocs
	}
	return DefaultRerankCandidateDocs
}

// ResolveHybridWeights returns the BM25 and vector weights for RRF fusion, each
// defaulting to 1.0 (classic equal-weight RRF) when unset (<= 0) or non-finite.
func (c AIConfig) ResolveHybridWeights() (bm25, vector float64) {
	return normHybridWeight(c.BM25Weight), normHybridWeight(c.VectorWeight)
}

func normHybridWeight(w float64) float64 {
	if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
		return 1.0
	}
	return w
}

// ResolveEmbedConcurrency returns the number of simultaneous embedding requests
// for the bulk-embed worker pool: the configured value when > 0, else the
// per-provider default. Always >= 1.
func (c AIConfig) ResolveEmbedConcurrency(provider string) int {
	n := c.EmbedConcurrency
	if n <= 0 {
		n = ProviderEmbedConcurrencyDefault(provider)
	}
	if n < 1 {
		n = 1
	}
	return n
}

// ReasoningEfforts is the accepted set of ai.reasoning_effort values, in
// increasing depth. Empty is also accepted by config set and means "leave it
// to the model", which is why it is not a member here.
var ReasoningEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh"}

// IsValidReasoningEffort reports whether v names a reasoning depth, ignoring
// surrounding space and case. Empty is deliberately NOT valid: callers handle
// it separately as "unset, use the model default".
func IsValidReasoningEffort(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	for _, e := range ReasoningEfforts {
		if v == e {
			return true
		}
	}
	return false
}

// ResolveReasoningEffort returns the configured reasoning depth for a
// production generation, or "" when it is unset or unrecognized.
func (c AIConfig) ResolveReasoningEffort() string {
	v := strings.ToLower(strings.TrimSpace(c.ReasoningEffort))
	if IsValidReasoningEffort(v) {
		return v
	}
	return ""
}

// DefaultTaskPreset is the default query instruction preset for EmbeddingGemma.
const DefaultTaskPreset = "search"

// TaskPresets lists the canonical query instruction presets.
var TaskPresets = []string{"search", "code", "qa", "none"}

// IsValidTaskPreset reports whether v names a valid task preset, ignoring case
// and surrounding whitespace. Accepts "search", "code", "qa", "none", and alias "symmetric".
func IsValidTaskPreset(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "search", "code", "qa", "none", "symmetric":
		return true
	default:
		return false
	}
}

// ResolveTaskPreset returns the normalized task preset for query instruction formatting.
// If unset or unrecognized, returns DefaultTaskPreset ("search"). Alias "symmetric" maps to "none".
func (c AIConfig) ResolveTaskPreset() string {
	v := strings.ToLower(strings.TrimSpace(c.TaskPreset))
	switch v {
	case "code", "qa", "none":
		return v
	case "symmetric":
		return "none"
	case "search":
		return "search"
	default:
		return DefaultTaskPreset
	}
}

// RAG context (parent-document) budget defaults. Most notes are 1-8 KB so
// virtually all are fed whole; only an unusually long note is windowed around
// the matched section.
const (
	DefaultRAGContextBudgetRunes = 60000 // ~15k tokens total across all notes
	DefaultRAGNoteBudgetRunes    = 20000 // ~5k tokens per note
	DefaultRAGCandidateDocs      = 12    // over-fetch; the budget + DefaultRAGMaxNotes decide how many fit
	DefaultRAGMaxNotes           = 10    // hard cap on notes in the context, below the candidate over-fetch
)

const (
	// DefaultRerankModel is the local cross-encoder rerank model served by the
	// bundled llama.cpp engine.
	DefaultRerankModel = "bge-reranker-v2-m3"
	// DefaultRerankCandidateDocs is the over-fetch pool the reranker reorders:
	// retrieval returns this many candidates, the cross-encoder scores them, and
	// the caller's limit decides how many survive.
	DefaultRerankCandidateDocs = 50
)

// ResolveRAGContextBudget returns the total RAG context budget in runes,
// defaulting when unset (<= 0).
func (c AIConfig) ResolveRAGContextBudget() int {
	if c.RAGContextBudgetRunes > 0 {
		return c.RAGContextBudgetRunes
	}
	return DefaultRAGContextBudgetRunes
}

// ResolveRAGNoteBudget returns the per-note RAG context budget in runes,
// defaulting when unset (<= 0).
func (c AIConfig) ResolveRAGNoteBudget() int {
	if c.RAGNoteBudgetRunes > 0 {
		return c.RAGNoteBudgetRunes
	}
	return DefaultRAGNoteBudgetRunes
}

// LlamaConfig configures the bundled-engine provider ("llama-local"), which
// drives a local llama.cpp llama-server managed by the internal/llama supervisor.
type LlamaConfig struct {
	// EnginePath overrides the resolved llama-server binary (normally found as a
	// bundled sibling, in the cache, or on PATH).
	EnginePath string `yaml:"engine_path,omitempty" json:"engine_path,omitempty"`
	// GenEndpoint / EmbedEndpoint / RerankEndpoint pin a role's base URL instead
	// of resolving it from the running engine's sidecar. Normally empty; set for
	// a manually-started server or in tests.
	GenEndpoint    string `yaml:"gen_endpoint,omitempty" json:"gen_endpoint,omitempty"`
	EmbedEndpoint  string `yaml:"embed_endpoint,omitempty" json:"embed_endpoint,omitempty"`
	RerankEndpoint string `yaml:"rerank_endpoint,omitempty" json:"rerank_endpoint,omitempty"`
	// Disabled silences the provider in the catalog and GUI selection.
	// Absent == enabled. Ships disabled (opt-in).
	Disabled bool `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

// ProviderDisabled returns whether the named provider has been explicitly
// disabled in cfg. Unknown provider names return false (enabled by default).
func (cfg AIConfig) ProviderDisabled(name string) bool {
	switch name {
	case "gemini":
		return cfg.Gemini.Disabled
	case "llama-local":
		return cfg.Llama.Disabled
	}
	return false
}

// SetProviderDisabled sets the disabled flag for the named provider. Unknown
// provider names are a no-op. Pointer receiver: it mutates cfg.
func (cfg *AIConfig) SetProviderDisabled(name string, disabled bool) {
	switch name {
	case "gemini":
		cfg.Gemini.Disabled = disabled
	case "llama-local":
		cfg.Llama.Disabled = disabled
	}
}

// DefaultSimilarityThreshold is the conservative floor for semantic search.
const DefaultSimilarityThreshold = 0.20

// DefaultAIConfig returns sensible defaults. SimilarityThreshold is left at
// zero so ResolveSimilarityThresholdFull falls through to the active
// embedding model's RecommendedSimilarityThreshold (e.g., gemini-embedding-2 -> 0.60)
// instead of permanently shadowing it with the conservative global default.
func DefaultAIConfig() AIConfig {
	return AIConfig{
		Provider:        "gemini",
		EmbeddingModel:  "gemini-embedding-2",
		GenerationModel: "gemini-4-hydrogen",
		Dimensions:      768,
		Gemini: GeminiConfig{
			Project:     "",
			Location:    "us-central1",
			APIKeyEnv:   "GEMINI_API_KEY",
			UseVertexAI: false,
			AppLabel:    "2nb",
			Disabled:    false,
		},
		Llama: LlamaConfig{
			Disabled: true,
		},
	}
}

// ResolvedThresholdSource labels where ResolveSimilarityThreshold picked its
// value from.
type ResolvedThresholdSource string

const (
	ThresholdSourceVaultConfig     ResolvedThresholdSource = "vault config"
	ThresholdSourceUserCalibration ResolvedThresholdSource = "user calibration"
	ThresholdSourceModel           ResolvedThresholdSource = "model recommendation"
	ThresholdSourceDefault         ResolvedThresholdSource = "default"
)

// ResolveSimilarityThresholdFull returns the active minimum cosine similarity
// for semantic search along with the provenance of the chosen value:
//
//  1. Vault config (ai.similarity_threshold > 0)     -> ThresholdSourceVaultConfig
//  2. User catalog (global or per-vault models.yaml) -> ThresholdSourceUserCalibration
//  3. Builtin catalog recommendation                  -> ThresholdSourceModel
//  4. DefaultSimilarityThreshold                      -> ThresholdSourceDefault
//
// Pass vaultRoot="" when there's no open vault; the user-catalog layer is
// skipped in that case.
func (c AIConfig) ResolveSimilarityThresholdFull(vaultRoot string) (float64, ResolvedThresholdSource) {
	if c.SimilarityThreshold > 0 {
		return c.SimilarityThreshold, ThresholdSourceVaultConfig
	}
	ep := c.EffectiveEmbeddingProvider()
	if vaultRoot != "" {
		if t := userCatalogSimilarityThreshold(vaultRoot, ep, c.EmbeddingModel); t > 0 {
			return t, ThresholdSourceUserCalibration
		}
	}
	if t := RecommendedSimilarityThresholdFor(ep, c.EmbeddingModel); t > 0 {
		return t, ThresholdSourceModel
	}
	return DefaultSimilarityThreshold, ThresholdSourceDefault
}

// RecommendedSimilarityThresholdFor returns the builtin catalog's recommended
// threshold for (provider, modelID). Returns 0 when the model isn't in the
// catalog or has no recommendation.
func RecommendedSimilarityThresholdFor(provider, modelID string) float64 {
	if provider == "" || modelID == "" {
		return 0
	}
	for _, m := range BuiltinCatalog() {
		if m.Type == "embedding" && m.Provider == provider && m.ID == modelID {
			return m.RecommendedSimilarityThreshold
		}
	}
	return 0
}

func userCatalogSimilarityThreshold(vaultRoot, provider, modelID string) float64 {
	if row, _, ok := UserThresholdRow(vaultRoot, provider, modelID); ok {
		return row.RecommendedSimilarityThreshold
	}
	return 0
}

// EmbeddingDimensionsFor returns the declared output dimension for the
// embedding model (provider, modelID) from the merged catalog. Returns 0 when
// the model isn't in the catalog or declares no dimension.
func EmbeddingDimensionsFor(vaultRoot, provider, modelID string) int {
	if provider == "" || modelID == "" {
		return 0
	}
	if vaultRoot != "" {
		for _, m := range LoadUserCatalog(vaultRoot) {
			if m.Type == "embedding" && m.Provider == provider && m.ID == modelID && m.Dimensions > 0 {
				return m.Dimensions
			}
		}
	}
	for _, m := range BuiltinCatalog() {
		if m.Type == "embedding" && m.Provider == provider && m.ID == modelID && m.Dimensions > 0 {
			return m.Dimensions
		}
	}
	return 0
}

// SupportedDimensionsFor returns the Matryoshka output widths a model can emit
// (provider, modelID), from the merged catalog. Returns nil when the model
// declares none.
func SupportedDimensionsFor(vaultRoot, provider, modelID string) []int {
	if provider == "" || modelID == "" {
		return nil
	}
	if vaultRoot != "" {
		for _, m := range LoadUserCatalog(vaultRoot) {
			if m.Type == "embedding" && m.Provider == provider && m.ID == modelID && len(m.SupportedDimensions) > 0 {
				return m.SupportedDimensions
			}
		}
	}
	for _, m := range BuiltinCatalog() {
		if m.Type == "embedding" && m.Provider == provider && m.ID == modelID && len(m.SupportedDimensions) > 0 {
			return m.SupportedDimensions
		}
	}
	return nil
}

func catalogProviderFor(vaultRoot, modelType, modelID string) (string, bool) {
	if modelID == "" {
		return "", false
	}
	if vaultRoot != "" {
		for _, m := range LoadUserCatalog(vaultRoot) {
			if m.Type == modelType && m.ID == modelID {
				return m.Provider, true
			}
		}
	}
	for _, m := range BuiltinCatalog() {
		if m.Type == modelType && m.ID == modelID {
			return m.Provider, true
		}
	}
	return "", false
}

// IsRemovedProvider reports whether name refers to a legacy provider that was
// removed from 2nb (bedrock, openrouter, or ollama).
func IsRemovedProvider(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bedrock", "openrouter", "ollama":
		return true
	default:
		return false
	}
}

func removedProviderMessage(field, provider string) string {
	return fmt.Sprintf(
		"%s is set to removed provider %q; bedrock, openrouter, and ollama have been removed from 2nb. Switch to \"gemini\" or \"llama-local\" via `2nb ai setup` or `2nb config set ai.provider=gemini`.",
		field, strings.ToLower(strings.TrimSpace(provider)))
}

// Validate reports internal-consistency problems with the active AI selection
// that would silently break semantic search or generation.
//
// In addition to catalog provider mismatches, Validate flags configs that still
// reference removed providers (bedrock, openrouter, ollama) with an actionable
// migration error. Pass vaultRoot="" to validate against the builtin catalog only.
func (c AIConfig) Validate(vaultRoot string) []string {
	var issues []string
	if IsRemovedProvider(c.Provider) {
		issues = append(issues, removedProviderMessage("ai.provider", c.Provider))
	}
	if IsRemovedProvider(c.EmbeddingProvider) {
		issues = append(issues, removedProviderMessage("ai.embedding_provider", c.EmbeddingProvider))
	}
	if IsRemovedProvider(c.GenerationProvider) {
		issues = append(issues, removedProviderMessage("ai.generation_provider", c.GenerationProvider))
	}
	if IsRemovedProvider(c.Rerank.Provider) {
		issues = append(issues, removedProviderMessage("ai.rerank.provider", c.Rerank.Provider))
	}

	check := func(slot, activeProvider, override, modelID string) {
		if IsRemovedProvider(activeProvider) {
			return
		}
		p, ok := catalogProviderFor(vaultRoot, slot, modelID)
		if ok && p != activeProvider {
			if override != "" {
				issues = append(issues, fmt.Sprintf(
					"%s model %q belongs to provider %q but ai.%s_provider is %q, which cannot serve it; switch the %s model to a %q model, or set ai.%s_provider to %q.",
					slot, modelID, p, slot, activeProvider, slot, activeProvider, slot, p))
			} else {
				issues = append(issues, fmt.Sprintf(
					"%s model %q belongs to provider %q but ai.provider is %q, which cannot serve it; switch the %s model to a %q model, or set ai.%s_provider (or ai.provider) to %q.",
					slot, modelID, p, activeProvider, slot, activeProvider, slot, p))
			}
		}
	}
	check("embedding", c.EffectiveEmbeddingProvider(), c.EmbeddingProvider, c.EmbeddingModel)
	check("generation", c.EffectiveGenerationProvider(), c.GenerationProvider, c.GenerationModel)
	return issues
}
