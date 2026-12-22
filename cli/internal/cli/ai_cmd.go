package cli

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/apresai/2ndbrain/internal/ai"
	"github.com/apresai/2ndbrain/internal/llama"
	"github.com/apresai/2ndbrain/internal/output"
	"github.com/apresai/2ndbrain/internal/vault"
	"github.com/spf13/cobra"
)

var aiCmd = &cobra.Command{
	Use:   "ai",
	Short: "AI provider management",
	// Default action when invoked without a subcommand: show status.
	RunE: runAIStatus,
}

var aiStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show current AI provider status",
	RunE:  runAIStatus,
}

var aiEmbedCmd = &cobra.Command{
	Use:   "embed <text>",
	Short: "Generate embedding for text (debug/testing)",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runAIEmbed,
}

func init() {
	aiCmd.AddCommand(aiStatusCmd)
	aiCmd.AddCommand(aiEmbedCmd)
	aiCmd.GroupID = "ai"
	rootCmd.AddCommand(aiCmd)
}

type AIStatus struct {
	Provider           string `json:"provider"`
	EmbeddingProvider  string `json:"embedding_provider,omitempty"`
	GenerationProvider string `json:"generation_provider,omitempty"`
	EmbeddingModel     string `json:"embedding_model"`
	GenModel           string `json:"generation_model"`
	Dimensions         int    `json:"dimensions"`
	EmbedAvailable bool   `json:"embed_available"`
	GenAvailable   bool   `json:"gen_available"`
	// Rerank stage (optional cross-encoder that reorders hybrid candidates;
	// default off). RerankAvailable reflects a provider reachability probe.
	RerankEnabled   bool   `json:"rerank_enabled"`
	RerankModel     string `json:"rerank_model,omitempty"`
	RerankAvailable bool   `json:"rerank_available"`
	EmbeddingCount  int    `json:"embedding_count"`
	DocumentCount   int    `json:"document_count"`

	SimilarityThreshold       float64                    `json:"similarity_threshold"`
	SimilarityThresholdSource ai.ResolvedThresholdSource `json:"similarity_threshold_source"`

	// Portability fields — observed DB state (source of truth) plus
	// a derived status that callers can render without re-implementing
	// the decision table. These are the vault's self-describing answer
	// to "is this vault portable, and does it need reindexing?".
	VaultEmbeddingModels []string `json:"vault_embedding_models"` // DISTINCT embedding_model in DB
	VaultEmbeddingDim    int      `json:"vault_embedding_dim"`    // sampled BLOB length / 4
	VaultTotalDocs       int      `json:"vault_total_docs"`
	VaultEmbeddedDocs    int      `json:"vault_embedded_docs"`
	VaultEmbeddableDocs  int      `json:"vault_embeddable_docs"` // docs with content (embedded + awaiting); excludes empty notes. Status denominator.
	VaultEmptyDocs       int      `json:"vault_empty_docs"`      // empty/whitespace-only notes the embed pass skips (no chunk)
	PortabilityStatus    string   `json:"portability_status"`    // see derivePortability
	PortabilityAction    string   `json:"portability_action"`    // one-line fix hint

	// Providers surfaces per-provider readiness for the GUI's AI Hub
	// and the `ai status` pretty output. Each entry reflects configured
	// credentials, user disable flag, and a cheap reachability probe.
	Providers []ProviderStatus `json:"providers,omitempty"`

	// ModelAccess summarizes this account's persisted model-verification
	// state for the active provider (from `models verify` / `models test
	// --save` results in the user catalog). Nil when nothing was tested.
	ModelAccess *ModelAccessSummary `json:"model_access,omitempty"`

	// ActiveProviderDisabled flags the contradictory hand-edited state where
	// ai.<provider>.disabled is true for the ACTIVE provider. Disabled is
	// visibility-only (the provider still executes), but the GUI hides its
	// models everywhere, so surface it loudly. `config set ai.provider`
	// clears the flag, so only manual YAML edits produce this.
	ActiveProviderDisabled bool `json:"active_provider_disabled,omitempty"`

	// EmbedRetryAdvice is the concurrency hint when the last index rode out
	// throttled retries at a user-raised ai.embed_concurrency. Empty otherwise,
	// which is the common case: it never fires at the automatic setting.
	EmbedRetryAdvice string `json:"embed_retry_advice,omitempty"`
}

