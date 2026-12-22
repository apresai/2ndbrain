package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/apresai/2ndbrain/internal/ai"
	"github.com/apresai/2ndbrain/internal/output"
	"github.com/apresai/2ndbrain/internal/vault"
	"github.com/spf13/cobra"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage vault configuration",
	// Default action when invoked without a subcommand: show config.
	RunE: runConfigShow,
}

var configShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show full vault configuration",
	RunE:  runConfigShow,
}

var configGetEffective bool

var configGetCmd = &cobra.Command{
	Use:   "get <key>",
	Short: "Get a configuration value",
	Long: `Get a configuration value.

With --effective on ai.similarity_threshold, print the RESOLVED threshold and
its source (vault config > user calibration > model recommendation > default)
instead of the raw stored value, which is often 0/unset because the real value
falls through to the active embedding model's recommendation.`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeConfigKeys,
	RunE:              runConfigGet,
}

var configSetCmd = &cobra.Command{
	Use:   "set <key> <value> | set <k1=v1> [k2=v2 ...]",
	Short: "Set one or more configuration values atomically",
	Long: `Set a single key with "2nb config set <key> <value>", or set multiple
keys in one atomic vault open and save using "2nb config set k1=v1 k2=v2 ...".`,
	Args: cobra.MinimumNArgs(1),
	ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		// Only complete the first positional (the key). The value half
		// is free-form and depends on the key chosen.
		if len(args) == 0 {
			return completeConfigKeys(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	},
	RunE: runConfigSet,
}

var configSetKeyCmd = &cobra.Command{
	Use:               "set-key <provider>",
	Short:             "Store an API key securely in macOS Keychain",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeProviders,
	RunE:              runConfigSetKey,
}

func init() {
	configGetCmd.Flags().BoolVar(&configGetEffective, "effective", false,
		"Print the resolved value + source instead of the raw stored value (ai.similarity_threshold only)")
	configCmd.AddCommand(configShowCmd)
	configCmd.AddCommand(configGetCmd)
	configCmd.AddCommand(configSetCmd)
	configCmd.AddCommand(configSetKeyCmd)
	configCmd.GroupID = "config"
	rootCmd.AddCommand(configCmd)
}

// configDisplay wraps Config with vault location metadata so `config show`
// answers "which vault am I editing?" at the top instead of requiring the
// user to cross-reference with `2nb vault`.
type configDisplay struct {
	VaultRoot string `json:"vault_root" yaml:"vault_root"`
	VaultDir  string `json:"vault_dir" yaml:"vault_dir"`
	VaultName string `json:"vault_name" yaml:"vault_name"`
	Config    any    `json:"config" yaml:"config"`
}

func runConfigShow(cmd *cobra.Command, args []string) error {
	v, err := openVault()
	if err != nil {
		return err
	}
	defer v.Close()

	display := configDisplay{
		VaultRoot: v.Root,
		VaultDir:  v.DotDir,
		VaultName: v.Config.Name,
		Config:    v.Config,
	}

	format := getFormat(cmd)
	return output.Write(os.Stdout, format, display)
}

func runConfigGet(cmd *cobra.Command, args []string) error {
	v, err := openVault()
	if err != nil {
		return err
	}
	defer v.Close()

	key := args[0]

	// --effective resolves the value through its full resolution chain rather
	// than reading the raw stored key. Only ai.similarity_threshold has a
	// resolution chain today (raw is often 0/unset, with the real value coming
	// from the model recommendation), so --effective is meaningful only there.
	if configGetEffective {
		if key != "ai.similarity_threshold" {
			return exitWithError(ExitValidation, fmt.Sprintf("--effective is only supported for ai.similarity_threshold (got %q)", key))
		}
		threshold, src := v.Config.AI.ResolveSimilarityThresholdFull(v.Root)
		if flagPorcelain {
			fmt.Println(strconv.FormatFloat(threshold, 'g', -1, 64))
		} else {
			fmt.Printf("%g (%s)\n", threshold, src)
		}
		return nil
	}

	value, err := getConfigValue(v.Config.AI, key)
	if err != nil {
		return err
	}

	// An explicit --format renders the VALUE as that format. getConfigValue
	// returns the value already formatted as text, so json emits a quoted
	// string (`"bedrock"`, `"1024"`) rather than guessing a type back out of
	// it. The bare and --porcelain forms are untouched and still print the raw
	// scalar, which is the scripting contract `$(2nb config get ai.provider)`
	// depends on; --porcelain sets no format, so getFormat returns "" for it.
	if done, err := emitStructured(cmd, value); done {
		return err
	}
	fmt.Println(value)
	return nil
}

func parseConfigSetPairs(args []string) ([]ConfigSetResult, error) {
	if len(args) == 2 && !strings.Contains(args[0], "=") {
		return []ConfigSetResult{{Key: args[0], Value: args[1]}}, nil
	}
	pairs := make([]ConfigSetResult, 0, len(args))
	for _, arg := range args {
		k, v, ok := strings.Cut(arg, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, exitWithError(ExitValidation, fmt.Sprintf("expected <key> <value> or key=value pair(s), got %q", arg))
		}
		pairs = append(pairs, ConfigSetResult{Key: strings.TrimSpace(k), Value: v})
	}
	return pairs, nil
}

func runConfigSet(cmd *cobra.Command, args []string) error {
	pairs, err := parseConfigSetPairs(args)
	if err != nil {
		return err
	}

	v, err := openVaultAndSetActive()
	if err != nil {
		return err
	}
	defer v.Close()
	setupFileLogging(v)

	origAI := v.Config.AI
	staged := *v
	stagedAI := origAI
	staged.Config.AI = stagedAI

	dimsExplicit := false
	embedModelChanged := ""
	for _, pair := range pairs {
		key, value := pair.Key, pair.Value
		handled, err := applyModelSlotRoute(&staged, key, value)
		if err != nil {
			return err
		}
		if !handled {
			if err := setConfigValueWithRoot(&staged.Config.AI, key, value, v.Root); err != nil {
				return err
			}
		}
		if key == "ai.dimensions" {
			dimsExplicit = true
		}
		if key == "ai.embedding_model" {
			embedModelChanged = value
		}
	}

	if embedModelChanged != "" && !dimsExplicit {
		resyncEmbeddingDimensions(&staged, embedModelChanged, os.Stderr)
	}

	v.Config.AI = staged.Config.AI
	if err := v.Config.Save(v.DotDir); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	for _, pair := range pairs {
		slog.Info("config set", "key", pair.Key, "value", pair.Value)
	}

	// Surface (loudly, but non-blocking) any internal inconsistency the write
	// introduced. We warn rather than refuse so step-by-step reconfigures work.
	for _, issue := range v.Config.AI.Validate(v.Root) {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", issue)
		slog.Warn("ai config inconsistency", "issue", issue)
	}

	results := make([]ConfigSetResult, len(pairs))
	for i, pair := range pairs {
		effective, err := getConfigValue(v.Config.AI, pair.Key)
		if err != nil {
			effective = pair.Value
		}
		results[i] = ConfigSetResult{Key: pair.Key, Value: fmt.Sprint(effective)}
	}

	if len(results) == 1 {
		if done, err := emitStructured(cmd, results[0]); done {
			return err
		}
		if !flagPorcelain {
			fmt.Fprintf(os.Stderr, "Set %s = %s\n", pairs[0].Key, pairs[0].Value)
		}
		return nil
	}

	if done, err := emitStructured(cmd, results); done {
		return err
	}
	if !flagPorcelain {
		for _, pair := range pairs {
			fmt.Fprintf(os.Stderr, "Set %s = %s\n", pair.Key, pair.Value)
		}
	}
	return nil
}

// ConfigSetResult is the structured record for `config set`.
type ConfigSetResult struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// resyncEmbeddingDimensions updates v.Config.AI.Dimensions to match the
// embedding model `embedID` resolves to, and (when existing embeddings would
// be invalidated) prints a re-embed hint to `warn`. Factored out of
// runConfigSet so the wizard's --set-active path takes the EXACT same dimension
// sync the `config set ai.embedding_model` path takes. A stale dimension is a
// silent DIMENSION BREAK that disables semantic search.
func resyncEmbeddingDimensions(v *vault.Vault, embedID string, warn io.Writer) {
	dims := ai.EmbeddingDimensionsFor(v.Root, v.Config.AI.EffectiveEmbeddingProvider(), embedID)
	if dims <= 0 || dims == v.Config.AI.Dimensions {
		return
	}
	if v.DB != nil {
		if embCount, _ := v.DB.EmbeddingCount(); embCount > 0 {
			fmt.Fprintf(warn,
				"Note: embedding dimension changes from %d to %d; run `2nb index --force-reembed` to re-embed %d existing document(s).\n",
				v.Config.AI.Dimensions, dims, embCount)
		}
	}
	v.Config.AI.Dimensions = dims
}

func readAPIKeyLine(r io.Reader) (string, error) {
	reader := bufio.NewReader(r)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read key: %w", err)
	}
	if errors.Is(err, io.EOF) && line == "" {
		return "", fmt.Errorf("read key: %w", io.EOF)
	}
	key := strings.TrimSpace(line)
	if key == "" {
		return "", fmt.Errorf("empty key")
	}
	return key, nil
}

