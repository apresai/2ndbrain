package ai

import (
	"math"
	"strings"
	"testing"
)

func TestInferProvider(t *testing.T) {
	tests := []struct {
		modelID  string
		expected string
	}{
		{"gemini-4-hydrogen", "gemini"},
		{"gemini-helium", "gemini"},
		{"gemini-4-neon", "gemini"},
		{"gemma-4-31b-it", "gemini"},
		{"embeddinggemma-2", "llama-local"},
		{"gemma4-e2b", "llama-local"},
		{"gemma4-e4b", "llama-local"},
		{"bge-reranker-v2-m3", "llama-local"},
		{"unknown-model-id", ""},
	}
	for _, tt := range tests {
		t.Run(tt.modelID, func(t *testing.T) {
			got := InferProvider(tt.modelID)
			if got != tt.expected {
				t.Errorf("InferProvider(%q) = %q, want %q", tt.modelID, got, tt.expected)
			}
		})
	}
}

func TestInferModelType(t *testing.T) {
	tests := []struct {
		modelID  string
		expected string
	}{
		{"gemini-embedding-2", "embedding"},
		{"embeddinggemma-2", "embedding"},
		{"bge-reranker-v2-m3", "rerank"},
		{"gemini-4-hydrogen", "generation"},
		{"gemma4-e2b", "generation"},
	}
	for _, tt := range tests {
		t.Run(tt.modelID, func(t *testing.T) {
			got := InferModelType(tt.modelID)
			if got != tt.expected {
				t.Errorf("InferModelType(%q) = %q, want %q", tt.modelID, got, tt.expected)
			}
		})
	}
}

func TestProbeBudgetConstantsPinned(t *testing.T) {
	if probeGenMaxTokens < 1024 {
		t.Errorf("probeGenMaxTokens = %d, want >= 1024", probeGenMaxTokens)
	}
	if got := DefaultProbeSpec(ProbeTest).OutputTokens; got != probeGenMaxTokens {
		t.Errorf("ProbeTest cost spec OutputTokens = %d, want probeGenMaxTokens (%d)", got, probeGenMaxTokens)
	}
}

func TestResolveProbeDimensions(t *testing.T) {
	tests := []struct {
		name       string
		cfg        AIConfig
		provider   string
		modelID    string
		wantProbe  int
		wantStrict int
	}{
		{
			name:     "configured slot honors a supported override and enforces it",
			cfg:      AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2", Dimensions: 1024},
			provider: "gemini", modelID: "gemini-embedding-2",
			wantProbe: 1024, wantStrict: 1024,
		},
		{
			name:     "configured slot default width is enforced",
			cfg:      AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2", Dimensions: 768},
			provider: "gemini", modelID: "gemini-embedding-2",
			wantProbe: 768, wantStrict: 768,
		},
		{
			name:     "configured slot out-of-catalog override is requested but not enforced",
			cfg:      AIConfig{EmbeddingProvider: "llama-local", EmbeddingModel: "embeddinggemma-2", Dimensions: 1024},
			provider: "llama-local", modelID: "embeddinggemma-2",
			wantProbe: 1024, wantStrict: 0,
		},
		{
			name:     "configured slot matryoshka width is enforced",
			cfg:      AIConfig{EmbeddingProvider: "llama-local", EmbeddingModel: "embeddinggemma-2", Dimensions: 256},
			provider: "llama-local", modelID: "embeddinggemma-2",
			wantProbe: 256, wantStrict: 256,
		},
		{
			name:     "other model takes a width it supports",
			cfg:      AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2", Dimensions: 1024},
			provider: "gemini", modelID: "gemini-embedding-001",
			wantProbe: 1024, wantStrict: 1024,
		},
		{
			name:     "other model ignores a width it cannot emit and uses its catalog default",
			cfg:      AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2", Dimensions: 999},
			provider: "gemini", modelID: "gemini-embedding-001",
			wantProbe: 768, wantStrict: 768,
		},
		{
			name:     "other provider with no dimensions uses the catalog default",
			cfg:      AIConfig{Provider: "gemini", EmbeddingModel: "gemini-embedding-2"},
			provider: "llama-local", modelID: "embeddinggemma-2",
			wantProbe: 768, wantStrict: 768,
		},
		{
			name:     "unknown model enforces nothing",
			cfg:      AIConfig{Provider: "gemini"},
			provider: "gemini", modelID: "not-in-any-catalog",
			wantProbe: 0, wantStrict: 0,
		},
		{
			name:     "unknown model in the configured slot requests the override, enforces nothing",
			cfg:      AIConfig{Provider: "gemini", EmbeddingModel: "not-in-any-catalog", Dimensions: 512},
			provider: "gemini", modelID: "not-in-any-catalog",
			wantProbe: 512, wantStrict: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			probe, strict := resolveProbeDimensions(tt.cfg, tt.provider, tt.modelID, "")
			if probe != tt.wantProbe || strict != tt.wantStrict {
				t.Errorf("resolveProbeDimensions = (%d, %d), want (%d, %d)", probe, strict, tt.wantProbe, tt.wantStrict)
			}
		})
	}
}