// ModelAccessSummary aggregates persisted per-account test outcomes.
type ModelAccessSummary struct {
	Verified       int    `json:"verified"`
	AccessDenied   int    `json:"access_denied"`
	OtherFailures  int    `json:"other_failures"`
	LastVerifiedAt string `json:"last_verified_at,omitempty"`
}

// summarizeModelAccess folds the user catalog's persisted test results for
// active providers into counts the GUI and `ai status` can render.
func summarizeModelAccess(vaultRoot string, providers ...string) *ModelAccessSummary {
	activeSet := make(map[string]bool, len(providers))
	for _, p := range providers {
		if p != "" {
			activeSet[p] = true
		}
	}
	var out ModelAccessSummary
	any := false
	for _, m := range ai.LoadUserCatalog(vaultRoot) {
		if !activeSet[m.Provider] || m.TestedAt == "" {
			continue
		}
		any = true
		switch {
		case m.TestError == "":
			out.Verified++
		case m.TestErrorCode == string(ai.TestErrAccessDenied):
			out.AccessDenied++
		default:
			out.OtherFailures++
		}
		if m.TestedAt > out.LastVerifiedAt {
			out.LastVerifiedAt = m.TestedAt
		}
	}
	if !any {
		return nil
	}
	return &out
}

// ProviderStatus is the GUI-facing shape of a single provider's health.
type ProviderStatus struct {
	Name          string `json:"name"`             // bedrock | openrouter | ollama
	ConfigPresent bool   `json:"config_present"`   // creds / endpoint configured
	Disabled      bool   `json:"disabled"`         // user explicitly silenced via ai.<provider>.disabled
	Reachable     bool   `json:"reachable"`        // cheap probe succeeded
	Reason        string `json:"reason,omitempty"` // human-readable "why not ready" when relevant
	Detail        string `json:"detail,omitempty"` // endpoint / region / env var name for UX
	// TokenSource is bedrock-only: env | file | keychain | none.
	TokenSource string `json:"token_source,omitempty"`
}

