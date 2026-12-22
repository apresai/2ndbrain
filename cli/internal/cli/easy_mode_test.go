package cli

import (
	"testing"

	"github.com/apresai/2ndbrain/internal/ai"
)

// TestEasyModeDefaults_GeminiMatchesDefault ensures Gemini easy mode mirrors
// DefaultAIConfig() exactly (single source of truth).
func TestEasyModeDefaults_GeminiMatchesDefault(t *testing.T) {
	embed, gen, dims := easyModeDefaults("gemini")
	d := ai.DefaultAIConfig()

	if gen != d.GenerationModel {
		t.Errorf("gemini easy-mode generation = %q, want %q", gen, d.GenerationModel)
	}
	if embed != d.EmbeddingModel {
		t.Errorf("gemini easy-mode embedding = %q, want %q", embed, d.EmbeddingModel)
	}
	if dims != d.Dimensions {
		t.Errorf("gemini easy-mode dims = %d, want %d", dims, d.Dimensions)
	}
}

func TestEasyModeDefaults_LlamaLocalMatchesDefault(t *testing.T) {
	embed, gen, dims := easyModeDefaults("llama-local")

	if gen != "gemma4-e2b" {
		t.Errorf("llama-local easy-mode generation = %q, want gemma4-e2b", gen)
	}
	if embed != "embeddinggemma-2" {
		t.Errorf("llama-local easy-mode embedding = %q, want embeddinggemma-2", embed)
	}
	if dims != 768 {
		t.Errorf("llama-local easy-mode dims = %d, want 768", dims)
	}
}
