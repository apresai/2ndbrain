package ai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func setupDiscoveryCacheDir(t *testing.T) string {
	t.Helper()
	setupHome(t)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv(skipKeychainEnv, "1")
	return filepath.Join(cache, "2nb", "discovery")
}

func writeSyntheticDiscoveryCache(t *testing.T, path, region string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cachedDiscovery{
		Version: DiscoveryCacheVersion,
		Region:  region,
		Models:  []ModelInfo{{ID: "gemini-test-model", Provider: "gemini", Type: "generation", Tier: TierUnverified}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverySeenRoundTrip(t *testing.T) {
	setupDiscoveryCacheDir(t)

	seen, err := LoadDiscoverySeen()
	if err != nil {
		t.Fatalf("load missing: %v", err)
	}
	if seen != nil {
		t.Fatalf("missing baseline must load as nil, got %+v", seen)
	}

	if err := SaveDiscoverySeen([]string{"gemini|zeta", "gemini|alpha", "", "gemini|zeta", "llama-local|m1"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	seen, err = LoadDiscoverySeen()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if seen == nil {
		t.Fatal("saved baseline did not load")
	}
	want := []string{"gemini|alpha", "gemini|zeta", "llama-local|m1"}
	if !reflect.DeepEqual(seen.Keys, want) {
		t.Fatalf("keys = %v, want sorted deduped %v", seen.Keys, want)
	}
	if seen.Version != discoverySeenVersion {
		t.Fatalf("version = %d, want %d", seen.Version, discoverySeenVersion)
	}
	if seen.SavedAt == "" {
		t.Fatal("SavedAt not stamped")
	}
	if _, err := time.Parse(time.RFC3339, seen.SavedAt); err != nil {
		t.Fatalf("SavedAt %q is not RFC3339: %v", seen.SavedAt, err)
	}
}

func TestLoadDiscoverySeen_CorruptAndVersionMismatchReseed(t *testing.T) {
	dir := setupDiscoveryCacheDir(t)
	path := filepath.Join(dir, "discovery-seen.json")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if seen, err := LoadDiscoverySeen(); err != nil || seen != nil {
		t.Fatalf("corrupt baseline must load as (nil, nil), got (%+v, %v)", seen, err)
	}

	if err := os.WriteFile(path, []byte(`{"version":99,"keys":["gemini|m"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if seen, err := LoadDiscoverySeen(); err != nil || seen != nil {
		t.Fatalf("version-mismatched baseline must load as (nil, nil), got (%+v, %v)", seen, err)
	}
}

func TestDiffAgainstSeen_FirstRunSeedsSilently(t *testing.T) {
	current := []ModelInfo{
		{ID: "gemini-4-hydrogen", Provider: "gemini"},
		{ID: "gemini-helium", Provider: "gemini"},
	}
	d := DiffAgainstSeen(current, nil, nil, nil)
	if !d.FirstRun {
		t.Fatal("nil baseline must report FirstRun")
	}
	if len(d.New) != 0 || len(d.Gone) != 0 {
		t.Fatalf("first run must badge nothing: new=%v gone=%v", d.New, d.Gone)
	}
	if d.New == nil || d.Gone == nil {
		t.Fatal("New/Gone must be non-nil so JSON emits [] not null")
	}
}

func TestDiffAgainstSeen_NewAndGone(t *testing.T) {
	seen := &DiscoverySeen{Version: discoverySeenVersion, Keys: []string{"gemini|old-model", "gemini|kept-model"}}
	current := []ModelInfo{
		{ID: "kept-model", Provider: "gemini"},
		{ID: "brand-new", Provider: "gemini"},
	}
	d := DiffAgainstSeen(current, nil, seen, nil)
	if d.FirstRun {
		t.Fatal("existing baseline must not report FirstRun")
	}
	if len(d.New) != 1 || d.New[0].ID != "brand-new" {
		t.Fatalf("New = %+v, want exactly brand-new", d.New)
	}
	if len(d.Gone) != 1 || d.Gone[0] != "gemini|old-model" {
		t.Fatalf("Gone = %v, want exactly gemini|old-model", d.Gone)
	}
}

func TestDiffAgainstSeen_FailedProviderShieldsGone(t *testing.T) {
	seen := &DiscoverySeen{Version: discoverySeenVersion, Keys: []string{
		"llama-local|local-model", "gemini|delisted-model",
	}}
	current := []ModelInfo{{ID: "fresh", Provider: "gemini"}}
	failed := map[string]bool{"llama-local": true}
	d := DiffAgainstSeen(current, nil, seen, failed)
	if len(d.Gone) != 1 || d.Gone[0] != "gemini|delisted-model" {
		t.Fatalf("Gone = %v, want only gemini|delisted-model", d.Gone)
	}
	if len(d.New) != 1 || d.New[0].ID != "fresh" {
		t.Fatalf("New = %+v, want exactly fresh", d.New)
	}
}

func TestDiffAgainstSeen_AdoptedModelIsNotGone(t *testing.T) {
	seen := &DiscoverySeen{Version: discoverySeenVersion, Keys: []string{
		"gemini|gemini-adopted", "gemini|truly-delisted",
	}}
	catalog := []ModelInfo{{ID: "gemini-adopted", Provider: "gemini"}}
	d := DiffAgainstSeen(nil, catalog, seen, nil)
	if len(d.Gone) != 1 || d.Gone[0] != "gemini|truly-delisted" {
		t.Fatalf("Gone = %v, want only gemini|truly-delisted", d.Gone)
	}
	if len(d.New) != 0 {
		t.Fatalf("catalog rows must never be badged NEW, got %+v", d.New)
	}
}

func TestNextSeenKeys_CarriesFailedProvidersForward(t *testing.T) {
	seen := &DiscoverySeen{Version: discoverySeenVersion, Keys: []string{
		"llama-local|local-model", "gemini|delisted-model",
	}}
	current := []ModelInfo{{ID: "fresh", Provider: "gemini"}}
	got := NextSeenKeys(current, seen, map[string]bool{"llama-local": true})
	want := []string{"gemini|fresh", "llama-local|local-model"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NextSeenKeys = %v, want %v", got, want)
	}

	got = NextSeenKeys(current, nil, map[string]bool{"llama-local": true})
	if !reflect.DeepEqual(got, []string{"gemini|fresh"}) {
		t.Fatalf("first-run NextSeenKeys = %v, want just the current keys", got)
	}
}

func TestFailedDiscoveryProviders(t *testing.T) {
	warnings := []string{
		"gemini discovery failed: invalid key",
		"policy: unknown vendor slug",
		"model gemini-foo discovery failed somewhere else entirely",
	}
	got := FailedDiscoveryProviders(warnings)
	want := map[string]bool{"gemini": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FailedDiscoveryProviders = %v, want %v", got, want)
	}
}

func TestDiscoveryCacheAgesForConfig_SyntheticFile(t *testing.T) {
	dir := setupDiscoveryCacheDir(t)
	geminiPath := filepath.Join(dir, "gemini-api.json")
	writeSyntheticDiscoveryCache(t, geminiPath, "api", time.Now().Add(-2*time.Hour))

	ages := DiscoveryCacheAgesForConfig(DefaultAIConfig())
	if len(ages) != 1 {
		t.Fatalf("expected 1 age row, got %+v", ages)
	}
	if ages[0].Source != "gemini" || !ages[0].Exists || ages[0].Stale {
		t.Fatalf("gemini row = %+v, want exists and fresh", ages[0])
	}
	if ages[0].AgeSeconds < 7100 || ages[0].AgeSeconds > 7300 {
		t.Fatalf("age = %ds, want ~7200", ages[0].AgeSeconds)
	}
}

func TestInvalidateDiscoveryCacheForConfig_RemovesGeminiCacheKeepsBaseline(t *testing.T) {
	dir := setupDiscoveryCacheDir(t)
	geminiPath := filepath.Join(dir, "gemini-api.json")
	writeSyntheticDiscoveryCache(t, geminiPath, "api", time.Now())
	if err := SaveDiscoverySeen([]string{"gemini|m"}); err != nil {
		t.Fatal(err)
	}

	aiCfg := DefaultAIConfig()
	removed, err := InvalidateDiscoveryCacheForConfig(aiCfg)
	if err != nil {
		t.Fatalf("invalidate: %v", err)
	}
	if len(removed) != 1 || removed[0] != geminiPath {
		t.Fatalf("removed = %v, want [%s]", removed, geminiPath)
	}
	if _, statErr := os.Stat(geminiPath); !os.IsNotExist(statErr) {
		t.Fatalf("gemini cache file survived invalidation")
	}
	if seen, loadErr := LoadDiscoverySeen(); loadErr != nil || seen == nil {
		t.Fatalf("seen baseline must survive invalidation, got (%+v, %v)", seen, loadErr)
	}
}
