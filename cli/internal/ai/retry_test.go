package ai

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"
)

type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}
func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) find(msg string) (slog.Record, map[string]any, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.records {
		if r.Message != msg {
			continue
		}
		attrs := map[string]any{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.Any()
			return true
		})
		return r, attrs, true
	}
	return slog.Record{}, nil, false
}

func captureLogs(t *testing.T) *captureHandler {
	t.Helper()
	h := &captureHandler{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return h
}

func TestGeminiRetryIsLoggedAndCounted(t *testing.T) {
	err := &genai.APIError{Code: 429, Status: "RESOURCE_EXHAUSTED", Message: "quota exceeded"}
	if !isGeminiRateLimited(err) {
		t.Fatal("429 RESOURCE_EXHAUSTED must be rate-limited")
	}

	h := captureLogs(t)
	counter := &RetryCounter{}
	ctx := WithRetryCounter(context.Background(), counter)

	noteGeminiRetry(ctx, "embed", 2, geminiMaxAttempts, 400*time.Millisecond, err)

	rec, attrs, ok := h.find("gemini retry")
	if !ok {
		t.Fatal(`no "gemini retry" record was logged`)
	}
	if rec.Level != slog.LevelInfo {
		t.Errorf("level = %v, want Info", rec.Level)
	}
	if attrs["attempt"] != int64(2) {
		t.Errorf("attempt = %v, want 2", attrs["attempt"])
	}
	if attrs["of"] != int64(geminiMaxAttempts) {
		t.Errorf("of = %v, want %d", attrs["of"], geminiMaxAttempts)
	}
	if attrs["wait"] != 400*time.Millisecond {
		t.Errorf("wait = %v, want 400ms", attrs["wait"])
	}
	if attrs["cause"] != "throttled" {
		t.Errorf("cause = %v, want throttled", attrs["cause"])
	}
	if counter.Count() != 1 {
		t.Errorf("counter = %d, want 1", counter.Count())
	}
	if counter.Cause() != "Gemini throttled" {
		t.Errorf("counter cause = %q, want %q", counter.Cause(), "Gemini throttled")
	}
	if counter.MaxAttempts() != geminiMaxAttempts {
		t.Errorf("counter max = %d, want %d", counter.MaxAttempts(), geminiMaxAttempts)
	}
	if got := RetriesFrom(ctx); got != 1 {
		t.Errorf("RetriesFrom = %d, want 1", got)
	}
}

func TestRetryCounterIsOptional(t *testing.T) {
	h := captureLogs(t)
	noteGeminiRetry(context.Background(), "generate", 1, geminiMaxAttempts, time.Second, &genai.APIError{Code: 503})
	if _, _, ok := h.find("gemini retry"); !ok {
		t.Error("a retry with no counter attached must still be logged")
	}
	if got := RetriesFrom(context.Background()); got != 0 {
		t.Errorf("RetriesFrom with no counter = %d, want 0", got)
	}
}

func TestGeminiRetryCause(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"429", &genai.APIError{Code: 429}, "throttled"},
		{"503", &genai.APIError{Code: 503}, "server error"},
		{"deadline", context.DeadlineExceeded, "server error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := geminiRetryCause(tc.err); got != tc.want {
				t.Errorf("geminiRetryCause = %q, want %q", got, tc.want)
			}
		})
	}
}
