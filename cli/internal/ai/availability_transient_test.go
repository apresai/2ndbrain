package ai

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestFailureTTL_TransientVsDefinitive(t *testing.T) {
	transient := []TestErrorCode{TestErrTimeout, TestErrProviderUnreachable, TestErrThrottled}
	definitive := []TestErrorCode{
		TestErrBadCredentials, TestErrAccessDenied, TestErrNotFound,
		TestErrIncompatible, TestErrInvalidRequest, TestErrUnknown,
	}
	for _, code := range transient {
		if got := failureTTL(code); got != transientFailureTTL {
			t.Errorf("%s is transient: TTL = %s, want %s", code, got, transientFailureTTL)
		}
	}
	for _, code := range definitive {
		if got := failureTTL(code); got != availableCacheTTL {
			t.Errorf("%s is definitive: TTL = %s, want %s", code, got, availableCacheTTL)
		}
	}
	if transientFailureTTL >= availableCacheTTL {
		t.Errorf("a transient failure must expire sooner than a definitive one: %s vs %s",
			transientFailureTTL, availableCacheTTL)
	}
}

func TestAvailabilityFromProbe_CachesForTheRightDuration(t *testing.T) {
	deadline := func(c *availableCache) time.Duration {
		c.mu.Lock()
		defer c.mu.Unlock()
		return time.Until(c.until)
	}

	t.Run("transient expires quickly", func(t *testing.T) {
		var c availableCache
		ok, code := availabilityFromProbe("gemini", &c, false, fmt.Errorf("probe: %w", context.DeadlineExceeded))
		if ok || code != TestErrTimeout {
			t.Fatalf("got (%v, %q), want (false, %q)", ok, code, TestErrTimeout)
		}
		if d := deadline(&c); d > transientFailureTTL {
			t.Errorf("a transient failure must not be held for long: %s left", d)
		}
		if _, hit := c.get(); !hit {
			t.Error("a transient failure must still be cached briefly")
		}
	})

	t.Run("definitive is held for the full TTL", func(t *testing.T) {
		var c availableCache
		ok, code := availabilityFromProbe("gemini", &c, false, errors.New("GEMINI_API_KEY is not set"))
		if ok || code != TestErrBadCredentials {
			t.Fatalf("got (%v, %q), want (false, %q)", ok, code, TestErrBadCredentials)
		}
		v, hit := c.get()
		if !hit || v {
			t.Errorf("a definitive failure must cache false; got hit=%v v=%v", hit, v)
		}
		if d := deadline(&c); d <= transientFailureTTL {
			t.Errorf("a definitive failure must outlast a transient one: %s left", d)
		}
	})

	t.Run("missing credentials is definitive even though it wraps a deadline", func(t *testing.T) {
		var c availableCache
		err := fmt.Errorf("missing credentials: %w", context.DeadlineExceeded)
		ok, code := availabilityFromProbe("gemini", &c, false, err)
		if ok || code != TestErrBadCredentials {
			t.Fatalf("got (%v, %q), want (false, %q)", ok, code, TestErrBadCredentials)
		}
		if d := deadline(&c); d <= transientFailureTTL {
			t.Errorf("missing credentials must be held for the full TTL: %s left", d)
		}
	})

	t.Run("success is cached", func(t *testing.T) {
		var c availableCache
		ok, code := availabilityFromProbe("gemini", &c, true, nil)
		if !ok || code != "" {
			t.Fatalf("got (%v, %q), want (true, \"\")", ok, code)
		}
		v, hit := c.get()
		if !hit || !v {
			t.Errorf("success must cache true; got hit=%v v=%v", hit, v)
		}
	})

	t.Run("the provider argument reaches remediation", func(t *testing.T) {
		var c availableCache
		_, code := availabilityFromProbe("llama-local", &c, false, errors.New("connection refused"))
		if got := RemediationFor(code, "llama-local", ""); got == RemediationFor(code, "gemini", "") {
			t.Errorf("expected llama-local and gemini remediation to differ for %q", code)
		} else if got == "" {
			t.Errorf("expected llama-local-specific remediation for %q", code)
		}
	})
}

func TestAvailableCache_HitStillCarriesTheCode(t *testing.T) {
	var c availableCache
	if _, code := availabilityFromProbe("gemini", &c, false, errors.New("GEMINI_API_KEY is not set")); code != TestErrBadCredentials {
		t.Fatalf("first probe: got %q, want %q", code, TestErrBadCredentials)
	}

	v, code, hit := c.getWithCode()
	if !hit {
		t.Fatal("second call should hit the cache")
	}
	if v {
		t.Error("cached value should be false")
	}
	if code != TestErrBadCredentials {
		t.Errorf("a cache hit must still explain itself: got %q, want %q", code, TestErrBadCredentials)
	}

	var ok availableCache
	availabilityFromProbe("gemini", &ok, true, nil)
	if v, code, hit := ok.getWithCode(); !hit || !v || code != "" {
		t.Errorf("cached success = (%v, %q, hit=%v), want (true, \"\", true)", v, code, hit)
	}
}
