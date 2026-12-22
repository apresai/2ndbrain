# AI Providers Reference

The canonical reference for 2nb's AI provider layer: the default Google Gemini setup, open-source BYOK / BYOP architecture, Bedrock setup, authentication and token precedence, the Bedrock mantle plane, the opt-in providers, embedding request shapes, live pricing, invoke strategies, the classic-plane compatibility gate, the retrieval-quality probe, the cost estimator, and the builtin model catalog. CLAUDE.md points here; this file is the single home for these facts.

## Defaults

The default provider is **Google Gemini**: generation is `gemini-4-hydrogen`, embeddings are `gemini-embedding-2` (768 dims, 8K context, recommended similarity threshold `0.60`). Defaults live in `DefaultAIConfig()` (`cli/internal/ai/config.go`).

## Google Gemini Setup (Native Default)

2nb connects natively to Google Gemini using the unified `google.golang.org/genai` Go SDK.

### Open-Source BYOK / BYOP Architecture
2nb is an open-source tool. Users supply their own credentials — 2nb never hardcodes or relies on any maintainer project, personal account, or secrets:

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

## Bedrock authentication

Bedrock auth uses a Bedrock **API key (bearer token)** or the AWS SDK credential chain (SigV4 from env or `~/.aws`).

Token precedence, highest first:

1. `AWS_BEARER_TOKEN_BEDROCK` (environment variable)
2. `~/.config/2nb/bedrock.json` (XDG-aware; written by dashboard Settings or `2nb config bedrock --set`)
3. macOS Keychain (`2nb config set-key bedrock`)
4. SigV4 (the AWS SDK credential chain)

**`prefer_stored_token: true` in bedrock.json inverts that for 2nb only** (set via `2nb config bedrock --set --prefer-stored-token`, or the Settings AI checkbox): the stored key (file, then Keychain) wins over the env var, which keeps serving every other tool in the shell. This works via `ResolveBedrockToken` plus an in-process env overwrite in the hydrate shim, so the classic SDK path and the mantle plane both follow it. With no stored key the env var still applies (the flag never bricks a working setup). The internal `2NB_BEDROCK_IGNORE_PREFER_STORED=1` escape hatch restores env-first for one process: the app's verify-before-accept sets it so a CANDIDATE key probed via the env var is actually the key being tested.

`ensureBedrockBearerToken` (`cli/internal/ai/bedrock.go`) exports a stored token into the env var the AWS SDK reads. The SDK **prefers a bearer token over SigV4**, so a stored key overrides `~/.aws` for Bedrock. File `region`, when set, overlays vault `ai.bedrock.region` via `ResolveBedrockConfig`. The token is never written into vault `config.yaml`. A world-readable `bedrock.json` is refused. This mechanism is how the macOS app reaches Bedrock without your shell's credentials.

## Model routes: `(provider, id, plane, region)`

A catalog row's identity is its **route**, not its model id. The same model can
be served on both Bedrock planes and in several regions, and those endpoints
have independent entitlement, pricing, and wire dialect, so each is its own row.

- **Plane** (`classic` / `mantle`) selects the CLIENT; `InvokeStrategy` selects
  the ENVELOPE within that client. The mantle plane has one dialect, classic
  has many. `ModelInfo.Plane` is derived from the strategy for builtins, and
  stamped by discovery for everything else.
- **Region** is the endpoint the route calls, not a preference. An empty region
  on a Bedrock row means an *unpinned template* (a builtin authored
  region-agnostically, or a row predating routes). Templates are retired by
  `retireSupersededTemplates` once concrete per-region routes cover them, so a
  model is never listed both ways. Retirement redistributes the template's
  facts, but only into EMPTY fields, so a concrete row carrying an old snapshot
  of a builtin fact used to keep it forever; since 0.22.3
  `reconcileBuiltinFacts` runs straight after retirement and gives every row of
  a builtin model the builtin's `name`, `dimensions`, `context_length`,
  `config_hint`, `recommended`, `supported_dimensions`, `modalities` and
  `recommended_similarity_threshold`, keeping only what a user row actually
  authored (`authored_facts`, or a stamped `threshold_source: user`). It shares
  `takeTopFact` with the exact-route overlay rather than restating the rules.
