package ai

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genai"
)

// iupacElements holds all 118 periodic-table element names in lowercase.
// Gemini 4 models are named after chemical elements (both `gemini-4-<element>`
// and shortened `gemini-<element>` forms such as `gemini-helium`).
var iupacElements = map[string]bool{
	"hydrogen": true, "helium": true, "lithium": true, "beryllium": true,
	"boron": true, "carbon": true, "nitrogen": true, "oxygen": true,
	"fluorine": true, "neon": true, "sodium": true, "magnesium": true,
	"aluminum": true, "aluminium": true, "silicon": true, "phosphorus": true,
	"sulfur": true, "sulphur": true, "chlorine": true, "argon": true,
	"potassium": true, "calcium": true, "scandium": true, "titanium": true,
	"vanadium": true, "chromium": true, "manganese": true, "iron": true,
	"cobalt": true, "nickel": true, "copper": true, "zinc": true,
	"gallium": true, "germanium": true, "arsenic": true, "selenium": true,
	"bromine": true, "krypton": true, "rubidium": true, "strontium": true,
	"yttrium": true, "zirconium": true, "niobium": true, "molybdenum": true,
	"technetium": true, "ruthenium": true, "rhodium": true, "palladium": true,
	"silver": true, "cadmium": true, "indium": true, "tin": true,
	"antimony": true, "tellurium": true, "iodine": true, "xenon": true,
	"cesium": true, "caesium": true, "barium": true, "lanthanum": true,
	"cerium": true, "praseodymium": true, "neodymium": true, "promethium": true,
	"samarium": true, "europium": true, "gadolinium": true, "terbium": true,
	"dysprosium": true, "holmium": true, "erbium": true, "thulium": true,
	"ytterbium": true, "lutetium": true, "hafnium": true, "tantalum": true,
	"tungsten": true, "rhenium": true, "osmium": true, "iridium": true,
	"platinum": true, "gold": true, "mercury": true, "thallium": true,
	"lead": true, "bismuth": true, "polonium": true, "astatine": true,
	"radon": true, "francium": true, "radium": true, "actinium": true,
	"thorium": true, "protactinium": true, "uranium": true, "neptunium": true,
	"plutonium": true, "americium": true, "curium": true, "berkelium": true,
	"californium": true, "einsteinium": true, "fermium": true, "mendelevium": true,
	"nobelium": true, "lawrencium": true, "rutherfordium": true, "dubnium": true,
	"seaborgium": true, "bohrium": true, "hassium": true, "meitnerium": true,
	"darmstadtium": true, "roentgenium": true, "copernicium": true, "nihonium": true,
	"flerovium": true, "moscovium": true, "livermorium": true, "tennessine": true,
	"oganesson": true,
}

// geminiXHighCappedElements lists elemental Gemini 4 models known to reject
// XHIGH thinking with HTTP 400 (max supported level is HIGH).
var geminiXHighCappedElements = map[string]bool{
	"carbon": true,
	"argon":  true,
}

// geminiReleaseDates maps known Gemini model IDs to verified ISO release dates
// (YYYY-MM-DD) so discovery and catalog listings sort newest first.
var geminiReleaseDates = map[string]string{
	"gemini-helium":             "2026-12-18",
	"gemini-4-helium":           "2026-12-18",
	"gemini-4-neon":             "2026-11-15",
	"gemini-4-carbon":           "2026-10-15",
	"gemini-4-hydrogen":         "2026-10-01",
	"gemini-4-argon":            "2026-09-15",
	"gemini-3.8-flash":          "2026-08-01",
	"gemini-3.7-flash":          "2026-07-01",
	"gemini-3.6-flash":          "2026-06-01",
	"gemini-embedding-2":        "2026-06-01",
	"gemini-3.5-flash":          "2026-05-01",
	"gemini-3.5-flash-lite":     "2026-05-01",
	"gemma-4-31b-it":            "2026-04-01",
	"gemma-4-26b-a4b-it":        "2026-04-01",
	"gemini-embedding-2-preview": "2026-03-01",
	"gemini-3.1-pro-preview":    "2026-02-01",
	"gemini-3.1-pro-preview-customtools": "2026-02-01",
	"gemini-3.1-flash-lite":     "2026-02-01",
	"gemini-3.1-flash-lite-preview": "2026-02-01",
	"gemini-3-flash-preview":    "2025-12-01",
	"gemini-3-pro-preview":      "2025-11-18",
	"gemini-2.5-flash-lite":     "2025-07-22",
	"gemini-embedding-001":      "2025-07-14",
	"gemini-2.5-pro":            "2025-06-17",
	"gemini-2.5-flash":          "2025-06-17",
}

