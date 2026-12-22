package ai

import (
	"context"
	"os"
	"slices"
	"testing"

	"google.golang.org/genai"
)

func TestGeminiElementalClassification(t *testing.T) {
	cases := []struct {
		id          string
		want4       bool
		wantThink   bool
		wantXHigh   bool
		wantMinimal bool
	}{
		{"gemini-4-hydrogen", true, true, true, false},
		{"gemini-helium", true, true, true, true},
		{"gemini-4-helium", true, true, true, true},
		{"gemini-4-neon", true, true, true, false},
		{"gemini-4-argon", true, true, false, false},
		{"gemini-4-carbon", true, true, false, false},
		// Future elemental models (with or without -4-).
		{"gemini-4-lithium", true, true, true, false},
		{"gemini-krypton-preview", true, true, true, false},
		// With API resource prefixes.
		{"models/gemini-helium", true, true, true, true},
		{"publishers/google/models/gemini-4-neon", true, true, true, false},
		// Gemini 3.x and 2.5.
		{"gemini-3.8-flash", false, true, false, false},
		{"gemini-3.5-flash-lite", false, true, false, true},
		{"gemini-2.5-flash", false, false, false, false},
		// Excluded non-text models.
		{"gemini-4-live", false, false, false, false},
		{"gemini-4-live-translate", false, false, false, false},
		{"gemini-3.8-flash-tts", false, false, false, false},
		{"gemini-3.1-flash-image", false, false, false, false},
		{"gemini-embedding-2", false, false, false, false},
		{"gemini-nano-banana-3", false, false, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			if got := IsGemini4Model(tc.id); got != tc.want4 {
				t.Errorf("IsGemini4Model(%q) = %v, want %v", tc.id, got, tc.want4)
			}
			if got := IsGeminiThinkingLevelModel(tc.id); got != tc.wantThink {
				t.Errorf("IsGeminiThinkingLevelModel(%q) = %v, want %v", tc.id, got, tc.wantThink)
			}
			if got := GeminiSupportsXHigh(tc.id); got != tc.wantXHigh {
				t.Errorf("GeminiSupportsXHigh(%q) = %v, want %v", tc.id, got, tc.wantXHigh)
			}
			if got := GeminiSupportsMinimal(tc.id); got != tc.wantMinimal {
				t.Errorf("GeminiSupportsMinimal(%q) = %v, want %v", tc.id, got, tc.wantMinimal)
			}
		})
	}
}

func TestGeminiReleaseDateAndSort(t *testing.T) {
	if got := GeminiReleaseDate("gemini-helium"); got != "2026-12-18" {
		t.Errorf("gemini-helium release date = %q, want 2026-12-18", got)
	}
	if got := GeminiReleaseDate("antigravity-preview-09-2026"); got != "2026-09-01" {
		t.Errorf("MM-YYYY parse = %q, want 2026-09-01", got)
	}
	if got := GeminiReleaseDate("gemini-custom-2027-03-15"); got != "2027-03-15" {
		t.Errorf("YYYY-MM-DD parse = %q, want 2027-03-15", got)
	}

	models := []ModelInfo{
		{ID: "gemini-2.5-flash", ReleaseDate: "2025-06-17"},
		{ID: "gemini-4-argon", ReleaseDate: "2026-09-15"},
		{ID: "gemini-4-hydrogen", ReleaseDate: "2026-10-01"},
		{ID: "gemini-4-neon", ReleaseDate: "2026-11-15"},
		{ID: "gemini-helium", ReleaseDate: "2026-12-18"},
		{ID: "gemini-4-lithium", ReleaseDate: ""}, // brand-new undated elemental
		{ID: "gemini-3.8-flash", ReleaseDate: "2026-08-01"},
	}
	SortGeminiModelsNewestFirst(models)
	got := make([]string, len(models))
	for i, m := range models {
		got[i] = m.ID
	}
	want := []string{
		"gemini-4-lithium",
		"gemini-helium",
		"gemini-4-neon",
		"gemini-4-hydrogen",
		"gemini-4-argon",
		"gemini-3.8-flash",
		"gemini-2.5-flash",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("sorted = %v, want %v", got, want)
	}
}

