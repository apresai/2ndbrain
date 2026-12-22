package ai

import "testing"

func TestSupportedDimensionsFor(t *testing.T) {
	dims := SupportedDimensionsFor("", "gemini", "gemini-embedding-2")
	want := []int{768, 1024, 1536, 3072}
	if len(dims) != len(want) {
		t.Fatalf("gemini-embedding-2 supported = %v, want %v", dims, want)
	}
	for i := range want {
		if dims[i] != want[i] {
			t.Fatalf("gemini-embedding-2 supported = %v, want %v", dims, want)
		}
	}
	localDims := SupportedDimensionsFor("", "llama-local", "embeddinggemma-2")
	wantLocal := []int{128, 256, 512, 768}
	if len(localDims) != len(wantLocal) {
		t.Fatalf("embeddinggemma-2 supported = %v, want %v", localDims, wantLocal)
	}
	if got := SupportedDimensionsFor("", "gemini", "nonexistent-model"); got != nil {
		t.Errorf("unknown model = %v, want nil", got)
	}
	if got := SupportedDimensionsFor("", "", ""); got != nil {
		t.Errorf("empty provider/model = %v, want nil", got)
	}
}