var (
	reDateYYYYMMDD = regexp.MustCompile(`(?:^|-)(\d{4})-(\d{2})-(\d{2})(?:-|$)`)
	reDateMMYYYY   = regexp.MustCompile(`(?:^|-)(\d{2})-(\d{4})(?:-|$)`)
	reGeminiVer    = regexp.MustCompile(`^gemini-(\d+)(?:\.(\d+))?(?:-|$)`)
)

// stripGeminiModelPrefix removes API resource prefixes from Developer API
// ("models/") and Vertex AI ("publishers/google/models/") model names.
func stripGeminiModelPrefix(name string) string {
	s := strings.TrimSpace(name)
	s = strings.TrimPrefix(s, "publishers/google/models/")
	s = strings.TrimPrefix(s, "models/")
	return s
}

func isExcludedGeminiNonTextToken(lower string) bool {
	for _, tok := range []string{
		"-live", "-tts", "-image", "nano-banana", "transcribe",
		"robotics", "computer-use", "embedding",
	} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

// geminiElementName extracts the IUPAC element name from elemental Gemini 4
// model IDs (both `gemini-4-<element>` and shortened `gemini-<element>` forms,
// including optional suffixes like `-preview` or `-exp`).
func geminiElementName(modelID string) (string, bool) {
	lower := strings.ToLower(stripGeminiModelPrefix(modelID))
	if isExcludedGeminiNonTextToken(lower) {
		return "", false
	}
	var rest string
	switch {
	case strings.HasPrefix(lower, "gemini-4-"):
		rest = strings.TrimPrefix(lower, "gemini-4-")
	case strings.HasPrefix(lower, "gemini-"):
		rest = strings.TrimPrefix(lower, "gemini-")
	default:
		return "", false
	}
	if rest == "" {
		return "", false
	}
	token, _, _ := strings.Cut(rest, "-")
	if iupacElements[token] {
		return token, true
	}
	return "", false
}

// IsGemini4Model reports whether modelID belongs to the Gemini 4 reasoning
// family (elemental IDs such as gemini-4-hydrogen, gemini-helium,
// gemini-4-neon, gemini-4-carbon, gemini-4-argon, and future periodic-table
// releases, excluding live/TTS/image variants).
func IsGemini4Model(modelID string) bool {
	lower := strings.ToLower(stripGeminiModelPrefix(modelID))
	if isExcludedGeminiNonTextToken(lower) {
		return false
	}
	if _, ok := geminiElementName(lower); ok {
		return true
	}
	return strings.HasPrefix(lower, "gemini-4-")
}

// IsGeminiThinkingLevelModel reports whether modelID uses thinkingLevel
// (Gemini 3.x and Gemini 4 models) instead of legacy temperature/thinkingBudget.
func IsGeminiThinkingLevelModel(modelID string) bool {
	lower := strings.ToLower(stripGeminiModelPrefix(modelID))
	if isExcludedGeminiNonTextToken(lower) {
		return false
	}
	if IsGemini4Model(lower) {
		return true
	}
	return strings.HasPrefix(lower, "gemini-3")
}

// GeminiSupportsXHigh reports whether modelID accepts ThinkingLevel "XHIGH".
// Supported on hydrogen, helium, neon, and future elemental models not in the
// known-capped set {carbon, argon}.
func GeminiSupportsXHigh(modelID string) bool {
	elem, ok := geminiElementName(modelID)
	if !ok {
		return false
	}
	return !geminiXHighCappedElements[elem]
}

// GeminiSupportsMinimal reports whether modelID accepts ThinkingLevel "MINIMAL".
// Currently supported on helium (gemini-helium, gemini-4-helium) and flash-lite.
func GeminiSupportsMinimal(modelID string) bool {
	lower := strings.ToLower(stripGeminiModelPrefix(modelID))
	if elem, ok := geminiElementName(lower); ok && elem == "helium" {
		return true
	}
	return strings.Contains(lower, "flash-lite")
}

// GeminiReleaseDate returns a known or inferred YYYY-MM-DD release date for a
// Gemini model ID, or "" if unknown.
func GeminiReleaseDate(modelID string) string {
	id := strings.ToLower(stripGeminiModelPrefix(modelID))
	if d, ok := geminiReleaseDates[id]; ok {
		return d
	}
	if m := reDateYYYYMMDD.FindStringSubmatch(id); len(m) == 4 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		if y >= 2023 && y <= 2099 && mo >= 1 && mo <= 12 && day >= 1 && day <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", y, mo, day)
		}
	}
	if m := reDateMMYYYY.FindStringSubmatch(id); len(m) == 3 {
		mo, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		if y >= 2023 && y <= 2099 && mo >= 1 && mo <= 12 {
			return fmt.Sprintf("%04d-%02d-01", y, mo)
		}
	}
	return ""
}

