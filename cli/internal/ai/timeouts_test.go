package ai

import (
	"testing"
	"time"

	"github.com/apresai/2ndbrain/internal/llama"
)

func TestTimeoutBudgetsNested(t *testing.T) {
	var geminiBackoff time.Duration
	for a := 0; a < geminiMaxAttempts-1; a++ {
		w := retryBackoff(a)
		if geminiMaxRetryDelay > w {
			w = geminiMaxRetryDelay
		}
		geminiBackoff += w
	}
	if geminiRetryBackoffWorstTotal < geminiBackoff {
		t.Errorf("geminiRetryBackoffWorstTotal = %v < the loop's real worst backoff %v", geminiRetryBackoffWorstTotal, geminiBackoff)
	}
	if GeminiWorstCase < geminiMaxAttempts*GeminiAttemptTimeout+geminiRetryBackoffWorstTotal {
		t.Errorf("GeminiWorstCase = %v does not contain %d attempts x %v + %v backoff", GeminiWorstCase, geminiMaxAttempts, GeminiAttemptTimeout, geminiRetryBackoffWorstTotal)
	}

	if LocalWorstCase < llama.HealthTimeout+localAttemptTimeout {
		t.Errorf("LocalWorstCase = %v does not contain the engine health wait %v + one attempt %v", LocalWorstCase, llama.HealthTimeout, localAttemptTimeout)
	}

	cases := []struct {
		name, provider, strategy string
		inner                    time.Duration
	}{
		{"gemini", "gemini", "", GeminiWorstCase},
		{"llama-local", llamaProviderName, "", LocalWorstCase},
		{"unknown provider", "someday-provider", "", 0},
	}
	for _, c := range cases {
		for _, modelType := range []string{"generation", "embedding"} {
			got := ProbeDeadline(c.provider, c.strategy, modelType)
			if got < c.inner+ProbeSlack {
				t.Errorf("ProbeDeadline(%s, %s) = %v, below its inner worst case %v + ProbeSlack %v", c.name, modelType, got, c.inner, ProbeSlack)
			}
			if MaxProbeDeadline() < got {
				t.Errorf("MaxProbeDeadline() = %v < ProbeDeadline(%s, %s) = %v", MaxProbeDeadline(), c.name, modelType, got)
			}
		}
	}
}