func runAIStatus(cmd *cobra.Command, args []string) error {
	v, err := openVault()
	if err != nil {
		return err
	}
	defer v.Close()

	initAIProviders(v)
	ctx := context.Background()
	cfg := v.Config.AI
	embedProvider := cfg.EffectiveEmbeddingProvider()
	genProvider := cfg.EffectiveGenerationProvider()

	threshold, thresholdSource := cfg.ResolveSimilarityThresholdFull(v.Root)
	status := AIStatus{
		Provider:                  cfg.Provider,
		EmbeddingProvider:         embedProvider,
		GenerationProvider:        genProvider,
		EmbeddingModel:            cfg.EmbeddingModel,
		GenModel:                  cfg.GenerationModel,
		Dimensions:                cfg.Dimensions,
		SimilarityThreshold:       threshold,
		SimilarityThresholdSource: thresholdSource,
	}

	status.RerankEnabled = cfg.RerankEnabled()
	if status.RerankEnabled {
		status.RerankModel = cfg.ResolveRerankModel()
	}
	emb, embErr := ai.DefaultRegistry.Embedder(embedProvider)
	gen, genErr := ai.DefaultRegistry.Generator(genProvider)
	var rr ai.RerankProvider
	var rrErr error
	if status.RerankEnabled {
		rr, rrErr = ai.DefaultRegistry.Reranker(cfg.EffectiveRerankProvider())
	}

	// Probe each role ONCE. The verdict is then carried to every place that
	// reports it (see providerReadiness) rather than re-derived, which for a
	// transient failure would miss the short cache TTL and probe again.
	var embedReady, genReady, rerankReady providerReadiness
	probes := []readinessProbe{}
	if embErr == nil {
		probes = append(probes, readinessProbe{emb, &embedReady})
	}
	if genErr == nil {
		probes = append(probes, readinessProbe{gen, &genReady})
	}
	if status.RerankEnabled && rrErr == nil {
		probes = append(probes, readinessProbe{rr, &rerankReady})
	}
	resolveReadinessAll(ctx, probes...)

	status.EmbedAvailable = embedReady.ready
	status.GenAvailable = genReady.ready
	status.RerankAvailable = rerankReady.ready

	// Count embeddings and documents
	status.EmbeddingCount, _ = v.DB.EmbeddingCount()
	var docCount int
	v.DB.Conn().QueryRow("SELECT COUNT(*) FROM documents").Scan(&docCount)
	status.DocumentCount = docCount

	// Portability state: observe the DB directly so status always
	// reflects reality (not drift-prone config cache).
	totalDocs, embeddedDocs, embeddableUnembedded, errCounts := v.DB.EmbeddingCounts()
	if errCounts != nil {
		slog.Warn("embedding counts query failed", "err", errCounts)
	}
	status.VaultTotalDocs = totalDocs
	status.VaultEmbeddedDocs = embeddedDocs
	// Embeddable = docs with real content (embedded + still-awaiting). Empty
	// notes (no chunk) are excluded so status surfaces show coverage over what
	// can actually be embedded, not a misleading gap against blank notes.
	status.VaultEmbeddableDocs = embeddedDocs + embeddableUnembedded
	status.VaultEmptyDocs = totalDocs - embeddedDocs - embeddableUnembedded
	status.VaultEmbeddingDim, _ = v.DB.SampleEmbeddingDim()
	status.VaultEmbeddingModels, _ = v.DB.DistinctEmbeddingModels()

	status.PortabilityStatus, status.PortabilityAction = derivePortability(
		cfg, emb, knownReadiness(embedReady),
		status.VaultEmbeddingDim, status.VaultEmbeddingModels, totalDocs, embeddedDocs, embeddableUnembedded,
		vault.CheckIndexFreshness(v.DB),
	)

	status.Providers = collectProviderStatus(ctx, cfg, embedReady, genReady)
	status.ModelAccess = summarizeModelAccess(v.Root, cfg.ActiveProviders()...)
	for _, p := range cfg.ActiveProviders() {
		if cfg.ProviderDisabled(p) {
			status.ActiveProviderDisabled = true
			break
		}
	}
	status.EmbedRetryAdvice = embedRetryAdvice(v)

	format := getFormat(cmd)
	if format != "" {
		return output.Write(os.Stdout, format, status)
	}

	models, err := loadVerifiedModelCatalog(ctx, cfg, v.Root)
	if err != nil {
		return err
	}
	embedModel, _ := lookupModelInfo(models, embedProvider, cfg.EmbeddingModel)
	genModel, _ := lookupModelInfo(models, genProvider, cfg.GenerationModel)

	// Pretty output
	if cfg.IsMixedProviders() {
		fmt.Printf("Provider:         mixed (embed: %s, generation: %s)\n", embedProvider, genProvider)
	} else {
		fmt.Printf("Provider:         %s\n", status.Provider)
	}
	if status.ActiveProviderDisabled {
		for _, p := range cfg.ActiveProviders() {
			if cfg.ProviderDisabled(p) {
				fmt.Printf("  ⚠ ai.%s.disabled is true for an ACTIVE provider. Disabled only hides its models\n"+
					"    from catalogs and dropdowns (it still executes), so the GUI and CLI will disagree.\n"+
					"    Fix: `2nb config set ai.%s.disabled false`\n", p, p)
			}
		}
	}
	fmt.Printf("Embedding model:  %s\n", status.EmbeddingModel)
	fmt.Printf("  pricing:        %s\n", ai.VerbosePriceLabel(embedModel))
	fmt.Printf("Generation model: %s\n", status.GenModel)
	fmt.Printf("  pricing:        %s\n", ai.VerbosePriceLabel(genModel))
	fmt.Printf("Dimensions:       %d\n", status.Dimensions)
	fmt.Printf("Embed ready:      %v\n", status.EmbedAvailable)
	fmt.Printf("Generation ready: %v\n", status.GenAvailable)
	if status.RerankEnabled {
		fmt.Printf("Rerank:           on — %s (ready: %v)\n", status.RerankModel, status.RerankAvailable)
	} else {
		fmt.Printf("Rerank:           off\n")
	}
	fmt.Printf("Documents:        %d\n", status.DocumentCount)
	// Denominator is embeddable docs (content-bearing); empty notes are hidden
	// so coverage reads cleanly against what can actually be embedded.
	fmt.Printf("Embeddings:       %d/%d\n", status.EmbeddingCount, status.VaultEmbeddableDocs)
	if status.EmbedRetryAdvice != "" {
		// The account is throttling and the user chose the concurrency that
		// causes it. Say both, with the number to change.
		fmt.Printf("Throttling:       %s\n", status.EmbedRetryAdvice)
	}
	fmt.Printf("Search threshold: %g (%s)\n", status.SimilarityThreshold, status.SimilarityThresholdSource)
	// A threshold 2nb decided to ignore has to be SAID, not silently dropped:
	// the user set a number, search stopped using it, and nothing else in the
	// output would tell them which file to look at.
	if notice := unstampedThresholdNotice(v.Root, embedProvider, cfg.EmbeddingModel); notice != "" {
		fmt.Print(notice)
	}
	if ma := status.ModelAccess; ma != nil && (ma.Verified > 0 || ma.AccessDenied > 0 || ma.OtherFailures > 0) {
		fmt.Printf("Model access:     %d verified, %d access denied, %d other failures (last verified %s; run `2nb models verify` to refresh)\n",
			ma.Verified, ma.AccessDenied, ma.OtherFailures, ma.LastVerifiedAt)
	}
	// Loud degradation: an asymmetric model (Nova) embeds queries
	// GENERIC_RETRIEVAL, which collapses the cosine scale (true matches land
	// ~0.25-0.45). A threshold above ~0.45 is almost certainly carried over from
	// the old symmetric embedding and will silently reject every semantic match,
	// degrading search to BM25-only. Flag it with the one-line fix.
	if ai.IsAsymmetricEmbeddingModel(status.EmbeddingModel) && status.SimilarityThreshold > 0.45 {
		fmt.Printf("  ⚠ threshold %g looks calibrated for the old symmetric embedding; semantic search\n"+
			"    will reject real matches. Fix: `2nb config set ai.similarity_threshold 0.25`.\n", status.SimilarityThreshold)
		// Name the cause instead of guessing at it. The old text always said
		// "or clear the saved calibration", which sent a user hunting for a
		// calibration that does not exist whenever the value came from the
		// builtin catalog or from vault config.
		switch status.SimilarityThresholdSource {
		case ai.ThresholdSourceUserCalibration:
			fmt.Printf("    It is a saved calibration: %s\n",
				thresholdCalibrationOrigin(v.Root, embedProvider, cfg.EmbeddingModel))
		case ai.ThresholdSourceVaultConfig:
			fmt.Printf("    It comes from ai.similarity_threshold in this vault's config.yaml.\n")
		default:
			fmt.Printf("    It is this model's built-in recommendation, so there is no calibration to clear.\n")
		}
	}

	// Vault embedding state (portability) — the authoritative "is this
	// vault ready to use here?" section. Always shown so the user never
	// has to hunt through debug logs to find out why search degraded.
	fmt.Println()
	fmt.Println("Vault Embedding State:")
	if status.VaultEmbeddingDim > 0 {
		modelStr := "(no model recorded)"
		if len(status.VaultEmbeddingModels) == 1 {
			modelStr = status.VaultEmbeddingModels[0]
		} else if len(status.VaultEmbeddingModels) > 1 {
			modelStr = fmt.Sprintf("mixed: %s", strings.Join(status.VaultEmbeddingModels, ", "))
		}
		fmt.Printf("  As-embedded:    %s (%dd), %d of %d docs\n", modelStr, status.VaultEmbeddingDim, status.VaultEmbeddedDocs, status.VaultEmbeddableDocs)
	} else {
		fmt.Printf("  As-embedded:    (no embeddings yet), %d docs\n", status.VaultEmbeddableDocs)
	}
	fmt.Printf("  Current cfg:    %s / %s (%dd)\n", embedProvider, cfg.EmbeddingModel, cfg.Dimensions)
	fmt.Printf("  Status:         %s\n", strings.ToUpper(strings.ReplaceAll(status.PortabilityStatus, "_", " ")))
	if status.PortabilityAction != "" {
		fmt.Printf("  Action:         %s\n", status.PortabilityAction)
	}

	// Provider snapshot — useful to see which are enabled / reachable at a glance.
	if len(status.Providers) > 0 {
		fmt.Println()
		fmt.Println("Providers:")
		for _, p := range status.Providers {
			state := "ready"
			switch {
			case p.Disabled:
				state = "disabled"
			case !p.ConfigPresent:
				state = "not configured"
			case !p.Reachable:
				state = "unreachable"
			}
			detail := ""
			if p.Detail != "" {
				detail = "  " + p.Detail
			}
			reason := ""
			if p.Reason != "" {
				reason = " — " + p.Reason
			}
			fmt.Printf("  %-11s %s%s%s\n", p.Name, state, detail, reason)
		}
	}

	// Suggest local alternative for paid providers
	if embedProvider != "ollama" && embedProvider != "llama-local" && ai.HasKnownPricing(embedModel) && !ai.IsExplicitlyFree(embedModel) {
		fmt.Fprintf(os.Stderr, "\nTip: run `2nb ai setup` for free on-device AI with Local Gemma (llama-local)\n")
	}

	return nil
}

