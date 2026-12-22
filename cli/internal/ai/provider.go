package ai

import (
	"context"
	"sort"
)

// KnownProviders is the canonical list of AI providers 2nb supports.
// Used by shell completion, wizard defaults, and test assertions.
var KnownProviders = []string{"gemini", "llama-local"}

// IsKnownProvider reports whether name is one of the providers 2nb supports.
func IsKnownProvider(name string) bool {
	for _, p := range KnownProviders {
		if p == name {
			return true
		}
	}
	return false
}

// Embedding purposes. Asymmetric models like Google Gemini and EmbeddingGemma
// embed stored documents and search queries differently. PurposeIndex is the
// default (stored content); PurposeQuery is for the query side of retrieval.
const (
	PurposeIndex     = "index"
	PurposeQuery     = "query"
	PurposeQueryText = "query_text"
)

// EmbedConfig is the resolved set of per-request embedding options.
// Zero value = stored-document defaults (PurposeIndex, model's default dimension).
type EmbedConfig struct {
	Purpose   string // PurposeIndex (default) or PurposeQuery
	Dimension int    // 0 = the model/config default
	Title     string // optional title for document embeddings (e.g. Gemini RETRIEVAL_DOCUMENT)
}

// EmbedOption tunes a single Embed call.
type EmbedOption func(*EmbedConfig)

// WithPurpose sets the embedding purpose (PurposeIndex / PurposeQuery).
func WithPurpose(p string) EmbedOption { return func(c *EmbedConfig) { c.Purpose = p } }

// WithDimension overrides the output embedding dimension for this call. 0 = default.
func WithDimension(d int) EmbedOption { return func(c *EmbedConfig) { c.Dimension = d } }

// WithTitle sets the document title for asymmetric document indexing.
func WithTitle(title string) EmbedOption { return func(c *EmbedConfig) { c.Title = title } }

