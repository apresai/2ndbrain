package ai

import (
	"fmt"
	"sync"
)

// Registry holds registered AI providers.
type Registry struct {
	mu          sync.RWMutex
	embedders   map[string]EmbeddingProvider
	generators  map[string]GenerationProvider
	unavailable map[string]error
}

// NewRegistry creates an empty provider registry.
func NewRegistry() *Registry {
	return &Registry{
		embedders:   make(map[string]EmbeddingProvider),
		generators:  make(map[string]GenerationProvider),
		unavailable: make(map[string]error),
	}
}

// NoteUnavailable records why a provider could not register, so later
// Embedder/Generator lookups wrap the cause instead of returning a
// bare "not registered". Register* clears the note: the MCP server is
// long-lived and a stale cause must not outlive the config fix that resolved it.
func (r *Registry) NoteUnavailable(name string, err error) {
	if r == nil || name == "" || err == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unavailable == nil {
		r.unavailable = make(map[string]error)
	}
	r.unavailable[name] = err
}

func (r *Registry) clearUnavailableLocked(name string) {
	delete(r.unavailable, name)
}

func (r *Registry) missingLocked(kind, name string) error {
	if err := r.unavailable[name]; err != nil {
		return fmt.Errorf("%s provider %q not registered: %w", kind, name, err)
	}
	return fmt.Errorf("%s provider %q not registered", kind, name)
}

// RegisterEmbedder adds an embedding provider.
func (r *Registry) RegisterEmbedder(name string, p EmbeddingProvider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.embedders[name] = p
	r.clearUnavailableLocked(name)
}

// RegisterGenerator adds a generation provider.
func (r *Registry) RegisterGenerator(name string, p GenerationProvider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.generators[name] = p
	r.clearUnavailableLocked(name)
}

// Embedder returns the named embedding provider.
func (r *Registry) Embedder(name string) (EmbeddingProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.embedders[name]
	if !ok {
		return nil, r.missingLocked("embedding", name)
	}
	return p, nil
}

// Generator returns the named generation provider.
func (r *Registry) Generator(name string) (GenerationProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.generators[name]
	if !ok {
		return nil, r.missingLocked("generation", name)
	}
	return p, nil
}

// EmbedderNames returns all registered embedding provider names.
func (r *Registry) EmbedderNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.embedders))
	for name := range r.embedders {
		names = append(names, name)
	}
	return names
}

// DefaultRegistry is the global provider registry.
var DefaultRegistry = NewRegistry()
