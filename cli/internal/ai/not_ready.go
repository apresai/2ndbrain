package ai

import "fmt"

// This file renders a readiness verdict into words. It is the counterpart to
// probe_error.go, which classifies an error INTO a TestErrorCode; here a code
// becomes prose. The two live apart on purpose: classification is about what
// the provider did, rendering is about what to tell the user.
//
// It lives in this package rather than in internal/cli because internal/mcp and
// internal/retrieve report readiness failures too, and a user should meet one
// explanation of a given failure wherever they meet it.

// NotReadyMessage renders the one-line "why not ready, and what to do" shown
// when a registered provider fails its readiness probe. kind is the role it was
// being used for, "embedding" or "generation", so the message names the thing
// the user was trying to do.
func NotReadyMessage(kind, provider string, code TestErrorCode) string {
	if code == "" {
		return fmt.Sprintf("%s provider %q is not ready and did not report a cause. %s",
			kind, provider, UnclassifiedNextStep(provider))
	}
	return fmt.Sprintf("%s provider %q is not ready (%s). %s",
		kind, provider, code, ReadinessRemediation(code, provider))
}

// UnclassifiedNextStep is where to look when a provider failed its probe but
// cannot say why (llama-local answers a bare bool).
//
// It is phrased as a place to check, never as a diagnosis, because no cause was
// observed.
func UnclassifiedNextStep(provider string) string {
	if provider == "llama-local" {
		return "Check the bundled engine with `2nb ai engine status`."
	}
	return "Run `2nb doctor` for a full check."
}

// ReadinessRemediation delegates to RemediationFor and falls back to a generic
// hint when a code has no tailored remediation text.
func ReadinessRemediation(code TestErrorCode, provider string) string {
	if r := RemediationFor(code, provider, ""); r != "" {
		return r
	}
	return "The readiness probe failed without a recognizable cause. Run `2nb doctor` for a full check, and `2nb --verbose` to see the underlying error."
}

// NotReadySummary is the short human clause for surfaces where the
// machine-readable code alone would be terse, notably `ai status`'s
// per-provider `reason` field and `mcp doctor`'s detail line.
func NotReadySummary(code TestErrorCode) string {
	switch code {
	case TestErrTimeout:
		return "the readiness probe timed out"
	case TestErrProviderUnreachable:
		return "the provider is unreachable"
	case TestErrThrottled:
		return "the provider is throttling requests"
	case TestErrBadCredentials:
		return "credentials were rejected"
	case TestErrAccessDenied:
		return "these credentials may not query the provider"
	case TestErrNotFound:
		return "the model was not found"
	case TestErrIncompatible:
		return "2nb cannot call this model"
	case TestErrInvalidRequest:
		return "the provider rejected the request"
	default:
		return "the readiness probe failed"
	}
}
