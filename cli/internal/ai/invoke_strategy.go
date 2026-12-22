package ai

// Invoke strategies name the API dialect used to call a model.
const (
	// StrategyLlamaChat is localhost llama.cpp llama-server /v1/chat/completions.
	StrategyLlamaChat = "llama_chat"

	// StrategyLlamaEmbeddings is localhost llama-server /v1/embeddings.
	StrategyLlamaEmbeddings = "llama_embeddings"

	// StrategyLlamaRerank is localhost llama-server /v1/rerank (cross-encoder,
	// --reranking --pooling rank).
	StrategyLlamaRerank = "llama_rerank"
)

// KnownInvokeStrategies returns the full list of recognized strategies.
func KnownInvokeStrategies() []string {
	return []string{
		StrategyLlamaChat,
		StrategyLlamaEmbeddings,
		StrategyLlamaRerank,
	}
}

// IsKnownInvokeStrategy reports whether s is one of the strategies this
// binary recognizes. Unknown strategies are preserved on catalog load.
func IsKnownInvokeStrategy(s string) bool {
	if s == "" {
		return false
	}
	for _, k := range KnownInvokeStrategies() {
		if k == s {
			return true
		}
	}
	return false
}
