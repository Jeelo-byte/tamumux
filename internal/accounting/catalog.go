package accounting

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

// DefaultPriceSourceLabel clearly identifies built-in reference rates as
// estimated public list prices rather than official billed or user-entered rates.
const DefaultPriceSourceLabel = "built-in reference rate (estimated)"

var (
	defaultPriceEffectiveFrom = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	catalogPrefixes = []string{
		"protected.",
		"tamus.",
		"tamu.",
		"global.anthropic.",
		"us.anthropic.",
		"us.meta.",
		"us.amazon.",
		"anthropic.",
		"amazon.",
		"meta.",
		"openai/",
		"anthropic/",
		"google/",
		"meta-llama/",
		"meta/",
		"azure/",
		"bedrock/",
	}

	trailingVersionTag  = regexp.MustCompile(`-v\d+:\d+$`)
	trailingISODate     = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)
	trailingCompactDate = regexp.MustCompile(`-\d{8}$`)
)

type catalogEntry struct {
	key       string
	normKey   string
	bucketKey api.BucketKey
	in        int64
	out       int64
	cached    *int64
	reasoning *int64
}

func microPtr(v int64) *int64 { return &v }

// defaultCatalog holds public API reference list prices in integer microdollars
// per 1M tokens ($1.00 = 1_000_000 microUSD). Entries are sorted longest-normKey-first
// in init() so more specific variants (e.g. gpt-4.1-mini, gpt-4.1-nano) always
// match before shorter base names (e.g. gpt-4.1).
var defaultCatalog = func() []catalogEntry {
	entries := []catalogEntry{
		// OpenAI
		{key: "gpt-5.4", bucketKey: api.BucketCommercialCloud, in: 2_500_000, out: 15_000_000, cached: microPtr(250_000)},
		{key: "gpt-5.2", bucketKey: api.BucketCommercialCloud, in: 1_750_000, out: 14_000_000, cached: microPtr(175_000)},
		{key: "gpt-5.1", bucketKey: api.BucketCommercialCloud, in: 1_250_000, out: 10_000_000, cached: microPtr(125_000)},
		{key: "gpt-5", bucketKey: api.BucketCommercialCloud, in: 1_250_000, out: 10_000_000, cached: microPtr(125_000)},
		{key: "gpt-5-mini", bucketKey: api.BucketCommercialCloud, in: 250_000, out: 2_000_000, cached: microPtr(25_000)},
		{key: "gpt-5-nano", bucketKey: api.BucketCommercialCloud, in: 50_000, out: 400_000, cached: microPtr(5_000)},
		{key: "gpt-4.1", bucketKey: api.BucketCommercialCloud, in: 2_000_000, out: 8_000_000, cached: microPtr(500_000)},
		{key: "gpt-4.1-mini", bucketKey: api.BucketCommercialCloud, in: 400_000, out: 1_600_000, cached: microPtr(100_000)},
		{key: "gpt-4.1-nano", bucketKey: api.BucketCommercialCloud, in: 100_000, out: 400_000, cached: microPtr(25_000)},
		{key: "gpt-4o", bucketKey: api.BucketCommercialCloud, in: 2_500_000, out: 10_000_000, cached: microPtr(1_250_000)},
		{key: "gpt-4o-mini", bucketKey: api.BucketCommercialCloud, in: 150_000, out: 600_000, cached: microPtr(75_000)},
		{key: "o4-mini", bucketKey: api.BucketCommercialCloud, in: 1_100_000, out: 4_400_000, cached: microPtr(275_000)},
		{key: "o3", bucketKey: api.BucketCommercialCloud, in: 2_000_000, out: 8_000_000, cached: microPtr(500_000)},
		{key: "o3-mini", bucketKey: api.BucketCommercialCloud, in: 1_100_000, out: 4_400_000, cached: microPtr(550_000)},
		{key: "o1", bucketKey: api.BucketCommercialCloud, in: 15_000_000, out: 60_000_000, cached: microPtr(7_500_000)},
		{key: "o1-mini", bucketKey: api.BucketCommercialCloud, in: 1_100_000, out: 4_400_000, cached: microPtr(550_000)},

		// Anthropic
		{key: "claude-opus-4-6", bucketKey: api.BucketCommercialCloud, in: 5_000_000, out: 25_000_000, cached: microPtr(500_000)},
		{key: "claude-opus-4-5", bucketKey: api.BucketCommercialCloud, in: 5_000_000, out: 25_000_000, cached: microPtr(500_000)},
		{key: "claude-opus-4-1", bucketKey: api.BucketCommercialCloud, in: 15_000_000, out: 75_000_000, cached: microPtr(1_500_000)},
		{key: "claude-opus-4", bucketKey: api.BucketCommercialCloud, in: 15_000_000, out: 75_000_000, cached: microPtr(1_500_000)},
		{key: "claude-sonnet-4-6", bucketKey: api.BucketCommercialCloud, in: 3_000_000, out: 15_000_000, cached: microPtr(300_000)},
		{key: "claude-sonnet-4-5", bucketKey: api.BucketCommercialCloud, in: 3_000_000, out: 15_000_000, cached: microPtr(300_000)},
		{key: "claude-sonnet-4", bucketKey: api.BucketCommercialCloud, in: 3_000_000, out: 15_000_000, cached: microPtr(300_000)},
		{key: "claude-haiku-4-5", bucketKey: api.BucketCommercialCloud, in: 1_000_000, out: 5_000_000, cached: microPtr(100_000)},
		{key: "claude-3-7-sonnet", bucketKey: api.BucketCommercialCloud, in: 3_000_000, out: 15_000_000, cached: microPtr(300_000)},
		{key: "claude-3-5-sonnet", bucketKey: api.BucketCommercialCloud, in: 3_000_000, out: 15_000_000, cached: microPtr(300_000)},
		{key: "claude-3-5-haiku", bucketKey: api.BucketCommercialCloud, in: 800_000, out: 4_000_000, cached: microPtr(80_000)},

		// Google Gemini
		{key: "gemini-3-pro", bucketKey: api.BucketCommercialCloud, in: 2_000_000, out: 12_000_000, cached: microPtr(200_000)},
		{key: "gemini-3-flash", bucketKey: api.BucketCommercialCloud, in: 500_000, out: 3_000_000, cached: microPtr(50_000)},
		{key: "gemini-2.5-pro", bucketKey: api.BucketCommercialCloud, in: 1_250_000, out: 10_000_000, cached: microPtr(125_000)},
		{key: "gemini-2.5-flash", bucketKey: api.BucketCommercialCloud, in: 300_000, out: 2_500_000, cached: microPtr(30_000)},
		{key: "gemini-2.5-flash-lite", bucketKey: api.BucketCommercialCloud, in: 100_000, out: 400_000, cached: microPtr(10_000)},
		{key: "gemini-2.0-flash", bucketKey: api.BucketCommercialCloud, in: 100_000, out: 400_000, cached: microPtr(25_000)},
		{key: "gemini-2.0-flash-lite", bucketKey: api.BucketCommercialCloud, in: 75_000, out: 300_000},
		{key: "gemini-1.5-pro", bucketKey: api.BucketCommercialCloud, in: 1_250_000, out: 5_000_000, cached: microPtr(312_500)},
		{key: "gemini-1.5-flash", bucketKey: api.BucketCommercialCloud, in: 75_000, out: 300_000, cached: microPtr(18_750)},

		// Open-weights / TAMUS hosted / commercial open models
		{key: "llama-3.3-70b", bucketKey: api.BucketTAMUSHosted, in: 590_000, out: 790_000},
		{key: "llama-3.1-405b", bucketKey: api.BucketTAMUSHosted, in: 3_000_000, out: 3_000_000},
		{key: "llama-3.1-70b", bucketKey: api.BucketTAMUSHosted, in: 590_000, out: 790_000},
		{key: "llama-3.1-8b", bucketKey: api.BucketTAMUSHosted, in: 50_000, out: 80_000},
		{key: "llama-4-maverick", bucketKey: api.BucketTAMUSHosted, in: 200_000, out: 600_000},
		{key: "llama-4-scout", bucketKey: api.BucketTAMUSHosted, in: 110_000, out: 340_000},
		{key: "deepseek-r1", bucketKey: api.BucketTAMUSHosted, in: 550_000, out: 2_190_000, cached: microPtr(140_000)},
		{key: "deepseek-v3", bucketKey: api.BucketTAMUSHosted, in: 270_000, out: 1_100_000, cached: microPtr(70_000)},
		{key: "deepseek-chat", bucketKey: api.BucketTAMUSHosted, in: 270_000, out: 1_100_000, cached: microPtr(70_000)},
		{key: "deepseek-reasoner", bucketKey: api.BucketTAMUSHosted, in: 550_000, out: 2_190_000, cached: microPtr(140_000)},
		{key: "qwen3-235b", bucketKey: api.BucketTAMUSHosted, in: 200_000, out: 880_000},
		{key: "qwen3-32b", bucketKey: api.BucketTAMUSHosted, in: 100_000, out: 300_000},
		{key: "qwen2.5-72b", bucketKey: api.BucketTAMUSHosted, in: 350_000, out: 400_000},
		{key: "qwen2.5-coder-32b", bucketKey: api.BucketTAMUSHosted, in: 200_000, out: 200_000},
		{key: "mistral-large", bucketKey: api.BucketCommercialCloud, in: 2_000_000, out: 6_000_000},
		{key: "mistral-small", bucketKey: api.BucketTAMUSHosted, in: 100_000, out: 300_000},
		{key: "codestral", bucketKey: api.BucketTAMUSHosted, in: 300_000, out: 900_000},
		{key: "gpt-oss-120b", bucketKey: api.BucketTAMUSHosted, in: 150_000, out: 600_000},
		{key: "gpt-oss-20b", bucketKey: api.BucketTAMUSHosted, in: 50_000, out: 200_000},
	}
	for i := range entries {
		entries[i].normKey = normalizeSeparators(entries[i].key)
	}
	slices.SortFunc(entries, func(a, b catalogEntry) int {
		if len(a.normKey) != len(b.normKey) {
			if len(a.normKey) > len(b.normKey) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.normKey, b.normKey)
	})
	return entries
}()

