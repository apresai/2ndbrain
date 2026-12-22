# AI Providers Reference

The canonical reference for 2nb's AI provider layer: **Google Gemini** (Developer API and Vertex AI), the open-source BYOK / BYOP architecture, **Local Gemma** (`llama-local` on-device bundled `llama.cpp` Metal runtime), provider readiness reporting, invoke strategies, the retrieval-quality probe, the cost estimator, and migration errors for removed legacy providers. CLAUDE.md points here; this file is the single home for these facts.

## Supported Providers and Defaults

2nb supports two AI providers:

1. **`gemini` (default):** Google Gemini via the Developer API (`GEMINI_API_KEY`) or Vertex AI (`ai.gemini.project` with Google ADC). Default generation model is `gemini-4-hydrogen`; default embedding model is `gemini-embedding-2` (768 dims, 8K context, recommended similarity threshold `0.60`).
2. **`llama-local` (opt-in, on-device):** Bundled arm64 Metal `llama.cpp` runtime running sha256-pinned GGUF weights locally (`embeddinggemma-2`, `gemma4-e2b`, `gemma4-e4b`, `bge-reranker-v2-m3`).

Defaults live in `DefaultAIConfig()` (`cli/internal/ai/config.go`).

### Removed Legacy Providers

AWS Bedrock (classic and mantle planes), OpenRouter, and Ollama have been removed. If an existing vault's `config.yaml` still names `bedrock`, `openrouter`, or `ollama` (in `ai.provider` or any per-slot override `ai.embedding_provider`, `ai.generation_provider`, `ai.rerank.provider`), config validation returns an actionable migration error directing you to switch via `2nb ai setup` or `2nb config set ai.provider=gemini`. Unknown legacy YAML fields in older `config.yaml` files are ignored on load.

## Google Gemini Setup (Native Default)

2nb connects natively to Google Gemini using the unified `google.golang.org/genai` Go SDK.

### Open-Source BYOK / BYOP Architecture

2nb is an open-source tool. Users supply their own credentials; 2nb never hardcodes or relies on any maintainer project, personal account, or secrets:

1. **Mode 1: Gemini Developer API Key (BYOK)**:
   - For fast developer workflows without GCP project setup.
   - Configure with `export GEMINI_API_KEY="AIza..."` or store in Keychain via `2nb config set-key gemini` (or GUI Settings).
   - *Policy*: `2nb` strictly ignores and rejects `GOOGLE_API_KEY` to avoid SDK precedence conflicts. Always use `GEMINI_API_KEY` or `2nb config set-key gemini`.
2. **Mode 2: Vertex AI on User's GCP Project (BYOP)**:
   - For enterprise and GCP-first setups.
   - Configure with user's own GCP project: `2nb config set ai.gemini.project <your-gcp-project-id>` (or `export GOOGLE_CLOUD_PROJECT=<your-gcp-project-id>`).
   - Authenticate with Application Default Credentials: `gcloud auth application-default login` (or `GOOGLE_APPLICATION_CREDENTIALS`).
   - Region defaults to `us-central1`, configurable via `2nb config set ai.gemini.location <location>`.

### Models and Asymmetry