// geminiGenerationRank returns a numeric generation rank so unknown newly
// released models still sort sensibly relative to known families.
func geminiGenerationRank(modelID string) int {
	lower := strings.ToLower(stripGeminiModelPrefix(modelID))
	if IsGemini4Model(lower) {
		return 400
	}
	if m := reGeminiVer.FindStringSubmatch(lower); len(m) >= 2 {
		maj, _ := strconv.Atoi(m[1])
		min := 0
		if len(m) >= 3 && m[2] != "" {
			min, _ = strconv.Atoi(m[2])
		}
		return maj*100 + min
	}
	if strings.HasPrefix(lower, "gemma-4") {
		return 200
	}
	if strings.HasPrefix(lower, "gemini-embedding-2") {
		return 200
	}
	if strings.HasPrefix(lower, "gemini-embedding-") {
		return 100
	}
	// Floating aliases (gemini-flash-latest, gemini-pro-latest) sit below
	// explicit versioned releases.
	return 50
}

// SortGeminiModelsNewestFirst sorts Gemini models newest first using:
// 1. Unknown elemental Gemini 4 models (likely brand-new releases) first,
//    then descending ReleaseDate (non-empty dates before undated non-4 models).
// 2. Generation rank descending (Gemini 4 > 3.8 > 3.7 > ... > 2.5 > gemma-4 > aliases).
// 3. Model ID ascending as deterministic tiebreaker.
func SortGeminiModelsNewestFirst(models []ModelInfo) {
	sort.SliceStable(models, func(i, j int) bool {
		return geminiModelNewer(models[i], models[j])
	})
}

func geminiModelNewer(a, b ModelInfo) bool {
	aElemNew := IsGemini4Model(a.ID) && a.ReleaseDate == ""
	bElemNew := IsGemini4Model(b.ID) && b.ReleaseDate == ""
	if aElemNew != bElemNew {
		return aElemNew
	}
	if a.ReleaseDate != b.ReleaseDate {
		if a.ReleaseDate == "" {
			return false
		}
		if b.ReleaseDate == "" {
			return true
		}
		return a.ReleaseDate > b.ReleaseDate
	}
	ra, rb := geminiGenerationRank(a.ID), geminiGenerationRank(b.ID)
	if ra != rb {
		return ra > rb
	}
	return a.ID < b.ID
}

