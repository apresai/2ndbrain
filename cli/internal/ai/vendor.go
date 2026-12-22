package ai

import (
	"regexp"
	"sort"
	"strings"
)

// VendorInfo carries the derived vendor identity for a model. The GUI
// uses this to group the catalog under disclosure headers.
//
// Vendor is a stable machine key ("google", "baai", ...) suitable for
// filtering and bulk toggle. Display is the human label the UI shows
// ("Google", "BAAI"). Family names the model series inside a vendor
// ("Gemini 4", "Gemma", "BGE").
type VendorInfo struct {
	Vendor  string
	Display string
	Family  string
}

// VendorOf returns the vendor identity for a model on the supported providers
// (gemini and llama-local). Unrecognized providers return ("other", "Other", "").
func VendorOf(modelID, provider string) VendorInfo {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	switch provider {
	case "gemini":
		return vendorForGemini(lower)
	case "llama-local":
		return vendorForLlamaLocal(lower)
	}
	return VendorInfo{Vendor: "other", Display: "Other"}
}

func vendorForGemini(lower string) VendorInfo {
	family := "Gemini"
	switch {
	case IsGemini4Model(lower):
		family = "Gemini 4"
	case strings.HasPrefix(lower, "gemini-embedding"):
		family = "Gemini Embedding"
	case strings.HasPrefix(lower, "gemma"):
		family = "Gemma"
	}
	return VendorInfo{Vendor: "google", Display: "Google", Family: family}
}

func vendorForLlamaLocal(lower string) VendorInfo {
	switch {
	case strings.HasPrefix(lower, "embeddinggemma"), strings.HasPrefix(lower, "gemma"):
		return VendorInfo{Vendor: "google", Display: "Google", Family: "Gemma"}
	case strings.HasPrefix(lower, "bge-"):
		return VendorInfo{Vendor: "baai", Display: "BAAI", Family: "BGE"}
	}
	return VendorInfo{Vendor: "other", Display: "Other"}
}

// VersionSortKey produces a sort key where "larger" means "newer". The
// AI Hub sorts each vendor group by this key in descending order so the
// latest model shows first.
func VersionSortKey(modelID string) string {
	lower := strings.ToLower(modelID)
	// Pad each number to 8 digits so "v9" sorts before "v10" when
	// compared lexicographically.
	padded := numRun.ReplaceAllStringFunc(lower, func(match string) string {
		if len(match) >= 8 {
			return match
		}
		return strings.Repeat("0", 8-len(match)) + match
	})
	return padded + "|" + lower
}

var numRun = regexp.MustCompile(`\d+`)

// SortByVersionDesc sorts models in-place newest-first using
// VersionSortKey. Stable: models with equal keys stay in input order.
func SortByVersionDesc(models []ModelInfo) {
	sort.SliceStable(models, func(i, j int) bool {
		return VersionSortKey(models[i].ID) > VersionSortKey(models[j].ID)
	})
}
