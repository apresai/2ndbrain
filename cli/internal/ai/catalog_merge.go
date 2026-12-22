package ai

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// MergedListOptions controls what gets included in the model list.
type MergedListOptions struct {
	Config      AIConfig // current vault config
	Discover    bool     // include vendor-discovered models
	CheckStatus bool     // probe reachability and credentials
	// DiscoverCached serves Gemini discovery from the 24h disk cache when warm
	// (see discovery_cache.go).
	DiscoverCached bool
	// VaultRoot, if set, loads the per-vault user catalog from
	// <VaultRoot>/.2ndbrain/models.yaml in addition to the global one.
	VaultRoot string
	// EnabledOnly, when true, filters out entries whose Enabled field is
	// explicitly set to false.
	EnabledOnly bool
	// IncludeDisabledProviders keeps models from providers the user has
	// silenced via ai.<provider>.disabled.
	IncludeDisabledProviders bool
}

// MergedModelList is the output of BuildModelList.
type MergedModelList struct {
	Verified   []ModelInfo `json:"verified"`
	Unverified []ModelInfo `json:"unverified,omitempty"`
	Warnings   []string    `json:"warnings,omitempty"`
}

// BuildModelList produces a unified model catalog by merging these layers
// (lowest to highest precedence):
//
//  1. BuiltinCatalog() - hand-curated verified models in Go source
//  2. User catalog (global ~/.config/2nb/models.yaml)
//  3. User catalog (per-vault .2ndbrain/models.yaml)
//  4. Live vendor discovery (only if Discover=true and entry not already present)
func BuildModelList(ctx context.Context, opts MergedListOptions) (*MergedModelList, error) {
	catalog := BuiltinCatalog()
	result := &MergedModelList{}

	user := LoadUserCatalog(opts.VaultRoot)
	if len(user) > 0 {
		catalog = overlay(catalog, user, true)
	}

	// Mark active models based on current config.
	for i := range catalog {
		catalog[i].Active = isActiveModel(catalog[i], opts.Config)
	}

	// Vendor policy: give every nil-Enabled model on a policied provider an
	// explicit tri-state before filterEnabled runs.
	policies, policyWarnings := LoadVendorPolicies(opts.VaultRoot)
	result.Warnings = append(result.Warnings, policyWarnings...)
	policyGuard := VendorPolicyActiveGuard(opts.Config)
	result.Warnings = append(result.Warnings, applyVendorPolicy(catalog, policies, policyGuard)...)

	if opts.CheckStatus {
		applyStatusChecks(ctx, catalog, opts.Config)
	}

	if opts.EnabledOnly {
		catalog = filterEnabled(catalog)
	}
	if !opts.IncludeDisabledProviders {
		catalog = filterDisabledProviders(catalog, opts.Config)
	}
	result.Verified = catalog

	if opts.Discover {
		vendorModels, warnings := discoverVendorModels(ctx, opts.Config, opts.DiscoverCached, opts.IncludeDisabledProviders)
		result.Warnings = append(result.Warnings, warnings...)
		result.Unverified = mergeDiscovered(catalog, vendorModels)
		result.Warnings = append(result.Warnings, applyVendorPolicy(result.Unverified, policies, policyGuard)...)
		if opts.EnabledOnly {
			result.Unverified = filterEnabled(result.Unverified)
		}
		if !opts.IncludeDisabledProviders {
			result.Unverified = filterDisabledProviders(result.Unverified, opts.Config)
		}
	}

	markActiveModels(opts.Config, &result.Verified, &result.Unverified)

	applyCatalogUIFields(result.Verified, opts.Config)
	applyCatalogUIFields(result.Unverified, opts.Config)

	sortModels(result.Verified)
	sortModels(result.Unverified)

	return result, nil
}

// markActiveModels sets Active on matching rows across Verified and Unverified.
func markActiveModels(cfg AIConfig, lists ...*[]ModelInfo) {
	for _, l := range lists {
		for i := range *l {
			(*l)[i].Active = isActiveModel((*l)[i], cfg)
		}
	}
}

// LookupLocalModelPricing resolves pricing and locality metadata for
// (provider, modelID) strictly from local catalogs (BuiltinCatalog merged
// with global + per-vault user models.yaml), performing zero network I/O.
func LookupLocalModelPricing(vaultRoot, provider, modelID string) ModelInfo {
	catalog := BuiltinCatalog()
	user := LoadUserCatalog(vaultRoot)
	if len(user) > 0 {
		catalog = overlay(catalog, user, true)
	}

	var best ModelInfo
	found := false
	for _, m := range catalog {
		if m.ID != modelID {
			continue
		}
		if provider != "" && m.Provider != provider {
			continue
		}
		if !found {
			best = m
			found = true
			continue
		}
		if HasKnownPricing(m) && !HasKnownPricing(best) {
			best = m
		}
	}
	if found {
		return best
	}
	return ModelInfo{
		ID:       modelID,
		Provider: provider,
		Local:    !IsCloudProvider(provider, false),
	}
}

// isActiveModel returns true if the row matches the config's active slot.
func isActiveModel(m ModelInfo, cfg AIConfig) bool {
	var want RouteKey
	switch m.Type {
	case "embedding":
		want = cfg.EmbeddingRoute()
	case "generation":
		want = cfg.GenerationRoute()
	default:
		return false
	}
	return m.Provider == want.Provider && want.ID != "" && m.ID == want.ID
}

