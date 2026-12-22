package ai

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"google.golang.org/genai"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestClassifyProbeError(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		err      error
		want     TestErrorCode
	}{
		{"nil", "gemini", nil, ""},
		{"incompatible", "gemini", &IncompatibleModelError{Reason: "image model"}, TestErrIncompatible},
		{"incompatible wrapped", "gemini", fmt.Errorf("preflight: %w", &IncompatibleModelError{Reason: "x"}), TestErrIncompatible},
		{"deadline", "gemini", context.DeadlineExceeded, TestErrTimeout},
		{"deadline wrapped", "llama-local", fmt.Errorf("probe: %w", context.DeadlineExceeded), TestErrTimeout},
		{"engine not running", "llama-local", errors.New("llama-local embedding engine not running (start it: 2nb ai engine start)"), TestErrProviderUnreachable},
		{"engine not running generation", "llama-local", errors.New("llama-local generation engine not running (start it: 2nb ai engine start)"), TestErrProviderUnreachable},
		{"not running generic", "llama-local", errors.New("something is not running"), TestErrProviderUnreachable},

		// HTTP error wrapper.
		{"http 401", "llama-local", &ProviderHTTPError{Provider: "llama-local", StatusCode: 401}, TestErrBadCredentials},
		{"http 403", "llama-local", &ProviderHTTPError{Provider: "llama-local", StatusCode: 403}, TestErrAccessDenied},
		{"http 404", "llama-local", &ProviderHTTPError{Provider: "llama-local", StatusCode: 404}, TestErrNotFound},
		{"http 408", "llama-local", &ProviderHTTPError{Provider: "llama-local", StatusCode: 408}, TestErrTimeout},
		{"http 429", "llama-local", &ProviderHTTPError{Provider: "llama-local", StatusCode: 429}, TestErrThrottled},
		{"http 500", "llama-local", &ProviderHTTPError{Provider: "llama-local", StatusCode: 500}, TestErrProviderUnreachable},
		{"http 400", "llama-local", &ProviderHTTPError{Provider: "llama-local", StatusCode: 400}, TestErrInvalidRequest},
		{"http wrapped", "llama-local", fmt.Errorf("embed: %w", &ProviderHTTPError{Provider: "llama-local", StatusCode: 404}), TestErrNotFound},

		// Network failures.
		{"net op error", "llama-local", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, TestErrProviderUnreachable},
		{"net timeout", "llama-local", &timeoutNetError{}, TestErrTimeout},
		{"stringly connection refused", "llama-local", errors.New("dial tcp 127.0.0.1:9: connect: connection refused"), TestErrProviderUnreachable},
		{"stringly no such host", "gemini", errors.New("Get http://nope.invalid: no such host"), TestErrProviderUnreachable},
		{"stringly connection reset", "gemini", errors.New("read tcp: connection reset by peer"), TestErrProviderUnreachable},
		{"stringly deadline", "gemini", errors.New("operation error: context deadline exceeded"), TestErrTimeout},

		// Gemini / Google Cloud GenAI SDK and gRPC error classification.
		{"gemini 401 unauthenticated", "gemini", &genai.APIError{Code: 401, Message: "API key not valid"}, TestErrBadCredentials},
		{"gemini 403 access denied", "gemini", &genai.APIError{Code: 403, Message: "Permission denied on resource"}, TestErrAccessDenied},
		{"gemini 403 invalid key", "gemini", &genai.APIError{Code: 403, Message: "Invalid API key"}, TestErrBadCredentials},
		{"gemini 404 not found", "gemini", &genai.APIError{Code: 404, Message: "models/gemini-not-found is not found"}, TestErrNotFound},
		{"gemini 429 throttled", "gemini", &genai.APIError{Code: 429, Message: "Resource exhausted"}, TestErrThrottled},
		{"gemini grpc unauthenticated", "gemini", status.Error(codes.Unauthenticated, "bad token"), TestErrBadCredentials},
		{"gemini grpc permission denied", "gemini", status.Error(codes.PermissionDenied, "missing role"), TestErrAccessDenied},
		{"gemini grpc not found", "gemini", status.Error(codes.NotFound, "model not found"), TestErrNotFound},
		{"gemini grpc resource exhausted", "gemini", status.Error(codes.ResourceExhausted, "quota exceeded"), TestErrThrottled},
		{"gemini missing api key string", "gemini", errors.New("GEMINI_API_KEY is not set: set GEMINI_API_KEY or run `2nb config set-key gemini`"), TestErrBadCredentials},
		{"gemini prohibited google api key", "gemini", errors.New("GOOGLE_API_KEY is prohibited by project policy; unset it and use GEMINI_API_KEY or Vertex AI ADC"), TestErrBadCredentials},
		{"gemini missing adc", "gemini", errors.New("could not find default credentials"), TestErrBadCredentials},

		{"opaque", "gemini", errors.New("something inexplicable"), TestErrUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyProbeError(tt.provider, tt.err)
			if got != tt.want {
				t.Errorf("ClassifyProbeError(%q, %v) = %q, want %q", tt.provider, tt.err, got, tt.want)
			}
		})
	}
}