- **Generation (Gemini 4 Elemental Lineup)**: `gemini-4-hydrogen` (default, 1M unified context, Free Tier + Paid Tier, `low`/`medium`/`high`/`xhigh` thinking), `gemini-helium` (high-volume successor to Hydrogen, >40% fewer output tokens, `global`/`us` only, `minimal`/`low`/`medium`/`high`/`xhigh` thinking; Developer API also exposes `gemini-4-helium`), `gemini-4-neon` (mid-tier frontier reasoning, Paid Tier, `low`/`medium`/`high`/`xhigh`), and `gemini-4-carbon` (flagship deep reasoning, Paid Tier, `$4.00/$20.00`, `low`/`medium`/`high`). `gemini-4-argon` was deprecated 2026-12-15 and auto-routes to Carbon at Carbon rates. Elemental Gemini 4 models (both `gemini-4-<element>` and `gemini-<element>`) omit sampler `Temperature` and floor `MaxOutputTokens >= 32,768`.
- **Live Discovery**: `2nb models discover --provider gemini` (and `models list --discover`) queries the Gemini Developer API (`v1beta/models`) or Vertex AI (`v1beta1/publishers/google/models`, since Vertex returns HTTP 404 on `v1` listing) with a 24h disk cache, admits all GenAI-capable generation and embedding models, excludes TTS/image/live/Lyria/decision models, and sorts newest first by release date. Switch in one command with `2nb models use <model-id> [--thinking <level>] [--test]`.
- **Embeddings**: `gemini-embedding-2` (768 dimensions default, 8,192 input token context, multimodal + text, supported Matryoshka dimensions: 768, 1024, 1536, 3072 with L2 unit normalization). Also supports `gemini-embedding-001` (2,048 context). *(Google's active GA embedding models use `gemini-embedding-*` IDs.)*
- **Asymmetric Retrieval**: Documents are indexed with `TaskType: RETRIEVAL_DOCUMENT` and document title context. Queries are embedded with `TaskType: RETRIEVAL_QUERY`. Recommended similarity threshold is `0.60`.
- **Sub-batching and Rate-Limit Retries**: `GeminiProvider.Embed` automatically partitions large multi-section documents into ordered sub-batches of at most `100` chunks and `48 KB` UTF-8 bytes per `EmbedContent` call so single-note indexing never hits Gemini API's 100-request cap or Vertex AI's 20,000-token batch ceiling. Both embed and generation calls retry `429 RESOURCE_EXHAUSTED` and transient `500`/`503` faults up to `5` attempts, honoring Google `RetryInfo` (`retryDelay` / `Please retry in Xs`) capped at `20s` per wait, while logging via `slog.Info` and recording into `ai.RetryCounter`.

## Model Identity

Catalog identity is a minimal `RouteKey{Provider, ID}` pair (`cli/internal/ai/route.go`). Dual-plane routing, region overrides, and `id@plane/region` route strings were removed along with Bedrock (see superseded [ADR 0002](adr/0002-model-routes.md)).

## Per-Slot Providers

`ai.embedding_provider`, `ai.generation_provider`, and `ai.rerank.provider` let any slot override `ai.provider` independently (`AIConfig.Effective{Embedding,Generation,Rerank}Provider()`, `ActiveProviders()`). For example, you can run on-device `llama-local` (`embeddinggemma-2`) for embeddings paired with cloud `gemini` (`gemini-4-hydrogen`) for generation. Setting `ai.provider` clears per-slot overrides so all slots switch together.

## llama-local (Local Gemma, Fully Offline)

`llama-local` is an opt-in offline provider (`disabled: true` on a fresh vault): the bundled arm64 Metal `llama.cpp` runtime inside `SecondBrain.app/Contents/Resources/llama/` (pinned `b12428`, inside-out signed) runs Gemma weights locally on demand with no API key or Homebrew dependency. The GGUF weights are downloaded on demand (never bundled), sha256-verified into `~/Library/Caches/2nb/models/` from ungated Hugging Face repos:

- `embeddinggemma-2` (default embedder, Q8_0, ~310 MB, Gemma 4 encoder, Apache-2.0, `0.60` recommended similarity threshold; legacy `embeddinggemma-300m` ~334 MB with `0.35` threshold remains supported for previously indexed vaults)
- `gemma4-e2b` (default local generator, Q4_K_M, ~3.11 GB)
- `gemma4-e4b` (optional generator, Q4_K_M, ~4.98 GB)
- `bge-reranker-v2-m3` (default rerank model, Q8_0, ~636 MB, Apache-2.0)

Fetch weights via `2nb ai engine pull <id>`, the `2nb ai setup` llama-local branch, or Settings > AI & Models > `Local Gemma (On-Device)` in the macOS app. `EnsureModel` fails closed on an empty or mismatched sha256, and a 60s idle watchdog bounds a stalled transfer. Model pins and licenses (Apache-2.0 for `embeddinggemma-2` and `bge-reranker-v2-m3`; Gemma Terms of Use for `gemma4-*` and legacy `embeddinggemma-300m`) live in `cli/internal/llama/models.go`; attribution is in `THIRD_PARTY_NOTICES.md`.

`LocateEngine` auto-discovers `llama-server` across `ai.llama.engine_path`, `TWONB_ENGINE_PATH`, executable-relative `llama/llama-server` / sibling, `$APP`/`~/Applications`/`/Applications` `SecondBrain.app/Contents/Resources/llama/`, `EngineCacheDir()`, and `PATH` as a CLI fallback. Providers start role servers invisibly on demand via `EnsureEndpointFor` (per-role `flock`, detached `2nb ai engine serve --idle-timeout 10m`, auto-stop after 10 minutes idle). `Settings > AI & Models` lets you choose `Local Gemma (On-Device)` or `Google Gemini (Cloud)` independently for **Generation** and **Embeddings**, exposes EmbeddingGemma Matryoshka dimensions (`256d`/`512d`/`768d`, plus `128d` via CLI) with automatic client-side L2 re-normalization and task instruction presets (`ai.task_preset`: `search`, `code`, `qa`, `none`), and triggers vault re-embedding without surfacing server/PID/port/launchd UI. Architecture details: [llama-local-engine.md](llama-local-engine.md) and [embedding-gemma-tuning.md](embedding-gemma-tuning.md).

## Provider Readiness: What "Not Ready" Reports and What Gets Cached

`Available(ctx) bool` answers only yes or no. Providers that classify their own failures implement the optional `ai.AvailabilityReporter`:

```go
type AvailabilityReporter interface {
	AvailableDetail(ctx context.Context) (bool, TestErrorCode)
}
```

`Available()` is a thin wrapper over it. Callers use `ai.Availability(ctx, provider)`, which does the optional-interface assertion in one place and returns `(ready, code)`. Testing `Available()` and then re-asking for the reason can get a different answer than the first ask, and on a transient failure whose 2s TTL can lapse between calls, it would pay a fresh probe.

Inside the CLI the resolved verdict travels as `providerReadiness` (`cli/internal/cli/readiness.go`) rather than being re-derived at each surface that reports it. `ai status` resolves the embedder, generator, and reranker once each, concurrently, and hands the embedder's verdict to both `derivePortability` and the per-provider `reason` field.

**One vocabulary, three renderers, sized to their surface.** All live in `cli/internal/ai/not_ready.go`. `NotReadyMessage(kind, provider, code)` produces the full sentence used by CLI paths (`ask`, `chat`, `polish`, `index --force-reembed`, `ai embed-probe`, `eval`, `eval answers`, `suggest-links`, `suggest-target`) and the MCP twins (`kb_ask`, `kb_polish`, `kb_suggest_links`). `NotReadySummary(code)` is the short clause behind `ai status`'s per-provider `reason` and `mcp doctor`'s detail. The `VectorCompat` degradation banner formats its own line and carries the code only, since it prints on every degraded query.

**What is not covered.** `llama-local` returns a bare bool, so its failures carry no code. Those surfaces say the provider "did not report a cause" and point to the bundled engine via `ai.UnclassifiedNextStep`.

**Caching rule** (`failureTTL`, `cli/internal/ai/availability.go`): a *definitive* failure (`bad_credentials`, `access_denied`, `not_found`, `incompatible`, `invalid_request`, `unknown`) is held for the full 30s TTL. A *transient* one (`timeout`, `provider_unreachable`, `throttled`) is held for only **2 seconds**, which bounds retry storms in long-lived MCP servers while still picking up recovery promptly. `unknown` is definitive deliberately: a genuine transient landing there is a missing rule in `ClassifyProbeError`.

## Invoke Strategies

Catalog entries carry an `InvokeStrategy` naming the API dialect (`cli/internal/ai/invoke_strategy.go`):

- `llama_chat`
- `llama_embeddings`
- `llama_rerank`

Empty means "use provider default" (which covers `gemini` via the `google.golang.org/genai` SDK). Legacy Bedrock, OpenRouter, and Ollama strategies have been removed.

## Pricing

2nb uses local catalog pricing metadata (`BuiltinCatalog` + `UserCatalog`) with zero network fetches at runtime; live HTTP pricing offer-file fetches (AWS Bedrock and OpenRouter) have been removed.

## Retrieval-Quality Probe

Scores stored embeddings by checking whether each resolved wikilink's target appears in the source's top-K semantic neighbors. Returns MRR@K and Recall@K (K=10) over the usable-pair set. Requires at least 10 resolved wikilink pairs (configurable via `MinLinksForRetrievalProbe`); below that it returns `ErrTooFewLinks` so callers skip silently. Zero API cost.

## Cost Estimator

Per-probe token assumptions:

| Probe | Input tokens | Output tokens | Requests | Constant |
|---|---|---|---|---|
| `test` | 20 | 1024 | 1 | `probeGenMaxTokens` (the probe's output budget) |
| `bench_embed` | 10 | 0 | 1 | |
| `bench_gen` | 20 | 1024 | 1 | `BenchGenMaxTokens` |
| `bench_rag` | 2500 | 4096 | 1 | `RAGGenMaxTokens` (the same budget `ask`/RAG generation spends) |
| `retrieval` | 0 | 0 | 0 | zero-API |

The specs quote the shared constants in `cost_estimate.go` so estimates cannot drift from what a probe may bill. Every generation budget follows the project rule: **budgets bound runaway cost, they must never fail a working model**. `KnownPricing` distinguishes known-free (`Local=true`, or an explicit $0 with `PriceSource` set) from unknown.

For runtime metering in `.2ndbrain/metrics.db` (`ai_usage_ledger` schema v4), CLI and MCP call sites price each slot locally via `ai.LookupLocalModelPricing` (BuiltinCatalog + UserCatalog, zero network I/O) and `ai.EstimateUsageCost`: cloud `gemini` calls accrue USD based on actual `UsageGenerator` counts or `chars/4` estimates, while on-device `llama-local` calls record `$0.00` (`known_pricing=true`). Re-embed time and cost estimates combine `VaultEmbedCorpusSizing()` from `index.db` (`embeddable_docs`, `total_chunks`, `total_chars`) with `HistoricalEmbedThroughput` (falling back to provider/concurrency baselines) and track live remaining time using work-weighted (`0.5 * docShare + 0.5 * charShare`) progress in `EmbedETATracker`.

## Builtin Catalog

Static vendor vocabulary covers `gemini` and `llama-local` only. Curated entries include:

- **Google Gemini generation**: `gemini-4-hydrogen` (default), `gemini-helium`, `gemini-4-neon`, `gemini-4-carbon`, and deprecated `gemini-4-argon` (auto-routes to Carbon).
- **Google Gemini embeddings**: `gemini-embedding-2` (768 dims default, Matryoshka 768/1024/1536/3072), `gemini-embedding-001`.
- **Local Gemma (`llama-local`)**: `embeddinggemma-2` (default local embedder, 768 dims default, Matryoshka 128/256/512/768, Apache-2.0), legacy `embeddinggemma-300m`, `gemma4-e2b` (default local generator), `gemma4-e4b`, and `bge-reranker-v2-m3` (default rerank model, Apache-2.0).
