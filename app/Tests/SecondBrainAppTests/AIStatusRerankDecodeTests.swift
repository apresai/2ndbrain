import Foundation
import Testing
@testable import SecondBrain

/// Locks the Swift decoding of the rerank slot fields in `2nb ai status --json`
/// (added alongside surfacing the rerank slot across the GUI), including the
/// back-compat path: an older CLI that omits them decodes to nil, not a failure.
@Test("AIStatusInfo decodes the rerank slot fields")
func aiStatusDecodesRerankFields() throws {
    let json = """
    {
      "provider":"llama-local",
      "embedding_model":"embeddinggemma-2",
      "generation_model":"gemma4-e2b",
      "dimensions":768,
      "embed_available":true,
      "gen_available":true,
      "embedding_count":10,
      "document_count":12,
      "rerank_enabled":true,
      "rerank_model":"bge-reranker-v2-m3",
      "rerank_available":true
    }
    """
    let s = try JSONDecoder().decode(AIStatusInfo.self, from: Data(json.utf8))
    #expect(s.rerankEnabled == true)
    #expect(s.rerankModel == "bge-reranker-v2-m3")
    #expect(s.rerankAvailable == true)
}

@Test("AIStatusInfo without rerank fields decodes them as nil (older CLI)")
func aiStatusRerankBackCompat() throws {
    let json = """
    {
      "provider":"gemini",
      "embedding_model":"gemini-embedding-2",
      "generation_model":"gemini-4-hydrogen",
      "dimensions":768,
      "embed_available":true,
      "gen_available":true,
      "embedding_count":0,
      "document_count":0
    }
    """
    let s = try JSONDecoder().decode(AIStatusInfo.self, from: Data(json.utf8))
    #expect(s.rerankEnabled == nil)
    #expect(s.rerankModel == nil)
    #expect(s.rerankAvailable == nil)
}