// applyStatusChecks probes credentials for supported providers and sets CredsOK
// on matching catalog entries.
func applyStatusChecks(ctx context.Context, catalog []ModelInfo, cfg AIConfig) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var (
		geminiOK bool
		wg       sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		geminiOK = CheckGeminiCredentials(ctx, cfg.Gemini)
	}()
	wg.Wait()

	for i := range catalog {
		if catalog[i].Provider == "gemini" {
			catalog[i].CredsOK = &geminiOK
		}
	}
}

// discoverVendorModels queries configured provider APIs for their model catalogs.
// Errors are returned as warnings so callers can explain why a provider
// contributed no discovered rows.
func discoverVendorModels(ctx context.Context, cfg AIConfig, useCache, includeDisabled bool) ([]ModelInfo, []string) {
	if !includeDisabled && cfg.ProviderDisabled("gemini") {
		slog.Debug("vendor discovery skipped: provider disabled", "provider", "gemini")
		return nil, nil
	}
	if !CheckGeminiCredentials(ctx, cfg.Gemini) {
		slog.Debug("gemini discovery skipped: credentials not configured")
		return nil, nil
	}
	list := ListGeminiVendorModels
	if useCache {
		list = ListGeminiVendorModelsCached
	}
	models, err := list(ctx, cfg.Gemini)
	if err != nil {
		msg := fmt.Sprintf("gemini discovery failed: %v", err)
		slog.Warn("vendor discovery failed", "provider", "gemini", "err", err)
		return nil, []string{msg}
	}
	return dedupeDiscoveredRoutes(models), nil
}

// dedupeDiscoveredRoutes collapses duplicate (provider, id) rows, keeping the first.
func dedupeDiscoveredRoutes(models []ModelInfo) []ModelInfo {
	seen := make(map[string]bool, len(models))
	out := make([]ModelInfo, 0, len(models))
	for _, m := range models {
		k := routeKey(m.Route())
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, m)
	}
	return out
}

func filterEnabled(models []ModelInfo) []ModelInfo {
	out := models[:0:0]
	for _, m := range models {
		if m.Enabled != nil && !*m.Enabled {
			continue
		}
		out = append(out, m)
	}
	return out
}

func filterDisabledProviders(models []ModelInfo, cfg AIConfig) []ModelInfo {
	out := models[:0:0]
	for _, m := range models {
		if cfg.ProviderDisabled(m.Provider) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// sortModels sorts by provider, then type (embedding first). Gemini models
// sort newest first by release date; other providers keep alphabetical ID order.
func sortModels(models []ModelInfo) {
	sort.Slice(models, func(i, j int) bool {
		if models[i].Provider != models[j].Provider {
			return models[i].Provider < models[j].Provider
		}
		if models[i].Type != models[j].Type {
			return models[i].Type == "embedding"
		}
		if models[i].Provider == "gemini" {
			return geminiModelNewer(models[i], models[j])
		}
		return models[i].ID < models[j].ID
	})
}

func applyCatalogUIFields(models []ModelInfo, cfg AIConfig) {
	for i := range models {
		vendor := VendorOf(models[i].ID, models[i].Provider)
		models[i].Vendor = vendor.Vendor
		models[i].VendorDisplay = vendor.Display
		models[i].Family = vendor.Family
		models[i].VersionSortKey = VersionSortKey(models[i].ID)
		models[i].Compatible, models[i].CompatibilityReason = catalogCompatibility(models[i])
		models[i].Working = catalogWorking(models[i], cfg)
	}
}

func catalogWorking(m ModelInfo, cfg AIConfig) bool {
	if m.TestError != "" {
		return false
	}
	if m.Active || isActiveModel(m, cfg) {
		return true
	}
	if m.TestedAt == "" {
		return false
	}
	if m.Enabled != nil && !*m.Enabled {
		return false
	}
	return m.Compatible
}

func catalogCompatibility(m ModelInfo) (bool, string) {
	if !IsKnownProvider(m.Provider) {
		return false, fmt.Sprintf("provider %q is no longer supported; use gemini or llama-local", m.Provider)
	}
	return true, ""
}

func builtinDeclares(provider, id string) bool {
	for _, m := range BuiltinCatalog() {
		if m.Provider == provider && m.ID == id {
			return true
		}
	}
	return false
}

// AdoptRoutingHints fills entry's empty InvokeStrategy, Endpoint, and (for
// non-builtin models) ContextLen from `from`.
func AdoptRoutingHints(entry *ModelInfo, from ModelInfo) {
	if entry.InvokeStrategy == "" && from.InvokeStrategy != "" {
		entry.InvokeStrategy = from.InvokeStrategy
	}
	if entry.Endpoint == "" && from.Endpoint != "" {
		entry.Endpoint = from.Endpoint
	}
	if entry.ContextLen == 0 && from.ContextLen != 0 && !builtinDeclares(entry.Provider, entry.ID) {
		entry.ContextLen = from.ContextLen
	}
}

func mergeDiscovered(catalog []ModelInfo, discovered []ModelInfo) []ModelInfo {
	idx := make(map[string]int, len(catalog))
	for i, c := range catalog {
		idx[routeKey(c.Route())] = i
	}
	var unverified []ModelInfo
	for _, m := range discovered {
		if i, ok := idx[routeKey(m.Route())]; ok {
			AdoptRoutingHints(&catalog[i], m)
			continue
		}
		unverified = append(unverified, m)
	}
	return unverified
}