// derivePortability inspects current config vs. observed DB state and
// returns a status label plus a one-line action hint. The labels are the
// stable public contract — Swift and automation consumers switch on
// these strings, so renames are a breaking change.
func derivePortability(cfg ai.AIConfig, embedder ai.EmbeddingProvider, embed readinessResolver, vaultDim int, vaultModels []string, totalDocs, embeddedDocs, embeddableUnembedded int, freshness vault.IndexFreshness) (status, action string) {
	embedProvider := cfg.EffectiveEmbeddingProvider()
	// Empty notes (no chunk) can never be embedded, so they're excluded from
	// every decision here and from the counts callers display (the embeddable
	// total = embeddedDocs+embeddableUnembedded). A vault whose only gap is
	// empty notes therefore reads clean, with no "stale" and no skipped-note
	// caveat. See DB.EmbeddingCounts.
	if totalDocs == 0 {
		return "empty_vault", "Create documents and run `2nb index` to build the search index."
	}
	if embeddedDocs == 0 {
		// No AI provider configured yet → keep the onboarding nudge, even when
		// the only docs so far are empty notes (saying "ok / fully embedded"
		// would be misleading when semantic search isn't set up at all).
		if embedProvider == "" {
			return "no_provider", "Run `2nb ai setup` to enable semantic search. Keyword search works today."
		}
		// Provider is set but nothing is embedded. If every doc is an empty
		// note there is nothing to embed — report healthy rather than sending
		// the user to `2nb index`, which would skip them again. Otherwise the
		// vault genuinely needs indexing.
		if embeddableUnembedded == 0 {
			return "ok", ""
		}
		return "unindexed", "Run `2nb index` to generate embeddings. Keyword search works today."
	}
	if embedProvider == "" {
		return "no_provider", "Run `2nb ai setup` to enable semantic search."
	}
	if embedder == nil {
		return "no_provider", fmt.Sprintf("Provider %q is configured but not registered. Run `2nb ai setup` to repair.", embedProvider)
	}
	// The LABEL is the stable contract (config_doctor and the macOS
	// VaultStatusView both switch on it); only the hint text changes, and it now
	// names the classified cause instead of listing every provider's likeliest
	// problem and leaving the user to guess which one applies.
	if r := embed(); !r.ready {
		return "provider_unavailable", r.hint(embedProvider)
	}
	providerDim := embedder.Dimensions()
	if providerDim != vaultDim {
		return "dimension_break", fmt.Sprintf("Vault was embedded with %dd vectors but current provider produces %dd. Run `2nb index --force-reembed` or switch provider back to the one that built this vault.", vaultDim, providerDim)
	}
	if len(vaultModels) > 1 {
		return "mixed", "Vault contains embeddings from multiple models. Run `2nb index --force-reembed` to normalize on the currently configured model."
	}
	if len(vaultModels) == 1 && vaultModels[0] != cfg.EmbeddingModel {
		return "model_mismatch", fmt.Sprintf("Vault was embedded with %q but config is %q (same dim, still usable). Run `2nb index` to re-embed on the next content change, or `--force-reembed` to refresh now.", vaultModels[0], cfg.EmbeddingModel)
	}
	// A newer 2nb changed chunking/embedding LOGIC at the same model+dimension —
	// undetectable above (model/dim match), but the stored vectors are stale. A
	// re-embed also re-chunks + catches up unembedded docs, so it takes precedence
	// over the mild "stale" catch-up below.
	if freshness.ReembedRecommended {
		return "upgrade_reembed_recommended", "A newer 2nb improved chunking/embeddings for this vault. Run `2nb index --force-reembed` to apply it."
	}
	if embeddableUnembedded > 0 {
		// Only count docs that *can* be embedded; empty notes are excluded so
		// the denominator and the "catch up" advice are both actionable.
		embeddable := embeddedDocs + embeddableUnembedded
		return "stale", fmt.Sprintf("%d of %d docs are embedded. Run `2nb index` to catch up.", embeddedDocs, embeddable)
	}
	// A newer 2nb changed index-only logic (FTS/link/tag extraction). Milder than a
	// re-embed and fixed by a plain reindex; surfaced after the embed-coverage
	// catch-up above, before a clean OK.
	if freshness.ReindexRecommended {
		return "upgrade_reindex_recommended", "A newer 2nb improved indexing for this vault. Run `2nb index` to apply it."
	}
	// All content-bearing docs are embedded. Any remaining docs are empty notes,
	// which are hidden from the status counts, so this reads as a clean OK.
	return "ok", ""
}