func runConfigSetKey(cmd *cobra.Command, args []string) error {
	provider := args[0]

	fmt.Fprintf(os.Stderr, "Enter API key for %s: ", provider)
	key, err := readAPIKeyLine(os.Stdin)
	if err != nil {
		return err
	}

	if provider == "bedrock" {
		if err := ai.UpdateBedrockFile("", &key, false); err != nil {
			return err
		}
	}

	if err := ai.SetAPIKey(provider, key); err != nil {
		if provider == "bedrock" && runtime.GOOS != "darwin" {
			fmt.Fprintf(os.Stderr, "Stored bedrock API key in %s\n", ai.BedrockFilePath())
			return nil
		}
		return err
	}

	if provider == "bedrock" {
		fmt.Fprintf(os.Stderr, "Stored bedrock API key in %s and macOS Keychain\n", ai.BedrockFilePath())
		return nil
	}
	fmt.Fprintf(os.Stderr, "Stored %s API key in macOS Keychain\n", provider)
	return nil
}

// settableConfigKeys is the source-of-truth list of keys accepted by
// `config get` / `config set`. Drives both the switch statements below,
// shell completion (completeConfigKeys), and the "unknown key" error
// message. Order is presentation order.
var settableConfigKeys = []string{
	"ai.provider",
	"ai.embedding_provider",
	"ai.generation_provider",
	"ai.embedding_model",
	"ai.embedding_plane",
	"ai.embedding_region",
	"ai.generation_model",
	"ai.generation_plane",
	"ai.generation_region",
	"ai.dimensions",
	"ai.task_preset",
	"ai.llama.task_prefix",
	"ai.similarity_threshold",
	"ai.bm25_weight",
	"ai.vector_weight",
	"ai.rag_context_budget",
	"ai.rag_note_budget",
	"ai.embed_concurrency",
	"ai.reasoning_effort",
	"ai.rerank.enabled",
	"ai.rerank.provider",
	"ai.rerank.model",
	"ai.rerank.plane",
	"ai.rerank.region",
	"ai.rerank.candidate_docs",
	"ai.gemini.project",
	"ai.gemini.location",
	"ai.gemini.api_key_env",
	"ai.gemini.use_vertex_ai",
	"ai.gemini.app_label",
	"ai.gemini.disabled",
	"ai.bedrock.profile",
	"ai.bedrock.region",
	"ai.bedrock.disabled",
	"ai.openrouter.api_key_env",
	"ai.openrouter.disabled",
	"ai.ollama.endpoint",
	"ai.ollama.disabled",
	"ai.llama.disabled",
	"ai.llama.engine_path",
	"ai.llama.gen_endpoint",
	"ai.llama.embed_endpoint",
	"ai.llama.rerank_endpoint",
}

