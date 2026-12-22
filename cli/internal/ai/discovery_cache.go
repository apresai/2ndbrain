package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Discovery is cached for 24h on disk under the XDG cache dir, with a stale
// entry used as fallback when the live call fails.

const discoveryCacheTTL = 24 * time.Hour

var discoveryCacheMu sync.Mutex

// cachedDiscovery is the on-disk envelope. Version guards against a future
// ModelInfo change silently deserializing into nonsense.
type cachedDiscovery struct {
	Version int         `json:"version"`
	Region  string      `json:"region"`
	Models  []ModelInfo `json:"models"`
}

// DiscoveryCacheVersion is the on-disk cache schema version.
const DiscoveryCacheVersion = 3

// geminiDiscoveryCachePath returns the cache path and human region tag for
// Gemini discovery ("api" for Developer API key mode, "vertex/<location>" for
// Vertex AI).
func geminiDiscoveryCachePath(cfg GeminiConfig) (path, regionTag string, err error) {
	dir, err := discoveryCacheDir()
	if err != nil {
		return "", "", err
	}
	if geminiUsesVertex(cfg) {
		loc := ResolveGCPLocation(cfg.Location)
		proj := ResolveGCPProject(cfg.Project)
		regionTag = "vertex/" + loc
		name := fmt.Sprintf("gemini-vertex-%s-%s.json", sanitizeCacheKey(loc), sanitizeCacheKey(proj))
		return filepath.Join(dir, name), regionTag, nil
	}
	return filepath.Join(dir, "gemini-api.json"), "api", nil
}

// listGeminiModelsThroughCache backs ListGeminiVendorModelsCached with the 24h
// disk cache and stale-on-error fallback.
func listGeminiModelsThroughCache(ctx context.Context, cfg GeminiConfig) ([]ModelInfo, error) {
	path, regionTag, pathErr := geminiDiscoveryCachePath(cfg)

	discoveryCacheMu.Lock()
	defer discoveryCacheMu.Unlock()

	if pathErr == nil {
		if models, ok := readDiscoveryCache(path, regionTag, true); ok {
			return models, nil
		}
	}

	models, err := ListGeminiVendorModels(ctx, cfg)
	if err != nil {
		if pathErr == nil {
			if stale, ok := readDiscoveryCache(path, regionTag, false); ok {
				slog.Warn("gemini discovery failed, using stale cache", "path", path, "err", err)
				return stale, nil
			}
		}
		return nil, err
	}
	if pathErr == nil {
		if writeErr := writeDiscoveryCache(path, regionTag, models); writeErr != nil {
			slog.Debug("write gemini discovery cache failed", "path", path, "err", writeErr)
		}
	}
	return models, nil
}

func discoveryCacheDir() (string, error) {
	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "2nb", "discovery"), nil
	}
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "2nb", "discovery"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache", "2nb", "discovery"), nil
}

// sanitizeCacheKey keeps a filename component to a safe alphabet so a
// hand-edited region/project can never escape the cache directory.
func sanitizeCacheKey(s string) string {
	if s == "" {
		return "none"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func readDiscoveryCache(path, region string, freshOnly bool) ([]ModelInfo, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	if freshOnly && time.Since(info.ModTime()) > discoveryCacheTTL {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var doc cachedDiscovery
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, false
	}
	if doc.Version != DiscoveryCacheVersion || doc.Region != region || len(doc.Models) == 0 {
		return nil, false
	}
	return doc.Models, true
}

func writeDiscoveryCache(path, region string, models []ModelInfo) error {
	if len(models) == 0 {
		return nil
	}
	data, err := json.Marshal(cachedDiscovery{
		Version: DiscoveryCacheVersion,
		Region:  region,
		Models:  models,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
