package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/apresai/2ndbrain/internal/ai"
	"github.com/apresai/2ndbrain/internal/vault"
)

// initAIProviders registers AI providers based on vault config.
// Idempotent: skips if the provider is already registered.
func initAIProviders(v *vault.Vault) {
	initAIProvidersFor(v.Config.AI, v.Root)
}

// initAIProvidersFor is initAIProviders over a bare config and vault root, so a
// caller that has no open vault can still register providers. `2nb doctor`'s
// credential and model tier depends on this: it must probe the provider
// without vault.Open's side effects (creating .2ndbrain/, appending to
// .gitignore, creating index.db). vaultRoot may be "" (kept for signature parity).
func initAIProvidersFor(cfg ai.AIConfig, vaultRoot string) {
	_ = vaultRoot
	ctx := context.Background()

	for _, providerName := range cfg.ActiveProviders() {
		if ai.IsRemovedProvider(providerName) {
			if !flagPorcelain {
				fmt.Fprintf(os.Stderr, "error: provider %q has been removed; switch to gemini or llama-local via `2nb ai setup` or `2nb config set ai.provider=gemini`\n", providerName)
			}
			continue
		}
		if providerSlotsRegistered(ai.DefaultRegistry, cfg, providerName) {
			continue
		}
		switch providerName {
		case "gemini":
			if err := ai.InitGemini(ctx, ai.DefaultRegistry, cfg.Gemini, cfg); err != nil {
				if !flagPorcelain {
					fmt.Fprintf(os.Stderr, "warning: gemini init: %v\n", err)
				}
			}
		case "llama-local":
			if err := ai.InitLlama(ctx, ai.DefaultRegistry, cfg.Llama, cfg); err != nil {
				if !flagPorcelain {
					fmt.Fprintf(os.Stderr, "warning: llama-local init: %v\n", err)
				}
			}
		}
	}
}

func providerSlotsRegistered(reg *ai.Registry, cfg ai.AIConfig, providerName string) bool {
	if providerName == "" {
		return true
	}
	if cfg.EffectiveEmbeddingProvider() == providerName {
		if _, err := reg.Embedder(providerName); err != nil {
			return false
		}
	}
	if cfg.EffectiveGenerationProvider() == providerName {
		if _, err := reg.Generator(providerName); err != nil {
			return false
		}
	}
	if cfg.RerankEnabled() && cfg.EffectiveRerankProvider() == providerName {
		if _, err := reg.Reranker(providerName); err != nil {
			return false
		}
	}
	return true
}
