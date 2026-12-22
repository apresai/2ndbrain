package ai

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestRegistryNotFound(t *testing.T) {
	r := NewRegistry()

	_, err := r.Embedder("nonexistent")
	if err == nil {
		t.Error("expected error for missing embedder")
	}

	_, err = r.Generator("nonexistent")
	if err == nil {
		t.Error("expected error for missing generator")
	}
}

type noopEmbedder struct{ name string }

func (n noopEmbedder) Name() string                   { return n.name }
func (noopEmbedder) Dimensions() int                { return 0 }
func (noopEmbedder) Available(context.Context) bool { return false }
func (noopEmbedder) Embed(context.Context, []string, ...EmbedOption) ([][]float32, error) {
	return nil, fmt.Errorf("noop")
}
func (noopEmbedder) ListModels(context.Context) ([]ModelInfo, error) { return nil, nil }

func TestRegistryUnavailableCauseWrapsAndClears(t *testing.T) {
	r := NewRegistry()
	cause := fmt.Errorf("missing credentials: run `2nb ai setup`")
	r.NoteUnavailable("gemini", cause)

	_, err := r.Embedder("gemini")
	if err == nil {
		t.Fatal("expected embedder lookup to fail")
	}
	if !strings.Contains(err.Error(), "2nb ai setup") {
		t.Errorf("embedder error lost the cause: %v", err)
	}
	_, err = r.Generator("gemini")
	if err == nil {
		t.Fatal("expected generator lookup to fail")
	}
	if !strings.Contains(err.Error(), "2nb ai setup") {
		t.Errorf("generator error lost the cause: %v", err)
	}

	r.RegisterEmbedder("gemini", noopEmbedder{name: "gemini"})
	if _, err := r.Embedder("gemini"); err != nil {
		t.Fatalf("register should have cleared the note: %v", err)
	}
	if _, err := r.Generator("gemini"); err == nil {
		t.Fatal("generator is still unregistered")
	} else if strings.Contains(err.Error(), "2nb ai setup") {
		t.Errorf("stale unavailable cause survived RegisterEmbedder: %v", err)
	}
}

func TestRegistryNames(t *testing.T) {
	r := NewRegistry()
	r.RegisterEmbedder("gemini", noopEmbedder{name: "gemini"})
	r.RegisterEmbedder("llama-local", noopEmbedder{name: "llama-local"})

	names := r.EmbedderNames()
	if len(names) != 2 {
		t.Errorf("got %d names, want 2", len(names))
	}
}
