package accounting

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		"gpt-6.9-mega",
		"claude-opus-9-9",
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
		if p.ModelID == "" || p.InputMicroUSDPerMTok <= 0 || p.OutputMicroUSDPerMTok < 0 {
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

func TestSitePricingJSONMatchesEmbeddedCatalog(t *testing.T) {
	siteBytes, err := os.ReadFile(filepath.Join("..", "..", "site", "pricing.json"))
	if err != nil {
		t.Fatalf("read site/pricing.json: %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(embeddedPricingJSON), bytes.TrimSpace(siteBytes)) {
		t.Fatal("site/pricing.json and internal/accounting/pricing.json diverged; keep them identical")
	}
}

func TestLiveTAMUModelCatalogCoverage(t *testing.T) {
	cases := []struct {
		modelID   string
		wantID    string
		wantIn    int64
		wantOut   int64
		wantCache *int64
	}{
		{"claude-sonnet-5-5", "catalog:claude-sonnet-5-5", 2_000_000, 10_000_000, ptr(int64(100_000))},
		{"claude-haiku-5-5", "catalog:claude-haiku-5-5", 100_000, 500_000, ptr(int64(10_000))},
		{"claude-opus-5-5", "catalog:claude-opus-5-5", 4_000_000, 20_000_000, ptr(int64(200_000))},
		{"gpt-5.4-mini", "catalog:gpt-5.4-mini", 750_000, 4_500_000, ptr(int64(75_000))},
		{"gpt-5.4-nano", "catalog:gpt-5.4-nano", 200_000, 1_250_000, ptr(int64(20_000))},
		{"gpt-5.5", "catalog:gpt-5.5", 5_000_000, 30_000_000, ptr(int64(500_000))},
		{"gpt-6.2-sol", "catalog:gpt-6.2-sol", 2_000_000, 10_000_000, ptr(int64(100_000))},
		{"gpt-6.3-astra", "catalog:gpt-6.3-astra", 8_000_000, 40_000_000, ptr(int64(400_000))},
		{"gemini-3.5-flash", "catalog:gemini-3.5-flash", 1_500_000, 9_000_000, ptr(int64(150_000))},
		{"gemini-3.8-flash", "catalog:gemini-3.8-flash", 750_000, 3_750_000, ptr(int64(75_000))},
		{"gemini-4-neon", "catalog:gemini-4-neon", 3_000_000, 15_000_000, ptr(int64(150_000))},
		{"gemini-4-carbon", "catalog:gemini-4-carbon", 4_000_000, 20_000_000, ptr(int64(200_000))},
		{"gemini-4-hydrogen", "catalog:gemini-4-hydrogen", 1_500_000, 7_500_000, ptr(int64(75_000))},
		{"google/gemma-4-31B-it", "catalog:gemma-4-31b-it", 140_000, 400_000, ptr(int64(50_000))},
		{"meta-models/Muse-Glimmer-30B", "catalog:muse-glimmer-30b", 350_000, 1_500_000, ptr(int64(40_000))},
		{"mistralai/Mistral-Medium-3.5-128B", "catalog:mistral-medium-3.5-128b", 1_500_000, 7_500_000, nil},
		{"nvidia/NVIDIA-Nemotron-3-Super-120B-A12B", "catalog:nvidia-nemotron-3-super-120b-a12b", 75_000, 400_000, nil},
		{"poolside/Laguna-S-2.1", "catalog:laguna-s-2.1", 100_000, 200_000, ptr(int64(10_000))},
		{"text-embedding-3-small", "catalog:text-embedding-3-small", 20_000, 0, nil},
	}
	for _, tc := range cases {
		p := LookupDefaultPrice(tc.modelID, api.BucketCommercialCloud)
		if p == nil {
			t.Fatalf("LookupDefaultPrice(%q) = nil", tc.modelID)
		}
		if p.ID != tc.wantID || p.InputMicroUSDPerMTok != tc.wantIn || p.OutputMicroUSDPerMTok != tc.wantOut {
			t.Errorf("%s: got %+v, want %s %d/%d", tc.modelID, p, tc.wantID, tc.wantIn, tc.wantOut)
		}
		if tc.wantCache != nil && (p.CachedInputMicroUSDPerMTok == nil || *p.CachedInputMicroUSDPerMTok != *tc.wantCache) {
			t.Errorf("%s: cached=%v want %d", tc.modelID, p.CachedInputMicroUSDPerMTok, *tc.wantCache)
		}
	}
	// Models with no verified public price remain unknown (nil).
	for _, unknown := range []string{"ornith-ai/Ornith-1.5-397B", "google/embeddinggemma-300m"} {
		if p := LookupDefaultPrice(unknown, api.BucketTAMUSHosted); p != nil {
			t.Errorf("expected %q to remain unknown, got %+v", unknown, p)
		}
	}
}

func TestFetchRemoteCatalogAndThreeTierPrecedence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"schema_version":1,"updated_at":"2026-12-24T12:00:00Z","source":"test","models":[{"key":"claude-sonnet-5-5","bucket_key":"commercial_cloud","input_microusd_per_mtok":1800000,"output_microusd_per_mtok":9000000,"cached_input_microusd_per_mtok":90000}]}`))
	}))
	defer srv.Close()

	doc, etag, err := FetchRemoteCatalog(t.Context(), srv.Client(), srv.URL, "")
	if err != nil || etag != `"v1"` || len(doc.Models) != 1 {
		t.Fatalf("FetchRemoteCatalog: doc=%+v etag=%q err=%v", doc, etag, err)
	}
	if _, _, err := FetchRemoteCatalog(t.Context(), srv.Client(), srv.URL, etag); err != ErrCatalogNotModified {
		t.Fatalf("expected ErrCatalogNotModified, got %v", err)
	}

	synced := CatalogPrices(doc, OnlineCatalogPriceSourceLabel, time.Now().UTC())
	user := []api.ModelPrice{{ID: "price_u", ModelID: "gpt-5.4-mini", BucketKey: api.BucketCommercialCloud, InputMicroUSDPerMTok: 999_000, OutputMicroUSDPerMTok: 1_999_000, SourceLabel: "manual"}}
	discovered := []api.ModelInfo{
		{ID: "gpt-5.4-mini", BucketKey: api.BucketCommercialCloud},
		{ID: "claude-sonnet-5-5", BucketKey: api.BucketCommercialCloud},
		{ID: "gpt-4.1", BucketKey: api.BucketCommercialCloud},
	}
	merged := MergeEffectivePricesWithCatalog(user, synced, discovered)
	if len(merged) != 3 {
		t.Fatalf("merged=%+v", merged)
	}
	byModel := map[string]api.ModelPrice{}
	for _, p := range merged {
		byModel[p.ModelID] = p
	}
	if byModel["gpt-5.4-mini"].InputMicroUSDPerMTok != 999_000 {
		t.Fatalf("user override lost: %+v", byModel["gpt-5.4-mini"])
	}
	if byModel["claude-sonnet-5-5"].InputMicroUSDPerMTok != 1_800_000 || byModel["claude-sonnet-5-5"].SourceLabel != OnlineCatalogPriceSourceLabel {
		t.Fatalf("online catalog lost: %+v", byModel["claude-sonnet-5-5"])
	}
	if byModel["gpt-4.1"].InputMicroUSDPerMTok != 2_000_000 || byModel["gpt-4.1"].SourceLabel != DefaultPriceSourceLabel {
		t.Fatalf("embedded fallback lost: %+v", byModel["gpt-4.1"])
	}

	// Non-loopback HTTP must be rejected.
	if _, _, err := FetchRemoteCatalog(t.Context(), srv.Client(), "http://example.com/pricing.json", ""); err == nil {
		t.Fatal("expected non-loopback HTTP catalog URL to be rejected")
	}

	// Redirect to non-loopback HTTP must be rejected even with a custom client.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/pricing.json", http.StatusFound)
	}))
	defer redir.Close()
	if _, _, err := FetchRemoteCatalog(t.Context(), redir.Client(), redir.URL, ""); err == nil {
		t.Fatal("expected insecure redirect to be rejected")
	}

	// Prefixed keys in a synced catalog must still honor exactMatchOnly for gpt-5/claude-.
	prefixedSynced := []api.ModelPrice{{ModelID: "openai/gpt-5", BucketKey: api.BucketCommercialCloud, InputMicroUSDPerMTok: 1_250_000, OutputMicroUSDPerMTok: 10_000_000}}
	if p := LookupPriceInCatalog(prefixedSynced, "gpt-5.5-mini", api.BucketCommercialCloud); p != nil {
		t.Fatalf("expected prefixed synced gpt-5 not to match gpt-5.5-mini, got %+v", p)
	}
}

func TestClassifyModelBucketHostedAndCommercial(t *testing.T) {
	hosted := []string{
		"meta-models/Muse-Glimmer-30B",
		"mistralai/Mistral-Medium-3.5-128B",
		"nvidia/NVIDIA-Nemotron-3-Super-120B-A12B",
		"ornith-ai/Ornith-1.5-397B",
		"poolside/Laguna-S-2.1",
		"TAMU: Study Mode",
		"google/gemma-4-31B-it",
		"google/embeddinggemma-300m",
		"llama-3.3-70b",
		"deepseek-r1",
		"qwen3-32b",
		"gpt-oss-120b",
	}
	for _, id := range hosted {
		if got := ClassifyModelBucket(id, nil, nil); got != api.BucketTAMUSHosted {
			t.Errorf("ClassifyModelBucket(%q) = %q, want %q", id, got, api.BucketTAMUSHosted)
		}
	}

	commercial := []string{
		"claude-opus-5-5",
		"protected.claude-opus-5-5",
		"anthropic.claude-opus-5-5",
		"claude-sonnet-5-5",
		"gpt-5.5",
		"protected.gpt-5.4-mini",
		"gpt-6.3-astra",
		"o3",
		"o3-mini",
		"gemini-4-neon",
		"gpt-image-2",
		"text-embedding-3-small",
	}
	for _, id := range commercial {
		if got := ClassifyModelBucket(id, nil, nil); got != api.BucketCommercialCloud {
			t.Errorf("ClassifyModelBucket(%q) = %q, want %q", id, got, api.BucketCommercialCloud)
		}
	}

	for _, id := range []string{"", "   ", "custom-internal-model"} {
		if got := ClassifyModelBucket(id, nil, nil); got != api.BucketUnknown {
			t.Errorf("ClassifyModelBucket(%q) = %q, want %q", id, got, api.BucketUnknown)
		}
	}

	// Unpriced hosted models stay unknown for cost lookup but still classify.
	for _, unknown := range []string{"ornith-ai/Ornith-1.5-397B", "google/embeddinggemma-300m"} {
		if p := LookupDefaultPrice(unknown, api.BucketTAMUSHosted); p != nil {
			t.Errorf("LookupDefaultPrice(%q) = %+v, want nil", unknown, p)
		}
		if got := ClassifyModelBucket(unknown, nil, nil); got != api.BucketTAMUSHosted {
			t.Errorf("ClassifyModelBucket(%q) = %q, want %q", unknown, got, api.BucketTAMUSHosted)
		}
	}
}

func TestClassifyModelBucketPrecedence(t *testing.T) {
	user := []api.ModelPrice{{
		ModelID:   "claude-opus-5-5",
		BucketKey: api.BucketTAMUSHosted,
	}}
	synced := []api.ModelPrice{{
		ModelID:   "claude-opus-5-5",
		BucketKey: api.BucketCommercialCloud,
	}}
	if got := ClassifyModelBucket("claude-opus-5-5", user, synced); got != api.BucketTAMUSHosted {
		t.Fatalf("user override = %q, want %q", got, api.BucketTAMUSHosted)
	}

	if got := ClassifyModelBucket("CLAUDE-OPUS-5-5", user, synced); got != api.BucketTAMUSHosted {
		t.Fatalf("case-insensitive user override = %q, want %q", got, api.BucketTAMUSHosted)
	}

	normalizedUser := []api.ModelPrice{{
		ModelID:   "openai/gpt-5.5",
		BucketKey: api.BucketTAMUSHosted,
	}}
	if got := ClassifyModelBucket("gpt-5.5", normalizedUser, nil); got != api.BucketTAMUSHosted {
		t.Fatalf("normalized user override = %q, want %q", got, api.BucketTAMUSHosted)
	}

	unknownUser := []api.ModelPrice{{
		ModelID:   "claude-opus-5-5",
		BucketKey: api.BucketUnknown,
	}}
	if got := ClassifyModelBucket("claude-opus-5-5", unknownUser, synced); got != api.BucketCommercialCloud {
		t.Fatalf("unknown user bucket should fall through to synced, got %q", got)
	}

	syncedHosted := []api.ModelPrice{{
		ModelID:   "claude-opus-5-5",
		BucketKey: api.BucketTAMUSHosted,
	}}
	if got := ClassifyModelBucket("claude-opus-5-5", nil, syncedHosted); got != api.BucketTAMUSHosted {
		t.Fatalf("synced catalog = %q, want %q", got, api.BucketTAMUSHosted)
	}

	if p := LookupPriceInCatalog(syncedHosted, "claude-opus-5-5", ""); p == nil || p.BucketKey != api.BucketTAMUSHosted {
		t.Fatalf("LookupPriceInCatalog with empty bucket must preserve catalog BucketKey, got %+v", p)
	}

	if got := ClassifyModelBucket("claude-opus-5-5", nil, nil); got != api.BucketCommercialCloud {
		t.Fatalf("embedded catalog = %q, want %q", got, api.BucketCommercialCloud)
	}

	if got := ClassifyModelBucket("mistral-large", nil, nil); got != api.BucketCommercialCloud {
		t.Fatalf("embedded mistral-large = %q, want %q (catalog beats family fallback)", got, api.BucketCommercialCloud)
	}

	syncedUnknown := []api.ModelPrice{{
		ModelID:   "custom-internal-model",
		BucketKey: api.BucketUnknown,
	}}
	if got := ClassifyModelBucket("custom-internal-model", nil, syncedUnknown); got != api.BucketUnknown {
		t.Fatalf("unknown synced bucket should fall through to rules, got %q", got)
	}

	syncedCustom := []api.ModelPrice{{
		ModelID:   "custom-internal-model",
		BucketKey: api.BucketCommercialCloud,
	}}
	if got := ClassifyModelBucket("custom-internal-model", nil, syncedCustom); got != api.BucketCommercialCloud {
		t.Fatalf("synced custom model = %q, want %q", got, api.BucketCommercialCloud)
	}

	if got := ClassifyModelBucket("llama-99-experimental", nil, nil); got != api.BucketTAMUSHosted {
		t.Fatalf("fallback llama family = %q, want %q", got, api.BucketTAMUSHosted)
	}
	if got := ClassifyModelBucket("anthropic/claude-future-preview", nil, nil); got != api.BucketCommercialCloud {
		t.Fatalf("fallback anthropic prefix = %q, want %q", got, api.BucketCommercialCloud)
	}
}
