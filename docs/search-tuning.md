# Search Tuning Reference

The canonical reference for 2nb's retrieval tuning surface: the similarity threshold, hybrid
(RRF) weighting, embedding concurrency, and the RAG context builder.
The threshold and weighting stages apply identically to `2nb search`, `2nb ask`, and the
MCP `kb_search`/`kb_ask` tools because all of them run through the shared `internal/retrieve`
pipeline; the embedding-concurrency and RAG-context sections cover the indexing and
answer-generation sides of the same loop.

## Similarity Threshold

Hybrid search drops vector hits below the active threshold. Resolution chain
(`AIConfig.ResolveSimilarityThresholdFull`):

1. Vault `ai.similarity_threshold` (if > 0)
2. A USER-AUTHORED `recommended_similarity_threshold` in the user catalog
   (`~/.config/2nb/models.yaml` or `.2ndbrain/models.yaml`)
3. The active model's recommendation in `BuiltinCatalog()`
4. `DefaultSimilarityThreshold` (`0.20`)

### What counts as a user calibration (provenance)

Rung 2 is not "any value present in the user file". `models calibrate --save` and
`models add --similarity-threshold` are the only writers, and both stamp the row
`threshold_source: user`. Every other save path (a probe, a benchmark, a
promotion) seeds its row from the MERGED catalog, so before 0.22.1 they copied
the BUILTIN recommendation into the user file, where it read back as a
calibration nobody took and froze out any later change to the builtin value.
`models bench` defaults to `--summary-scope global`, so one bench run in one
vault flipped every vault on the machine.

`ai.IsUserThreshold` is the predicate, and since 0.22.2 it is stamp-only. It
self-heals contaminated catalogs at read time with no migration:

| row | verdict |
|---|---|
| stamped `threshold_source: user` | the user's calibration |
| unstamped, whatever the value | ignored, so the resolver falls through to the builtin recommendation |

The 0.22.1 rule kept an unstamped value that DIFFERED from the builtin, on the
theory that a difference meant a real pre-stamp measurement. It does not. A real
vault carried 0.65, which is the value 2nb itself recommended for Nova until
June 2026: it differs from the current 0.25 only because the BUILTIN moved, and
at 0.65 an asymmetric embedding rejects every real match, so search silently
degraded to BM25 while `ai status` reported a measurement nobody took. A stamp
is a stamp. The cost is that a genuine pre-stamp calibration also stops
applying, which is why `2nb ai status` prints (and logs) a line naming the file,
the value it ignored, and the two commands that re-save it with provenance. It
also names the file and row carrying a calibration when it warns about a high
threshold, and says so plainly when the value is the builtin's own.

The same rule governs the model FACTS, PER FACT. A user-catalog row's `name`,
`dimensions` and `context_length` override the builtin only where the row's
`authored_facts` list names that field, which only `models add
--name/--dimensions/--context-length` appends to, one entry per flag passed;
`config_hint` and `recommended` are builtin-owned outright. One stamp for all
three was unsound: `models add --context-length` claimed a name the user never
typed, and a row that authored one fact donated its empty others to freshly
discovered routes. An unlisted `context_length` copied off the builtin by an old
probe save used to win forever, and `inheritModelFacts` spread it from one probed
region row to every sibling discovery found. A probe save now drops an unlisted
fact for a builtin model and keeps one for a model no builtin declares, where the
stored row is the only copy.

Since 0.22.3 the read side applies the same rules whatever ROUTE the user row
names, not only where it matches a builtin row exactly
(`reconcileBuiltinFacts`). Builtins are authored route-less, so a probe save
that pinned a plane and a region (`models test --save` after a region fallback)
writes a row no builtin shares a route key with: the overlay never ran for it,
the row superseded the builtin template instead, and template retirement only
fills EMPTY facts, so the row's stale snapshot stood. A released 0.22.2 vault had
Nova pinned to `classic/us-east-1` printing `context_length: 2048` and
`recommended_similarity_threshold: 0.65` in `models list --json` while `ai
status` correctly ignored the 0.65 and named the file it came from. The merged
view now shows the threshold the resolver actually uses, and `threshold_source`
appears only on a stamped value.

Different embedding models have very different baseline distributions. Builtin recommendations:
Google Gemini `gemini-embedding-2` / `gemini-embedding-001` `0.60` (native default; asymmetric retrieval via `RETRIEVAL_DOCUMENT` with title vs `RETRIEVAL_QUERY` with L2 unit normalization),
Local Gemma `embeddinggemma-2` `0.60` (Gemma 4 encoder, Apache-2.0, Matryoshka 128/256/512/768),
legacy `embeddinggemma-300m` `0.35`. The rest are estimates from training objectives.

### Configuring and reading the threshold

Configure via `2nb config set ai.similarity_threshold 0.60`, save calibration via
`2nb models calibrate --save`, or override per-query with `--threshold`. `2nb ai status` prints the active value and its source. `2nb models list` shows recommendations in a THRESHOLD column.
Search results display `(rrf=X.XXX, cos=Y.YYY)` so semantic relevance is judgable directly.

### Calibration

`2nb models calibrate` samples random doc pairs, computes the cosine distribution
(p50/p90/p95/p99), and recommends `p95 + 0.01` rounded up. Default 500 samples; small vaults
clamp to `n*(n-1)/2`. `--save` upserts a user-catalog entry carrying the threshold and its
`threshold_source: user` stamp, which is what marks it as a measurement rather
than a copy of the builtin recommendation.

## Hybrid Weighting

