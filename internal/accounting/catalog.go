package accounting

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

const (
	// DefaultPriceSourceLabel clearly identifies built-in reference rates as
	// estimated public list prices rather than official billed or user-entered rates.
	DefaultPriceSourceLabel = "built-in reference rate (estimated)"

	// OnlineCatalogPriceSourceLabel identifies reference rates synced from the
	// live online JSON catalog (hosted on GitHub Pages by default).
	OnlineCatalogPriceSourceLabel = "online reference catalog (estimated)"

	// DefaultPricingCatalogURL is the live GitHub Pages JSON feed mirrored from
	// site/pricing.json in this repository.
	DefaultPricingCatalogURL = "https://jeelo-byte.github.io/tamumux/pricing.json"

	maxRemoteCatalogBytes = 2 << 20
)

//go:embed pricing.json
var embeddedPricingJSON []byte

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
		"meta-models/",
		"meta/",
		"mistralai/",
		"nvidia/",
		"ornith-ai/",
		"poolside/",
		"azure/",
		"bedrock/",
	}

	trailingVersionTag  = regexp.MustCompile(`-v\d+:\d+$`)
	trailingISODate     = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)
	trailingCompactDate = regexp.MustCompile(`-\d{8}$`)

	// ErrCatalogNotModified is returned by FetchRemoteCatalog on HTTP 304.
	ErrCatalogNotModified = errors.New("pricing catalog not modified")
)

// CatalogDocument is the wire format shared by internal/accounting/pricing.json
// and the online GitHub Pages site/pricing.json feed.
type CatalogDocument struct {
	SchemaVersion int                  `json:"schema_version"`
	UpdatedAt     string               `json:"updated_at"`
	Source        string               `json:"source"`
	Models        []CatalogModelRecord `json:"models"`
}

// CatalogModelRecord represents one priced model entry in pricing.json.
type CatalogModelRecord struct {
	Key                            string        `json:"key"`
	BucketKey                      api.BucketKey `json:"bucket_key"`
	InputMicroUSDPerMTok           int64         `json:"input_microusd_per_mtok"`
	OutputMicroUSDPerMTok          int64         `json:"output_microusd_per_mtok"`
	CachedInputMicroUSDPerMTok     *int64        `json:"cached_input_microusd_per_mtok,omitempty"`
	ReasoningMicroUSDPerMTok       *int64        `json:"reasoning_microusd_per_mtok,omitempty"`
	LongContextThresholdTokens     *int64        `json:"long_context_threshold_tokens,omitempty"`
	LongInputMicroUSDPerMTok       *int64        `json:"long_input_microusd_per_mtok,omitempty"`
	LongOutputMicroUSDPerMTok      *int64        `json:"long_output_microusd_per_mtok,omitempty"`
	LongCachedInputMicroUSDPerMTok *int64        `json:"long_cached_input_microusd_per_mtok,omitempty"`
	SupportsPromptCaching          bool          `json:"supports_prompt_caching,omitempty"`
	Notes                          string        `json:"notes,omitempty"`
}

type catalogEntry struct {
	key        string
	normKey    string
	bucketKey  api.BucketKey
	in         int64
	out        int64
	cached     *int64
	reasoning  *int64
	longThresh *int64
	longIn     *int64
	longOut    *int64
	longCached *int64
}

