package ai

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Provider retries are logged here, and a RetryCounter the caller attaches to
// the context accumulates them so a live surface (the CLI slow-call notice) and
// the metrics observatory can report what actually happened rather than
// guessing from wall time.

// RetryState is one self-consistent view of a counter: a count, the cause of the
// retry that produced it, and the attempt budget of the loop that recorded it.
// The three always belong to the same retry, which is why it is one value rather
// than three reads.
type RetryState struct {
	Count       int
	Cause       string
	MaxAttempts int
}

// RetryCounter accumulates provider retries for one logical operation. Safe for
// concurrent use: the bulk embed pass runs many calls at once and they all
// report into the counter their shared context carries.
//
// The state is kept as ONE immutable value behind a single atomic pointer, so a
// reader can never see a count from one retry paired with the cause or the
// attempt budget of another. Writes are serialized by mu (a read-modify-write of
// the count); reads take no lock.
type RetryCounter struct {
	mu    sync.Mutex
	state atomic.Pointer[RetryState]
}

// Snapshot returns the whole state at once. Prefer it wherever more than one
// field is rendered together.
func (c *RetryCounter) Snapshot() RetryState {
	if c == nil {
		return RetryState{}
	}
	if s := c.state.Load(); s != nil {
		return *s
	}
	return RetryState{}
}

// Count returns how many retries have been recorded so far.
func (c *RetryCounter) Count() int { return c.Snapshot().Count }

// Cause returns the most recent retry's human cause (for example "Gemini throttled"),
// or "" when nothing has retried.
func (c *RetryCounter) Cause() string { return c.Snapshot().Cause }

// MaxAttempts returns the attempt budget of the loop that recorded the most
// recent retry, or 0 when nothing has retried.
func (c *RetryCounter) MaxAttempts() int { return c.Snapshot().MaxAttempts }

// Record adds one retry with the cause and attempt budget of the loop that made
// it. Callers are the provider retry loops; it is exported so a segregated test
// helper package can drive a retry-counting call site without reaching a
// provider, rather than the ai package carrying a test-only symbol.
func (c *RetryCounter) Record(cause string, maxAttempts int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := RetryState{Count: 1, Cause: cause, MaxAttempts: maxAttempts}
	if cur := c.state.Load(); cur != nil {
		next.Count = cur.Count + 1
	}
	c.state.Store(&next)
}

type retryCounterKey struct{}

// WithRetryCounter attaches a counter to ctx. Every provider retry made under
// that context is recorded on it.
func WithRetryCounter(ctx context.Context, c *RetryCounter) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, retryCounterKey{}, c)
}

// RetryCounterFrom returns the counter attached to ctx, or nil. A nil counter is
// usable: every method on it is nil-safe.
func RetryCounterFrom(ctx context.Context) *RetryCounter {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(retryCounterKey{}).(*RetryCounter)
	return c
}

// RetriesFrom returns how many retries were recorded under ctx.
func RetriesFrom(ctx context.Context) int { return RetryCounterFrom(ctx).Count() }

// noteGeminiRetry logs one Gemini retry (embed or generate) and records it on
// ctx's RetryCounter so slow rate-limited passes explain themselves in logs,
// CLI notices, and metrics.db rather than failing or sleeping silently.
func noteGeminiRetry(ctx context.Context, op string, attempt, max int, wait time.Duration, err error) {
	cause := geminiRetryCause(err)
	slog.Info("gemini retry",
		"op", op,
		"attempt", attempt,
		"of", max,
		"wait", wait,
		"cause", cause,
		"err", err,
	)
	RetryCounterFrom(ctx).Record("Gemini "+cause, max)
}

func geminiRetryCause(err error) string {
	if isGeminiRateLimited(err) {
		return "throttled"
	}
	return "server error"
}
