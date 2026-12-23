package accounting

import (
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func TestLookupDefaultPriceFamiliesAndNormalization(t *testing.T) {
	cases := []struct {
		name      string
		modelID   string
		bucket    api.BucketKey
		wantID    string
		wantIn    int64
		wantOut   int64
		hasCached bool
		wantCache int64
	}{
		// OpenAI
		{name: "gpt-5.4 exact", modelID: "gpt-5.4", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-5.4", wantIn: 2_500_000, wantOut: 15_000_000, hasCached: true, wantCache: 250_000},
		{name: "gpt-5.2 exact", modelID: "gpt-5.2", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-5.2", wantIn: 1_750_000, wantOut: 14_000_000, hasCached: true, wantCache: 175_000},
		{name: "gpt-5.1 exact", modelID: "gpt-5.1", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-5.1", wantIn: 1_250_000, wantOut: 10_000_000, hasCached: true, wantCache: 125_000},
		{name: "gpt-5 exact", modelID: "gpt-5", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-5", wantIn: 1_250_000, wantOut: 10_000_000, hasCached: true, wantCache: 125_000},
		{name: "gpt-5-mini beats gpt-5", modelID: "protected.gpt-5-mini", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-5-mini", wantIn: 250_000, wantOut: 2_000_000, hasCached: true, wantCache: 25_000},
		{name: "gpt-5-nano beats gpt-5", modelID: "openai/gpt-5-nano-2025-08-07", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-5-nano", wantIn: 50_000, wantOut: 400_000, hasCached: true, wantCache: 5_000},
		{name: "gpt-4.1 with date", modelID: "gpt-4.1-2025-04-14", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-4.1", wantIn: 2_000_000, wantOut: 8_000_000, hasCached: true, wantCache: 500_000},
		{name: "protected gpt-4.1-mini", modelID: "protected.gpt-4.1-mini", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-4.1-mini", wantIn: 400_000, wantOut: 1_600_000, hasCached: true, wantCache: 100_000},
		{name: "gpt-4.1-nano beats gpt-4.1", modelID: "protected.gpt-4.1-nano", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-4.1-nano", wantIn: 100_000, wantOut: 400_000, hasCached: true, wantCache: 25_000},
		{name: "azure gpt-4o with :free", modelID: "azure/gpt-4o:free", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-4o", wantIn: 2_500_000, wantOut: 10_000_000, hasCached: true, wantCache: 1_250_000},
		{name: "gpt-4o-mini beats gpt-4o", modelID: "gpt-4o-mini-2024-07-18", bucket: api.BucketCommercialCloud, wantID: "catalog:gpt-4o-mini", wantIn: 150_000, wantOut: 600_000, hasCached: true, wantCache: 75_000},
		{name: "o4-mini", modelID: "o4-mini-latest", bucket: api.BucketCommercialCloud, wantID: "catalog:o4-mini", wantIn: 1_100_000, wantOut: 4_400_000, hasCached: true, wantCache: 275_000},
		{name: "o3", modelID: "o3-2025-04-16", bucket: api.BucketCommercialCloud, wantID: "catalog:o3", wantIn: 2_000_000, wantOut: 8_000_000, hasCached: true, wantCache: 500_000},
		{name: "o3-mini beats o3", modelID: "o3-mini", bucket: api.BucketCommercialCloud, wantID: "catalog:o3-mini", wantIn: 1_100_000, wantOut: 4_400_000, hasCached: true, wantCache: 550_000},
		{name: "o1 preview", modelID: "o1-preview", bucket: api.BucketCommercialCloud, wantID: "catalog:o1", wantIn: 15_000_000, wantOut: 60_000_000, hasCached: true, wantCache: 7_500_000},
		{name: "o1-mini beats o1", modelID: "o1-mini", bucket: api.BucketCommercialCloud, wantID: "catalog:o1-mini", wantIn: 1_100_000, wantOut: 4_400_000, hasCached: true, wantCache: 550_000},

		// Anthropic (bedrock, dots, dates, version tags)
		{name: "global bedrock claude-opus-4-6", modelID: "global.anthropic.claude-opus-4-6-v1:0", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-opus-4-6", wantIn: 5_000_000, wantOut: 25_000_000, hasCached: true, wantCache: 500_000},
		{name: "claude-opus-4-5 beats 4", modelID: "claude-opus-4.5", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-opus-4-5", wantIn: 5_000_000, wantOut: 25_000_000, hasCached: true, wantCache: 500_000},
		{name: "claude-opus-4-1 beats 4", modelID: "us.anthropic.claude-opus-4-1-20250805-v1:0", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-opus-4-1", wantIn: 15_000_000, wantOut: 75_000_000, hasCached: true, wantCache: 1_500_000},
		{name: "claude-opus-4", modelID: "anthropic/claude-opus-4-20250514", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-opus-4", wantIn: 15_000_000, wantOut: 75_000_000, hasCached: true, wantCache: 1_500_000},
		{name: "claude-sonnet-4-6 dot normalized", modelID: "claude-sonnet-4.6", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-sonnet-4-6", wantIn: 3_000_000, wantOut: 15_000_000, hasCached: true, wantCache: 300_000},
		{name: "protected bedrock claude-sonnet-4-5", modelID: "protected.us.anthropic.claude-sonnet-4-5-20250929-v1:0", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-sonnet-4-5", wantIn: 3_000_000, wantOut: 15_000_000, hasCached: true, wantCache: 300_000},
		{name: "claude-sonnet-4", modelID: "claude-sonnet-4", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-sonnet-4", wantIn: 3_000_000, wantOut: 15_000_000, hasCached: true, wantCache: 300_000},
		{name: "claude-haiku-4-5 underscore", modelID: "claude_haiku_4_5", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-haiku-4-5", wantIn: 1_000_000, wantOut: 5_000_000, hasCached: true, wantCache: 100_000},
		{name: "claude-3-7-sonnet", modelID: "claude-3.7-sonnet-latest", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-3-7-sonnet", wantIn: 3_000_000, wantOut: 15_000_000, hasCached: true, wantCache: 300_000},
		{name: "claude-3-5-sonnet bedrock", modelID: "bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-3-5-sonnet", wantIn: 3_000_000, wantOut: 15_000_000, hasCached: true, wantCache: 300_000},
		{name: "claude-3-5-haiku", modelID: "claude-3.5-haiku-20241022", bucket: api.BucketCommercialCloud, wantID: "catalog:claude-3-5-haiku", wantIn: 800_000, wantOut: 4_000_000, hasCached: true, wantCache: 80_000},

		// Gemini
		{name: "gemini-3-pro", modelID: "google/gemini-3-pro-preview", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-3-pro", wantIn: 2_000_000, wantOut: 12_000_000, hasCached: true, wantCache: 200_000},
		{name: "gemini-3-flash", modelID: "gemini-3-flash", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-3-flash", wantIn: 500_000, wantOut: 3_000_000, hasCached: true, wantCache: 50_000},
		{name: "gemini-2.5-pro", modelID: "gemini-2.5-pro-preview-05-06", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-2.5-pro", wantIn: 1_250_000, wantOut: 10_000_000, hasCached: true, wantCache: 125_000},
		{name: "gemini-2.5-flash-lite beats flash", modelID: "protected.gemini-2.5-flash-lite", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-2.5-flash-lite", wantIn: 100_000, wantOut: 400_000, hasCached: true, wantCache: 10_000},
		{name: "gemini-2.5-flash", modelID: "gemini-2.5-flash", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-2.5-flash", wantIn: 300_000, wantOut: 2_500_000, hasCached: true, wantCache: 30_000},
		{name: "gemini-2.0-flash-lite beats flash", modelID: "gemini-2.0-flash-lite", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-2.0-flash-lite", wantIn: 75_000, wantOut: 300_000},
		{name: "gemini-1.5-pro", modelID: "gemini-1.5-pro-latest", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-1.5-pro", wantIn: 1_250_000, wantOut: 5_000_000, hasCached: true, wantCache: 312_500},
		{name: "gemini-1.5-flash", modelID: "gemini-1.5-flash", bucket: api.BucketCommercialCloud, wantID: "catalog:gemini-1.5-flash", wantIn: 75_000, wantOut: 300_000, hasCached: true, wantCache: 18_750},

		// Open-weights / TAMUS hosted
		{name: "tamus meta-llama 3.3 70b", modelID: "  tamus.meta-llama/Llama-3.3-70B-Instruct  ", bucket: api.BucketTAMUSHosted, wantID: "catalog:llama-3.3-70b", wantIn: 590_000, wantOut: 790_000},
		{name: "us.meta llama 4 maverick", modelID: "us.meta.llama-4-maverick-17b-128e-instruct-v1:0", bucket: api.BucketTAMUSHosted, wantID: "catalog:llama-4-maverick", wantIn: 200_000, wantOut: 600_000},
		{name: "deepseek-r1", modelID: "tamu.deepseek-r1", bucket: api.BucketTAMUSHosted, wantID: "catalog:deepseek-r1", wantIn: 550_000, wantOut: 2_190_000, hasCached: true, wantCache: 140_000},
		{name: "qwen2.5-coder-32b", modelID: "qwen2.5-coder-32b-instruct", bucket: api.BucketTAMUSHosted, wantID: "catalog:qwen2.5-coder-32b", wantIn: 200_000, wantOut: 200_000},
		{name: "mistral-large", modelID: "mistral-large-2411", bucket: api.BucketCommercialCloud, wantID: "catalog:mistral-large", wantIn: 2_000_000, wantOut: 6_000_000},
		{name: "gpt-oss-120b", modelID: "protected.gpt-oss-120b", bucket: api.BucketTAMUSHosted, wantID: "catalog:gpt-oss-120b", wantIn: 150_000, wantOut: 600_000},
		{name: "gpt-oss-20b", modelID: "gpt-oss-20b", bucket: api.BucketTAMUSHosted, wantID: "catalog:gpt-oss-20b", wantIn: 50_000, wantOut: 200_000},
	}

	wantTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := LookupDefaultPrice(tc.modelID, tc.bucket)
			if p == nil {
				t.Fatalf("LookupDefaultPrice(%q) = nil, want %s", tc.modelID, tc.wantID)
			}
			if p.ID != tc.wantID {
				t.Errorf("ID = %q, want %q", p.ID, tc.wantID)
			}
			if p.BucketKey != tc.bucket {
				t.Errorf("BucketKey = %q, want %q", p.BucketKey, tc.bucket)
			}
			if p.InputMicroUSDPerMTok != tc.wantIn || p.OutputMicroUSDPerMTok != tc.wantOut {
				t.Errorf("rates = %d/%d, want %d/%d", p.InputMicroUSDPerMTok, p.OutputMicroUSDPerMTok, tc.wantIn, tc.wantOut)
			}
			if tc.hasCached {
				if p.CachedInputMicroUSDPerMTok == nil || *p.CachedInputMicroUSDPerMTok != tc.wantCache {
					t.Errorf("cached = %v, want %d", p.CachedInputMicroUSDPerMTok, tc.wantCache)
				}
			}
			if p.SourceLabel != DefaultPriceSourceLabel {
				t.Errorf("SourceLabel = %q, want %q", p.SourceLabel, DefaultPriceSourceLabel)
			}
			if !p.EffectiveFrom.Equal(wantTime) {
				t.Errorf("EffectiveFrom = %s, want %s", p.EffectiveFrom, wantTime)
			}
		})
	}
}

func TestLookupDefaultPriceUnknownReturnsNil(t *testing.T) {
	for _, id := range []string{
		"",
		"   ",
		"mock-commercial",
		"mock-hosted",
		"unknown-model",
		"m",
		"custom-foo",
		"unpriced",
		"protected.unpriced-model",
		"o100",
		"gpt-99",
		"protected.gpt-5.5-mini",
		"gpt-5.4-mini",
		"claude-opus-4-8",
		"claude-unknown",
		"my-llama-clone",
	} {
		if p := LookupDefaultPrice(id, api.BucketCommercialCloud); p != nil {
			t.Errorf("LookupDefaultPrice(%q) = %+v, want nil", id, p)
		}
	}
}

func TestLookupDefaultPriceReturnsDetachedCopy(t *testing.T) {
	p1 := LookupDefaultPrice("gpt-4.1", api.BucketCommercialCloud)
	if p1 == nil || p1.CachedInputMicroUSDPerMTok == nil {
		t.Fatal("expected gpt-4.1 with cached rate")
	}
	p1.InputMicroUSDPerMTok = 999
	*p1.CachedInputMicroUSDPerMTok = 999

	p2 := LookupDefaultPrice("gpt-4.1", api.BucketCommercialCloud)
	if p2.InputMicroUSDPerMTok != 2_000_000 || *p2.CachedInputMicroUSDPerMTok != 500_000 {
		t.Fatalf("catalog mutated through returned pointer: %+v", p2)
	}
}

func TestDefaultModelPricesCompleteAndDetached(t *testing.T) {
	prices := DefaultModelPrices()
	if len(prices) < 50 {
		t.Fatalf("expected at least 50 built-in models, got %d", len(prices))
	}
	for _, p := range prices {
		if p.ModelID == "" || p.InputMicroUSDPerMTok <= 0 || p.OutputMicroUSDPerMTok <= 0 {
			t.Errorf("invalid catalog entry: %+v", p)
		}
		if p.SourceLabel != DefaultPriceSourceLabel {
			t.Errorf("entry %s has unexpected SourceLabel %q", p.ModelID, p.SourceLabel)
		}
	}
	prices[0].InputMicroUSDPerMTok = 1
	if DefaultModelPrices()[0].InputMicroUSDPerMTok == 1 {
		t.Fatal("DefaultModelPrices did not return a detached slice")
	}
}

func TestMergeEffectivePricesUserOverridesCatalog(t *testing.T) {
	user := []api.ModelPrice{
		{
			ID:                    "price_1",
			ModelID:               "protected.gpt-4.1",
			BucketKey:             api.BucketCommercialCloud,
			InputMicroUSDPerMTok:  9_000_000,
			OutputMicroUSDPerMTok: 19_000_000,
			SourceLabel:           "manual override",
		},
		{
			ID:                    "price_2",
			ModelID:               "claude-sonnet-4-5",
			BucketKey:             api.BucketUnknown,
			InputMicroUSDPerMTok:  1_000_000,
			OutputMicroUSDPerMTok: 2_000_000,
			SourceLabel:           "wildcard override",
		},
	}
	discovered := []api.ModelInfo{
		{ID: "protected.gpt-4.1", BucketKey: api.BucketCommercialCloud},
		{ID: "protected.gpt-4.1-mini", BucketKey: api.BucketCommercialCloud},
		{ID: "protected.gpt-4.1-mini", BucketKey: api.BucketCommercialCloud}, // duplicate
		{ID: "claude-sonnet-4-5", BucketKey: api.BucketCommercialCloud},      // overridden by wildcard
		{ID: "mock-commercial", BucketKey: api.BucketCommercialCloud},        // unknown -> omitted
		{ID: "llama-3.3-70b", BucketKey: api.BucketTAMUSHosted},
	}

	merged := MergeEffectivePrices(user, discovered)
	if len(merged) != 4 {
		t.Fatalf("got %d prices, want 4: %+v", len(merged), merged)
	}
	if merged[0].ID != "price_1" || merged[1].ID != "price_2" {
		t.Fatalf("expected user prices first, got %+v", merged[:2])
	}
	if merged[2].ModelID != "llama-3.3-70b" || merged[2].SourceLabel != DefaultPriceSourceLabel {
		t.Fatalf("unexpected merged[2]: %+v", merged[2])
	}
	if merged[3].ModelID != "protected.gpt-4.1-mini" || merged[3].SourceLabel != DefaultPriceSourceLabel {
		t.Fatalf("unexpected merged[3]: %+v", merged[3])
	}
}