func runAIEmbed(cmd *cobra.Command, args []string) error {
	v, err := openVault()
	if err != nil {
		return err
	}
	defer v.Close()

	initAIProviders(v)
	ctx := context.Background()
	cfg := v.Config.AI

	embedProvider := cfg.EffectiveEmbeddingProvider()
	embedder, err := ai.DefaultRegistry.Embedder(embedProvider)
	if err != nil {
		return fmt.Errorf("no embedding provider: %w", err)
	}

	text := strings.Join(args, " ")
	if !flagPorcelain {
		fmt.Fprintf(os.Stderr, "Embedding %d chars via %s...\n", len(text), embedProvider)
	}

	vecs, err := embedder.Embed(ctx, []string{text})
	if err != nil {
		return fmt.Errorf("embed: %w", err)
	}

	format := getFormat(cmd)
	return output.Write(os.Stdout, format, vecs[0])
}

// collectProviderStatus returns a per-provider readiness snapshot for Bedrock,
// OpenRouter, Ollama, and llama-local. Used by `ai status --json` and the GUI's
// AI Hub. It reports every provider, not just the active one, so the UI can show
// "Ollama is running" while Bedrock is active.
//
// The probes are cheap: OpenRouter is a credentials check with no request at
// all, Ollama and llama-local are local endpoint pings, and Bedrock is one free
// control-plane call. active carries the ACTIVE provider's already-resolved
// verdict so it is not asked again (the cache would usually have served the
// repeat for free; carrying it also guarantees both surfaces report the SAME
// answer). A provider that is not the active one was never asked and resolves
// its own.
func slotVerdictFor(providerName string, cfg ai.AIConfig, embedReady providerReadiness, genActive ...providerReadiness) (providerReadiness, bool) {
	if cfg.EffectiveEmbeddingProvider() == providerName && embedReady.resolved {
		return embedReady, true
	}
	if len(genActive) > 0 && cfg.EffectiveGenerationProvider() == providerName && genActive[0].resolved {
		return genActive[0], true
	}
	return providerReadiness{}, false
}

