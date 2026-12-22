package ai

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

// dotDirName mirrors vault.DotDirName. Duplicated here to keep the ai package
// free of a dependency on internal/vault (which imports ai -> cycle).
const dotDirName = ".2ndbrain"

// UserCatalogScope identifies where a user catalog entry lives.
type UserCatalogScope string

const (
	// ScopeGlobal is the per-user catalog at $XDG_CONFIG_HOME/2nb/models.yaml
	// (falling back to ~/.config/2nb/models.yaml).
	ScopeGlobal UserCatalogScope = "global"
	// ScopeVault is the per-vault catalog at <vault>/.2ndbrain/models.yaml.
	ScopeVault UserCatalogScope = "vault"
)

const userCatalogFileName = "models.yaml"
const userCatalogVersion = 1

var userCatalogMu sync.Mutex

// UserCatalog is the YAML shape for both global and per-vault catalog files.
type UserCatalog struct {
	Version int         `yaml:"version"`
	Models  []ModelInfo `yaml:"models"`
}

// LoadUserCatalog reads both the global and the per-vault user catalogs and
// returns a single merged slice. The vault catalog takes precedence over the
// global catalog when both contain an entry with the same (provider, id).
func LoadUserCatalog(vaultRoot string) []ModelInfo {
	userCatalogMu.Lock()
	defer userCatalogMu.Unlock()

	global := readCatalog(globalCatalogPath(), true).Models
	perVault := readCatalog(vaultCatalogPath(vaultRoot), true).Models

	merged := make([]ModelInfo, 0, len(global)+len(perVault))
	merged = append(merged, global...)
	merged = overlay(merged, perVault, false)
	for i := range merged {
		tagAsUserCatalog(&merged[i])
	}
	return merged
}

// SaveUserCatalogEntry writes a single entry to the catalog at scope. The
// file is created if it doesn't exist. An existing entry with the same
// (provider, id) is replaced wholesale.
func SaveUserCatalogEntry(scope UserCatalogScope, vaultRoot string, entry ModelInfo) error {
	userCatalogMu.Lock()
	defer userCatalogMu.Unlock()

	path, err := catalogPathForScope(scope, vaultRoot)
	if err != nil {
		return err
	}
	cat, err := readCatalogForWrite(path)
	if err != nil {
		return err
	}

	replaced := false
	want := routeKey(entry.Route())
	for i := range cat.Models {
		if routeKey(cat.Models[i].Route()) == want {
			cat.Models[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		cat.Models = append(cat.Models, entry)
	}

	return writeCatalog(path, cat)
}

// UserCatalogEntry returns the raw stored entry for (provider, id) from the
// single catalog file at scope. ok is false when the file has no such entry.
func UserCatalogEntry(scope UserCatalogScope, vaultRoot string, route RouteKey) (ModelInfo, bool) {
	userCatalogMu.Lock()
	defer userCatalogMu.Unlock()

	path, err := catalogPathForScope(scope, vaultRoot)
	if err != nil {
		return ModelInfo{}, false
	}
	cat, err := readCatalogForWrite(path)
	if err != nil {
		return ModelInfo{}, false
	}
	want := routeKey(route)
	for _, m := range cat.Models {
		if routeKey(m.Route()) == want {
			return m, true
		}
	}
	return ModelInfo{}, false
}

// RemoveUserCatalogEntry removes rows matching (provider, id) from scope.
// Returns the number of rows removed.
func RemoveUserCatalogEntry(scope UserCatalogScope, vaultRoot string, route RouteKey) (int, error) {
	userCatalogMu.Lock()
	defer userCatalogMu.Unlock()

	path, err := catalogPathForScope(scope, vaultRoot)
	if err != nil {
		return 0, err
	}
	cat, err := readCatalogForWrite(path)
	if err != nil {
		return 0, err
	}

	want := routeKey(route)
	kept := cat.Models[:0]
	n := 0
	for _, m := range cat.Models {
		if routeKey(m.Route()) == want {
			n++
			continue
		}
		kept = append(kept, m)
	}
	if n == 0 {
		return 0, nil
	}
	cat.Models = kept
	return n, writeCatalog(path, cat)
}

func globalCatalogPath() string {
	dir := globalConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, userCatalogFileName)
}

func vaultCatalogPath(vaultRoot string) string {
	if vaultRoot == "" {
		return ""
	}
	return filepath.Join(vaultRoot, dotDirName, userCatalogFileName)
}

// CatalogPathForScope returns the catalog file path for scope.
func CatalogPathForScope(scope UserCatalogScope, vaultRoot string) (string, error) {
	return catalogPathForScope(scope, vaultRoot)
}

func catalogPathForScope(scope UserCatalogScope, vaultRoot string) (string, error) {
	switch scope {
	case ScopeGlobal:
		p := globalCatalogPath()
		if p == "" {
			return "", fmt.Errorf("cannot resolve user home directory")
		}
		return p, nil
	case ScopeVault:
		if vaultRoot == "" {
			return "", fmt.Errorf("vault scope requires an open vault")
		}
		return vaultCatalogPath(vaultRoot), nil
	default:
		return "", fmt.Errorf("unknown scope %q (use global or vault)", scope)
	}
}

func readCatalog(path string, quarantineCorrupt bool) UserCatalog {
	empty := UserCatalog{Version: userCatalogVersion}
	if path == "" {
		return empty
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("read user catalog failed", "path", path, "err", err)
		}
		return empty
	}
	var cat UserCatalog
	if err := yaml.Unmarshal(data, &cat); err != nil {
		slog.Warn("parse user catalog failed", "path", path, "err", err)
		if quarantineCorrupt {
			if renameErr := os.Rename(path, path+".bak"); renameErr != nil {
				slog.Warn("quarantine corrupt user catalog failed", "path", path, "backup", path+".bak", "err", renameErr)
			} else {
				slog.Warn("quarantined corrupt user catalog", "path", path, "backup", path+".bak")
			}
		}
		return empty
	}
	if cat.Version == 0 {
		cat.Version = userCatalogVersion
	}
	return cat
}