`ReciprocalRankFusion` (`cli/internal/search/vector.go`) fuses the BM25 and vector rankings as
`score = Σ weight_i/(k + rank_i)`, `k=60`. `ai.bm25_weight` / `ai.vector_weight` bias the fusion
toward keyword or semantic recall; each defaults to `1.0` (classic equal-weight RRF) via
`AIConfig.ResolveHybridWeights`, applied centrally in the shared `internal/retrieve` pipeline
that backs `search`/`ask`/MCP. Raise `ai.vector_weight` to favor the semantic channel (now that
the asymmetric query purpose has sharpened it); raise `ai.bm25_weight` for exact-term-heavy
vaults. `config set` rejects a negative weight; `0` resolves to the `1.0` default.

**Cross-lingual retrieval:** `internal/eval/crosslingual_test.go`
(credential-gated) asserts that the same concept across six languages, including Japanese and
Chinese, embeds closer to the English anchor than an unrelated concept does. It is a
*directional* guard: the absolute cosine is model-controlled, so the test deliberately avoids a
brittle hard floor. Semantic search and `ask` retrieve across languages without translation.

## Embedding Concurrency

The bulk embed/re-embed pass (`vault.EmbedDocuments`, `cli/internal/vault/embedpass.go`, wrapped
by the CLI's `embedDocumentsWithProvider` and called directly by the MCP `kb_index` tool) is
**concurrent**: a bounded worker pool embeds docs in parallel (`embed.Document` is
concurrency-safe per doc; the WAL store plus `_txlock=immediate` serialize writes;
`EnsureVecChunks` is mutex-guarded so concurrent workers can't race the lazy `vec_chunks`
create). It replaced a sequential loop with a fixed per-doc throttle sleep: measured ~**5×
faster** on a 30-doc vault (64s→12s at concurrency 4), and the `reembed`/`index` rows in
`.2ndbrain/metrics.db` chart the gain.

The cap is `ai.embed_concurrency` (`config set`, 1 to 64, or **`0` to return to automatic**;
`0` was previously rejected by the setter despite its own error text promising it resolved to
the per-provider default, so the only way back to automatic was hand-editing `config.yaml`). It
defaults per-provider via `ProviderEmbedConcurrencyDefault` (`ai.ResolveEmbedConcurrency`):
**gemini 4**, `llama-local` 2 (`cli/internal/ai/ratelimit.go`).

The pass is self-correcting under throttling: Gemini retries `429 RESOURCE_EXHAUSTED` and
transient `500`/`503` faults up to `5` attempts, honoring Google `RetryInfo` delays capped at
`20s` per wait, and sub-batches chunks to at most `100` items and `48 KB` UTF-8 bytes per call,
so an over-set concurrency degrades to retries rather than failures. Find an account's real
ceiling with `2nb ai embed-probe`, which ramps concurrency over a discarded sample of vault
chunks and recommends the lowest level at >=90% of peak throughput before throttling.

Every retry logs one INFO line (attempt, budget, the wait about to be taken, the classified
cause); the count is recorded per operation in `metrics.db.embed_retries` and printed by
`2nb metrics`; and a call still running after two seconds prints a self-erasing stderr line
naming the wait and, once a retry has happened, the cause. `2nb vault status` and
`2nb ai status` print
"N throttled retries in the last index (embed_concurrency is C, automatic is A); consider
lowering ai.embed_concurrency" when the last build rode out retries AND the configured
concurrency is above the automatic value. Both conditions matter: at the automatic setting the
throttling is the provider's quota, not a number the user chose.

Both the CLI `index`/`--force-reembed` path and the MCP `kb_index` tool share this one pass (the
worker pool was extracted into `vault.EmbedDocuments`), so an agent-driven reindex gets the same
speedup and honors `ai.embed_concurrency`; the pass also cooperatively honors context
cancellation, so an MCP client that disconnects mid-index gets the partial result (`Cancelled`)
rather than a hang.

## RAG Context (parent-document)

`ask` / `kb_ask` build context via `internal/ragctx.Build` (shared, so the CLI and MCP paths
can't diverge): retrieval matches on precise per-chunk vectors, but the **full parent note** is
fed to the generator, the small-to-big / parent-document pattern. Each unique source note is
included whole when it fits the budget; only a note that exceeds it is **windowed** around the
matched heading section (`Result.HeadingPath`, expanding forward-first since answers usually
follow the matched heading), with `...` elision markers. This replaced a from-the-top 2000-rune
truncation that silently dropped answer-bearing sections deep in long notes.

Retrieval over-fetches `DefaultRAGCandidateDocs` (12) candidates; the budget and a
`DefaultRAGMaxNotes` (10) cap decide how many notes actually fit. The matched chunk is surfaced
from **both** channels: BM25 carries `HeadingPath` natively, and `vecChunkSearchByDoc` also
returns the winning `chunk_id`/heading (joined to the `chunks` table) so a vector-only hit
windows precisely. Notes are read via `document.ParseFile` plus `IndexableBody()`, so
`.canvas`/`.base` feed their synthetic markdown view (not raw JSON/YAML) and Obsidian
`%%comments%%` never leak to the model.

Budget defaults (runes ≈ chars; tokens ≈ runes/4, well within Gemini 4's 1M context window): total
`60000`, per-note `20000`. Configure via `ai.rag_context_budget`/`ai.rag_note_budget`
(`config set` rejects negative or >400000; `0` resolves to the default). All RAG-budget defaults
live in `internal/ai` (single source).
