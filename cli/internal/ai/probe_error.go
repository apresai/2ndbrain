package ai

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"google.golang.org/genai"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestErrorCode classifies a failed model test probe into a small, stable
// vocabulary that CLIs and GUIs can act on. Empty means no classification.
type TestErrorCode string

const (
	TestErrAccessDenied        TestErrorCode = "access_denied"
	TestErrNotFound            TestErrorCode = "not_found"
	TestErrThrottled           TestErrorCode = "throttled"
	TestErrBadCredentials      TestErrorCode = "bad_credentials"
	TestErrProviderUnreachable TestErrorCode = "provider_unreachable"
	TestErrInvalidRequest      TestErrorCode = "invalid_request"
	TestErrIncompatible        TestErrorCode = "incompatible"
	TestErrTimeout             TestErrorCode = "timeout"
	TestErrUnknown             TestErrorCode = "unknown"
)

// IncompatibleModelError marks a deterministic, local incompatibility.
type IncompatibleModelError struct{ Reason string }

func (e *IncompatibleModelError) Error() string { return e.Reason }

// ProviderHTTPError is a typed non-2xx HTTP response from an HTTP-based AI provider.
type ProviderHTTPError struct {
	Provider   string
	URL        string
	StatusCode int
	Body       string
	Code       string
}

func (e *ProviderHTTPError) Error() string {
	return fmt.Sprintf("%s %s: status %d: %s", e.Provider, e.URL, e.StatusCode, e.Body)
}

// ClassifyProbeError folds a probe failure from any provider into a
// TestErrorCode. Returns "" for nil errors.
func ClassifyProbeError(provider string, err error) TestErrorCode {
	_ = provider
	if err == nil {
		return ""
	}

	var incompat *IncompatibleModelError
	if errors.As(err, &incompat) {
		return TestErrIncompatible
	}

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

func isCredentialResolutionFailure(msg string) bool {
	switch {
	case strings.Contains(msg, "no api key"),
		strings.Contains(msg, "api key not found"),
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

func isBadKeyMessage(msg string) bool {
	msg = strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "invalid api key"),
		strings.Contains(msg, "api key format"),
		strings.Contains(msg, "authentication failed"):
		return true
	}
	return false
}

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

// RemediationFor returns a user-actionable fix hint for a classified probe failure.
func RemediationFor(code TestErrorCode, provider, strategy string) string {
	_ = strategy
	switch code {
	case TestErrAccessDenied:
		if provider == "gemini" {
			return "Your GCP principal lacks permission on your configured GCP project (roles/aiplatform.user) or the Vertex AI API is not enabled. Check IAM permissions in the Google Cloud Console."
		}
		return "Your account doesn't have access to this model. Check your plan or entitlements with the provider."
	case TestErrBadCredentials:
		if provider == "gemini" {
			return "Gemini credentials are missing, expired, or invalid. Set GEMINI_API_KEY for local tools or run `gcloud auth application-default login` for Vertex AI. Remember: GOOGLE_API_KEY is prohibited."
		}
		return "Credentials for this provider are missing or invalid."
	case TestErrThrottled:
		return "The request was rate-limited, so the model very likely works. Retry in a minute, or lower ai.embed_concurrency if this happened during indexing."
	case TestErrNotFound:
		if provider == "gemini" {
			return "The Gemini model ID was not found. Use gemini-embedding-2 (or gemini-embedding-001) for embeddings and gemini-4-hydrogen, gemini-helium, gemini-4-neon, or gemini-4-carbon for generation. Run `2nb models discover --provider gemini` to list all models available to your credentials."
		}
		return "The model ID wasn't found. Check the spelling, or whether the provider still offers it."
	case TestErrProviderUnreachable:
		if provider == "gemini" {
			return "The Google Cloud / Gemini endpoint is unreachable. Check your network or Google Cloud Service Health."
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
		return "The provider rejected the request as invalid. The model may need a different invoke strategy; see the notes in `2nb models list`."
	}
	return ""
}
