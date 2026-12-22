package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/apresai/2ndbrain/internal/ai"
	"github.com/apresai/2ndbrain/internal/vault"
	"github.com/spf13/cobra"
)

var (
	useProvider   string
	useModelType  string
	useThinking   string
	useDimensions int
	useTest       bool
	useScope      string
)

var modelsUseCmd = &cobra.Command{
	Use:   "use <model-id>",
	Short: "Select and configure a builtin or discovered model in one command",
	Long: `Switches the active embedding, generation, or rerank slot to <model-id>
in one atomic config write. If <model-id> comes from live vendor discovery and
is not yet in your user catalog, it is saved automatically with its routing
hints. Pass --test to probe the model live before updating config.yaml.`,
	Example: `  2nb models use gemini-4-neon --test
  2nb models use gemini-helium --thinking minimal
  2nb models use gemini-embedding-2 --dimensions 768`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeModelIDs,
	RunE:              runModelsUse,
}

func init() {
	modelsUseCmd.Flags().StringVar(&useProvider, "provider", "", "Provider: gemini, bedrock, openrouter, ollama, llama-local (auto-detected if omitted)")
	modelsUseCmd.Flags().StringVar(&useModelType, "type", "", "Model type: embedding, generation, or rerank (auto-detected if omitted)")
	modelsUseCmd.Flags().StringVar(&useThinking, "thinking", "", "Reasoning effort for generation models: none, minimal, low, medium, high, xhigh")
	modelsUseCmd.Flags().StringVar(&useThinking, "effort", "", "Alias for --thinking")
	modelsUseCmd.Flags().IntVar(&useDimensions, "dimensions", 0, "Embedding output dimensions (embedding models only)")
	modelsUseCmd.Flags().BoolVar(&useTest, "test", false, "Probe the model live before saving config; abort on failure")
	modelsUseCmd.Flags().StringVar(&useScope, "scope", "vault", "Catalog scope for persisting newly discovered models or --test verdicts: vault or global")
	_ = modelsUseCmd.RegisterFlagCompletionFunc("provider", completeProviders)
	_ = modelsUseCmd.RegisterFlagCompletionFunc("type", completeModelTypes)
	_ = modelsUseCmd.RegisterFlagCompletionFunc("scope", completeCatalogScopes)
	modelsCmd.AddCommand(modelsUseCmd)
}

