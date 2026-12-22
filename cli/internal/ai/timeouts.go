package ai

// Every timeout, retry count, and derived worst-case budget for the provider
// transports lives here, so the nesting invariant is auditable in one screen
// and machine-checked by TestTimeoutBudgetsNested:
//
//	every outer budget derives from its inner layer's worst case
//	(attempts x per-attempt timeout + backoff) plus slack,
//
// so the innermost bound always fires first and a timeout error names the
// real subsystem. A timeout bounds hangs and runaway cost; it must never fail
// a working but slow model.

import (
	"time"

	"github.com/apresai/2ndbrain/internal/llama"
)

// Google Gemini (Vertex AI / Gemini Developer API)

// GeminiAttemptTimeout bounds one Google GenAI call (Vertex AI or Gemini Developer API).
const GeminiAttemptTimeout = 45 * time.Second

// geminiMaxAttempts bounds the retry loop for Gemini requests (up to 4 retries
// so transient 429 RPM quota windows can clear cleanly).
const geminiMaxAttempts = 5

// geminiMaxRetryDelay caps a single retry backoff wait (including RetryInfo
// retryDelay hints from Google APIs) so Quota RPM refill windows (~12s) succeed
// without allowing an unbounded sleep inside an attempt budget.
const geminiMaxRetryDelay = 20 * time.Second

// geminiRetryBackoffWorstTotal is the worst-case total sleep the Gemini retry
// loop can insert across non-final attempts: (geminiMaxAttempts - 1) waits each
// capped at geminiMaxRetryDelay (80s today).
const geminiRetryBackoffWorstTotal = (geminiMaxAttempts - 1) * geminiMaxRetryDelay

// GeminiWorstCase is the longest one Gemini call can take before its own bounds
// resolve it: every attempt at the per-attempt timeout plus the worst-case retry
// loop backoff (5 x 45s + 80s = 305s today).
const GeminiWorstCase = geminiMaxAttempts*GeminiAttemptTimeout + geminiRetryBackoffWorstTotal

// retryBackoff returns the exponential delay before re-issuing 0-based
// attempt+1: 1s, 2s, 4s, ...
func retryBackoff(attempt int) time.Duration {
	return time.Duration(1<<attempt) * time.Second
}

// Local engine (llama-local)

// localAttemptTimeout bounds one HTTP call to the local llama-server. Local
// generation on a big model is slow but the server is on-box: two minutes of
// silence means wedged, not thinking. Shared by every local client constructor
// so LocalWorstCase cannot drift from what the clients enforce.
const localAttemptTimeout = 120 * time.Second

// LocalWorstCase is the ceiling for one local-provider call. The request path
// itself performs only a short (~2s) health probe before the attempt, not the
// llama manager's HealthTimeout-bounded readiness loop (that loop runs in the
// launchd manager's background goroutine); the derivation deliberately budgets
// the full cold-start wait anyway so a probe issued the moment the engine boots
// is never failed while the engine is still legitimately loading weights.
const LocalWorstCase = llama.HealthTimeout + localAttemptTimeout

// Probe deadlines (models test / verify / doctor)

// ProbeSlack is the headroom an outer probe deadline adds above the transport
// worst case it contains: classification, catalog persistence, and the fast
// non-final rounds of a throttle retry.
const ProbeSlack = 30 * time.Second

// ProbeDeadline returns the outer context deadline for one model probe,
// derived from the provider's transport worst case plus ProbeSlack so the
// innermost transport bound always fires first and a probe timeout names the
// transport, not the probe.
func ProbeDeadline(provider, strategy, modelType string) time.Duration {
	_, _ = strategy, modelType
	switch provider {
	case "gemini":
		return GeminiWorstCase + ProbeSlack
	case llamaProviderName:
		return LocalWorstCase + ProbeSlack
	default:
		return MaxProbeDeadline()
	}
}

// MaxProbeDeadline is the provider-blind ceiling: the largest ProbeDeadline
// any provider can return. Callers that cannot know the provider in advance
// (doctor's tier budgets, bench) derive from this.
func MaxProbeDeadline() time.Duration {
	max := GeminiWorstCase
	if LocalWorstCase > max {
		max = LocalWorstCase
	}
	return max + ProbeSlack
}
