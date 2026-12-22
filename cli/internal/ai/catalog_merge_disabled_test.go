package ai

import (
	"context"
	"testing"
)

func TestBuildModelList_IncludeDisabledProviders(t *testing.T) {
	setupHome(t)
	ctx := context.Background()
	cfg := DefaultAIConfig() // llama-local ships disabled

	count := func(models []ModelInfo, provider string) int {
		n := 0
		for _, m := range models {
			if m.Provider == provider {
				n++
			}
		}
		return n
	}

	without, err := BuildModelList(ctx, MergedListOptions{Config: cfg})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	if got := count(without.Verified, "llama-local"); got != 0 {
		t.Errorf("default build should drop disabled llama-local models, got %d", got)
	}

	with, err := BuildModelList(ctx, MergedListOptions{Config: cfg, IncludeDisabledProviders: true})
	if err != nil {
		t.Fatalf("BuildModelList: %v", err)
	}
	if got := count(with.Verified, "llama-local"); got == 0 {
		t.Error("IncludeDisabledProviders should keep llama-local models so the wizard isn't a dead-end")
	}
}