// ListGeminiVendorModels queries the live Gemini API (Developer API v1beta or
// Vertex AI v1beta1 publisher models) and returns all GenAI-capable generation
// and embedding models sorted newest first by release date.
func ListGeminiVendorModels(ctx context.Context, cfg GeminiConfig) ([]ModelInfo, error) {
	client, err := NewGeminiClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	isVertex := client.ClientConfig().Backend == genai.BackendVertexAI

	listCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	listCfg := &genai.ListModelsConfig{
		PageSize: 200,
	}
	// Vertex AI returns HTTP 404 on /v1/publishers/google/models and HTTP 200
	// on /v1beta1/publishers/google/models. Override APIVersion for listing only.
	if isVertex {
		listCfg.HTTPOptions = &genai.HTTPOptions{APIVersion: "v1beta1"}
	}

	page, err := client.Models.List(listCtx, listCfg)
	if err != nil {
		return nil, fmt.Errorf("list gemini models: %w", err)
	}

	type indexedModel struct {
		info ModelInfo
		idx  int
	}
	var raw []indexedModel
	idx := 0
	for {
		for _, m := range page.Items {
			if m == nil {
				continue
			}
			if info, ok := geminiModelFromAPI(m, isVertex); ok {
				raw = append(raw, indexedModel{info: info, idx: idx})
			}
			idx++
		}
		if page.NextPageToken == "" {
			break
		}
		page, err = page.Next(listCtx)
		if err != nil {
			return nil, fmt.Errorf("list gemini models next page: %w", err)
		}
	}

	// Google appends newer models toward the end of the listing. Sort with
	// reverse API index as a tiebreaker before deterministic ID order.
	sort.SliceStable(raw, func(i, j int) bool {
		a, b := raw[i], raw[j]
		aElemNew := IsGemini4Model(a.info.ID) && a.info.ReleaseDate == ""
		bElemNew := IsGemini4Model(b.info.ID) && b.info.ReleaseDate == ""
		if aElemNew != bElemNew {
			return aElemNew
		}
		if a.info.ReleaseDate != b.info.ReleaseDate {
			if a.info.ReleaseDate == "" {
				return false
			}
			if b.info.ReleaseDate == "" {
				return true
			}
			return a.info.ReleaseDate > b.info.ReleaseDate
		}
		ra, rb := geminiGenerationRank(a.info.ID), geminiGenerationRank(b.info.ID)
		if ra != rb {
			return ra > rb
		}
		if a.idx != b.idx {
			return a.idx > b.idx
		}
		return a.info.ID < b.info.ID
	})

	out := make([]ModelInfo, len(raw))
	for i, r := range raw {
		out[i] = r.info
	}
	return out, nil
}

// ListGeminiVendorModelsCached is ListGeminiVendorModels backed by a 24h disk
// cache (see discovery_cache.go) with stale-on-error fallback.
func ListGeminiVendorModelsCached(ctx context.Context, cfg GeminiConfig) ([]ModelInfo, error) {
	return listGeminiModelsThroughCache(ctx, cfg)
}

var geminiExcludedDiscoveryTokens = []string{
	"-tts", "-image", "nano-banana", "lyria", "-live", "transcribe",
	"robotics", "computer-use", "antigravity", "deep-research",
	"decision", "genie", "omni", "shieldgemma", "paligemma",
	"medgemma", "txgemma", "codegemma", "translategemma",
	"functiongemma", "diffusiongemma", "t5gemma",
	"textembedding-gecko", "multimodalembedding", "text-embedding-",
	"text-multilingual-embedding", "embeddinggemma",
	"-info", "-maas", "gemma-2b", "gemma-2-", "gemma-3n", "gemma-3-",
}