func collectProviderStatus(ctx context.Context, cfg ai.AIConfig, embedReady, genReady providerReadiness) []ProviderStatus {
	out := []ProviderStatus{
		geminiProviderStatus(ctx, cfg, embedReady, genReady),
		bedrockProviderStatus(ctx, cfg, embedReady, genReady),
		openrouterProviderStatus(cfg),
		ollamaProviderStatus(ctx, cfg),
		llamaProviderStatus(ctx, cfg),
	}
	return out
}

func geminiProviderStatus(ctx context.Context, cfg ai.AIConfig, active providerReadiness, genActive ...providerReadiness) ProviderStatus {
	useVertex := cfg.Gemini.UseVertexAI
	project := ai.ResolveGCPProject(cfg.Gemini.Project)
	location := cfg.Gemini.Location
	if location == "" {
		location = "us-central1"
	}

	hasKey := ai.HasAPIKey("gemini") || os.Getenv("GEMINI_API_KEY") != ""
	var detail string
	if useVertex || project != "" {
		if project == "" {
			detail = fmt.Sprintf("vertex:true location:%s (no project configured)", location)
		} else {
			detail = fmt.Sprintf("project:%s location:%s (vertex:true)", project, location)
		}
	} else if hasKey {
		detail = "APIKey:GEMINI_API_KEY"
	} else {
		detail = "unconfigured (set GEMINI_API_KEY or configure Vertex AI)"
	}

	s := ProviderStatus{
		Name:          "gemini",
		Disabled:      cfg.Gemini.Disabled,
		ConfigPresent: useVertex || project != "" || hasKey,
		Detail:        detail,
	}
	if s.Disabled {
		s.Reason = "disabled in vault config"
		return s
	}

	if v, ok := slotVerdictFor("gemini", cfg, active, genActive...); ok {
		s.Reachable = v.ready
		s.Reason = v.shortReason()
		return s
	}
	if emb, err := ai.DefaultRegistry.Embedder("gemini"); err == nil {
		r := resolveReadiness(ctx, emb)
		s.Reachable = r.ready
		s.Reason = r.shortReason()
	} else {
		if ai.CheckGeminiCredentials(ctx, cfg.Gemini) {
			s.Reachable = true
		} else {
			s.Reason = "credentials missing or unreachable"
		}
	}
	return s
}

