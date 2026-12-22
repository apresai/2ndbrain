package ai

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/aws/smithy-go"
	"google.golang.org/genai"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestErrorCode classifies a failed model test probe into a small, stable
// vocabulary that CLIs and GUIs can act on. Empty means "no classification":
// the probe passed, or the model was never tested.
//
// Why this exists: provider errors arrive as free-text strings, and the most
// actionable failure (an AWS account that cannot invoke a Bedrock model) was
// indistinguishable from bad credentials or throttling. The hard-won rule this
// package encodes: Bedrock's control-plane APIs (ListFoundationModels,
// GetFoundationModelAvailability) can report a model as AUTHORIZED/AVAILABLE
// while bedrock-runtime still returns HTTP 403 "not available for this
// account". That is AWS's staged frontier-model rollout gate, and it means the
// ONLY trustworthy invokability check is a real invoke probe, which is exactly
// what produces the errors classified here. Do not "optimize" the probe away
// in favor of an availability API call.
type TestErrorCode string

const (
	// TestErrAccessDenied: the provider authenticated us but refused this
	// model (Bedrock AccessDeniedException, OpenRouter 402/403).
	TestErrAccessDenied TestErrorCode = "access_denied"
	// TestErrNotFound: the model ID does not exist for this account/region.
	TestErrNotFound TestErrorCode = "not_found"
	// TestErrThrottled: rate-limited; the model very likely works.
	TestErrThrottled TestErrorCode = "throttled"
	// TestErrBadCredentials: credentials missing, expired, or invalid.
	TestErrBadCredentials TestErrorCode = "bad_credentials"
	// TestErrProviderUnreachable: network/endpoint failure or provider outage.
	TestErrProviderUnreachable TestErrorCode = "provider_unreachable"
	// TestErrInvalidRequest: the provider rejected the request shape.
	TestErrInvalidRequest TestErrorCode = "invalid_request"
	// TestErrIncompatible: 2nb's own static preflight refused the model; it
	// was never invoked.
	TestErrIncompatible TestErrorCode = "incompatible"
	// TestErrTimeout: the probe deadline elapsed.
	TestErrTimeout TestErrorCode = "timeout"
	// TestErrUnknown: a failure the classifier has no rule for. The raw
	// detail string is the only guidance.
	TestErrUnknown TestErrorCode = "unknown"
)

// IncompatibleModelError marks a deterministic, local incompatibility (static
// allowlist or lifecycle block). The model was never invoked, so this must not
// be presented as an account or credential problem.
type IncompatibleModelError struct{ Reason string }

func (e *IncompatibleModelError) Error() string { return e.Reason }

// ProviderHTTPError is a typed non-2xx HTTP response from an HTTP-based AI
// provider (OpenRouter, Ollama). Error() preserves the exact message text the
// stringly-typed fmt.Errorf paths produced before this type existed, so
// callers that match on message content keep working.
type ProviderHTTPError struct {
	Provider   string
	URL        string
	StatusCode int
	Body       string
	// Code is the provider's own machine-readable error code, when the
	// response carries one (e.g. the bedrock-mantle plane's
	// `{"error":{"code":"access_denied"}}`). It takes precedence over
	// StatusCode during classification, because a provider that overloads one
	// status for several causes still distinguishes them here. Empty when the
	// provider reports no code.
	Code string
}

func (e *ProviderHTTPError) Error() string {
	return fmt.Sprintf("%s %s: status %d: %s", e.Provider, e.URL, e.StatusCode, e.Body)
}