// geminiModelFromAPI classifies one genai.Model returned by the Developer API
// or Vertex AI into a 2nb ModelInfo, returning (info, true) for GenAI-capable
// text/multimodal generation models and Gemini embedding models.
func geminiModelFromAPI(m *genai.Model, isVertex bool) (ModelInfo, bool) {
	if m == nil {
		return ModelInfo{}, false
	}
	id := stripGeminiModelPrefix(m.Name)
	lower := strings.ToLower(id)
	if lower == "" || lower == "aqa" || lower == "gemma" || lower == "gemma2" || lower == "gemma3" || lower == "gemma4" {
		return ModelInfo{}, false
	}
	for _, tok := range geminiExcludedDiscoveryTokens {
		if strings.Contains(lower, tok) {
			return ModelInfo{}, false
		}
	}

	isEmbed := false
	isGen := false
	if isVertex {
		// Vertex AI publisherModels listing does not populate SupportedActions.
		if strings.HasPrefix(lower, "gemini-embedding-") {
			isEmbed = true
		} else if IsGemini4Model(lower) ||
			strings.HasPrefix(lower, "gemini-3") ||
			strings.HasPrefix(lower, "gemini-2.5") ||
			strings.HasPrefix(lower, "gemini-flash") ||
			strings.HasPrefix(lower, "gemini-pro") ||
			strings.HasPrefix(lower, "gemma-4-") {
			isGen = true
		}
	} else {
		if slices.Contains(m.SupportedActions, "embedContent") {
			isEmbed = true
		} else if slices.Contains(m.SupportedActions, "generateContent") {
			isGen = true
		}
	}
	if !isEmbed && !isGen {
		return ModelInfo{}, false
	}

	name := strings.TrimSpace(m.DisplayName)
	if name == "" {
		name = formatGeminiDisplayName(id)
	}
	ctxLen := int(m.InputTokenLimit)
	if ctxLen == 0 && isGen && IsGemini4Model(lower) {
		ctxLen = 1048576
	}
	releaseDate := GeminiReleaseDate(id)

	if isEmbed {
		if ctxLen == 0 && strings.HasPrefix(lower, "gemini-embedding-2") {
			ctxLen = 8192
		}
		notes := "discovered from Google Gemini API"
		if strings.Contains(lower, "preview") {
			notes = "preview embedding model discovered from Google Gemini API"
		}
		return ModelInfo{
			ID:                             id,
			Name:                           name,
			Provider:                       "gemini",
			Type:                           "embedding",
			Dimensions:                     DefaultGeminiDimensions,
			ContextLen:                     ctxLen,
			Tier:                           TierUnverified,
			ReleaseDate:                    releaseDate,
			ConfigHint:                     configHint("gemini", "embedding", id),
			RecommendedSimilarityThreshold: 0.60,
			Notes:                          notes,
		}, true
	}

	notes := buildGeminiDiscoveryNotes(lower, int(m.OutputTokenLimit))
	return ModelInfo{
		ID:          id,
		Name:        name,
		Provider:    "gemini",
		Type:        "generation",
		ContextLen:  ctxLen,
		Tier:        TierUnverified,
		ReleaseDate: releaseDate,
		ConfigHint:  configHint("gemini", "generation", id),
		Notes:       notes,
	}, true
}

func buildGeminiDiscoveryNotes(lower string, outputLimit int) string {
	switch lower {
	case "gemini-4-helium":
		return "Developer API alias for gemini-helium (Vertex AI serves gemini-helium); supports minimal/xhigh thinking"
	case "gemini-4-argon":
		return "deprecated 2026-12-15; routes to gemini-4-carbon at Carbon rates (migrate to gemini-4-carbon or gemini-4-neon)"
	}
	if elem, ok := geminiElementName(lower); ok {
		parts := []string{fmt.Sprintf("Gemini 4 elemental model (%s)", elem)}
		if GeminiSupportsMinimal(lower) {
			parts = append(parts, "supports minimal/xhigh thinking")
		} else if GeminiSupportsXHigh(lower) {
			parts = append(parts, "supports xhigh thinking")
		} else {
			parts = append(parts, "low/medium/high thinking")
		}
		if outputLimit > 0 {
			parts = append(parts, fmt.Sprintf("%d max out", outputLimit))
		}
		return strings.Join(parts, "; ")
	}
	if strings.HasPrefix(lower, "gemma-4-") {
		return "open-weights Gemma 4 hosted on Gemini API"
	}
	if strings.HasPrefix(lower, "gemini-3") {
		return "Gemini 3.x generation model discovered from API"
	}
	if strings.HasPrefix(lower, "gemini-2.5") {
		return "legacy Gemini 2.5 model discovered from API"
	}
	return "discovered from Google Gemini API"
}

func formatGeminiDisplayName(id string) string {
	parts := strings.Split(id, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		switch p {
		case "it":
			parts[i] = "IT"
		case "tts":
			parts[i] = "TTS"
		case "er":
			parts[i] = "ER"
		default:
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	title := strings.Join(parts, " ")
	if !strings.HasPrefix(strings.ToLower(title), "google ") {
		return "Google " + title
	}
	return title
}
