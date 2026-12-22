package ai

// Discovery freshness, invalidation, and the NEW/GONE diff behind
// `2nb models discover`.
//
// Three pieces:
//   - DiscoveryCacheAgesForConfig stats the Gemini discovery cache file and
//     reports its fetched-at time (mtime) and staleness against the 24h TTL.
//   - InvalidateDiscoveryCacheForConfig deletes the cached file so the next
//     cached read-through performs a live walk and re-warms the cache.
//   - The seen baseline (LoadDiscoverySeen / SaveDiscoverySeen +
//     DiffAgainstSeen) is stored at discovery-seen.json in the same cache dir,
//     holding the "provider|id" key set of the last reported pool.

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DiscoverySourceAge reports the freshness of one discovery cache file.
type DiscoverySourceAge struct {
	Source     string `json:"source"`
	Region     string `json:"region"`
	Path       string `json:"path,omitempty"`
	Exists     bool   `json:"exists"`
	FetchedAt  string `json:"fetched_at,omitempty"`
	AgeSeconds int64  `json:"age_seconds,omitempty"`
	Stale      bool   `json:"stale"`
}

// Age returns the source's age as a duration (0 when no cache file exists).
func (a DiscoverySourceAge) Age() time.Duration {
	return time.Duration(a.AgeSeconds) * time.Second
}

func discoverySourceAge(source, region, path string, pathErr error) DiscoverySourceAge {
	a := DiscoverySourceAge{Source: source, Region: region, Path: path}
	if pathErr != nil || path == "" {
		return a
	}
	info, err := os.Stat(path)
	if err != nil {
		return a
	}
	a.Exists = true
	fetched := info.ModTime()
	a.FetchedAt = fetched.UTC().Format(time.RFC3339)
	age := time.Since(fetched)
	if age < 0 {
		age = 0
	}
	a.AgeSeconds = int64(age / time.Second)
	a.Stale = age > discoveryCacheTTL
	return a
}

// DiscoveryCacheAgesForConfig reports cache freshness for Gemini when enabled
// and either configured or already cached.
func DiscoveryCacheAgesForConfig(cfg AIConfig) []DiscoverySourceAge {
	var out []DiscoverySourceAge
	if !cfg.Gemini.Disabled {
		path, regionTag, err := geminiDiscoveryCachePath(cfg.Gemini)
		age := discoverySourceAge("gemini", regionTag, path, err)
		if age.Exists || CheckGeminiCredentials(context.Background(), cfg.Gemini) {
			out = append(out, age)
		}
	}
	return out
}

// InvalidateDiscoveryCacheForConfig removes cached Gemini listings for cfg
// while preserving the seen baseline.
func InvalidateDiscoveryCacheForConfig(cfg AIConfig) ([]string, error) {
	var removed []string
	var firstErr error
	if path, _, pathErr := geminiDiscoveryCachePath(cfg.Gemini); pathErr == nil {
		discoveryCacheMu.Lock()
		err := os.Remove(path)
		discoveryCacheMu.Unlock()
		switch {
		case err == nil:
			removed = append(removed, path)
		case os.IsNotExist(err):
		case firstErr == nil:
			firstErr = err
		}
	}
	return removed, firstErr
}

const discoverySeenVersion = 1

// DiscoverySeen is the on-disk baseline for the NEW/GONE diff: the
// "provider|id" keys of every model the last successful discovery reported.
type DiscoverySeen struct {
	Version int      `json:"version"`
	SavedAt string   `json:"saved_at"`
	Keys    []string `json:"keys"`
}

// DiscoverySeenKey is the baseline key for one model: "provider|id".
func DiscoverySeenKey(m ModelInfo) string {
	return m.Provider + "|" + m.ID
}

func seenKeyProvider(key string) string {
	provider, _, ok := strings.Cut(key, "|")
	if !ok {
		return ""
	}
	return provider
}

func discoverySeenPath() (string, error) {
	dir, err := discoveryCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "discovery-seen.json"), nil
}

