package ai

import "fmt"

// BuiltinCatalog returns all models that 2nb has verified API harnesses for.
func BuiltinCatalog() []ModelInfo {
	var models []ModelInfo

	// Google Gemini Embeddings
	models = append(models, ModelInfo{
		ID:                             "gemini-embedding-2",
		Name:                           "Google Gemini Embedding 2",
		Provider:                       "gemini",
		Type:                           "embedding",
		Dimensions:                     768,
		SupportedDimensions:            []int{768, 1024, 1536, 3072},
		Modalities:                     []string{"text", "image", "video", "audio", "pdf"},
		ContextLen:                     8192,
		PriceIn:                        0.20,
		PriceOut:                       0,
		Local:                          false,
		Tier:                           TierVerified,
		ReleaseDate:                    "2026-06-01",
		Recommended:                    true,
		ConfigHint:                     configHint("gemini", "embedding", "gemini-embedding-2"),
		RecommendedSimilarityThreshold: 0.60,
		Notes:                          "Default Google multimodal + text embeddings (8K context, 768/1024/1536/3072 Matryoshka dims, unit-normalized)",
	})

	models = append(models, ModelInfo{
		ID:                             "gemini-embedding-001",
		Name:                           "Google Gemini Embedding 001",
		Provider:                       "gemini",
		Type:                           "embedding",
		Dimensions:                     768,
		SupportedDimensions:            []int{768, 1024, 1536, 3072},
		Modalities:                     []string{"text"},
		ContextLen:                     2048,
		PriceIn:                        0.15,
		PriceOut:                       0,
		Local:                          false,
		Tier:                           TierVerified,
		ReleaseDate:                    "2025-07-14",
		Recommended:                    true,
		ConfigHint:                     configHint("gemini", "embedding", "gemini-embedding-001"),
		RecommendedSimilarityThreshold: 0.60,
		Notes:                          "Google text embeddings (2K context, 768/1024/1536/3072 Matryoshka dims)",
	})

	// Google Gemini Generation (Gemini 4 Elemental Lineup)
	models = append(models, ModelInfo{
		ID:          "gemini-helium",
		Name:        "Google Gemini Helium",
		Provider:    "gemini",
		Type:        "generation",
		ContextLen:  1048576,
		PriceIn:     1.50,
		PriceOut:    7.50,
		Local:       false,
		Tier:        TierVerified,
		ReleaseDate: "2026-12-18",
		Recommended: true,
		ConfigHint:  configHint("gemini", "generation", "gemini-helium"),
		Notes:       "High-volume successor to Hydrogen (>40% fewer output tokens); global/us regions only; supports minimal/xhigh thinking",
	})

	models = append(models, ModelInfo{
		ID:          "gemini-4-neon",
		Name:        "Google Gemini 4 Neon",
		Provider:    "gemini",
		Type:        "generation",
		ContextLen:  1048576,
		PriceIn:     3.00,
		PriceOut:    15.00,
		Local:       false,
		Tier:        TierVerified,
		ReleaseDate: "2026-11-15",
		Recommended: true,
		ConfigHint:  configHint("gemini", "generation", "gemini-4-neon"),
		Notes:       "Mid-tier frontier reasoning and engineering (Paid Tier), 1M context; supports xhigh thinking",
	})

	models = append(models, ModelInfo{
		ID:          "gemini-4-hydrogen",
		Name:        "Google Gemini 4 Hydrogen",
		Provider:    "gemini",
		Type:        "generation",
		ContextLen:  1048576,
		PriceIn:     1.50,
		PriceOut:    7.50,
		Local:       false,
		Tier:        TierVerified,
		ReleaseDate: "2026-10-01",
		Recommended: true,
		ConfigHint:  configHint("gemini", "generation", "gemini-4-hydrogen"),
		Notes:       "2nb default; Gemini 4 multimodal reasoning and agentic model (Free Tier + Paid Tier), 1M context; supports xhigh thinking",
	})

	models = append(models, ModelInfo{
		ID:          "gemini-4-carbon",
		Name:        "Google Gemini 4 Carbon",
		Provider:    "gemini",
		Type:        "generation",
		ContextLen:  1048576,
		PriceIn:     4.00,
		PriceOut:    20.00,
		Local:       false,
		Tier:        TierVerified,
		ReleaseDate: "2026-10-15",
		Recommended: false,
		ConfigHint:  configHint("gemini", "generation", "gemini-4-carbon"),
		Notes:       "Gemini 4 flagship deep reasoning model (Paid Tier), 1M context; low/medium/high thinking",
	})

	models = append(models, ModelInfo{
		ID:          "gemini-4-argon",
		Name:        "Google Gemini 4 Argon",
		Provider:    "gemini",
		Type:        "generation",
		ContextLen:  1048576,
		PriceIn:     4.00,
		PriceOut:    20.00,
		Local:       false,
		Tier:        TierVerified,
		ReleaseDate: "2026-09-15",
		Recommended: false,
		ConfigHint:  configHint("gemini", "generation", "gemini-4-argon"),
		Notes:       "Deprecated 2026-12-15; blocked for new projects and routes to gemini-4-carbon at Carbon rates (migrate to gemini-4-carbon or gemini-4-neon)",
	})

	// llama-local Embedding (bundled llama.cpp engine)
	models = append(models, ModelInfo{
		ID:                             "embeddinggemma-2",
		Name:                           "EmbeddingGemma 2",
		Provider:                       llamaProviderName,
		Type:                           "embedding",
		Dimensions:                     768,
		SupportedDimensions:            []int{128, 256, 512, 768}, // Matryoshka
		ContextLen:                     2048,
		Local:                          true,
		Tier:                           TierVerified,
		Recommended:                    true,
		ConfigHint:                     configHint(llamaProviderName, "embedding", "embeddinggemma-2"),
		RecommendedSimilarityThreshold: 0.60,
		Notes:                          "Default local Gemma 4 text encoder (Apache 2.0, 310 MB Q8_0); 768d Matryoshka (512/256/128); asymmetric task prefixes (ai.task_preset)",
		InvokeStrategy:                 StrategyLlamaEmbeddings,
	})

	// Legacy 300M row: kept so vaults already indexed with it stay valid.
	models = append(models, ModelInfo{
		ID:                             "embeddinggemma-300m",
		Name:                           "EmbeddingGemma 300M",
		Provider:                       llamaProviderName,
		Type:                           "embedding",
		Dimensions:                     768,
		SupportedDimensions:            []int{128, 256, 512, 768}, // Matryoshka
		ContextLen:                     2048,
		Local:                          true,
		Tier:                           TierVerified,
		Recommended:                    false,
		ConfigHint:                     configHint(llamaProviderName, "embedding", "embeddinggemma-300m"),
		RecommendedSimilarityThreshold: 0.35,
		Notes:                          "Legacy local embedder (Gemma Terms); 768d Matryoshka (512/256/128); 2K context; asymmetric task prefixes (ai.task_preset)",
		InvokeStrategy:                 StrategyLlamaEmbeddings,
	})

	// llama-local Generation (bundled llama.cpp engine)
	for _, m := range []struct {
		id, name    string
		ctxLen      int
		recommended bool
	}{
		{"gemma4-e4b", "Gemma 4 E4B", 131072, false},
		{"gemma4-e2b", "Gemma 4 E2B", 131072, true},
	} {
		models = append(models, ModelInfo{
			ID:             m.id,
			Name:           m.name,
			Provider:       llamaProviderName,
			Type:           "generation",
			ContextLen:     m.ctxLen,
			Local:          true,
			Tier:           TierVerified,
			Recommended:    m.recommended,
			ConfigHint:     configHint(llamaProviderName, "generation", m.id),
			InvokeStrategy: StrategyLlamaChat,
		})
	}

	// Rerank (local cross-encoder; optional stage, default OFF)
	models = append(models, ModelInfo{
		ID:             "bge-reranker-v2-m3",
		Name:           "BGE Reranker v2 m3",
		Provider:       llamaProviderName,
		Type:           "rerank",
		ContextLen:     8192,
		Local:          true,
		Tier:           TierVerified,
		ConfigHint:     configHint(llamaProviderName, "rerank", "bge-reranker-v2-m3"),
		Notes:          "local cross-encoder reranker (bundled llama.cpp); default OFF",
		InvokeStrategy: StrategyLlamaRerank,
	})

	for i := range models {
		switch {
		case models[i].Local:
			models[i].PriceSource = "builtin"
		case models[i].PriceIn > 0 || models[i].PriceOut > 0 || models[i].PriceRequest > 0:
			models[i].PriceSource = "builtin"
		}
	}

	return models
}

// configHint returns a human-readable command to switch to a model.
func configHint(provider, modelType, modelID string) string {
	switch modelType {
	case "embedding":
		return fmt.Sprintf("2nb config set ai.provider %s && 2nb config set ai.embedding_model %s", provider, modelID)
	case "rerank":
		return fmt.Sprintf("2nb config set ai.rerank.model %s && 2nb config set ai.rerank.enabled true", modelID)
	default:
		return fmt.Sprintf("2nb config set ai.provider %s && 2nb config set ai.generation_model %s", provider, modelID)
	}
}

// catalogKey is the composite identity key for a ModelInfo: provider + id
// separated by NUL so neither field can spoof the other.
func catalogKey(provider, id string) string {
	return provider + "\x00" + id
}
