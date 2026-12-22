package ai

import (
	"strings"
	"testing"
)

func TestReadinessRemediation_FallbackForUnknown(t *testing.T) {
	for _, code := range []TestErrorCode{
		TestErrAccessDenied, TestErrBadCredentials, TestErrTimeout, TestErrProviderUnreachable,
		TestErrThrottled, TestErrNotFound, TestErrIncompatible, TestErrInvalidRequest,
	} {
		if got, want := ReadinessRemediation(code, "gemini"), RemediationFor(code, "gemini", ""); got != want {
			t.Errorf("%s should pass through unchanged:\n got  %q\n want %q", code, got, want)
		}
	}

	if got := ReadinessRemediation(TestErrUnknown, "gemini"); got == "" || !strings.Contains(got, "2nb doctor") {
		t.Errorf("an unknown cause still needs a next step: %q", got)
	}
}

func TestNotReadyMessage_UnclassifiedNeverBlamesCredentials(t *testing.T) {
	msg := NotReadyMessage("generation", "llama-local", "")
	if strings.Contains(msg, "credentials") {
		t.Errorf("an unclassified failure must not blame credentials: %q", msg)
	}
	if !strings.Contains(msg, "did not report a cause") {
		t.Errorf("expected the honest no-cause wording: %q", msg)
	}
	if !strings.Contains(msg, "ai engine status") {
		t.Errorf("llama-local should be told where to look: %q", msg)
	}

	classified := NotReadyMessage("embedding", "gemini", TestErrTimeout)
	if !strings.Contains(classified, string(TestErrTimeout)) {
		t.Errorf("expected the code in the message: %q", classified)
	}
	if !strings.HasPrefix(classified, "embedding provider") {
		t.Errorf("expected the role named first: %q", classified)
	}
}