// llamaProviderStatus reports readiness of the bundled-engine "llama-local"
// provider: whether the engine binary is locatable, and whether any engine role
// is running or ready for on-demand startup from cached weights.
func llamaProviderStatus(ctx context.Context, cfg ai.AIConfig) ProviderStatus {
	s := ProviderStatus{
		Name:     "llama-local",
		Disabled: cfg.Llama.Disabled,
	}
	enginePath := llama.LocateEngine(cfg.Llama.EnginePath)
	s.ConfigPresent = enginePath != ""
	if enginePath == "" {
		s.Detail = "engine not installed"
		s.Reason = "llama-server not found"
		return s
	}
	s.Detail = enginePath
	if s.Disabled {
		s.Reason = "disabled in vault config"
		return s
	}
	for _, r := range llama.Status(ctx).Roles {
		if r.Healthy {
			s.Reachable = true
			break
		}
	}
	if !s.Reachable {
		embedModel := llama.DefaultEmbedModelID
		if cfg.EffectiveEmbeddingProvider() == "llama-local" && cfg.EmbeddingModel != "" {
			embedModel = cfg.EmbeddingModel
		}
		genModel := "gemma4-e2b"
		if cfg.EffectiveGenerationProvider() == "llama-local" && cfg.GenerationModel != "" {
			genModel = cfg.GenerationModel
		}
		if llama.RoleCanStart(llama.RoleEmbed, embedModel) || llama.RoleCanStart(llama.RoleGen, genModel) {
			s.Reachable = true
		} else {
			s.Reason = "local model weights not downloaded"
		}
	}
	return s
}

func bedrockProviderStatus(ctx context.Context, cfg ai.AIConfig, active providerReadiness, genActive ...providerReadiness) ProviderStatus {
	resolved := ai.ResolveBedrockConfig(cfg.Bedrock)
	_, src := ai.ResolveBedrockToken()
	detail := resolved.Region
	if src != ai.BedrockTokenNone {
		detail = resolved.Region + " token:" + string(src)
	}
	s := ProviderStatus{
		Name:          "bedrock",
		Disabled:      cfg.Bedrock.Disabled,
		ConfigPresent: resolved.Region != "",
		Detail:        detail,
		TokenSource:   string(src),
	}
	if s.Disabled {
		s.Reason = "disabled in vault config"
		return s
	}
	if !s.ConfigPresent {
		s.Reason = "region not set (ai.bedrock.region)"
		return s
	}
	// Reuse only a verdict that was actually PROBED for the active slot.
	if v, ok := slotVerdictFor("bedrock", cfg, active, genActive...); ok {
		s.Reachable = v.ready
		s.Reason = v.shortReason()
		return s
	}
	if emb, err := ai.DefaultRegistry.Embedder("bedrock"); err == nil {
		r := resolveReadiness(ctx, emb)
		s.Reachable = r.ready
		s.Reason = r.shortReason()
	} else {
		s.Reason = "bedrock not registered (check ai.provider setup)"
	}
	return s
}

func openrouterProviderStatus(cfg ai.AIConfig) ProviderStatus {
	s := ProviderStatus{
		Name:          "openrouter",
		Disabled:      cfg.OpenRouter.Disabled,
		ConfigPresent: ai.HasAPIKey("openrouter"),
		Detail:        cfg.OpenRouter.APIKeyEnv,
	}
	if s.Disabled {
		s.Reason = "disabled in vault config"
		return s
	}
	if !s.ConfigPresent {
		s.Reason = "no API key (set $OPENROUTER_API_KEY or run `2nb config set-key openrouter`)"
		return s
	}
	// Having a key implies we can hit the API; we don't ping live here
	// to keep `ai status` fast. The Hub's test action will surface real
	// network issues when the user runs a probe.
	s.Reachable = true
	return s
}