// ParseCatalogJSON validates and parses a pricing.json document.
func ParseCatalogJSON(raw []byte) (CatalogDocument, error) {
	if len(raw) == 0 || len(raw) > maxRemoteCatalogBytes {
		return CatalogDocument{}, errors.New("pricing catalog payload is empty or too large")
	}
	var doc CatalogDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return CatalogDocument{}, fmt.Errorf("parse pricing catalog: %w", err)
	}
	if doc.SchemaVersion != 1 {
		return CatalogDocument{}, fmt.Errorf("unsupported pricing catalog schema_version %d", doc.SchemaVersion)
	}
	if len(doc.Models) == 0 {
		return CatalogDocument{}, errors.New("pricing catalog has no models")
	}
	seen := make(map[string]bool, len(doc.Models))
	for i := range doc.Models {
		m := &doc.Models[i]
		m.Key = strings.TrimSpace(m.Key)
		if m.Key == "" || ContainsSecret(m.Key) || api.RedactSecrets(m.Key) != m.Key {
			return CatalogDocument{}, fmt.Errorf("invalid catalog model key at index %d", i)
		}
		if m.InputMicroUSDPerMTok < 0 || m.OutputMicroUSDPerMTok < 0 ||
			(m.CachedInputMicroUSDPerMTok != nil && *m.CachedInputMicroUSDPerMTok < 0) ||
			(m.ReasoningMicroUSDPerMTok != nil && *m.ReasoningMicroUSDPerMTok < 0) ||
			(m.LongInputMicroUSDPerMTok != nil && *m.LongInputMicroUSDPerMTok < 0) ||
			(m.LongOutputMicroUSDPerMTok != nil && *m.LongOutputMicroUSDPerMTok < 0) ||
			(m.LongCachedInputMicroUSDPerMTok != nil && *m.LongCachedInputMicroUSDPerMTok < 0) {
			return CatalogDocument{}, fmt.Errorf("negative price for catalog model %q", m.Key)
		}
		hasLongRate := m.LongInputMicroUSDPerMTok != nil || m.LongOutputMicroUSDPerMTok != nil || m.LongCachedInputMicroUSDPerMTok != nil
		if m.LongContextThresholdTokens != nil && *m.LongContextThresholdTokens <= 0 {
			return CatalogDocument{}, fmt.Errorf("long_context_threshold_tokens must be positive for model %q", m.Key)
		}
		if hasLongRate && m.LongContextThresholdTokens == nil {
			return CatalogDocument{}, fmt.Errorf("long-context rates require long_context_threshold_tokens for model %q", m.Key)
		}
		if m.LongContextThresholdTokens != nil && !hasLongRate {
			return CatalogDocument{}, fmt.Errorf("long_context_threshold_tokens requires at least one long-context rate for model %q", m.Key)
		}
		switch m.BucketKey {
		case "", api.BucketCommercialCloud, api.BucketTAMUSHosted, api.BucketUnknown:
			if m.BucketKey == "" {
				m.BucketKey = api.BucketCommercialCloud
			}
		default:
			return CatalogDocument{}, fmt.Errorf("invalid bucket_key %q for model %q", m.BucketKey, m.Key)
		}
		norm := normalizeModelID(m.Key)
		if norm == "" || seen[norm] {
			return CatalogDocument{}, fmt.Errorf("duplicate or invalid normalized key for %q", m.Key)
		}
		seen[norm] = true
	}
	return doc, nil
}

// CatalogPrices converts a validated CatalogDocument into ModelPrice records.
func CatalogPrices(doc CatalogDocument, sourceLabel string, effectiveFrom time.Time) []api.ModelPrice {
	if sourceLabel == "" {
		sourceLabel = OnlineCatalogPriceSourceLabel
	}
	if effectiveFrom.IsZero() {
		effectiveFrom = defaultPriceEffectiveFrom
	}
	out := make([]api.ModelPrice, 0, len(doc.Models))
	for _, m := range doc.Models {
		p := api.ModelPrice{
			ID:                    "online:" + m.Key,
			ModelID:               m.Key,
			BucketKey:             m.BucketKey,
			EffectiveFrom:         effectiveFrom,
			InputMicroUSDPerMTok:  m.InputMicroUSDPerMTok,
			OutputMicroUSDPerMTok: m.OutputMicroUSDPerMTok,
			SourceLabel:           sourceLabel,
			UpdatedAt:             effectiveFrom,
		}
		if m.CachedInputMicroUSDPerMTok != nil {
			v := *m.CachedInputMicroUSDPerMTok
			p.CachedInputMicroUSDPerMTok = &v
		}
		if m.ReasoningMicroUSDPerMTok != nil {
			v := *m.ReasoningMicroUSDPerMTok
			p.ReasoningMicroUSDPerMTok = &v
		}
		if m.LongContextThresholdTokens != nil {
			v := *m.LongContextThresholdTokens
			p.LongContextThresholdTokens = &v
		}
		if m.LongInputMicroUSDPerMTok != nil {
			v := *m.LongInputMicroUSDPerMTok
			p.LongInputMicroUSDPerMTok = &v
		}
		if m.LongOutputMicroUSDPerMTok != nil {
			v := *m.LongOutputMicroUSDPerMTok
			p.LongOutputMicroUSDPerMTok = &v
		}
		if m.LongCachedInputMicroUSDPerMTok != nil {
			v := *m.LongCachedInputMicroUSDPerMTok
			p.LongCachedInputMicroUSDPerMTok = &v
		}
		out = append(out, p)
	}
	return out
}