func TestGeminiModelFromAPI_Filtering(t *testing.T) {
	// Developer API cases.
	devCases := []struct {
		name     string
		model    *genai.Model
		wantOK   bool
		wantID   string
		wantType string
	}{
		{
			name: "elemental helium",
			model: &genai.Model{
				Name:             "models/gemini-helium",
				DisplayName:      "Gemini Helium",
				InputTokenLimit:  1048576,
				OutputTokenLimit: 65536,
				SupportedActions: []string{"generateContent", "countTokens"},
			},
			wantOK: true, wantID: "gemini-helium", wantType: "generation",
		},
		{
			name: "elemental neon",
			model: &genai.Model{
				Name:             "models/gemini-4-neon",
				DisplayName:      "Gemini 4 Neon",
				InputTokenLimit:  1048576,
				OutputTokenLimit: 65536,
				SupportedActions: []string{"generateContent"},
			},
			wantOK: true, wantID: "gemini-4-neon", wantType: "generation",
		},
		{
			name: "gemini-embedding-2",
			model: &genai.Model{
				Name:             "models/gemini-embedding-2",
				DisplayName:      "Gemini Embedding 2",
				InputTokenLimit:  8192,
				SupportedActions: []string{"embedContent", "countTokens"},
			},
			wantOK: true, wantID: "gemini-embedding-2", wantType: "embedding",
		},
		{
			name: "gemma-4-31b-it kept",
			model: &genai.Model{
				Name:             "models/gemma-4-31b-it",
				DisplayName:      "Gemma 4 31B IT",
				InputTokenLimit:  262144,
				SupportedActions: []string{"generateContent"},
			},
			wantOK: true, wantID: "gemma-4-31b-it", wantType: "generation",
		},
		{
			name: "tts excluded",
			model: &genai.Model{
				Name:             "models/gemini-3.8-flash-tts",
				SupportedActions: []string{"generateContent"},
			},
			wantOK: false,
		},
		{
			name: "image excluded",
			model: &genai.Model{
				Name:             "models/gemini-3.1-flash-image",
				SupportedActions: []string{"generateContent"},
			},
			wantOK: false,
		},
		{
			name: "live bidi excluded",
			model: &genai.Model{
				Name:             "models/gemini-4-live",
				SupportedActions: []string{"bidiGenerateContent"},
			},
			wantOK: false,
		},
		{
			name: "lyria excluded",
			model: &genai.Model{
				Name:             "models/lyria-4",
				SupportedActions: []string{"generateContent"},
			},
			wantOK: false,
		},
		{
			name: "decision excluded",
			model: &genai.Model{
				Name:             "models/gemini-decision-2",
				SupportedActions: []string{"createDecision"},
			},
			wantOK: false,
		},
	}

	for _, tc := range devCases {
		t.Run("dev/"+tc.name, func(t *testing.T) {
			info, ok := geminiModelFromAPI(tc.model, false)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (info=%+v)", ok, tc.wantOK, info)
			}
			if !ok {
				return
			}
			if info.ID != tc.wantID || info.Type != tc.wantType || info.Provider != "gemini" {
				t.Errorf("got (%q, %q, %q), want (%q, %q, gemini)", info.ID, info.Type, info.Provider, tc.wantID, tc.wantType)
			}
		})
	}

	// Vertex AI publisherModels shape (no SupportedActions, no token limits).
	vInfo, vOK := geminiModelFromAPI(&genai.Model{Name: "publishers/google/models/gemini-helium"}, true)
	if !vOK || vInfo.ID != "gemini-helium" || vInfo.Type != "generation" || vInfo.ContextLen != 1048576 {
		t.Fatalf("vertex helium = (%+v, %v), want generation 1M ctx", vInfo, vOK)
	}
	vEmb, vEmbOK := geminiModelFromAPI(&genai.Model{Name: "publishers/google/models/gemini-embedding-2"}, true)
	if !vEmbOK || vEmb.ID != "gemini-embedding-2" || vEmb.Type != "embedding" || vEmb.ContextLen != 8192 {
		t.Fatalf("vertex embedding = (%+v, %v), want embedding 8192 ctx", vEmb, vEmbOK)
	}
	if _, ok := geminiModelFromAPI(&genai.Model{Name: "publishers/google/models/gemini-3.8-flash-tts"}, true); ok {
		t.Error("vertex TTS model must be excluded")
	}
}

// TestGemini_LiveDiscover_APIKey verifies live discovery against the real
// Gemini Developer API when GEMINI_API_KEY is available (skips otherwise).
func TestGemini_LiveDiscover_APIKey(t *testing.T) {
	if os.Getenv("GEMINI_API_KEY") == "" {
		t.Skip("GEMINI_API_KEY not set")
	}
	t.Setenv("2NB_DOCTOR_PROBE_GEMINI_MODE", "apikey")
	models, err := ListGeminiVendorModels(context.Background(), GeminiConfig{})
	if err != nil {
		t.Fatalf("ListGeminiVendorModels (API key): %v", err)
	}
	ids := map[string]bool{}
	for _, m := range models {
		ids[m.ID] = true
		if m.ID == "gemini-3.8-flash-tts" || m.ID == "gemini-4-live" || m.ID == "lyria-4" {
			t.Errorf("non-GenAI model %q leaked into discovery", m.ID)
		}
	}
	for _, want := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon", "gemini-4-carbon", "gemini-embedding-2"} {
		if !ids[want] {
			t.Errorf("expected %q in live Developer API discovery (got %d models)", want, len(models))
		}
	}
}

// TestGemini_LiveDiscover_Vertex verifies live discovery against Vertex AI
// using the v1beta1 publisher models override when ADC + project are configured.
func TestGemini_LiveDiscover_Vertex(t *testing.T) {
	proj := ResolveGCPProject("")
	if proj == "" {
		t.Skip("GOOGLE_CLOUD_PROJECT not set")
	}
	t.Setenv("2NB_DOCTOR_PROBE_GEMINI_MODE", "vertex")
	models, err := ListGeminiVendorModels(context.Background(), GeminiConfig{
		UseVertexAI: true,
		Project:     proj,
		Location:    "us-central1",
	})
	if err != nil {
		t.Skipf("Vertex AI live discovery unavailable: %v", err)
	}
	ids := map[string]bool{}
	for _, m := range models {
		ids[m.ID] = true
	}
	for _, want := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon", "gemini-4-carbon", "gemini-embedding-2"} {
		if !ids[want] {
			t.Errorf("expected %q in live Vertex AI discovery (got %d models)", want, len(models))
		}
	}
}