func readCatalogForWrite(path string) (UserCatalog, error) {
	empty := UserCatalog{Version: userCatalogVersion}
	if path == "" {
		return empty, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return empty, nil
		}
		slog.Warn("read user catalog failed", "path", path, "err", err)
		return empty, fmt.Errorf("read catalog: %w", err)
	}
	var cat UserCatalog
	if err := yaml.Unmarshal(data, &cat); err != nil {
		backup := path + ".bak"
		slog.Warn("parse user catalog failed before write", "path", path, "backup", backup, "err", err)
		if renameErr := os.Rename(path, backup); renameErr != nil {
			slog.Warn("quarantine corrupt user catalog failed before write", "path", path, "backup", backup, "err", renameErr)
			return empty, fmt.Errorf("catalog %s is corrupt and could not be moved to %s: %w", path, backup, renameErr)
		}
		slog.Warn("quarantined corrupt user catalog before write", "path", path, "backup", backup)
		return empty, nil
	}
	if cat.Version == 0 {
		cat.Version = userCatalogVersion
	}
	return cat, nil
}

func writeCatalog(path string, cat UserCatalog) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create catalog dir: %w", err)
	}
	data, err := yaml.Marshal(cat)
	if err != nil {
		return fmt.Errorf("marshal catalog: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write catalog: %w", err)
	}
	return nil
}

// overlay replaces entries in base with matching entries from top (by
// provider+id) and appends any top entries absent from base.
func overlay(base, top []ModelInfo, baseIsBuiltin bool) []ModelInfo {
	if len(top) == 0 {
		return base
	}
	index := map[string]int{}
	for i, m := range base {
		index[routeKey(m.Route())] = i
	}
	out := make([]ModelInfo, len(base))
	copy(out, base)
	for _, m := range top {
		key := routeKey(m.Route())
		if i, ok := index[key]; ok {
			out[i] = mergeFields(out[i], m, baseIsBuiltin)
		} else {
			out = append(out, m)
			index[key] = len(out) - 1
		}
	}
	return out
}

func modelHasAnyPrice(m ModelInfo) bool {
	return m.PriceIn != 0 || m.PriceOut != 0 || m.PriceRequest != 0
}

func hasUserPriceOverride(m ModelInfo) bool {
	return m.PriceSource == "user" && (m.PriceOverride || modelHasAnyPrice(m))
}

func takeTopFact(topSet, baseAuthored, topAuthored, baseIsBuiltin bool) (take, authored bool) {
	if topAuthored && topSet {
		return true, true
	}
	if baseIsBuiltin {
		return false, false
	}
	if baseAuthored {
		return false, true
	}
	return topSet, false
}