- **Canonical text form:** `[<provider>|]<id>[@<plane>[/<region>]]`, e.g.
  `xai.grok-4.6@mantle/us-west-2`. The separators are forced, not chosen: `:`
  appears in model ids (`cohere.rerank-v3-5:0`, `llama3.1:8b`) and `/` appears
  in OpenRouter ids, so `@` is the only unambiguous marker that also needs no
  shell quoting. Print `RouteKey.Unqualified()` in any suggested command: the
  provider prefix uses `|`, which a shell reads as a pipe.

**Discovery walks both planes across `us-east-1`, `us-east-2`, `us-west-2`**
(`BedrockDiscoveryRegions`). Classic previously listed only the primary region
while mantle listed three, so a model served only in another US region was
invisible. Listing is free and cached 24h per `(plane, region)`, so the extra
coverage costs six cached listings. `mantleDiscoveryRegions` stays narrower on
purpose: the mantle host is derived per region, so walking a region AWS does
not serve resolves a host that does not exist. A failure in a region the user
did **not** configure is logged, never warned, because the discover diff's GONE
shield keys off `"<source> discovery failed"` and a permanent warning would
permanently disable GONE detection.

**Config names the route explicitly.** Each model key is accompanied by a
plane and a region: `ai.generation_{plane,region}`, `ai.embedding_{plane,region}`,
and the nested `ai.rerank.{plane,region}` (rerank does NOT use the underscore
form). Setting the model key writes all three as one unit so a slot is never
half-routed. A bare id resolves when the model has exactly one route; with
several it is **refused**, printing each qualified form.

**Invocation refuses rather than guesses.** `ResolveSlotRoute` deliberately
does not fall back to `PreferRoutes`: preference is right for choosing what to
PROBE (a wrong guess costs a probe) and wrong for choosing what to INVOKE (a
wrong guess silently sends a real query to the wrong endpoint). This is the fix
for the live failure that motivated routes, where a bare mantle id fell through
to classic Converse and Bedrock answered `ValidationException: Invocation of
model ID xai.grok-4.6 with on-demand throughput isn't supported`.

`PreferRoutes` is the single definition of "best route" (configured route, then
last known good, then primary region, then classic before mantle, then
configured region order). It is shared by verify, the list view, and the
ambiguity messages so the notion cannot drift.

The pre-route resolvers (`resolveCatalogString` / `findCatalogString`,
`effectiveInvokeStrategy`, `resolveModelRegion`, `resolveModelEndpoint`) are
unexported. They answer only the route-less case: a bare id no catalog has
seen. Every serving path decides the route first and dispatches on it. A
resolved route is a decision, never an optional hint a lookup may reconsider.

`persistProbedRegion` is not a resolver. It is the save path's record of which
endpoint a probe actually called, and it is deliberately authoritative over
whatever route the base row carried.

## Bedrock mantle plane (partner-hosted frontier models)

Two builtin, non-curated generation entries, `openai.gpt-5.5` (region us-east-2) and `xai.grok-4.3` (region us-west-2), run on AWS's newer **mantle** plane. (Grok **4.6**, unlike 4.3, is dual-plane: its builtin entry is the CLASSIC `us.xai.grok-4.6` Converse profile in the builtin catalog below, and the mantle id `xai.grok-4.6` remains reachable via a user-catalog entry with the mantle strategy.) The mantle plane is an OpenAI-Responses REST API at `https://bedrock-mantle.<region>.api.aws` rather than the classic Converse API. Mantle models are **bearer-token only** (SigV4 does not work; set a key via Settings or `2nb config bedrock --set`), region-pinned per model (`ModelInfo.Region`), invisible to `ListFoundationModels`, and per-account entitlement varies.

### Enumerating the plane

**The plane IS enumerable** (corrected 2026-08-20; it was believed unenumerable): `GET https://bedrock-mantle.<region>.api.aws/v1/models` (bearer auth) lists each region's catalog. The listing path has **no `/openai` prefix**: the responses call uses `/openai/v1/responses`, the models listing does not, and the `/openai/v1/models` form 404s. Only the `id` field is reliable per AWS docs. Roughly 50 models per region across the documented mantle regions us-east-1/us-east-2/us-west-2 (`bedrockMantleRegions` in `cli/internal/ai/bedrock_mantle_models.go`, the maintenance point for new regions).

### Discovery and routing hints