type timeoutNetError struct{}

func (*timeoutNetError) Error() string   { return "i/o timeout" }
func (*timeoutNetError) Timeout() bool   { return true }
func (*timeoutNetError) Temporary() bool { return false }

func TestProviderHTTPErrorPreservesMessageShape(t *testing.T) {
	err := &ProviderHTTPError{Provider: "llama-local", URL: "http://127.0.0.1:8080/v1/embeddings", StatusCode: 404, Body: `{"error":"model not found"}`}
	want := `llama-local http://127.0.0.1:8080/v1/embeddings: status 404: {"error":"model not found"}`
	if err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
}

func TestRemediationFor(t *testing.T) {
	if got := RemediationFor(TestErrAccessDenied, "gemini", ""); !strings.Contains(got, "roles/aiplatform.user") {
		t.Errorf("gemini access_denied remediation missing IAM hint: %q", got)
	}
	if got := RemediationFor(TestErrBadCredentials, "gemini", ""); !strings.Contains(got, "GEMINI_API_KEY") {
		t.Errorf("gemini bad_credentials remediation missing key hint: %q", got)
	}
	if got := RemediationFor(TestErrProviderUnreachable, "llama-local", ""); !strings.Contains(got, "2nb ai engine start") {
		t.Errorf("llama-local unreachable remediation missing engine start hint: %q", got)
	}
	if got := RemediationFor(TestErrUnknown, "gemini", ""); got != "" {
		t.Errorf("unknown code should have no remediation, got %q", got)
	}
}

func TestProbeClassification_OfflineLlama(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TWONB_SKIP_ENGINE_AUTOSTART", "1")

	cfg := AIConfig{}
	result, err := TestProbeModel(context.Background(), cfg, "embeddinggemma-2", "llama-local", "embedding", "")
	if err != nil {
		t.Fatalf("TestProbeModel returned hard error: %v", err)
	}
	if result.OK {
		t.Fatal("probe against unstarted llama-local unexpectedly passed")
	}
	if result.Code != TestErrProviderUnreachable {
		t.Errorf("code = %q (detail %q), want provider_unreachable", result.Code, result.Detail)
	}
	if !strings.Contains(result.Remediation, "2nb ai engine start") {
		t.Errorf("remediation = %q, want '2nb ai engine start' hint", result.Remediation)
	}

	cfg.Llama.EmbedEndpoint = "http://127.0.0.1:9"
	result2, err := TestProbeModel(context.Background(), cfg, "embeddinggemma-2", "llama-local", "embedding", "")
	if err != nil {
		t.Fatalf("TestProbeModel returned hard error: %v", err)
	}
	if result2.OK {
		t.Fatal("probe against dead endpoint unexpectedly passed")
	}
	if result2.Code != TestErrProviderUnreachable && result2.Code != TestErrTimeout {
		t.Errorf("code = %q (detail %q), want provider_unreachable or timeout", result2.Code, result2.Detail)
	}
}