// ClassifyProbeError folds a probe failure from any provider into a
// TestErrorCode. Returns "" for nil errors. The raw error text should be kept
// alongside the code (TestProbeResult.Detail / ModelInfo.TestError); the code
// is for routing UI guidance, not for replacing the detail.
func ClassifyProbeError(provider string, err error) TestErrorCode {
	if err == nil {
		return ""
	}

	var incompat *IncompatibleModelError
	if errors.As(err, &incompat) {
		return TestErrIncompatible
	}

	// Credentials are checked BEFORE the deadline branch on purpose. When no
	// AWS credentials are configured the SDK falls through to the EC2 instance
	// metadata service, which is unreachable off EC2 and times out, and the
	// resulting error wraps context.DeadlineExceeded. Classified by deadline
	// first, the single most common real-world failure ("you have no
	// credentials") reports as a transient timeout with a "retry, the model may
	// be cold-starting" remediation, and callers that retry transients would
	// retry it forever. "Your credentials are missing" beats "the probe timed
	// out" whenever the text says so.
	msg := strings.ToLower(err.Error())
	if isCredentialResolutionFailure(msg) {
		return TestErrBadCredentials
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return TestErrTimeout
	}

	var httpErr *ProviderHTTPError
	if errors.As(err, &httpErr) {
		if code := classifyProviderErrorCode(httpErr.Code); code != "" {
			return code
		}
		return classifyHTTPStatus(httpErr.StatusCode)
	}

	var genaiErr *genai.APIError
	if errors.As(err, &genaiErr) {
		return classifyGenaiError(genaiErr)
	}
	var genaiValErr genai.APIError
	if errors.As(err, &genaiValErr) {
		return classifyGenaiError(&genaiValErr)
	}

	if s, ok := status.FromError(err); ok && s.Code() != codes.OK {
		return classifyGRPCError(s.Code())
	}

	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return classifySmithyError(apiErr)
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return TestErrTimeout
		}
		return TestErrProviderUnreachable
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return TestErrProviderUnreachable
	}
	// url.Error and "connection refused" style failures that lost their typed
	// chain through fmt.Errorf("%s", ...) wrapping.
	switch {
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "no such host"),
		strings.Contains(msg, "dial tcp"),
		strings.Contains(msg, "connection reset"),
		strings.Contains(msg, "engine not running"),
		strings.Contains(msg, "not running"),
		strings.Contains(msg, "not available for embedding"),
		strings.Contains(msg, "not available for generation"):
		return TestErrProviderUnreachable
	case strings.Contains(msg, "context deadline exceeded"):
		return TestErrTimeout
	}

	return TestErrUnknown
}

// isCredentialResolutionFailure reports whether an error's text is a
// credential-resolution failure. These happen before any API call and carry no
// smithy code: a missing OpenRouter key (GetAPIKey), an unresolvable AWS
// profile, an expired SSO session surfaced by the SDK's config loader, or a
// mantle model with no Bedrock API key (errNoMantleTokenText).
//
// It is matched on text because the SDK gives these no distinguishable type,
// and it is consulted EARLY in ClassifyProbeError (see the comment there): the
// no-credentials case reaches us wrapped in a context.DeadlineExceeded from the
// EC2 IMDS lookup, so a deadline-first ordering would misreport it as transient.
// msg must already be lower-cased.
func isCredentialResolutionFailure(msg string) bool {
	switch {
	case strings.Contains(msg, "no api key"),
		strings.Contains(msg, "api key not found"),
		strings.Contains(msg, "need a bedrock api key"),
		strings.Contains(msg, "failed to refresh cached credentials"),
		strings.Contains(msg, "no ec2 imds role found"),
		strings.Contains(msg, "failed to retrieve credentials"),
		strings.Contains(msg, "sso session"),
		strings.Contains(msg, "static credentials are empty"),
		strings.Contains(msg, "gemini_api_key"),
		strings.Contains(msg, "google_api_key"),
		strings.Contains(msg, "could not find default credentials"),
		strings.Contains(msg, "no gcp project configured"),
		strings.Contains(msg, "missing credentials"):
		return true
	}
	return false
}

