package ai

// ProviderEmbedConcurrencyDefault returns a conservative default number of
// simultaneous in-flight embedding requests for the bulk-embed worker pool.
//
// Gemini embeddings are RPM-throttled and accounts vary by tier or model quota,
// so this starts low (4) and is self-correcting: the embed path retries
// rate-limit and transient server faults with exponential backoff plus jitter
// (and honors Gemini RetryInfo delays), so an over-set value degrades to
// retries rather than failures. Raise it per-vault with `2nb config set
// ai.embed_concurrency N`, or find an account's real ceiling empirically with
// `2nb ai embed-probe` (it ramps 4,8,16,32). llama-local runs on-device and
// commonly serializes requests, so concurrency there is modest.
func ProviderEmbedConcurrencyDefault(provider string) int {
	switch provider {
	case "gemini":
		return 4
	case "llama-local":
		return 2
	default:
		return 4
	}
}