func unknownConfigKeyError(key string) error {
	return fmt.Errorf("unknown config key: %q\n\nValid keys:\n  %s", key, strings.Join(settableConfigKeys, "\n  "))
}

func getConfigValue(cfg ai.AIConfig, key string) (string, error) {
	switch key {
	case "ai.provider":
		return cfg.Provider, nil
	case "ai.embedding_provider":
		return cfg.EffectiveEmbeddingProvider(), nil
	case "ai.generation_provider":
		return cfg.EffectiveGenerationProvider(), nil
	case "ai.embedding_model":
		return cfg.EmbeddingModel, nil
	case "ai.embedding_plane":
		return string(cfg.EmbeddingPlane), nil
	case "ai.embedding_region":
		return cfg.EmbeddingRegion, nil
	case "ai.generation_model":
		return cfg.GenerationModel, nil
	case "ai.generation_plane":
		return string(cfg.GenerationPlane), nil
	case "ai.generation_region":
		return cfg.GenerationRegion, nil
	case "ai.dimensions":
		return fmt.Sprintf("%d", cfg.Dimensions), nil
	case "ai.task_preset", "ai.llama.task_prefix":
		return cfg.ResolveTaskPreset(), nil
	case "ai.similarity_threshold":
		return strconv.FormatFloat(cfg.SimilarityThreshold, 'g', -1, 64), nil
	case "ai.bm25_weight":
		return strconv.FormatFloat(cfg.BM25Weight, 'g', -1, 64), nil
	case "ai.vector_weight":
		return strconv.FormatFloat(cfg.VectorWeight, 'g', -1, 64), nil
	case "ai.rag_context_budget":
		return strconv.Itoa(cfg.RAGContextBudgetRunes), nil
	case "ai.rag_note_budget":
		return strconv.Itoa(cfg.RAGNoteBudgetRunes), nil
	case "ai.embed_concurrency":
		return strconv.Itoa(cfg.EmbedConcurrency), nil
	case "ai.reasoning_effort":
		return cfg.ReasoningEffort, nil
	case "ai.rerank.enabled":
		return strconv.FormatBool(cfg.Rerank.Enabled), nil
	case "ai.rerank.provider":
		return cfg.EffectiveRerankProvider(), nil
	case "ai.rerank.model":
		return cfg.Rerank.Model, nil
	case "ai.rerank.plane":
		return string(cfg.Rerank.Plane), nil
	case "ai.rerank.region":
		return cfg.Rerank.Region, nil
	case "ai.rerank.candidate_docs":
		return strconv.Itoa(cfg.Rerank.CandidateDocs), nil
	case "ai.gemini.project":
		return cfg.Gemini.Project, nil
	case "ai.gemini.location":
		return cfg.Gemini.Location, nil
	case "ai.gemini.api_key_env":
		return cfg.Gemini.APIKeyEnv, nil
	case "ai.gemini.use_vertex_ai":
		return strconv.FormatBool(cfg.Gemini.UseVertexAI), nil
	case "ai.gemini.app_label":
		return cfg.Gemini.AppLabel, nil
	case "ai.gemini.disabled":
		return strconv.FormatBool(cfg.Gemini.Disabled), nil
	case "ai.bedrock.profile":
		return cfg.Bedrock.Profile, nil
	case "ai.bedrock.region":
		return cfg.Bedrock.Region, nil
	case "ai.bedrock.disabled":
		return strconv.FormatBool(cfg.Bedrock.Disabled), nil
	case "ai.openrouter.api_key_env":
		return cfg.OpenRouter.APIKeyEnv, nil
	case "ai.openrouter.disabled":
		return strconv.FormatBool(cfg.OpenRouter.Disabled), nil
	case "ai.ollama.endpoint":
		return cfg.Ollama.Endpoint, nil
	case "ai.ollama.disabled":
		return strconv.FormatBool(cfg.Ollama.Disabled), nil
	case "ai.llama.disabled":
		return strconv.FormatBool(cfg.Llama.Disabled), nil
	case "ai.llama.engine_path":
		return cfg.Llama.EnginePath, nil
	case "ai.llama.gen_endpoint":
		return cfg.Llama.GenEndpoint, nil
	case "ai.llama.embed_endpoint":
		return cfg.Llama.EmbedEndpoint, nil
	case "ai.llama.rerank_endpoint":
		return cfg.Llama.RerankEndpoint, nil
	default:
		return "", unknownConfigKeyError(key)
	}
}

