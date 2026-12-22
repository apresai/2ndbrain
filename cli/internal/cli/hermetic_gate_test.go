package cli

import (
	"os"
	"strings"
	"testing"
)

// TestHermeticGateCoversEveryCredentialSourceTheHelperDoes verifies that
// cli/Makefile's HERMETIC_ENV scrubs Gemini/Google credentials and disables
// Keychain lookups, and that the `test:` recipe applies $(HERMETIC_ENV).
func TestHermeticGateCoversEveryCredentialSourceTheHelperDoes(t *testing.T) {
	makefile, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatalf("reading cli/Makefile: %v", err)
	}
	hermetic := strings.Join(strings.Fields(hermeticEnvBlock(t, string(makefile))), " ")

	for _, name := range []string{
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"GOOGLE_CLOUD_PROJECT",
		"GCLOUD_PROJECT",
		"CLOUDSDK_CORE_PROJECT",
	} {
		if !strings.Contains(hermetic, "-u "+name) && !strings.Contains(hermetic, name+"=") {
			t.Errorf("cli/Makefile HERMETIC_ENV neither unsets nor overrides %s", name)
		}
	}
	if !strings.Contains(hermetic, "2NB_SKIP_KEYCHAIN=1") {
		t.Error("HERMETIC_ENV must set 2NB_SKIP_KEYCHAIN=1")
	}
	if !recipeUsesHermeticEnv(string(makefile)) {
		t.Error("the `test:` recipe does not reference $(HERMETIC_ENV)")
	}
}

// recipeUsesHermeticEnv reports whether the `test:` target's recipe actually
// references the variable. Recipe lines are the tab-indented ones after the
// target, up to the next non-indented, non-blank line.
func recipeUsesHermeticEnv(makefile string) bool {
	lines := strings.Split(makefile, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "test:") {
			continue
		}
		for _, recipe := range lines[i+1:] {
			if strings.TrimSpace(recipe) == "" {
				continue
			}
			if !strings.HasPrefix(recipe, "\t") {
				break
			}
			if strings.Contains(recipe, "$(HERMETIC_ENV)") {
				return true
			}
		}
		return false
	}
	return false
}

// hermeticEnvBlock returns the HERMETIC_ENV assignment, continuation lines
// included. It fails rather than returning empty, so a renamed variable is a
// visible failure instead of a test that silently checks nothing.
func hermeticEnvBlock(t *testing.T, makefile string) string {
	t.Helper()
	lines := strings.Split(makefile, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "HERMETIC_ENV") {
			continue
		}
		var b strings.Builder
		for ; i < len(lines); i++ {
			b.WriteString(lines[i])
			b.WriteString(" ")
			if !strings.HasSuffix(strings.TrimSpace(lines[i]), "\\") {
				break
			}
		}
		return b.String()
	}
	t.Fatal("no HERMETIC_ENV assignment in cli/Makefile; if the hermetic gate was renamed, update this test rather than deleting it")
	return ""
}