`--discover` (on `models list`, `models verify`, and `models cost-preview`) merges the listing in as unverified generation rows **carrying their routing** (`invoke_strategy: bedrock_mantle_responses` plus a listing-region pin), so a probe of a discovered row dispatches over the mantle plane in the right region even though no catalog knows the id. The probe path takes the candidate's hints only when catalog resolution declares nothing: AUTHORED routing wins, but the absence of routing does not. A merged row whose routing fields are empty adopts the discovered row's hints in-memory at list time (`mergeDiscovered` plus `ai.AdoptRoutingHints`), so a row whose routing was stripped by a pre-0.19.0 save clobber self-heals on the next `verify --discover` instead of shadowing its own cure.

A passing `models verify --discover` persists that routing into the user catalog, after which the ordinary resolvers route every invoke. Until then, bare `models test <mantle-discovered-id>` still resolves classic and 404s (documented limitation; use `models verify --discover <id>`). Mantle listings ride the same 24h discovery cache, namespaced as `bedrock-mantle-<region>-<profile>.json`.

### Entitlement and dialect caveats

**Listing proves existence, not entitlement**: the staged rollout gates at invoke time, so listed models can still probe `access_denied`.

**Nor does listing prove the Responses dialect**: measured live 2026-08-20, part of the listed catalog (e.g. `deepseek.v3.2`) rejects `/openai/v1/responses` with a 400 naming the gap and answers only on the plane's unprefixed `/v1/chat/completions` route, which 2nb has no client for yet. Those models record an honest classified `invalid_request` on probe (a mantle chat-completions strategy is a tracked follow-up decision); frontier Responses models (`xai.grok-4.6` mantle, the openai line) pass.

On the probe result the effective strategy also drives the dual-plane precedence: an exact catalog entry beats the discovery hint, and the hint beats the profile-stripped base-match inference (so the classic `us.xai.grok-4.6` builtin cannot drag the mantle-listed bare `xai.grok-4.6` onto Converse).

### Error classification: the two 401s

The plane returns **HTTP 401 for two different causes**, so the status alone must never drive classification. The response body's `error.code` disambiguates them: `invalid_api_key` means a bad bearer token; `access_denied` means a valid token whose account is not entitled to the model (AWS's staged frontier rollout). `mantleHTTPError` lifts that code onto `ProviderHTTPError.Code`, which `ClassifyProbeError` consults **before** the HTTP status (`classifyProviderErrorCode`), so a gated model reports `access_denied` rather than sending a user with working credentials off to re-run `aws configure`.

### Remediation