// ModelsUseResult is the structured record emitted by `2nb models use`.
type ModelsUseResult struct {
	Action          string `json:"action"`
	Provider        string `json:"provider"`
	Slot            string `json:"slot"`
	Model           string `json:"model"`
	Dimensions      int    `json:"dimensions,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	DiscoveredAdded bool   `json:"discovered_added,omitempty"`
	Tested          bool   `json:"tested,omitempty"`
	ReembedNeeded   bool   `json:"reembed_needed,omitempty"`
	Note            string `json:"note,omitempty"`
}

func runModelsUse(cmd *cobra.Command, args []string) error {
	if err := refuseBodylessFormat(cmd, "models use"); err != nil {
		return err
	}

	thinkingChanged := cmd.Flags().Changed("thinking") || cmd.Flags().Changed("effort")
	dimsChanged := cmd.Flags().Changed("dimensions")

	if thinkingChanged {
		t := strings.ToLower(strings.TrimSpace(useThinking))
		if t != "" && !ai.IsValidReasoningEffort(t) {
			return exitWithError(ExitValidation, fmt.Sprintf("invalid --thinking value %q (want one of: %s, or empty to reset)", useThinking, strings.Join(ai.ReasoningEfforts, ", ")))
		}
	}
	if useModelType != "" && useModelType != "embedding" && useModelType != "generation" && useModelType != "rerank" {
		return exitWithError(ExitValidation, fmt.Sprintf("invalid --type %q (want embedding, generation, or rerank)", useModelType))
	}
	if dimsChanged && useDimensions <= 0 {
		return exitWithError(ExitValidation, "--dimensions must be a positive integer")
	}

	scope := ai.UserCatalogScope(useScope)
	if scope != ai.ScopeVault && scope != ai.ScopeGlobal {
		return exitWithError(ExitValidation, fmt.Sprintf("--scope must be %q or %q, got %q", ai.ScopeGlobal, ai.ScopeVault, useScope))
	}

	v, err := openVaultAndSetActive()
	if err != nil {
		return err
	}
	defer v.Close()
	setupFileLogging(v)

	ref, err := ai.ParseRouteRef(args[0])
	if err != nil {
		return exitWithError(ExitValidation, "error: "+err.Error())
	}
	if useProvider != "" {
		ref.Provider = useProvider
	}

	ctx := context.Background()
	candidate, fromDiscovery, err := resolveModelForUse(ctx, v, ref, useModelType)
	if err != nil {
		return err
	}

	provider := candidate.Provider
	if provider == "" {
		provider = ai.InferProvider(candidate.ID)
	}
	if !ai.IsKnownProvider(provider) {
		return exitWithError(ExitValidation, fmt.Sprintf("unknown provider %q; valid providers: %s", provider, strings.Join(ai.KnownProviders, ", ")))
	}
	modelType := useModelType
	if modelType == "" {
		modelType = candidate.Type
	}
	if modelType == "" {
		modelType = ai.InferModelType(candidate.ID)
	}

	if useTest && modelType == "rerank" {
		return exitWithError(ExitValidation, "rerank models do not support --test yet; omit --test to enable")
	}
	if dimsChanged && modelType != "embedding" {
		return exitWithError(ExitValidation, "--dimensions is only valid for embedding models")
	}
	if thinkingChanged && modelType != "generation" {
		return exitWithError(ExitValidation, "--thinking is only valid for generation models")
	}

	var notes []string
	tested := false
	discoveredAdded := false

	if useTest {
		regions := ai.ResolveBedrockRegions(v.Config.AI.Bedrock)
		probeCandidate := candidate
		probeCandidate.Provider = provider
		probeCandidate.Type = modelType
		result, probeErr := ai.TestProbeModelInfoInRegions(ctx, v.Config.AI, probeCandidate, v.Root, regions)
		if probeErr != nil {
			return fmt.Errorf("probe %s: %w", candidate.ID, probeErr)
		}
		if !result.OK {
			msg := fmt.Sprintf("probe failed for %s (%s): %s", candidate.ID, result.Code, result.Detail)
			if result.Remediation != "" {
				msg += "\nfix: " + result.Remediation
			}
			return exitWithError(ExitValidation, msg+"\n(config was not changed)")
		}
		tested = true
		entry := catalogEntryFromTestResult(ctx, v.Config.AI, v.Root, result)
		entry.Enabled = preserveScopeEnabled(scope, v.Root, entry.Provider, entry.ID)
		preserveRoutingFields(scope, v.Root, &entry)
		adoptCandidateRouting(&entry, candidate)
		preserveUserFacts(scope, v.Root, &entry)
		preserveUserThreshold(scope, v.Root, &entry)
		if saveErr := ai.SaveUserCatalogEntry(scope, v.Root, entry); saveErr != nil {
			fmt.Fprintf(os.Stderr, "warning: could not save probe verdict for %s: %v\n", candidate.ID, saveErr)
		}
		if fromDiscovery {
			discoveredAdded = true
		}
	} else if fromDiscovery {
		entry, exists := ai.UserCatalogEntry(scope, v.Root, candidate.Route())
		if !exists {
			entry = ai.ModelInfo{
				ID:          candidate.ID,
				Name:        candidate.Name,
				Provider:    provider,
				Type:        modelType,
				Dimensions:  candidate.Dimensions,
				ContextLen:  candidate.ContextLen,
				ReleaseDate: candidate.ReleaseDate,
				Notes:       candidate.Notes,
				Tier:        ai.TierUnverified,
			}
		}
		ai.AdoptRoutingHints(&entry, candidate)
		if entry.Tier == "" {
			entry.Tier = ai.TierUnverified
		}
		if saveErr := ai.SaveUserCatalogEntry(scope, v.Root, entry); saveErr != nil {
			return fmt.Errorf("save discovered model %s: %w", candidate.ID, saveErr)
		}
		discoveredAdded = true
	}

	cfg := v.Config.AI
	cfg.SetProviderDisabled(provider, false)

	reembedNeeded := false
	appliedEffort := ""
	appliedDims := 0

	switch modelType {
	case "generation":
		cfg.GenerationProvider = provider
		setModelSlot(&cfg, "ai.generation_model", candidate.ID, candidate.Plane, candidate.Region)
		if cfg.EffectiveEmbeddingProvider() == provider {
			cfg.Provider = provider
			cfg.EmbeddingProvider = ""
			cfg.GenerationProvider = ""
		}
		if thinkingChanged {
			effort := strings.ToLower(strings.TrimSpace(useThinking))
			if provider == "gemini" {
				effort = clampGeminiEffort(candidate.ID, effort, &notes)
			}
			cfg.ReasoningEffort = effort
			appliedEffort = effort
		} else if provider == "gemini" && cfg.ReasoningEffort != "" {
			clamped := clampGeminiEffort(candidate.ID, strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)), &notes)
			if clamped != cfg.ReasoningEffort {
				cfg.ReasoningEffort = clamped
			}
			appliedEffort = clamped
		} else {
			appliedEffort = cfg.ReasoningEffort
		}

	case "embedding":
		prevDims := cfg.Dimensions
		prevModel := cfg.EmbeddingModel
		cfg.EmbeddingProvider = provider
		setModelSlot(&cfg, "ai.embedding_model", candidate.ID, candidate.Plane, candidate.Region)
		if cfg.EffectiveGenerationProvider() == provider {
			cfg.Provider = provider
			cfg.EmbeddingProvider = ""
			cfg.GenerationProvider = ""
		}
		if dimsChanged {
			if supported := ai.SupportedDimensionsFor(v.Root, provider, candidate.ID); len(supported) > 0 && !containsInt(supported, useDimensions) {
				return exitWithError(ExitValidation, fmt.Sprintf("dimension %d not supported by %s (Matryoshka widths: %s)", useDimensions, candidate.ID, intsCSV(supported)))
			}
			cfg.Dimensions = useDimensions
		} else if d := ai.EmbeddingDimensionsFor(v.Root, provider, candidate.ID); d > 0 {
			cfg.Dimensions = d
		}
		appliedDims = cfg.Dimensions
		if v.DB != nil {
			if embCount, _ := v.DB.EmbeddingCount(); embCount > 0 && (prevModel != candidate.ID || prevDims != cfg.Dimensions) {
				reembedNeeded = true
				notes = append(notes, fmt.Sprintf("run `2nb index --force-reembed` to update %d indexed document(s)", embCount))
			}
		}

	case "rerank":
		cfg.Rerank.Provider = provider
		cfg.Rerank.Enabled = true
		setModelSlot(&cfg, "ai.rerank.model", candidate.ID, candidate.Plane, candidate.Region)
	}

	v.Config.AI = cfg
	if err := v.Config.Save(v.DotDir); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	slog.Info("models use", "provider", provider, "slot", modelType, "model", candidate.ID, "dims", appliedDims, "effort", appliedEffort, "tested", tested, "discovered_added", discoveredAdded)

	res := ModelsUseResult{
		Action:          "use",
		Provider:        provider,
		Slot:            modelType,
		Model:           candidate.ID,
		Dimensions:      appliedDims,
		ReasoningEffort: appliedEffort,
		DiscoveredAdded: discoveredAdded,
		Tested:          tested,
		ReembedNeeded:   reembedNeeded,
		Note:            strings.Join(notes, "; "),
	}
	if done, err := emitStructured(cmd, res); done {
		return err
	}
	if !flagPorcelain {
		extra := ""
		if appliedDims > 0 {
			extra = fmt.Sprintf(" (%dd)", appliedDims)
		}
		if appliedEffort != "" {
			extra += fmt.Sprintf(" [thinking: %s]", appliedEffort)
		}
		fmt.Printf("Using %s/%s for %s%s\n", provider, candidate.ID, modelType, extra)
		if discoveredAdded {
			fmt.Printf("  Saved discovered model to %s catalog.\n", scope)
		}
		if tested {
			fmt.Printf("  Live probe passed.\n")
		}
		if res.Note != "" {
			fmt.Printf("  Note: %s\n", res.Note)
		}
	}
	return nil
}

func clampGeminiEffort(modelID, effort string, notes *[]string) string {
	switch effort {
	case "xhigh":
		if !ai.GeminiSupportsXHigh(modelID) {
			*notes = append(*notes, fmt.Sprintf("%s does not support xhigh; set thinking effort to high", modelID))
			return "high"
		}
	case "minimal":
		if !ai.GeminiSupportsMinimal(modelID) {
			*notes = append(*notes, fmt.Sprintf("%s does not support minimal; set thinking effort to low", modelID))
			return "low"
		}
	}
	return effort
}

func resolveModelForUse(ctx context.Context, v *vault.Vault, ref ai.RouteRef, modelTypeOverride string) (ai.ModelInfo, bool, error) {
	lookup := func(cached bool) (*ai.MergedModelList, error) {
		return ai.BuildModelList(ctx, ai.MergedListOptions{
			Config:                   v.Config.AI,
			VaultRoot:                v.Root,
			Discover:                 true,
			DiscoverCached:           cached,
			IncludeDisabledProviders: true,
		})
	}

	match := func(list *ai.MergedModelList) (ai.ModelInfo, bool, bool, error) {
		if list == nil {
			return ai.ModelInfo{}, false, false, nil
		}
		findIn := func(rows []ai.ModelInfo) []ai.ModelInfo {
			var out []ai.ModelInfo
			for _, m := range rows {
				if !ref.Matches(m) {
					continue
				}
				if modelTypeOverride != "" && m.Type != modelTypeOverride {
					continue
				}
				out = append(out, m)
			}
			return out
		}
		vMatches := findIn(list.Verified)
		if len(vMatches) > 0 {
			chosen, err := pickSingleRouteForUse(vMatches, ref, v.Config.AI)
			return chosen, false, true, err
		}
		uMatches := findIn(list.Unverified)
		if len(uMatches) > 0 {
			chosen, err := pickSingleRouteForUse(uMatches, ref, v.Config.AI)
			return chosen, true, true, err
		}
		return ai.ModelInfo{}, false, false, nil
	}

	list, err := lookup(true)
	if err == nil {
		if m, disc, found, merr := match(list); merr != nil {
			return ai.ModelInfo{}, false, merr
		} else if found {
			return m, disc, nil
		}
	}

	inferred := ref.Provider
	if inferred == "" {
		inferred = ai.InferProvider(ref.ID)
	}
	if inferred == "gemini" && ai.CheckGeminiCredentials(ctx, v.Config.AI.Gemini) {
		if live, lerr := lookup(false); lerr == nil {
			if m, disc, found, merr := match(live); merr != nil {
				return ai.ModelInfo{}, false, merr
			} else if found {
				return m, disc, nil
			}
		}
	}

	// Unknown model ID: allow explicit use just like `config set ai.<slot>_model`.
	modelType := modelTypeOverride
	if modelType == "" {
		modelType = ai.InferModelType(ref.ID)
	}
	return ai.ModelInfo{
		ID:       ref.ID,
		Provider: inferred,
		Type:     modelType,
		Plane:    ref.Plane,
		Region:   ref.Region,
	}, false, nil
}

func pickSingleRouteForUse(matches []ai.ModelInfo, ref ai.RouteRef, cfg ai.AIConfig) (ai.ModelInfo, error) {
	if len(matches) == 1 {
		return matches[0], nil
	}
	if ref.Plane != "" || ref.Region != "" {
		return ai.ModelInfo{}, exitWithError(ExitValidation, fmt.Sprintf("%s matched %d routes; qualify more specifically", ref.ID, len(matches)))
	}
	return ai.PreferRoutes(matches, cfg)[0], nil
}
