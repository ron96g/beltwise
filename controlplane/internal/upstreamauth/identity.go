// Package upstreamauth sets the identity the factory presents to a model provider. The model proxy and the model
// catalog share it, because a provider (Copilot) decides which models a caller may use by that identity: a catalog
// asked under another identity would list models the proxy cannot call (ADR-0189).
package upstreamauth

import "net/http"

// Apply sets the caller identity on an outbound provider request: the provider key as a Bearer token and nothing
// else (no integration id). The key is never logged or returned (rule 16).
func Apply(h http.Header, key string) {
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
}