The remediation is **mantle-aware**: because mantle models are invisible to the Bedrock control plane, `RemediationFor` (keyed on the resolved `InvokeStrategy`, threaded through `TestProbeModel`) points a gated mantle model at **AWS Sales** and disclaims a 2nb/credential fault ("your other models still work"), NOT the Bedrock console's "Model access" page, which does not govern mantle models. The probe result carries the model's `invoke_strategy` (additive JSON) so the macOS AI Hub suppresses its "Open AWS console" button for mantle `access_denied` (the page can't unblock the model).

### Client

The client is `cli/internal/ai/bedrock_mantle.go` (`BedrockMantleGenerator`, strategy `bedrock_mantle_responses`); `NewBedrockGeneration` dispatches to it by strategy, and a smoke probe sends `reasoning.effort: none` so default-on reasoning does not starve the answer, and any call sending `none` (smoke probes, eval, bench) resends once with `low` when a model rejects it (`xai.grok-4.6` returns 400 `unsupported_value` on `reasoning.effort`); the generator remembers the refusal and sends `low` directly after that. The resolved endpoint host is constrained to `https` plus `*.api.aws` so a poisoned vault-scoped `models.yaml` cannot exfiltrate the bearer token. Generation-only for now (no mantle embeddings or rerank).

## Provider readiness: what "not ready" reports, and what gets cached

`Available(ctx) bool` answers only yes or no, and it is implemented on ~12 types across three interfaces, so it was never widened. Instead the three Bedrock providers (embedder, generator, reranker) implement the optional `ai.AvailabilityReporter`:

```go
type AvailabilityReporter interface {
	AvailableDetail(ctx context.Context) (bool, TestErrorCode)
}
```

`Available()` is a thin wrapper over it, so no call site changed. The shared `bedrockAvailableProbe` (a free control-plane `ListFoundationModels`, 5s) now returns its error instead of swallowing it at `slog.Debug`, and `ClassifyProbeError` turns that into the same `TestErrorCode` vocabulary `models test` and the macOS app already use.

**Why it matters:** `2nb index --force-reembed` refuses to run against an unready provider, and the message it printed was `is not ready (check credentials)` for **every** cause. A five-second network blip therefore accused the user's credentials. The message now names the cause (via `ai.NotReadyMessage` -> `ai.ReadinessRemediation`), so a timeout reads `is not ready (timeout). The probe timed out. …` and only a genuine auth failure mentions credentials. A provider that cannot classify itself says so and points at where to look, rather than guessing (see **What is not covered** below).

**Ask once, carry the answer.** Callers use `ai.Availability(ctx, provider)`, which does the optional-interface assertion in one place and returns `(ready, code)`. Testing `Available()` and then re-asking for the reason can get a different answer than the first ask, and because a transient failure is deliberately short-lived in the cache, that second ask can find the entry lapsed and pay a fresh probe, on exactly the path this reporting exists to explain.

Inside the CLI the resolved verdict travels as `providerReadiness` (`cli/internal/cli/readiness.go`) rather than being re-derived at each surface that reports it. `ai status` resolves the embedder, generator, and reranker once each, concurrently (the pattern `vault status` already used), and hands the embedder's verdict to both `derivePortability` and the per-provider `reason` field. This is a correctness and consistency change more than a latency one: for a healthy provider or a *definitive* failure the cache already collapsed the repeats, so the live-probe count is unchanged at one per registered role. The difference shows on a *transient* failure, whose 2s TTL a repeat can miss, paying a fresh 5s probe; and on every path, carrying one verdict means the surfaces cannot disagree.

**One vocabulary, three renderers, sized to their surface.** All live in `cli/internal/ai/not_ready.go`. `NotReadyMessage(kind, provider, code)` produces the full sentence used by the CLI paths (`ask`, `chat`, `polish`, `index --force-reembed`, `ai embed-probe`, `eval`, `eval answers`, `suggest-links`, `suggest-target`) and the MCP twins (`kb_ask`, `kb_polish`, `kb_suggest_links`). `NotReadySummary(code)` is the short clause behind `ai status`'s per-provider `reason` and `mcp doctor`'s detail. The `VectorCompat` degradation banner formats its own line and carries the CODE ONLY, deliberately: it prints on every degraded query, so the remediation would make it several hundred characters. The split is deliberate: **`internal/cli` owns the carrier** (`providerReadiness`, which holds a resolved verdict and travels between surfaces), **`internal/ai` owns the words**.

**What is not covered.** `AvailabilityReporter` is implemented by the classic Bedrock embedder, generator, and reranker only. ollama, openrouter, llama-local (and `BedrockMantleGenerator`, which reports available whenever it holds a token) answer a bare bool, so their failures carry no code. Those surfaces say the provider "did not report a cause" and then name where to look, per provider (`ai.UnclassifiedNextStep`): Ollama's daemon and endpoint, `OPENROUTER_API_KEY`, the bundled engine.

That phrasing is deliberate in both directions. The wording it replaced said "check credentials" for every provider, which is wrong for ollama and llama-local, which have none. But it was NOT wrong for openrouter, whose probe sends a bearer token and can fail on a rejected key, so the credential hint survives there rather than being dropped everywhere in the name of caution. Giving these providers real codes is a per-provider probe change (each already discards the error it would need) and is the natural follow-up.

`kind` names the role ("embedding" or "generation") so the message says which thing the user was trying to do. `derivePortability`'s `provider_unavailable` LABEL is unchanged (`config_doctor` and the macOS `VaultStatusView` both switch on it); only its hint text now names the cause instead of listing every provider's likeliest problem and leaving the user to guess.

**One `access_denied` override.** The readiness probe is a control-plane listing, so a denial means the IAM principal cannot call `bedrock:ListFoundationModels`. `RemediationFor` answers for `models test`, which invokes a model, and so reads `access_denied` as model entitlement and points at the Bedrock console's "Model access" page. That page cannot grant an API permission, so `ai.ReadinessRemediation` substitutes text naming the permission. Every other code means the same thing on both paths, and a test in `internal/ai` guards the divergence now that both functions are neighbours.

**Caching rule** (`failureTTL`, `cli/internal/ai/availability.go`): a *definitive* failure (`bad_credentials`, `access_denied`, `not_found`, `incompatible`, `invalid_request`, `unknown`) is held for the full 30s TTL, because it will still be false a second from now. A *transient* one (`timeout`, `provider_unreachable`, `throttled`) is held for only **2 seconds**. Not zero: an MCP server holds one provider instance for its whole life and consults `Available()` on every `kb_search`/`kb_ask`, so with no entry at all a black-holed network adds the probe's full 5s timeout to every tool call, and a throttled control plane receives a fresh burst of requests per call, which is the cache being disabled in the exact regime it exists to protect. Two seconds bounds the storm while still seeing a recovered provider almost immediately. `unknown` is definitive deliberately: it preserves the amortization the cache exists for, and a genuine transient landing there is a missing rule in `ClassifyProbeError`, which is where it should be fixed.

Missing credentials is the case that ties the two together. With no credentials the AWS SDK falls through to the EC2 instance metadata service, which is unreachable off EC2 and returns an error *wrapping* `context.DeadlineExceeded`. `ClassifyProbeError` therefore checks for credential-resolution failures **before** the deadline branch; otherwise every credential-free caller would classify as `timeout`, hold it for only the 2s transient TTL, and pay the full 5s probe again every couple of seconds. Setting `AWS_EC2_METADATA_DISABLED=true` (as CI does) turns that path into a 3ms `bad_credentials`.

## Opt-in providers: Ollama and OpenRouter

**Ollama (local) and OpenRouter are opt-in**: both ship `disabled: true` in a fresh vault's `config.yaml`, so selection UIs show only Bedrock until the user enables them. `2nb ai setup` (a Bedrock-first wizard that detects AWS creds, confirms region, verifies models, and reminds you to enable Bedrock model access in the AWS console), the macOS AI Hub, or activating the provider with `2nb config set ai.provider <name>` clears the `disabled` flag. `Disabled` only hides a provider's models from dropdowns; an explicitly-chosen active provider still runs.

## llama-local (supervised Gemma, fully offline)

llama-local is an opt-in offline provider (`disabled: true` on a fresh vault): the bundled arm64 Metal `llama.cpp` runtime inside `SecondBrain.app/Contents/Resources/llama/` (pinned `b12428`, inside-out signed) runs Gemma weights locally on demand with no API key or Homebrew dependency. The GGUF weights are downloaded on demand (never bundled), sha256-verified into `~/Library/Caches/2nb/models/` from ungated Hugging Face repos: `embeddinggemma-2` (default embedder, Q8_0, ~310 MB, Gemma 4 encoder, Apache-2.0, `0.60` recommended similarity threshold; legacy `embeddinggemma-300m` ~334 MB with `0.35` threshold remains supported for previously indexed vaults), `gemma4-e2b` (generation, Q4_K_M, ~3.11 GB, default local generator), `gemma4-e4b` (optional Q4_K_M, ~4.98 GB), and `bge-reranker-v2-m3` (rerank, Q8_0, ~636 MB, Apache-2.0). Fetch them via `2nb ai engine pull <id>`, the `2nb ai setup` llama-local branch, or Settings > Gemini > `Local Gemma (On-Device)` in the macOS app. `EnsureModel` fails closed on an empty or mismatched sha256, and a 60s idle watchdog bounds a stalled transfer. Model pins and licenses (Apache-2.0 for `embeddinggemma-2` and `bge-reranker-v2-m3`; Gemma Terms of Use for `gemma4-*` and legacy `embeddinggemma-300m`) live in `cli/internal/llama/models.go`; attribution is in `THIRD_PARTY_NOTICES.md`.

`LocateEngine` auto-discovers `llama-server` across `ai.llama.engine_path`, `TWONB_ENGINE_PATH`, executable-relative `llama/llama-server` / sibling, `$APP`/`~/Applications`/`/Applications` `SecondBrain.app/Contents/Resources/llama/`, `EngineCacheDir()`, and `PATH` as a CLI fallback. Providers start role servers invisibly on demand via `EnsureEndpointFor` (per-role `flock`, detached `2nb ai engine serve --idle-timeout 10m`, auto-stop after 10 minutes idle); `Settings > AI & Models` lets you choose `Local Gemma (On-Device)` or `Google Gemini (Cloud)` independently for **Generation** and **Embeddings** (e.g., on-device `embeddinggemma-2` via `ai.embedding_provider=llama-local` paired with cloud `gemini-4-hydrogen` via `ai.generation_provider=gemini`), exposes EmbeddingGemma Matryoshka dimensions (`256d`/`512d`/`768d`, plus `128d` via CLI) with automatic client-side L2 re-normalization and task instruction presets (`ai.task_preset`: `search`, `code`, `qa`, `none`), and triggers vault re-embedding without surfacing server/PID/port/launchd UI. Architecture details: [llama-local-engine.md](llama-local-engine.md) and [embedding-gemma-tuning.md](embedding-gemma-tuning.md).

## Bedrock embedding (Marengo)

Beyond builtin models, the Bedrock embedder supports TwelveLabs Marengo embed via Bedrock InvokeModel. Marengo 2.7 takes `{"inputType":"text","inputText":"..."}`; Marengo 3.0 wraps the text: `{"inputType":"text","text":{"inputText":"..."}}`. Both return `{"data":{"embedding":[...]}}`. Add via `2nb models add <id> --provider bedrock --type embedding --price-request <USD>`.

## Live pricing

`models list`, `ai status`, and `index` fetch pricing from OpenRouter `/models` and AWS pricing offer files, with a 24h disk cache at `$XDG_CACHE_HOME/2nb/pricing` (macOS: `~/Library/Caches/2nb/pricing`). Fetches carry a 15s timeout; an air-gapped machine falls back to the stale cache, then to builtin metadata.

**A FAILED fetch is cached too, and that is load-bearing.** Only successes were stored, so a fetch that could not finish was retried in full by the next caller, and the one after that. The `AmazonBedrock` offer file is 16MB against that 15s deadline, so on any link slower than roughly 1MB/s to `pricing.us-east-1.amazonaws.com` it CANNOT complete: `models list` paid about 30s on every invocation rather than once, and one test binary paid it twelve times and blew Go's 10m package timeout. The 30s is TWO SEQUENTIAL LEGS, not two files: `EnrichModelPricing` fetches OpenRouter first and Bedrock after it, while the two Bedrock offer files inside `loadBedrockPricing` go out on their own goroutines and so cost one 15s deadline between them, not two. `loadCachedHTTPBody` now stamps a failure and suppresses another attempt for `pricingFetchCooldown` (10 minutes), still preferring a stale cache over a wait. The fix lives in that one function rather than in `loadBedrockPricing` and `loadOpenRouterPricing`, which had the identical `if pricing.ready` shape and would have drifted.

The cooldown is recorded in TWO places because neither covers the other: an on-disk stamp in the pricing cache directory carries a failure to the NEXT process, which is what the CLI needs since every invocation is a fresh one, and an in-memory map covers repeated calls within one process, which is what the MCP server and a test binary need. **Both are keyed by the offer URL, never by the cache entry's filename.** The two Bedrock offer URLs carry no region while their cache filenames do (`bedrock-us-east-1.json` and `bedrock-us-west-2.json` are the same bytes), so a path-keyed stamp would be keyed on a dimension the URL does not have, and a machine with a second configured region would re-pay the full stall against a URL the first had already proved was failing. The later of the two deadlines wins, so an old stamp cannot cut an in-process cooldown short and a fresh one still cools a process that has not failed itself; a success clears both, so a recovered network is picked up without user action. `make test` redirects `XDG_CACHE_HOME`, so a failed fetch during the test suite cannot leave a stamp the developer's own `models list` would then read.

## Invoke strategies

Catalog entries carry an `InvokeStrategy` naming the API dialect. Strategies (in `cli/internal/ai/invoke_strategy.go`):

- `bedrock_converse`
- `bedrock_invoke_anthropic`, `bedrock_invoke_nova`, `bedrock_invoke_nova_embed`, `bedrock_invoke_titan_embed`, `bedrock_invoke_cohere_embed`, `bedrock_invoke_marengo_2_7`, `bedrock_invoke_marengo_3_0`
- `bedrock_mantle_responses` (OpenAI-Responses dialect on the per-model-region bedrock-mantle plane; generation-only)
- `anthropic_messages`
- `openai_chat`, `openai_embeddings`
- `openrouter_chat`, `openrouter_embeddings`
- `ollama_generate`, `ollama_embeddings`

Empty means "use provider default". The user catalog overrides the builtin catalog. Adding a model variant no longer requires dispatcher code changes: a catalog entry with the right strategy is enough.

## Classic-plane compatibility gate (default-allow)

The classic-plane generation compatibility gate is **default-allow** (`bedrockModelSupported` in `cli/internal/ai/bedrock_support.go`, called from discovery's `catalogCompatibility` and from `BedrockPreflightModel` before every probe): only five conceptual deny categories are checked statically (image-generation, video-generation, rerank-as-generation, video-understanding (pegasus), and Palmyra Vision), and everything else on the classic Converse plane is admitted, including a vendor family 2nb has never invoked. Before this, an unrecognized vendor needed a code change to even become visible (Grok 4.6 needed one, PR #213); now it surfaces through `models list --discover` immediately as an unverified, probeable row, and `models test`/`models verify` is the real compatibility check: it measures entitlement and dialect fit directly and persists a classified failure (e.g. `incompatible`) if a model turns out to need a non-Converse wire format.

The embedding and rerank gates are unaffected and stay explicit per-family allowlists, since each vendor's `InvokeModel` body shape is genuinely different (no analogous uniform dialect to default-allow into). `internal/ai/discovery_cache.go`'s `DiscoveryCacheVersion` was bumped to 2 alongside this change so a cache written under the old, narrower gate cannot keep serving a stale catalog for its 24h TTL.

## Retrieval-quality probe

Scores stored embeddings by checking whether each resolved wikilink's target appears in the source's top-K semantic neighbors. Returns MRR@K and Recall@K (K=10) over the usable-pair set. Requires at least 10 resolved wikilink pairs (configurable via `MinLinksForRetrievalProbe`); below that it returns `ErrTooFewLinks` so callers skip silently. Zero API cost.

## Cost estimator

Per-probe token assumptions:

| Probe | Input tokens | Output tokens | Requests | Constant |
|---|---|---|---|---|
| `test` | 20 | 1024 | 1 | `probeGenMaxTokens` (the probe's output budget) |
| `bench_embed` | 10 | 0 | 1 | |
| `bench_gen` | 20 | 1024 | 1 | `BenchGenMaxTokens` |
| `bench_rag` | 2500 | 4096 | 1 | `RAGGenMaxTokens` (the same budget `ask`/RAG generation spends) |
| `retrieval` | 0 | 0 | 0 | zero-API |

The specs quote the shared constants in `cost_estimate.go` so estimates cannot drift from what a probe may bill. Every generation budget follows the project rule: **budgets bound runaway cost, they must never fail a working model**. Classic always-reasoning models bill roughly 180 reasoning tokens before any answer text, with no off switch; `TestGenerationBudgetsPinned` holds the floors. `KnownPricing` distinguishes known-free (`Local=true`, or an explicit $0 with `PriceSource` set) from unknown.

For runtime metering in `.2ndbrain/metrics.db` (`ai_usage_ledger` schema v4), CLI and MCP call sites price each slot locally via `ai.LookupLocalModelPricing` (BuiltinCatalog + UserCatalog, zero network I/O) and `ai.EstimateUsageCost`: cloud providers (`gemini`, `bedrock`, `openrouter`) accrue USD based on actual `UsageGenerator` counts or `chars/4` estimates, while on-device providers (`llama-local`, `ollama`) record `$0.00` (`known_pricing=true`). Re-embed time and cost estimates combine `VaultEmbedCorpusSizing()` from `index.db` (`embeddable_docs`, `total_chunks`, `total_chars`) with `HistoricalEmbedThroughput` (falling back to provider/concurrency baselines) and track live remaining time using work-weighted (`0.5 * docShare + 0.5 * charShare`) progress in `EmbedETATracker`.

## Builtin catalog

Curated Bedrock entries and their release invariants:

- **Anthropic line**: Haiku 4.5 (the tested default), Sonnet 4.6, Sonnet 5, Opus 4.6, and Opus 4.8. Sonnet 5 and Opus 4.8 ship **unpinned** (live offer-file pricing) with a staged-rollout note.
- **Deliberately non-curated**: Opus 4.7 and Fable 5. Discovery still surfaces them.
- **`us.xai.grok-4.6`** is a builtin CLASSIC-plane entry: Converse via the cross-region profile, 500K context, geo pricing pinned. The first xAI model on the classic plane (2026-08-19), per-account gated like the Anthropic frontier. The probe budget covers its always-on reasoning, which bills roughly 180 output tokens for a trivial answer.
- **Mantle builtins**: `openai.gpt-5.5` (us-east-2) and `xai.grok-4.3` (us-west-2), both non-curated; see the mantle plane section above.
- **Catalog freshness** is guarded by cred-gated tests: `TestBuiltinBedrockAnthropicModelsStillListed` and `TestLivePricing_ResolvesUnpinnedBuiltinAnthropic`. Run them before releases.
