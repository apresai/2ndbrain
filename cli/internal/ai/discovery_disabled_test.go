package ai

import (
	"context"
	"testing"
	"time"
)

func TestDiscoverySkipsDisabledProviders(t *testing.T) {
	setupDiscoveryCacheDir(t)

	cfg := AIConfig{}
	cfg.SetProviderDisabled("gemini", true)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	models, warnings := discoverVendorModels(ctx, cfg, true, false)
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none: a disabled provider is not a failure", warnings)
	}
	if len(models) != 0 {
		t.Errorf("models = %d rows, want 0: a disabled provider contributes nothing", len(models))
	}
}

func TestDiscoveryIncludesDisabledProvidersForTheWizard(t *testing.T) {
	setupDiscoveryCacheDir(t)
	t.Setenv("GEMINI_API_KEY", "test-key-for-cache-hit")

	cfg := AIConfig{}
	cfg.SetProviderDisabled("gemini", true)
	path, regionTag, err := geminiDiscoveryCachePath(cfg.Gemini)
	if err != nil {
		t.Fatalf("geminiDiscoveryCachePath: %v", err)
	}
	writeSyntheticDiscoveryCache(t, path, regionTag, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	models, _ := discoverVendorModels(ctx, cfg, true, true)
	if len(models) == 0 {
		t.Errorf("wizard include-disabled walk returned 0 rows from warm Gemini cache")
	}
}

func TestDiscoverServesTheSeededCache(t *testing.T) {
	setupDiscoveryCacheDir(t)
	t.Setenv("GEMINI_API_KEY", "test-key-for-cache-hit")

	cfg := AIConfig{}
	path, regionTag, err := geminiDiscoveryCachePath(cfg.Gemini)
	if err != nil {
		t.Fatalf("geminiDiscoveryCachePath: %v", err)
	}
	writeSyntheticDiscoveryCache(t, path, regionTag, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	models, warnings := discoverVendorModels(ctx, cfg, true, false)
	if len(models) == 0 {
		t.Fatalf("cached discovery returned 0 rows (warnings: %v)", warnings)
	}
}
