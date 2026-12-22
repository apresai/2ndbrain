package ai

import "testing"

func TestVendorOf_Gemini(t *testing.T) {
	cases := []struct {
		id, wantVendor, wantDisplay, wantFamily string
	}{
		{"gemini-4-hydrogen", "google", "Google", "Gemini 4"},
		{"gemini-helium", "google", "Google", "Gemini 4"},
		{"gemini-4-neon", "google", "Google", "Gemini 4"},
		{"gemini-4-carbon", "google", "Google", "Gemini 4"},
		{"gemini-embedding-2", "google", "Google", "Gemini Embedding"},
		{"gemma-4-31b-it", "google", "Google", "Gemma"},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got := VendorOf(tc.id, "gemini")
			if got.Vendor != tc.wantVendor || got.Display != tc.wantDisplay || got.Family != tc.wantFamily {
				t.Errorf("VendorOf(%q, gemini) = %+v, want (%q, %q, %q)", tc.id, got, tc.wantVendor, tc.wantDisplay, tc.wantFamily)
			}
		})
	}
}

func TestVendorOf_LlamaLocal(t *testing.T) {
	cases := []struct {
		id, wantVendor, wantDisplay, wantFamily string
	}{
		{"embeddinggemma-2", "google", "Google", "Gemma"},
		{"gemma4-e2b", "google", "Google", "Gemma"},
		{"gemma4-e4b", "google", "Google", "Gemma"},
		{"bge-reranker-v2-m3", "baai", "BAAI", "BGE"},
		{"some-random-local-model", "other", "Other", ""},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got := VendorOf(tc.id, "llama-local")
			if got.Vendor != tc.wantVendor || got.Display != tc.wantDisplay || got.Family != tc.wantFamily {
				t.Errorf("VendorOf(%q, llama-local) = %+v, want (%q, %q, %q)", tc.id, got, tc.wantVendor, tc.wantDisplay, tc.wantFamily)
			}
		})
	}
}

func TestVendorOf_UnknownProvider(t *testing.T) {
	got := VendorOf("foo", "mystery-provider")
	if got.Vendor != "other" {
		t.Errorf("unknown provider should return vendor=other, got %q", got.Vendor)
	}
}

func TestVersionSortKey_NewestSortsFirst(t *testing.T) {
	ids := []string{
		"gemini-2.5-flash",
		"gemini-4-hydrogen",
		"gemini-4-carbon",
		"gemini-3-pro",
	}
	models := make([]ModelInfo, len(ids))
	for i, id := range ids {
		models[i] = ModelInfo{ID: id}
	}
	SortByVersionDesc(models)
	if models[len(models)-1].ID != "gemini-2.5-flash" {
		t.Errorf("expected 2.5 model last, got last=%q (order=%v)", models[len(models)-1].ID, idsOf(models))
	}
	if models[0].ID != "gemini-4-hydrogen" {
		t.Errorf("expected gemini-4-hydrogen at top, got %q (order=%v)", models[0].ID, idsOf(models))
	}
}

func TestVersionSortKey_PadsSingleDigits(t *testing.T) {
	models := []ModelInfo{{ID: "foo-v9"}, {ID: "foo-v10"}}
	SortByVersionDesc(models)
	if models[0].ID != "foo-v10" {
		t.Errorf("expected v10 first, got %v", idsOf(models))
	}
}

func idsOf(m []ModelInfo) []string {
	out := make([]string, len(m))
	for i, mm := range m {
		out[i] = mm.ID
	}
	return out
}