func TestValidateEmbeddingProbeVector(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	tests := []struct {
		name       string
		vecs       [][]float32
		strict     int
		wantErr    string
		wantDetail string
	}{
		{"nil result", nil, 0, "got empty embedding vector", ""},
		{"empty first vector", [][]float32{{}}, 0, "got empty embedding vector", ""},
		{"wrong width", [][]float32{{1, 0, 0}}, 4, "embedding dimension mismatch from m: got 3d, expected 4d", ""},
		{"NaN component", [][]float32{{1, nan}}, 0, "non-finite", ""},
		{"Inf component", [][]float32{{inf, 1}}, 0, "non-finite", ""},
		{"all zeros", [][]float32{{0, 0, 0}}, 3, "zero/degenerate L2 norm", ""},
		{"vanishing norm", [][]float32{{1e-9, 1e-9}}, 0, "zero/degenerate L2 norm", ""},
		{"3-4-5 vector", [][]float32{{3, 4}}, 2, "", "dims=2, L2=5.00"},
		{"unit vector, width not enforced", [][]float32{{1, 0, 0, 0}}, 0, "", "dims=4, L2=1.00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateEmbeddingProbeVector("m", tt.vecs, tt.strict)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.wantDetail {
				t.Errorf("detail = %q, want %q", got, tt.wantDetail)
			}
		})
	}
}

func TestValidateGenerationProbeResponse(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr string
	}{
		{"empty", "", "", "empty response from m"},
		{"whitespace only", " \n\t ", "", "empty response from m"},
		{"digit", "4", "4", ""},
		{"digit with newline", "\n4\n", "4", ""},
		{"sentence", "2+2 equals 4.", "2+2 equals 4.", ""},
		{"word, mixed case", "Four", "Four", ""},
		{"internal whitespace collapsed", "The answer\n\n  is   4", "The answer is 4", ""},
		{"unrelated", "I cannot help with that", "", `unexpected response from m (expected 4, got "I cannot help with that")`},
		{"wrong number", "5", "", "unexpected response from m (expected 4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateGenerationProbeResponse("m", tt.raw)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateGenerationProbeResponse_TruncatesByRune(t *testing.T) {
	long := "4 " + strings.Repeat("é", 200)
	got, err := validateGenerationProbeResponse("m", long)
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(strings.TrimSuffix(got, "..."))); n != 80 {
		t.Errorf("truncated to %d runes, want 80", n)
	}
	if !strings.HasSuffix(got, "...") {
		t.Errorf("truncated response should end with ellipsis: %q", got)
	}
	for _, r := range got {
		if r == '\uFFFD' {
			t.Fatalf("truncation split a multi-byte rune: %q", got)
		}
	}
	if got := truncateProbeRunes("short", 80); got != "short" {
		t.Errorf("short input changed: %q", got)
	}
}

func TestProbeLlamaLocalGuard_ExplicitEndpointDialed(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("TWONB_SKIP_ENGINE_AUTOSTART", "1")

	cfg := AIConfig{}
	cfg.Llama.GenEndpoint = "http://127.0.0.1:9"
	res, err := TestProbeModel(t.Context(), cfg, "gemma4-e2b", "llama-local", "generation", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("generation probe against a dead endpoint passed")
	}
	if strings.Contains(res.Detail, "not available for generation") {
		t.Errorf("explicit endpoint should be dialed, got the weights guard: %q", res.Detail)
	}
	if res.Code != TestErrProviderUnreachable && res.Code != TestErrTimeout {
		t.Errorf("code = %q (detail %q)", res.Code, res.Detail)
	}

	res, err = TestProbeModel(t.Context(), AIConfig{}, "gemma4-e2b", "llama-local", "generation", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Code != TestErrProviderUnreachable {
		t.Errorf("default probe without weights: ok=%v code=%q detail=%q", res.OK, res.Code, res.Detail)
	}
}