func normalizeSeparators(s string) string {
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, ".", "-")
	return s
}

// normalizeModelID strips whitespace, lowercases, removes known TAMU/cloud/Bedrock/Azure
// prefixes and trailing date/version/tag suffixes, and normalizes separators.
func normalizeModelID(modelID string) string {
	s := strings.ToLower(strings.TrimSpace(modelID))
	if s == "" {
		return ""
	}
	for {
		changed := false
		for _, p := range catalogPrefixes {
			if strings.HasPrefix(s, p) {
				s = strings.TrimPrefix(s, p)
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for {
		prev := s
		s = strings.TrimSuffix(s, ":free")
		s = trailingVersionTag.ReplaceAllString(s, "")
		s = strings.TrimSuffix(s, "-preview")
		s = strings.TrimSuffix(s, "-latest")
		s = trailingISODate.ReplaceAllString(s, "")
		s = trailingCompactDate.ReplaceAllString(s, "")
		if s == prev {
			break
		}
	}
	return normalizeSeparators(s)
}

func (e catalogEntry) toModelPrice(modelID string, bucketKey api.BucketKey) api.ModelPrice {
	p := api.ModelPrice{
		ID:                    "catalog:" + e.key,
		ModelID:               modelID,
		BucketKey:             bucketKey,
		EffectiveFrom:         defaultPriceEffectiveFrom,
		InputMicroUSDPerMTok:  e.in,
		OutputMicroUSDPerMTok: e.out,
		SourceLabel:           DefaultPriceSourceLabel,
		UpdatedAt:             defaultPriceEffectiveFrom,
	}
	if e.cached != nil {
		v := *e.cached
		p.CachedInputMicroUSDPerMTok = &v
	}
	if e.reasoning != nil {
		v := *e.reasoning
		p.ReasoningMicroUSDPerMTok = &v
	}
	return p
}

// LookupDefaultPrice returns an estimated built-in reference price for modelID,
// or nil when the model is unknown/synthetic so callers preserve CostUnknown.
func LookupDefaultPrice(modelID string, bucketKey api.BucketKey) *api.ModelPrice {
	trimmed := strings.TrimSpace(modelID)
	norm := normalizeModelID(trimmed)
	if norm == "" {
		return nil
	}
	for _, e := range defaultCatalog {
		// Dates and provider tags have already been stripped. An extra
		// version or tier in these families can have a different price
		// (e.g. gpt-5.5-mini must not inherit gpt-5's rate).
		exactOnly := strings.HasPrefix(e.key, "gpt-5") || strings.HasPrefix(e.key, "claude-")
		if norm == e.normKey || (!exactOnly && strings.HasPrefix(norm, e.normKey+"-")) {
			p := e.toModelPrice(trimmed, bucketKey)
			return &p
		}
	}
	return nil
}

// DefaultModelPrices returns a detached copy of all built-in reference prices.
func DefaultModelPrices() []api.ModelPrice {
	out := make([]api.ModelPrice, len(defaultCatalog))
	for i, e := range defaultCatalog {
		out[i] = e.toModelPrice(e.key, e.bucketKey)
	}
	slices.SortFunc(out, func(a, b api.ModelPrice) int {
		if c := strings.Compare(a.ModelID, b.ModelID); c != 0 {
			return c
		}
		return strings.Compare(string(a.BucketKey), string(b.BucketKey))
	})
	return out
}

// MergeEffectivePrices merges user-saved prices (taking precedence) with built-in
// reference prices for discovered models. A user price with an empty or unknown
// bucket key overrides built-in rates for that model across all buckets, matching
// store.FindEffectivePriceForBucket semantics.
func MergeEffectivePrices(userPrices []api.ModelPrice, discovered []api.ModelInfo) []api.ModelPrice {
	out := make([]api.ModelPrice, 0, len(userPrices)+len(discovered))
	type key struct {
		modelID string
		bucket  api.BucketKey
	}
	userExact := make(map[key]bool, len(userPrices))
	userWildcard := make(map[string]bool, len(userPrices))
	for _, p := range userPrices {
		out = append(out, p)
		userExact[key{p.ModelID, p.BucketKey}] = true
		if p.BucketKey == "" || p.BucketKey == api.BucketUnknown {
			userWildcard[p.ModelID] = true
		}
	}

	seenDefault := make(map[key]bool, len(discovered))
	defaults := make([]api.ModelPrice, 0, len(discovered))
	for _, m := range discovered {
		k := key{m.ID, m.BucketKey}
		if userExact[k] || userWildcard[m.ID] || seenDefault[k] {
			continue
		}
		if p := LookupDefaultPrice(m.ID, m.BucketKey); p != nil {
			seenDefault[k] = true
			defaults = append(defaults, *p)
		}
	}
	slices.SortFunc(defaults, func(a, b api.ModelPrice) int {
		if c := strings.Compare(a.ModelID, b.ModelID); c != 0 {
			return c
		}
		return strings.Compare(string(a.BucketKey), string(b.BucketKey))
	})
	return append(out, defaults...)
}