func classifyGenaiError(e *genai.APIError) TestErrorCode {
	switch e.Code {
	case 401:
		return TestErrBadCredentials
	case 403:
		if isBadKeyMessage(e.Message) {
			return TestErrBadCredentials
		}
		return TestErrAccessDenied
	case 404:
		return TestErrNotFound
	case 408:
		return TestErrTimeout
	case 429:
		return TestErrThrottled
	case 500, 502, 503, 504:
		return TestErrProviderUnreachable
	case 400:
		return TestErrInvalidRequest
	}
	switch strings.ToUpper(e.Status) {
	case "UNAUTHENTICATED":
		return TestErrBadCredentials
	case "PERMISSION_DENIED":
		return TestErrAccessDenied
	case "NOT_FOUND":
		return TestErrNotFound
	case "RESOURCE_EXHAUSTED":
		return TestErrThrottled
	case "DEADLINE_EXCEEDED":
		return TestErrTimeout
	case "UNAVAILABLE", "INTERNAL":
		return TestErrProviderUnreachable
	case "INVALID_ARGUMENT":
		return TestErrInvalidRequest
	}
	return TestErrUnknown
}

func classifyGRPCError(code codes.Code) TestErrorCode {
	switch code {
	case codes.Unauthenticated:
		return TestErrBadCredentials
	case codes.PermissionDenied:
		return TestErrAccessDenied
	case codes.NotFound:
		return TestErrNotFound
	case codes.ResourceExhausted:
		return TestErrThrottled
	case codes.DeadlineExceeded:
		return TestErrTimeout
	case codes.Unavailable, codes.Internal:
		return TestErrProviderUnreachable
	case codes.InvalidArgument:
		return TestErrInvalidRequest
	default:
		return TestErrUnknown
	}
}

// isBadKeyMessage reports whether an access-denied body is really about the
// credential itself rather than about what the principal may do. Kept
// deliberately narrow, and matched on phrasings observed live against real
// Bedrock: a false positive here would tell someone with a genuine IAM gap to
// go looking at their key.
func isBadKeyMessage(msg string) bool {
	msg = strings.ToLower(msg)
	switch {
	// "Invalid API Key format: Must start with pre-defined prefix" and its
	// siblings ("Delimiter ':' not found", "Base64 decoding failed"): the key
	// never had the right shape.
	case strings.Contains(msg, "invalid api key"),
		strings.Contains(msg, "api key format"):
		return true
	// "Authentication failed: Please make sure your API Key is valid." A
	// WELL-FORMED key that the service rejects, i.e. revoked, rotated, or
	// expired. This is the everyday case; the malformed shapes above are
	// copy-paste errors caught once at entry. Bedrock uses this phrasing only
	// for authentication: an entitlement denial reads "You don't have access to
	// the model..." or "...is not authorized to perform: bedrock:...".
	case strings.Contains(msg, "authentication failed"):
		return true
	}
	return false
}

func classifySmithyError(apiErr smithy.APIError) TestErrorCode {
	code := apiErr.ErrorCode()
	switch {
	case strings.EqualFold(code, "AccessDeniedException"),
		strings.EqualFold(code, "AccessDenied"):
		// Bedrock answers a BAD API KEY with AccessDenied too, not with an
		// auth-shaped code. Taking that at face value sends the user to fix IAM
		// permissions for what is actually a bad key, and the readiness
		// remediation goes further and explicitly rules the credential
		// explanation out. The message body is the only thing that separates
		// them. Measured live against real Bedrock: a malformed key returns
		// "Invalid API Key format: …" and a revoked one returns "Authentication
		// failed: Please make sure your API Key is valid."
		//
		// An empty message falls through to access_denied, which is the
		// pre-existing behavior.
		if isBadKeyMessage(apiErr.ErrorMessage()) {
			return TestErrBadCredentials
		}
		return TestErrAccessDenied
	case strings.EqualFold(code, "ResourceNotFoundException"):
		return TestErrNotFound
	case strings.EqualFold(code, "ThrottlingException"),
		strings.EqualFold(code, "TooManyRequestsException"),
		strings.EqualFold(code, "ServiceQuotaExceededException"):
		return TestErrThrottled
	case strings.EqualFold(code, "ExpiredTokenException"),
		strings.EqualFold(code, "ExpiredToken"),
		strings.EqualFold(code, "UnrecognizedClientException"),
		strings.EqualFold(code, "InvalidSignatureException"),
		strings.EqualFold(code, "InvalidClientTokenId"),
		strings.EqualFold(code, "IncompleteSignature"),
		strings.EqualFold(code, "UnauthorizedException"):
		return TestErrBadCredentials
	case strings.EqualFold(code, "ValidationException"):
		return TestErrInvalidRequest
	case strings.EqualFold(code, "ModelTimeoutException"):
		return TestErrTimeout
	case strings.EqualFold(code, "ServiceUnavailableException"),
		strings.EqualFold(code, "InternalServerException"),
		strings.EqualFold(code, "ModelNotReadyException"):
		return TestErrProviderUnreachable
	}
	if apiErr.ErrorFault() == smithy.FaultServer {
		return TestErrProviderUnreachable
	}
	return TestErrUnknown
}