// ResolveEmbedOptions folds options into an EmbedConfig with PurposeIndex default.
func ResolveEmbedOptions(opts ...EmbedOption) EmbedConfig {
	cfg := EmbedConfig{Purpose: PurposeIndex}
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

// EmbeddingProvider generates vector embeddings from text.
type EmbeddingProvider interface {
	Name() string
	Embed(ctx context.Context, texts []string, opts ...EmbedOption) ([][]float32, error)
	Dimensions() int
	Available(ctx context.Context) bool
	ListModels(ctx context.Context) ([]ModelInfo, error)
}

// GenerationProvider generates text from prompts.
type GenerationProvider interface {
	Name() string
	Generate(ctx context.Context, prompt string, opts GenOpts) (string, error)
	Available(ctx context.Context) bool
	ListModels(ctx context.Context) ([]ModelInfo, error)
}

// RerankHit is one reranked candidate: the index into the input document slice
// and the model's relevance score, best-first.
type RerankHit struct {
	Index int
	Score float64
}

// RerankProvider reorders a candidate document set by relevance to a query with
// a cross-encoder. Unlike EmbeddingProvider it consumes raw text, not vectors,
// so it is fully decoupled from the embedder. topN bounds how many hits come
// back (0 = all).
type RerankProvider interface {
	Name() string
	Rerank(ctx context.Context, query string, docs []string, topN int) ([]RerankHit, error)
	Available(ctx context.Context) bool
}

// GenUsage is the token usage of one generation, as reported by the provider.
type GenUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// UsageGenerator is an optional extension a GenerationProvider may implement to
// report a generation's real token usage. `ask`/RAG records it for the
// observatory; providers that don't implement it fall back to a chars/4 estimate.
type UsageGenerator interface {
	GenerateWithUsage(ctx context.Context, prompt string, opts GenOpts) (string, GenUsage, error)
}

// AvailabilityReporter is an optional interface a provider may implement
// alongside Available: it answers the same question and additionally reports
// why an unavailable provider is unavailable, as a TestErrorCode.
type AvailabilityReporter interface {
	AvailableDetail(ctx context.Context) (bool, TestErrorCode)
}

// Availability asks a provider whether it is ready, and why not when it can
// say. The code is "" for a ready provider and for one that cannot explain itself.
func Availability(ctx context.Context, p any) (bool, TestErrorCode) {
	if r, ok := p.(AvailabilityReporter); ok {
		return r.AvailableDetail(ctx)
	}
	if a, ok := p.(interface {
		Available(context.Context) bool
	}); ok {
		return a.Available(ctx), ""
	}
	return false, ""
}

// Ptr returns a pointer to v. Use for optional GenOpts fields like Temperature.
func Ptr[T any](v T) *T { return &v }

// GenOpts configures text generation.
type GenOpts struct {
	Temperature  *float64 // nil = omit (model uses its default); non-nil = send this value
	MaxTokens    int
	SystemPrompt string
	// ReasoningEffort tunes reasoning-model effort ("none" | "minimal" | "low" |
	// "medium" | "high" | "xhigh"). Read by Gemini models; llama-local ignores it.
	ReasoningEffort string
}

// GenOption tunes the GenOpts a pipeline helper builds internally (RAG,
// CondenseQuestion).
type GenOption func(*GenOpts)

// WithReasoningEffort sets the reasoning depth of a pipeline generation. An
// empty effort is a no-op, leaving the reasoning field unset so the model's
// default applies.
func WithReasoningEffort(effort string) GenOption {
	return func(o *GenOpts) {
		if effort != "" {
			o.ReasoningEffort = effort
		}
	}
}

func applyGenOptions(base GenOpts, opts []GenOption) GenOpts {
	for _, o := range opts {
		if o != nil {
			o(&base)
		}
	}
	return base
}

// ModelTier indicates whether a model has a verified API harness in 2nb.
type ModelTier string

const (
	// TierVerified means 2nb has tested this model's invoke format and it works.
	TierVerified ModelTier = "verified"
	// TierUserVerified means the user's own catalog (or a passing `models test --save`)
	// has recorded that this model works for them.
	TierUserVerified ModelTier = "user_verified"
	// TierUnverified means the vendor API lists this model but 2nb hasn't built/tested a harness for it.
	TierUnverified ModelTier = "unverified"
)

// ModelInfo describes an available model. Both json and yaml tags are set:
// JSON is used for CLI --json output and vendor API payloads; YAML is used
// for the user catalog file at ~/.config/2nb/models.yaml.
type ModelInfo struct {
	ID       string `json:"id" yaml:"id"`
	Name     string `json:"name" yaml:"name,omitempty"`
	Provider string `json:"provider" yaml:"provider"`
	Type     string `json:"type" yaml:"type"` // "embedding", "generation", or "rerank"
	// UI identity fields are derived at catalog-list time from ID+Provider.
	// They are JSON-only so user catalogs keep the canonical minimal schema.
	Vendor         string `json:"vendor,omitempty" yaml:"-"`
	VendorDisplay  string `json:"vendor_display,omitempty" yaml:"-"`
	Family         string `json:"family,omitempty" yaml:"-"`
	VersionSortKey string `json:"version_sort_key,omitempty" yaml:"-"`
	Dimensions     int    `json:"dimensions,omitempty" yaml:"dimensions,omitempty"`
	ContextLen     int    `json:"context_length,omitempty" yaml:"context_length,omitempty"`
	// SupportedDimensions lists every output dimension a Matryoshka embedding
	// model accepts. Empty = only Dimensions.
	SupportedDimensions []int `json:"supported_dimensions,omitempty" yaml:"supported_dimensions,omitempty"`
	// Modalities lists the input modalities an embedding model accepts. Empty = text only.
	Modalities []string `json:"modalities,omitempty" yaml:"modalities,omitempty"`
	// RecommendedSimilarityThreshold is the suggested minimum cosine similarity
	// for semantic search with this embedding model. Only meaningful for
	// Type="embedding". Zero means fall back to ai.DefaultSimilarityThreshold.
	RecommendedSimilarityThreshold float64 `json:"recommended_similarity_threshold,omitempty" yaml:"recommended_similarity_threshold,omitempty"`
	PriceIn                        float64 `json:"price_input_per_million" yaml:"price_input_per_million,omitempty"`
	PriceOut                       float64 `json:"price_output_per_million" yaml:"price_output_per_million,omitempty"`
	PriceRequest                   float64 `json:"price_per_request,omitempty" yaml:"price_per_request,omitempty"`
	Local                          bool    `json:"local" yaml:"local,omitempty"`

	// Tier indicates whether 2nb has a verified harness for this model.
	Tier ModelTier `json:"tier,omitempty" yaml:"tier,omitempty"`
	// ReleaseDate is the model's known or inferred release date (YYYY-MM-DD)
	// when available, used to sort discovered Gemini models newest first.
	ReleaseDate string `json:"release_date,omitempty" yaml:"release_date,omitempty"`
	// Recommended marks a curated pick: the short list of models 2nb suggests
	// per provider.
	Recommended bool `json:"recommended,omitempty" yaml:"recommended,omitempty"`
	// Active is true when this model is currently configured.
	Active bool `json:"active,omitempty" yaml:"-"`
	// Reachable indicates provider connectivity: nil=unchecked, true/false=probed.
	Reachable *bool `json:"reachable,omitempty" yaml:"-"`
	// CredsOK indicates credential availability: nil=N/A or unchecked.
	CredsOK *bool `json:"credentials,omitempty" yaml:"-"`
	// ConfigHint shows how to switch to this model.
	ConfigHint string `json:"config_hint,omitempty" yaml:"config_hint,omitempty"`
	// RateLimitRPS is the known rate limit in requests per second (0=unknown).
	RateLimitRPS float64 `json:"rate_limit_rps,omitempty" yaml:"rate_limit_rps,omitempty"`
	// RateLimitTPM is the known rate limit in tokens per minute (0=unknown).
	RateLimitTPM int `json:"rate_limit_tpm,omitempty" yaml:"rate_limit_tpm,omitempty"`
	// Notes contains caveats about the model.
	Notes string `json:"notes,omitempty" yaml:"notes,omitempty"`
	// PriceSource records which layer supplied the pricing: "builtin", "bundled",
	// "user", "vendor". Empty when price fields are zero/unknown.
	PriceSource string `json:"price_source,omitempty" yaml:"price_source,omitempty"`
	// PriceOverride is set when a user explicitly wants their price fields to
	// override builtin or vendor pricing, including explicit zero-cost entries.
	PriceOverride bool `json:"price_override,omitempty" yaml:"price_override,omitempty"`
	// ThresholdSource records who authored RecommendedSimilarityThreshold on a
	// user-catalog row. The only value ever written is ThresholdSourceUser.
	ThresholdSource string `json:"threshold_source,omitempty" yaml:"threshold_source,omitempty"`
	// AuthoredFacts names the model facts on this row that the user typed, from
	// the closed set FactName / FactDimensions / FactContextLen, sorted and
	// deduplicated.
	AuthoredFacts []string `json:"authored_facts,omitempty" yaml:"authored_facts,omitempty"`
	// TestedAt is an ISO-8601 timestamp recorded when the model last ran
	// `2nb models test`. Present only on user-catalog entries.
	TestedAt string `json:"tested_at,omitempty" yaml:"tested_at,omitempty"`

	// InvokeStrategy names the API dialect used to call this model (see the
	// Strategy* constants). Empty means "use the provider's default path".
	InvokeStrategy string `json:"invoke_strategy,omitempty" yaml:"invoke_strategy,omitempty"`

	// Endpoint is a full endpoint URL override when needed. Normally empty.
	Endpoint string `json:"endpoint,omitempty" yaml:"endpoint,omitempty"`

	// TestLatencyMs is the latency of the last passing test probe, in
	// milliseconds. Paired with TestedAt; 0 when no test has succeeded.
	TestLatencyMs int64 `json:"test_latency_ms,omitempty" yaml:"test_latency_ms,omitempty"`

	// TestError holds the failure reason from the most recent test attempt.
	// Non-empty iff the last attempt failed; TestedAt then reflects the
	// failure time.
	TestError string `json:"test_error,omitempty" yaml:"test_error,omitempty"`

	// TestErrorCode classifies TestError into the stable TestErrorCode
	// vocabulary. Empty when the last test passed or the model was never tested.
	TestErrorCode string `json:"test_error_code,omitempty" yaml:"test_error_code,omitempty"`

	// Benchmark is the most-recent benchmark summary for this model. Nil
	// when the model has never been benchmarked.
	Benchmark *BenchmarkSummary `json:"benchmark,omitempty" yaml:"benchmark,omitempty"`

	// Enabled controls whether this model appears in selection dropdowns.
	// Nil ("unset") defers to the tier default (verified / user_verified =
	// visible, unverified = hidden).
	Enabled *bool `json:"enabled,omitempty" yaml:"enabled,omitempty"`

	// Compatible reports whether this binary knows how to invoke the model's
	// declared provider/type path. CompatibilityReason explains false values.
	Compatible          bool   `json:"compatible" yaml:"-"`
	CompatibilityReason string `json:"compatibility_reason,omitempty" yaml:"-"`

	// Working is the "this account can actually use it" flag.
	Working bool `json:"working" yaml:"-"`
}

// BenchmarkSummary is the most-recent benchmark snapshot for a model,
// stored inline in the catalog for fast dropdown / wizard rendering.
type BenchmarkSummary struct {
	RanAt         string  `json:"ran_at,omitempty" yaml:"ran_at,omitempty"`
	AvgLatencyMs  int64   `json:"avg_latency_ms,omitempty" yaml:"avg_latency_ms,omitempty"`
	QualityScore  float64 `json:"quality_score,omitempty" yaml:"quality_score,omitempty"`
	VaultDocCount int     `json:"vault_doc_count,omitempty" yaml:"vault_doc_count,omitempty"`
}

// DefaultGenOpts returns sensible defaults for generation.
func DefaultGenOpts() GenOpts {
	return GenOpts{
		Temperature: Ptr(0.1),
		MaxTokens:   1024,
	}
}

// ThresholdSourceUser is the only value ever written to
// ModelInfo.ThresholdSource.
const ThresholdSourceUser = "user"

// The closed set of values ModelInfo.AuthoredFacts may hold.
const (
	FactName       = "name"
	FactDimensions = "dimensions"
	FactContextLen = "context_length"
)

// AuthoredFactNames is the closed set in canonical order.
func AuthoredFactNames() []string { return []string{FactName, FactDimensions, FactContextLen} }

// HasAuthoredFact reports whether the user typed this row's value for one
// named fact.
func HasAuthoredFact(m ModelInfo, fact string) bool {
	for _, f := range m.AuthoredFacts {
		if f == fact {
			return true
		}
	}
	return false
}

// WithAuthoredFacts returns the list plus the named facts, sorted and
// deduplicated.
func WithAuthoredFacts(list []string, facts ...string) []string {
	seen := make(map[string]bool, len(list)+len(facts))
	out := make([]string, 0, len(list)+len(facts))
	for _, f := range append(append([]string{}, list...), facts...) {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsUserThreshold reports whether a raw user-catalog row's
// recommended_similarity_threshold is the user's own calibration rather than a
// copy of the builtin recommendation.
func IsUserThreshold(m ModelInfo) bool {
	return m.RecommendedSimilarityThreshold > 0 && m.ThresholdSource == ThresholdSourceUser
}