// LoadDiscoverySeen reads the baseline from discovery-seen.json. A missing,
// corrupt, or version-mismatched file returns (nil, nil) so the caller re-seeds.
func LoadDiscoverySeen() (*DiscoverySeen, error) {
	path, err := discoverySeenPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var seen DiscoverySeen
	if err := json.Unmarshal(data, &seen); err != nil {
		slog.Warn("parse discovery seen baseline failed; re-seeding", "path", path, "err", err)
		return nil, nil
	}
	if seen.Version != discoverySeenVersion {
		slog.Warn("discovery seen baseline version mismatch; re-seeding", "path", path, "version", seen.Version)
		return nil, nil
	}
	return &seen, nil
}

// SaveDiscoverySeen writes the baseline key set (sorted, deduped) to
// discovery-seen.json.
func SaveDiscoverySeen(keys []string) error {
	path, err := discoverySeenPath()
	if err != nil {
		return err
	}
	sorted := dedupeSorted(keys)
	data, err := json.Marshal(DiscoverySeen{
		Version: discoverySeenVersion,
		SavedAt: time.Now().UTC().Format(time.RFC3339),
		Keys:    sorted,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func dedupeSorted(keys []string) []string {
	set := make(map[string]bool, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" || set[k] {
			continue
		}
		set[k] = true
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// DiscoveryDiff is the NEW/GONE comparison of the current discovered pool
// against the seen baseline.
type DiscoveryDiff struct {
	New      []ModelInfo `json:"new"`
	Gone     []string    `json:"gone"`
	FirstRun bool        `json:"first_run,omitempty"`
}

// DiffAgainstSeen compares the current discovered pool against the seen
// baseline. A nil seen (no baseline file) is the first run.
func DiffAgainstSeen(current []ModelInfo, catalog []ModelInfo, seen *DiscoverySeen, failed map[string]bool) DiscoveryDiff {
	d := DiscoveryDiff{New: []ModelInfo{}, Gone: []string{}}
	if seen == nil {
		d.FirstRun = true
		return d
	}
	seenSet := make(map[string]bool, len(seen.Keys))
	for _, k := range seen.Keys {
		seenSet[k] = true
	}
	currentSet := make(map[string]bool, len(current))
	for _, m := range current {
		key := DiscoverySeenKey(m)
		if currentSet[key] {
			continue
		}
		currentSet[key] = true
		if !seenSet[key] {
			d.New = append(d.New, m)
		}
	}
	catalogSet := make(map[string]bool, len(catalog))
	for _, m := range catalog {
		catalogSet[DiscoverySeenKey(m)] = true
	}
	for _, k := range dedupeSorted(seen.Keys) {
		if currentSet[k] || catalogSet[k] || failed[seenKeyProvider(k)] {
			continue
		}
		d.Gone = append(d.Gone, k)
	}
	return d
}

// NextSeenKeys builds the baseline to persist after this listing: every
// current key, plus previously-seen keys from providers whose discovery
// failed this run.
func NextSeenKeys(current []ModelInfo, seen *DiscoverySeen, failed map[string]bool) []string {
	keys := make([]string, 0, len(current))
	for _, m := range current {
		keys = append(keys, DiscoverySeenKey(m))
	}
	if seen != nil {
		for _, k := range seen.Keys {
			if failed[seenKeyProvider(k)] {
				keys = append(keys, k)
			}
		}
	}
	return dedupeSorted(keys)
}

// FailedDiscoveryProviders parses BuildModelList's discovery warnings
// ("<source> discovery failed: ...") into the provider slugs the seen keys use.
func FailedDiscoveryProviders(warnings []string) map[string]bool {
	out := map[string]bool{}
	for _, w := range warnings {
		source, _, ok := strings.Cut(w, " discovery failed")
		if !ok || source == "" || strings.Contains(source, " ") {
			continue
		}
		out[source] = true
	}
	return out
}
