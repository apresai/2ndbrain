package ai

import "strings"

// RouteKey is the composite identity of one catalog row: provider and model id.
type RouteKey struct {
	Provider string
	ID       string
}

// Route returns the row's composite identity.
func (m ModelInfo) Route() RouteKey {
	return RouteKey{Provider: m.Provider, ID: m.ID}
}

// routeKey is the composite identity key for a catalog row: provider and id,
// NUL-separated so neither field can spoof the other.
func routeKey(k RouteKey) string {
	return k.Provider + "\x00" + k.ID
}

// String renders a fully-qualified route: provider|id.
func (k RouteKey) String() string {
	var b strings.Builder
	if k.Provider != "" {
		b.WriteString(k.Provider)
		b.WriteByte('|')
	}
	b.WriteString(k.ID)
	return b.String()
}

// Unqualified renders the route without the provider prefix: id.
func (k RouteKey) Unqualified() string {
	return k.ID
}