func setSlotProvider(cfg *ai.AIConfig, dst *string, value string) error {
	v := strings.TrimSpace(value)
	if v == "" {
		*dst = ""
		return nil
	}
	if !ai.IsKnownProvider(v) {
		return fmt.Errorf("unknown provider %q; valid providers: %s", value, strings.Join(ai.KnownProviders, ", "))
	}
	*dst = v
	cfg.SetProviderDisabled(v, false)
	return nil
}

func containsInt(xs []int, want int) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func intsCSV(xs []int) string {
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = strconv.Itoa(x)
	}
	return strings.Join(parts, ", ")
}

func setConfigValue(cfg *ai.AIConfig, key, value string) error {
	return setConfigValueWithRoot(cfg, key, value, "")
}

func setConfigValueWithRoot(cfg *ai.AIConfig, key, value, vaultRoot string) error {
	switch key {
	case "ai.provider":
		if !ai.IsKnownProvider(value) {
			return fmt.Errorf("unknown provider %q; valid providers: %s", value, strings.Join(ai.KnownProviders, ", "))
		}
		cfg.Provider = value
		// Setting the unified ai.provider clears per-slot overrides so legacy
		// single-provider workflows switch all slots together.
		cfg.EmbeddingProvider = ""
		cfg.GenerationProvider = ""
		cfg.Rerank.Provider = ""
		// Activating a provider clears its disabled flag. An active-but-disabled
		// provider is contradictory: the CLI still runs it, but the GUI hides
		// every one of its models, so the two surfaces disagree about the same
		// vault. Mirrors `ai setup`, which enables the chosen provider.
		cfg.SetProviderDisabled(value, false)
	case "ai.embedding_provider":
		return setSlotProvider(cfg, &cfg.EmbeddingProvider, value)
	case "ai.generation_provider":
		return setSlotProvider(cfg, &cfg.GenerationProvider, value)
	case "ai.embedding_model":
		// Clearing the route is REQUIRED, not tidiness. This raw path is
		// still reached by `ai setup`, `ai local`, and `models wizard
		// --set-active`, which write only the id; leaving the previous
		// model's plane and region behind pins the NEW model to the OLD
		// endpoint, which is the misroute this whole change removes.
		// A cleared slot re-resolves (or refuses) on the next invoke.
		cfg.SetEmbeddingModel(value)
	case "ai.embedding_plane":
		p, err := parsePlaneValue(value, "embedding")
		if err != nil {
			return err
		}
		cfg.EmbeddingPlane = p
	case "ai.embedding_region":
		if err := validateRegionValue(value); err != nil {
			return err
		}
		cfg.EmbeddingRegion = value
	case "ai.generation_model":
		// Clearing the route is REQUIRED, not tidiness. This raw path is
		// still reached by `ai setup`, `ai local`, and `models wizard
		// --set-active`, which write only the id; leaving the previous
		// model's plane and region behind pins the NEW model to the OLD
		// endpoint, which is the misroute this whole change removes.
		// A cleared slot re-resolves (or refuses) on the next invoke.
		cfg.SetGenerationModel(value)
	case "ai.generation_plane":
		p, err := parsePlaneValue(value, "generation")
		if err != nil {
			return err
		}
		cfg.GenerationPlane = p
	case "ai.generation_region":
		if err := validateRegionValue(value); err != nil {
			return err
		}
		cfg.GenerationRegion = value
	case "ai.dimensions":
		var d int
		if _, err := fmt.Sscanf(value, "%d", &d); err != nil {
			return fmt.Errorf("dimensions must be a number")
		}
		if d <= 0 {
			return fmt.Errorf("dimensions must be a positive integer")
		}
		// Matryoshka models emit only specific output widths; an unsupported
		// value is rejected by the provider at embed time (a silent search
		// break), so refuse it here against the model's declared set. Models
		// that declare no set (SupportedDimensionsFor == nil) are unconstrained.
		if supported := ai.SupportedDimensionsFor(vaultRoot, cfg.EffectiveEmbeddingProvider(), cfg.EmbeddingModel); len(supported) > 0 && !containsInt(supported, d) {
			return fmt.Errorf("dimension %d not supported by %s (Matryoshka widths: %s)", d, cfg.EmbeddingModel, intsCSV(supported))
		}
		cfg.Dimensions = d
	case "ai.task_preset", "ai.llama.task_prefix":
		v := strings.ToLower(strings.TrimSpace(value))
		if v == "" {
			cfg.TaskPreset = ""
			return nil
		}
		if !ai.IsValidTaskPreset(v) {
			return fmt.Errorf("task_preset must be one of %s (got %q); empty clears it and leaves the default %q", strings.Join(ai.TaskPresets, ", "), value, ai.DefaultTaskPreset)
		}
		if v == "symmetric" {
			v = "none"
		}
		cfg.TaskPreset = v
	case "ai.similarity_threshold":
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("similarity_threshold must be a float between 0 and 1 (got %q)", value)
		}
		if f < 0 || f > 1 {
			return fmt.Errorf("similarity_threshold must be between 0 and 1 (got %g)", f)
		}
		cfg.SimilarityThreshold = f
	case "ai.bm25_weight":
		f, err := strconv.ParseFloat(value, 64)
		if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("bm25_weight must be a finite non-negative number (got %q); 0 resolves to the default 1.0", value)
		}
		cfg.BM25Weight = f
	case "ai.vector_weight":
		f, err := strconv.ParseFloat(value, 64)
		if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("vector_weight must be a finite non-negative number (got %q); 0 resolves to the default 1.0", value)
		}
		cfg.VectorWeight = f
	case "ai.rag_context_budget":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 400000 {
			return fmt.Errorf("rag_context_budget must be a non-negative rune count <= 400000 (got %q); 0 resolves to the default %d", value, ai.DefaultRAGContextBudgetRunes)
		}
		cfg.RAGContextBudgetRunes = n
	case "ai.rag_note_budget":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 400000 {
			return fmt.Errorf("rag_note_budget must be a non-negative rune count <= 400000 (got %q); 0 resolves to the default %d", value, ai.DefaultRAGNoteBudgetRunes)
		}
		cfg.RAGNoteBudgetRunes = n
	case "ai.embed_concurrency":
		// 0 is accepted, not rejected: it is the documented "unset" value that
		// ResolveEmbedConcurrency maps back to the per-provider default. The old
		// `n < 1` guard promised that in its own error text while making it
		// unreachable, so the only way back to automatic was hand-editing YAML.
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 64 {
			return fmt.Errorf("embed_concurrency must be an integer between 1 and 64 (got %q); 0/unset resolves to the per-provider default", value)
		}
		cfg.EmbedConcurrency = n
	case "ai.reasoning_effort":
		// Empty clears the setting: no reasoning field is sent and the model's
		// own default applies. Anything else must name a real depth, since a
		// value the provider rejects would fail every generation, and one it
		// silently ignores would look like the setting did nothing.
		v := strings.ToLower(strings.TrimSpace(value))
		if v != "" && !ai.IsValidReasoningEffort(v) {
			return fmt.Errorf("reasoning_effort must be one of %s (got %q); empty clears it and leaves the model's default", strings.Join(ai.ReasoningEfforts, ", "), value)
		}
		cfg.ReasoningEffort = v
	case "ai.rerank.enabled":
		b, err := parseConfigBool(key, value)
		if err != nil {
			return err
		}
		cfg.Rerank.Enabled = b
	case "ai.rerank.provider":
		return setSlotProvider(cfg, &cfg.Rerank.Provider, value)
	case "ai.rerank.model":
		cfg.SetRerankModel(value)
	case "ai.rerank.plane":
		p, err := parsePlaneValue(value, "rerank")
		if err != nil {
			return err
		}
		cfg.Rerank.Plane = p
	case "ai.rerank.region":
		if err := validateRegionValue(value); err != nil {
			return err
		}
		cfg.Rerank.Region = value
	case "ai.rerank.candidate_docs":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 100 {
			return fmt.Errorf("rerank.candidate_docs must be an integer between 0 and 100 (got %q); 0/unset resolves to the default %d, and Bedrock Rerank caps one query at 100 docs", value, ai.DefaultRerankCandidateDocs)
		}
		cfg.Rerank.CandidateDocs = n
	case "ai.gemini.project":
		cfg.Gemini.Project = value
	case "ai.gemini.location":
		cfg.Gemini.Location = value
	case "ai.gemini.api_key_env":
		cfg.Gemini.APIKeyEnv = value
	case "ai.gemini.use_vertex_ai":
		b, err := parseConfigBool(key, value)
		if err != nil {
			return err
		}
		cfg.Gemini.UseVertexAI = b
	case "ai.gemini.app_label":
		cfg.Gemini.AppLabel = value
	case "ai.gemini.disabled":
		b, err := parseConfigBool(key, value)
		if err != nil {
			return err
		}
		cfg.Gemini.Disabled = b
	case "ai.bedrock.profile":
		cfg.Bedrock.Profile = value
	case "ai.bedrock.region":
		cfg.Bedrock.Region = value
	case "ai.bedrock.disabled":
		b, err := parseConfigBool(key, value)
		if err != nil {
			return err
		}
		cfg.Bedrock.Disabled = b
	case "ai.openrouter.api_key_env":
		cfg.OpenRouter.APIKeyEnv = value
	case "ai.openrouter.disabled":
		b, err := parseConfigBool(key, value)
		if err != nil {
			return err
		}
		cfg.OpenRouter.Disabled = b
	case "ai.ollama.endpoint":
		cfg.Ollama.Endpoint = value
	case "ai.ollama.disabled":
		b, err := parseConfigBool(key, value)
		if err != nil {
			return err
		}
		cfg.Ollama.Disabled = b
	case "ai.llama.disabled":
		b, err := parseConfigBool(key, value)
		if err != nil {
			return err
		}
		cfg.Llama.Disabled = b
	case "ai.llama.engine_path":
		cfg.Llama.EnginePath = value
	case "ai.llama.gen_endpoint":
		cfg.Llama.GenEndpoint = value
	case "ai.llama.embed_endpoint":
		cfg.Llama.EmbedEndpoint = value
	case "ai.llama.rerank_endpoint":
		cfg.Llama.RerankEndpoint = value
	default:
		return unknownConfigKeyError(key)
	}
	return nil
}

// parseConfigBool centralizes the accepted spellings of a boolean config
// value so `config set ai.bedrock.disabled true` / `1` / `yes` all work
// uniformly. GUI callers always pass literal "true"/"false" from
// String(Bool), but terminal users reach for `yes`/`no` / `on`/`off`.
func parseConfigBool(key, value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "y", "on":
		return true, nil
	case "false", "0", "no", "n", "off":
		return false, nil
	}
	return false, fmt.Errorf("%s must be a boolean (got %q); accepted: true/false, yes/no, on/off, 1/0", key, value)
}