// classifyProviderErrorCode maps a provider's own error code onto a
// TestErrorCode, for providers that overload one HTTP status across causes the
// status alone cannot separate. Returns "" for an unknown or absent code, so
// the caller falls back to classifyHTTPStatus.
//
// The bedrock-mantle plane returns HTTP 401 for BOTH a bad bearer token and a
// valid token whose account is not entitled to the model. Live-probed
// 2026-07-08 against bedrock-mantle.{us-west-2,us-east-2}.api.aws:
//
//	bad token, entitled model  -> 401 {"error":{"code":"invalid_api_key"}}
//	valid token, gated model   -> 401 {"error":{"code":"access_denied"}}
//
// (Both carry type "permission_denied_error", so only `code` separates them.)
// Classifying every mantle 401 as bad_credentials told users to re-run
// `aws configure` when their credentials were provably fine.
func classifyProviderErrorCode(code string) TestErrorCode {
	switch code {
	case "access_denied":
		return TestErrAccessDenied
	case "invalid_api_key":
		return TestErrBadCredentials
	}
	return ""
}

func classifyHTTPStatus(status int) TestErrorCode {
	switch {
	case status == 401:
		return TestErrBadCredentials
	case status == 402, status == 403:
		return TestErrAccessDenied
	case status == 404:
		return TestErrNotFound
	case status == 408:
		return TestErrTimeout
	case status == 429:
		return TestErrThrottled
	case status >= 500:
		return TestErrProviderUnreachable
	case status >= 400:
		return TestErrInvalidRequest
	}
	return TestErrUnknown
}