func mergeFields(base, top ModelInfo, baseIsBuiltin bool) ModelInfo {
	out := base
	var authored []string
	takeFact := func(fact string, topSet bool) bool {
		take, isAuthored := takeTopFact(topSet, HasAuthoredFact(base, fact), HasAuthoredFact(top, fact), baseIsBuiltin)
		if isAuthored {
			authored = append(authored, fact)
		}
		return take
	}
	if takeFact(FactName, top.Name != "") {
		out.Name = top.Name
	}
	if takeFact(FactDimensions, top.Dimensions != 0) {
		out.Dimensions = top.Dimensions
	}
	if takeFact(FactContextLen, top.ContextLen != 0) {
		out.ContextLen = top.ContextLen
	}
	out.AuthoredFacts = WithAuthoredFacts(nil, authored...)
	if top.PriceSource == "user" {
		if hasUserPriceOverride(top) {
			out.PriceIn = top.PriceIn
			out.PriceOut = top.PriceOut
			out.PriceRequest = top.PriceRequest
			out.PriceSource = "user"
			out.PriceOverride = true
		}
	} else if top.PriceSource != "" {
		out.PriceIn = top.PriceIn
		out.PriceOut = top.PriceOut
		out.PriceRequest = top.PriceRequest
		out.PriceSource = top.PriceSource
		out.PriceOverride = top.PriceOverride
	} else {
		if top.PriceIn != 0 {
			out.PriceIn = top.PriceIn
		}
		if top.PriceOut != 0 {
			out.PriceOut = top.PriceOut
		}
		if top.PriceRequest != 0 {
			out.PriceRequest = top.PriceRequest
		}
	}
	if top.ConfigHint != "" && !baseIsBuiltin {
		out.ConfigHint = top.ConfigHint
	}
	if top.Notes != "" {
		out.Notes = top.Notes
	}
	if top.TestedAt != "" {
		out.TestedAt = top.TestedAt
		out.TestLatencyMs = top.TestLatencyMs
		out.TestError = top.TestError
		out.TestErrorCode = top.TestErrorCode
	}
	if top.RecommendedSimilarityThreshold > 0 && (!baseIsBuiltin || IsUserThreshold(top)) {
		out.RecommendedSimilarityThreshold = top.RecommendedSimilarityThreshold
		out.ThresholdSource = top.ThresholdSource
	}
	if top.InvokeStrategy != "" {
		out.InvokeStrategy = top.InvokeStrategy
	}
	if top.Endpoint != "" {
		out.Endpoint = top.Endpoint
	}
	if top.Benchmark != nil {
		b := *top.Benchmark
		out.Benchmark = &b
	}
	if top.Enabled != nil {
		e := *top.Enabled
		out.Enabled = &e
	}
	out.Tier = elevateTier(out.Tier, top.Tier)
	if top.Recommended && !baseIsBuiltin {
		out.Recommended = true
	}
	if top.Local {
		out.Local = true
	}
	return out
}

func elevateTier(a, b ModelTier) ModelTier {
	if tierRank(b) > tierRank(a) {
		return b
	}
	return a
}

func tierRank(t ModelTier) int {
	switch t {
	case TierVerified:
		return 3
	case TierUserVerified:
		return 2
	case TierUnverified:
		return 1
	}
	return 0
}

func tagAsUserCatalog(m *ModelInfo) {
	if m.Tier == "" {
		m.Tier = TierUserVerified
	}
	switch {
	case m.PriceOverride:
		m.PriceSource = "user"
	case m.PriceSource == "user":
		if modelHasAnyPrice(*m) {
			m.PriceOverride = true
		} else {
			m.PriceSource = ""
		}
	case m.PriceSource == "" && modelHasAnyPrice(*m):
		m.PriceSource = "user"
		m.PriceOverride = true
	}
}

// UserThresholdRow finds the stored row that supplies the user's own similarity
// threshold for (provider, modelID), scanning vault before global.
func UserThresholdRow(vaultRoot, provider, modelID string) (ModelInfo, UserCatalogScope, bool) {
	if provider == "" || modelID == "" {
		return ModelInfo{}, "", false
	}
	for _, scope := range []UserCatalogScope{ScopeVault, ScopeGlobal} {
		if scope == ScopeVault && vaultRoot == "" {
			continue
		}
		for _, m := range userCatalogRows(scope, vaultRoot) {
			if m.Type == "embedding" && m.Provider == provider && m.ID == modelID && IsUserThreshold(m) {
				return m, scope, true
			}
		}
	}
	return ModelInfo{}, "", false
}

// UnstampedThresholdRow finds a stored row carrying a positive
// recommended_similarity_threshold without the ThresholdSourceUser stamp.
func UnstampedThresholdRow(vaultRoot, provider, modelID string) (ModelInfo, UserCatalogScope, bool) {
	if provider == "" || modelID == "" {
		return ModelInfo{}, "", false
	}
	for _, scope := range []UserCatalogScope{ScopeVault, ScopeGlobal} {
		if scope == ScopeVault && vaultRoot == "" {
			continue
		}
		for _, m := range userCatalogRows(scope, vaultRoot) {
			if m.Type != "embedding" || m.Provider != provider || m.ID != modelID {
				continue
			}
			if m.RecommendedSimilarityThreshold > 0 && m.ThresholdSource != ThresholdSourceUser {
				return m, scope, true
			}
		}
	}
	return ModelInfo{}, "", false
}

func userCatalogRows(scope UserCatalogScope, vaultRoot string) []ModelInfo {
	userCatalogMu.Lock()
	defer userCatalogMu.Unlock()

	path, err := catalogPathForScope(scope, vaultRoot)
	if err != nil {
		return nil
	}
	cat, err := readCatalogForWrite(path)
	if err != nil {
		return nil
	}
	return cat.Models
}