func ollamaProviderStatus(ctx context.Context, cfg ai.AIConfig) ProviderStatus {
	endpoint := cfg.Ollama.Endpoint
	if endpoint == "" {
		endpoint = "http://localhost:11434"
	}
	s := ProviderStatus{
		Name:          "ollama",
		Disabled:      cfg.Ollama.Disabled,
		ConfigPresent: true, // endpoint always has a default
		Detail:        endpoint,
	}
	if s.Disabled {
		s.Reason = "disabled in vault config"
		return s
	}
	// Cheap HTTP probe regardless of provider registration — users want
	// to see "Ollama is running" even if Bedrock is the currently-active
	// provider, so we don't gate on DefaultRegistry.
	reqCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, "GET", endpoint+"/api/tags", nil)
	if err == nil {
		resp, reqErr := http.DefaultClient.Do(req)
		if reqErr == nil {
			resp.Body.Close()
			s.Reachable = resp.StatusCode < 500
		}
	}
	if !s.Reachable {
		s.Reason = "not running on " + endpoint
	}
	return s
}

// unstampedThresholdNotice reports a recommended_similarity_threshold sitting in
// a user catalog that 2nb no longer applies, or "" when there is none.
//
// Until 0.22.2 an unstamped value that differed from the builtin was treated as
// a calibration written before provenance existed. That heuristic read a mirror
// of a RETIRED builtin as a measurement, so a Nova row carrying 0.65 (2nb's own
// recommendation until June 2026, now 2.6x the current 0.25) silently rejected
// every semantic match. Only a stamp counts now, and the cost of that is that a
// real pre-stamp calibration stops applying: this notice is what keeps that
// from being invisible. It names the file, the value, and the two commands that
// re-save it with provenance.
//
// Two lines rather than one, so neither wraps past a terminal width.
func unstampedThresholdNotice(vaultRoot, provider, modelID string) string {
	row, scope, ok := ai.UnstampedThresholdRow(vaultRoot, provider, modelID)
	if !ok {
		return ""
	}
	path, err := ai.CatalogPathForScope(scope, vaultRoot)
	if err != nil {
		path = string(scope) + " catalog"
	}
	slog.Info("ignored an unstamped similarity threshold",
		"path", path, "provider", provider, "model", modelID,
		"threshold", row.RecommendedSimilarityThreshold, "scope", string(scope))
	return fmt.Sprintf(
		"  note: recommended_similarity_threshold %g on the %s row in %s is ignored since 0.22.2:\n"+
			"    it carries no threshold_source stamp, so it cannot be told apart from a copy of an\n"+
			"    older built-in value. To keep it, run `2nb models calibrate --save`, or\n"+
			"    `2nb models add %s --similarity-threshold %g`.\n",
		row.RecommendedSimilarityThreshold, modelID, path, modelID, row.RecommendedSimilarityThreshold)
}

// thresholdCalibrationOrigin says where a resolved "user calibration" similarity
// threshold physically lives, so `ai status` can name the file to edit. Only a
// STAMPED row can resolve as a calibration (ai.IsUserThreshold), so there is one
// message: the branch that described an unstamped pre-stamp value is gone with
// the value-comparison heuristic that used to admit one. An unstamped row is
// reported separately, by unstampedThresholdNotice, as a value 2nb ignored.
func thresholdCalibrationOrigin(vaultRoot, provider, modelID string) string {
	// The SAME lookup the resolver uses, deliberately. This used to call
	// UserCatalogRouteToPreserve, which needs a UNIQUE stored row for the model,
	// while the resolver takes the first matching row: with two stored routes
	// the message said "no user-catalog row carries it" about a value the
	// resolver was actively using.
	_, scope, ok := ai.UserThresholdRow(vaultRoot, provider, modelID)
	if !ok {
		return "no user-catalog row carries it; check ai.similarity_threshold in this vault's config.yaml."
	}
	path, err := ai.CatalogPathForScope(scope, vaultRoot)
	if err != nil {
		path = string(scope) + " catalog"
	}
	return fmt.Sprintf("recommended_similarity_threshold on the %s row in %s (saved by `2nb models calibrate --save` or `2nb models add`). Remove that key to fall back to the built-in value.", modelID, path)
}