// ValidateCatalogURL permits only HTTPS URLs or loopback HTTP URLs (for local tests).
func ValidateCatalogURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return DefaultPricingCatalogURL, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return "", errors.New("invalid pricing catalog URL")
	}
	if u.Scheme != "https" {
		host := u.Hostname()
		isLoopback := host == "localhost" || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())
		if !(u.Scheme == "http" && isLoopback) {
			return "", errors.New("pricing catalog URL must use HTTPS")
		}
	}
	return u.String(), nil
}

// FetchRemoteCatalog downloads and validates a remote pricing.json feed.
// If etag is non-empty and the server responds 304 Not Modified, it returns
// ErrCatalogNotModified.
func FetchRemoteCatalog(ctx context.Context, client *http.Client, rawURL, etag string) (CatalogDocument, string, error) {
	dest, err := ValidateCatalogURL(rawURL)
	if err != nil {
		return CatalogDocument{}, "", err
	}
	var hc http.Client
	if client == nil {
		hc = http.Client{Timeout: 15 * time.Second}
	} else {
		hc = *client
	}
	origCheck := hc.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if _, err := ValidateCatalogURL(req.URL.String()); err != nil {
			return err
		}
		if origCheck != nil {
			return origCheck(req, via)
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dest, nil)
	if err != nil {
		return CatalogDocument{}, "", err
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(etag) != "" {
		req.Header.Set("If-None-Match", strings.TrimSpace(etag))
	}
	resp, err := hc.Do(req)
	if err != nil {
		return CatalogDocument{}, "", fmt.Errorf("fetch pricing catalog: %s", api.RedactSecrets(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return CatalogDocument{}, strings.TrimSpace(resp.Header.Get("ETag")), ErrCatalogNotModified
	}
	if resp.StatusCode != http.StatusOK {
		return CatalogDocument{}, "", fmt.Errorf("pricing catalog HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteCatalogBytes+1))
	if err != nil {
		return CatalogDocument{}, "", fmt.Errorf("read pricing catalog: %w", err)
	}
	if len(data) > maxRemoteCatalogBytes {
		return CatalogDocument{}, "", errors.New("pricing catalog exceeds size limit")
	}
	doc, err := ParseCatalogJSON(data)
	if err != nil {
		return CatalogDocument{}, "", err
	}
	return doc, strings.TrimSpace(resp.Header.Get("ETag")), nil
}

func buildEntries(doc CatalogDocument) []catalogEntry {
	entries := make([]catalogEntry, 0, len(doc.Models))
	for _, m := range doc.Models {
		e := catalogEntry{
			key:       m.Key,
			normKey:   normalizeModelID(m.Key),
			bucketKey: m.BucketKey,
			in:        m.InputMicroUSDPerMTok,
			out:       m.OutputMicroUSDPerMTok,
		}
		if m.CachedInputMicroUSDPerMTok != nil {
			v := *m.CachedInputMicroUSDPerMTok
			e.cached = &v
		}
		if m.ReasoningMicroUSDPerMTok != nil {
			v := *m.ReasoningMicroUSDPerMTok
			e.reasoning = &v
		}
		if m.LongContextThresholdTokens != nil {
			v := *m.LongContextThresholdTokens
			e.longThresh = &v
		}
		if m.LongInputMicroUSDPerMTok != nil {
			v := *m.LongInputMicroUSDPerMTok
			e.longIn = &v
		}
		if m.LongOutputMicroUSDPerMTok != nil {
			v := *m.LongOutputMicroUSDPerMTok
			e.longOut = &v
		}
		if m.LongCachedInputMicroUSDPerMTok != nil {
			v := *m.LongCachedInputMicroUSDPerMTok
			e.longCached = &v
		}
		entries = append(entries, e)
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
}

var (
	embeddedCatalogDoc = func() CatalogDocument {
		doc, err := ParseCatalogJSON(embeddedPricingJSON)
		if err != nil {
			panic("invalid embedded pricing.json: " + err.Error())
		}
		return doc
	}()
	defaultCatalog = buildEntries(embeddedCatalogDoc)
)

// EmbeddedCatalogCount returns the number of models in the built-in pricing.json.
func EmbeddedCatalogCount() int { return len(defaultCatalog) }

// EmbeddedCatalogUpdatedAt returns the updated_at timestamp of the built-in catalog.
func EmbeddedCatalogUpdatedAt() string { return embeddedCatalogDoc.UpdatedAt }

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

func (e catalogEntry) toModelPrice(modelID string, bucketKey api.BucketKey, idPrefix, sourceLabel string) api.ModelPrice {
	p := api.ModelPrice{
		ID:                    idPrefix + e.key,
		ModelID:               modelID,
		BucketKey:             bucketKey,
		EffectiveFrom:         defaultPriceEffectiveFrom,
		InputMicroUSDPerMTok:  e.in,
		OutputMicroUSDPerMTok: e.out,
		SourceLabel:           sourceLabel,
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
	if e.longThresh != nil {
		v := *e.longThresh
		p.LongContextThresholdTokens = &v
	}
	if e.longIn != nil {
		v := *e.longIn
		p.LongInputMicroUSDPerMTok = &v
	}
	if e.longOut != nil {
		v := *e.longOut
		p.LongOutputMicroUSDPerMTok = &v
	}
	if e.longCached != nil {
		v := *e.longCached
		p.LongCachedInputMicroUSDPerMTok = &v
	}
	return p
}

func cloneModelPrice(src api.ModelPrice, modelID string, bucketKey api.BucketKey) api.ModelPrice {
	p := src
	if modelID != "" {
		p.ModelID = modelID
	}
	if bucketKey != "" {
		p.BucketKey = bucketKey
	}
	if src.CachedInputMicroUSDPerMTok != nil {
		v := *src.CachedInputMicroUSDPerMTok
		p.CachedInputMicroUSDPerMTok = &v
	}
	if src.ReasoningMicroUSDPerMTok != nil {
		v := *src.ReasoningMicroUSDPerMTok
		p.ReasoningMicroUSDPerMTok = &v
	}
	if src.LongContextThresholdTokens != nil {
		v := *src.LongContextThresholdTokens
		p.LongContextThresholdTokens = &v
	}
	if src.LongInputMicroUSDPerMTok != nil {
		v := *src.LongInputMicroUSDPerMTok
		p.LongInputMicroUSDPerMTok = &v
	}
	if src.LongOutputMicroUSDPerMTok != nil {
		v := *src.LongOutputMicroUSDPerMTok
		p.LongOutputMicroUSDPerMTok = &v
	}
	if src.LongCachedInputMicroUSDPerMTok != nil {
		v := *src.LongCachedInputMicroUSDPerMTok
		p.LongCachedInputMicroUSDPerMTok = &v
	}
	return p
}

func exactMatchOnly(key string) bool {
	return strings.HasPrefix(key, "gpt-5") || strings.HasPrefix(key, "gpt-6") || strings.HasPrefix(key, "claude-")
}

func isAuthoritativeBucket(key api.BucketKey) bool {
	return key == api.BucketCommercialCloud || key == api.BucketTAMUSHosted
}

func lookupUserPrice(userPrices []api.ModelPrice, trimmed, norm string) *api.ModelPrice {
	for i := range userPrices {
		if strings.EqualFold(userPrices[i].ModelID, trimmed) {
			return &userPrices[i]
		}
	}
	bestIdx := -1
	bestLen := -1
	for i := range userPrices {
		keyNorm := normalizeModelID(userPrices[i].ModelID)
		if keyNorm == "" || keyNorm != norm {
			continue
		}
		if len(keyNorm) > bestLen {
			bestLen = len(keyNorm)
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return nil
	}
	return &userPrices[bestIdx]
}

func lookupDefaultCatalogBucket(modelID string) api.BucketKey {
	trimmed := strings.TrimSpace(modelID)
	norm := normalizeModelID(trimmed)
	if norm == "" {
		return ""
	}
	for _, e := range defaultCatalog {
		exactOnly := exactMatchOnly(e.key)
		if norm == e.normKey || (!exactOnly && strings.HasPrefix(norm, e.normKey+"-")) {
			return e.bucketKey
		}
	}
	return ""
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func equalsOrHasPrefix(s, token string) bool {
	return s == token || strings.HasPrefix(s, token)
}

func classifyByFamily(trimmed string) api.BucketKey {
	lower := strings.ToLower(trimmed)
	norm := normalizeModelID(trimmed)

	if hasAnyPrefix(lower, []string{
		"tamu:",
		"tamus.",
		"meta-models/",
		"meta-llama/",
		"mistralai/",
		"nvidia/",
		"ornith-ai/",
		"poolside/",
		"google/gemma",
		"google/embeddinggemma",
	}) {
		return api.BucketTAMUSHosted
	}
	for _, token := range []string{
		"tamu:",
		"tamu-",
		"study-mode",
		"muse-glimmer",
		"mistral-medium",
		"mistral-small",
		"codestral",
		"nvidia-nemotron",
		"nemotron",
		"ornith-",
		"laguna-",
		"gemma-",
		"embeddinggemma",
		"llama-",
		"deepseek-",
		"qwen",
		"gpt-oss-",
	} {
		if equalsOrHasPrefix(norm, token) {
			return api.BucketTAMUSHosted
		}
	}

	if hasAnyPrefix(lower, []string{
		"anthropic/",
		"anthropic.",
		"global.anthropic.",
		"us.anthropic.",
		"openai/",
		"azure/",
		"bedrock/",
	}) {
		return api.BucketCommercialCloud
	}
	if strings.HasPrefix(norm, "claude-") ||
		(strings.HasPrefix(norm, "gpt-") && !strings.HasPrefix(norm, "gpt-oss-")) ||
		norm == "o1" || strings.HasPrefix(norm, "o1-") ||
		norm == "o3" || strings.HasPrefix(norm, "o3-") ||
		norm == "o4" || strings.HasPrefix(norm, "o4-") ||
		strings.HasPrefix(norm, "gemini-") ||
		strings.HasPrefix(norm, "text-embedding-") ||
		strings.HasPrefix(norm, "chatgpt-") ||
		strings.HasPrefix(norm, "nova-") {
		return api.BucketCommercialCloud
	}
	return api.BucketUnknown
}

// ClassifyModelBucket determines which TAMU budget bucket (commercial_cloud,
// tamus_hosted, or unknown) a model belongs to.
// Precedence: userPrices override > syncedCatalog > embedded catalog > family/prefix rules.
func ClassifyModelBucket(modelID string, userPrices, syncedCatalog []api.ModelPrice) api.BucketKey {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return api.BucketUnknown
	}
	norm := normalizeModelID(trimmed)

	if p := lookupUserPrice(userPrices, trimmed, norm); p != nil && isAuthoritativeBucket(p.BucketKey) {
		return p.BucketKey
	}
	if p := LookupPriceInCatalog(syncedCatalog, trimmed, ""); p != nil && isAuthoritativeBucket(p.BucketKey) {
		return p.BucketKey
	}
	if bucket := lookupDefaultCatalogBucket(trimmed); isAuthoritativeBucket(bucket) {
		return bucket
	}
	return classifyByFamily(trimmed)
}

// LookupPriceInCatalog matches modelID against a synced online catalog slice
// using the same normalization and longest-key precedence as LookupDefaultPrice.
func LookupPriceInCatalog(catalog []api.ModelPrice, modelID string, bucketKey api.BucketKey) *api.ModelPrice {
	trimmed := strings.TrimSpace(modelID)
	norm := normalizeModelID(trimmed)
	if norm == "" || len(catalog) == 0 {
		return nil
	}
	bestIdx := -1
	bestLen := -1
	for i := range catalog {
		keyNorm := normalizeModelID(catalog[i].ModelID)
		if keyNorm == "" {
			continue
		}
		exactOnly := exactMatchOnly(keyNorm)
		if norm == keyNorm || (!exactOnly && strings.HasPrefix(norm, keyNorm+"-")) {
			if len(keyNorm) > bestLen {
				bestLen = len(keyNorm)
				bestIdx = i
			}
		}
	}
	if bestIdx < 0 {
		return nil
	}
	matched := cloneModelPrice(catalog[bestIdx], trimmed, bucketKey)
	return &matched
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
		exactOnly := exactMatchOnly(e.key)
		if norm == e.normKey || (!exactOnly && strings.HasPrefix(norm, e.normKey+"-")) {
			p := e.toModelPrice(trimmed, bucketKey, "catalog:", DefaultPriceSourceLabel)
			return &p
		}
	}
	return nil
}

// DefaultModelPrices returns a detached copy of all built-in reference prices.
func DefaultModelPrices() []api.ModelPrice {
	out := make([]api.ModelPrice, len(defaultCatalog))
	for i, e := range defaultCatalog {
		out[i] = e.toModelPrice(e.key, e.bucketKey, "catalog:", DefaultPriceSourceLabel)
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
// reference prices for discovered models.
func MergeEffectivePrices(userPrices []api.ModelPrice, discovered []api.ModelInfo) []api.ModelPrice {
	return MergeEffectivePricesWithCatalog(userPrices, nil, discovered)
}

// MergeEffectivePricesWithCatalog applies the 3-tier precedence:
// user overrides > synced online catalog > embedded built-in catalog.
func MergeEffectivePricesWithCatalog(userPrices, syncedCatalog []api.ModelPrice, discovered []api.ModelInfo) []api.ModelPrice {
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
		p := LookupPriceInCatalog(syncedCatalog, m.ID, m.BucketKey)
		if p == nil {
			p = LookupDefaultPrice(m.ID, m.BucketKey)
		}
		if p != nil {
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