// RemediationFor returns a one-paragraph, user-actionable fix hint for a
// classified probe failure. Empty for codes with no better advice than the
// raw error text.
//
// strategy is the model's resolved InvokeStrategy (from resolveInvokeStrategy),
// used to tailor Bedrock guidance: a model on the mantle plane
// (StrategyBedrockMantleResponses) is entitled per-account through AWS Sales,
// NOT the Bedrock console's "Model access" page (mantle models are invisible to
// that control plane), so it needs different text than classic Bedrock. Pass ""
// when the strategy is unknown to get the generic per-provider text.
// Readiness callers must use ReadinessRemediation (not_ready.go) instead: it
// overrides access_denied, because a readiness probe is a control-plane listing
// rather than a model invocation, so the console's Model access page cannot fix
// it. The divergence is deliberate and tested.
func RemediationFor(code TestErrorCode, provider, strategy string) string {
	mantle := strategy == StrategyBedrockMantleResponses
	switch code {
	case TestErrAccessDenied:
		if provider == "gemini" {
			return "Your GCP principal lacks permission on your configured GCP project (roles/aiplatform.user) or the Vertex AI API is not enabled. Check IAM permissions in the Google Cloud Console."
		}
		if provider == "bedrock" {
			if mantle {
				return "Your AWS account isn't entitled to this model on the Bedrock mantle plane. This is AWS's staged, per-account rollout, not a 2nb or credential problem, and your other models still work. Request access by contacting AWS Sales (https://aws.amazon.com/contact-us/sales-support/); the Bedrock console's Model access page does not govern mantle models, so it can't unblock this one."
			}
			return "Your AWS account can't invoke this model yet. AWS's staged rollout can gate newer frontier models even when the console shows access as granted. Request access under Bedrock > Model access in the AWS console; if it already shows granted and invocations still 403, only an AWS Support case unblocks it."
		}
		return "Your account doesn't have access to this model. Check your plan or entitlements with the provider."
	case TestErrBadCredentials:
		switch provider {
		case "gemini":
			return "Gemini credentials are missing, expired, or invalid. Set GEMINI_API_KEY for local tools or run `gcloud auth application-default login` for Vertex AI. Remember: GOOGLE_API_KEY is prohibited."
		case "bedrock":
			if mantle {
				return "The Bedrock API key was rejected by the mantle plane (invalid or expired bearer token). Store a valid key in Settings (Cmd+,) or `2nb config bedrock --set` / `2nb config set-key bedrock`; the mantle plane is bearer-token only and does not accept SigV4 credentials."
			}
			return "AWS credentials are missing, expired, or invalid. Refresh your SSO session or run `aws configure`, or store a Bedrock API key in Settings (Cmd+,) or `2nb config bedrock --set` / `2nb config set-key bedrock`."
		case "openrouter":
			return "OpenRouter API key is missing or invalid. Set OPENROUTER_API_KEY or run `2nb config set-key openrouter`."
		}
		return "Credentials for this provider are missing or invalid."
	case TestErrThrottled:
		return "The request was rate-limited, so the model very likely works. Retry in a minute, or lower ai.embed_concurrency if this happened during indexing."
	case TestErrNotFound:
		if provider == "gemini" {
			return "The Gemini model ID was not found. Use gemini-embedding-2 (or gemini-embedding-001) for embeddings and gemini-4-hydrogen, gemini-helium, gemini-4-neon, or gemini-4-carbon for generation. Run `2nb models discover --provider gemini` to list all models available to your credentials."
		}
		if provider == "bedrock" {
			return "The model ID wasn't found in this region. Check ai.bedrock.region, or use the region-prefixed inference-profile ID (us., eu., global.)."
		}
		return "The model ID wasn't found. Check the spelling, or whether the provider still offers it."
	case TestErrProviderUnreachable:
		if provider == "gemini" {
			return "The Google Cloud / Gemini endpoint is unreachable. Check your network or Google Cloud Service Health."
		}
		if provider == "ollama" {
			return "Ollama isn't reachable. Start it with `ollama serve`, or fix ai.ollama.endpoint."
		}
		if provider == "llama-local" {
			return "The local engine isn't running. Start it with '2nb ai engine start' (or install with '2nb ai engine install')."
		}
		return "The provider endpoint is unreachable. Check your network, or the provider's status page."
	case TestErrTimeout:
		return "The probe timed out. Retry; if it persists the model may be cold-starting or the provider degraded."
	case TestErrIncompatible:
		return "2nb doesn't support this model's invoke path, so it was not called. Pick a compatible model from `2nb models list`."
	case TestErrInvalidRequest:
		if provider == "bedrock" {
			return "The provider rejected the request as invalid. Bedrock also returns this when the model isn't served from the probed region or must be called via a region-prefixed inference-profile ID (us., eu., global.) — check `2nb config bedrock` (region and included regions) and ai.bedrock.region. Otherwise the model may need a different invoke strategy; see the notes in `2nb models list`."
		}
		return "The provider rejected the request as invalid. The model may need a different invoke strategy; see the notes in `2nb models list`."
	}
	return ""
}
