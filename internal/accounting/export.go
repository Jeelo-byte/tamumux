package accounting

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

// secretShape matches key-like tokens only at a word boundary, so ordinary names
// such as "desk-laptop" survive. "tamu_" needs a longer tail because people name
// keys "tamu_personal".
var secretShape = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])((sk-|tmx_local_|ghp_|gho_)[A-Za-z0-9_\-]{6,}|tamu_[A-Za-z0-9_\-]{20,})|bearer\s+\S+`)

// ContainsSecret reports whether an identifier (alias, name, label) looks like
// pasted key material.
func ContainsSecret(s string) bool { return secretShape.MatchString(s) }

// RedactIdentifier redacts key-like identifiers and leaves ordinary ones intact.
// Free text should use api.RedactSecrets instead.
func RedactIdentifier(s string) string {
	if !ContainsSecret(s) {
		return s
	}
	return secretShape.ReplaceAllString(s, "${1}[REDACTED]")
}

type exportSection struct {
	name string
	rows []api.UsageBreakdownRow
}

func sections(r api.UsageReport) []exportSection {
	return []exportSection{
		{"model", r.ByModel}, {"alias", r.ByAlias}, {"account", r.ByAccount},
		{"bucket", r.ByBucket}, {"client", r.ByClient},
	}
}

// ExportUsageCSV writes one total row followed by every breakdown. Only
// aggregate counters and redacted labels are emitted.
func ExportUsageCSV(report api.UsageReport) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{
		"range", "from", "to", "section", "key", "label", "requests", "attempts", "failures",
		"input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens",
		"known_cost_microusd", "known_cost_usd", "unknown_cost_count",
		"measured_count", "estimated_count", "avg_latency_ms",
		"uncached_input_tokens", "processed_tokens", "cache_savings_microusd", "cache_savings_usd",
	}); err != nil {
		return nil, err
	}
	n := func(v int64) string { return strconv.FormatInt(v, 10) }
	write := func(section string, r api.UsageBreakdownRow, measured, estimated, latency string) error {
		uncached := r.UncachedInputTokens
		if uncached == 0 && r.InputTokens > r.CachedTokens {
			uncached = r.InputTokens - r.CachedTokens
		}
		processed := r.ProcessedTokens
		if processed == 0 {
			processed = r.InputTokens + r.OutputTokens
		}
		return w.Write([]string{
			csvCell(report.Range), report.From.Format(time.RFC3339), report.To.Format(time.RFC3339),
			section, csvCell(r.Key), csvCell(r.Label), n(r.Requests), n(r.Attempts), n(r.Failures),
			n(r.InputTokens), n(r.OutputTokens), n(r.CachedTokens), n(r.ReasoningTokens),
			n(r.KnownCostMicroUSD), decimalUSD(r.KnownCostMicroUSD), n(r.UnknownCostCount),
			measured, estimated, latency,
			n(uncached), n(processed), n(r.CacheSavingsMicroUSD), decimalUSD(r.CacheSavingsMicroUSD),
		})
	}
	total := api.UsageBreakdownRow{
		Key: "total", Label: "Total", Requests: report.TotalRequests, Attempts: report.TotalAttempts,
		Failures: report.TotalFailures, InputTokens: report.InputTokens, UncachedInputTokens: report.UncachedInputTokens,
		OutputTokens: report.OutputTokens, CachedTokens: report.CachedTokens, ReasoningTokens: report.ReasoningTokens,
		ProcessedTokens: report.ProcessedTokens, KnownCostMicroUSD: report.KnownCostMicroUSD,
		CacheSavingsMicroUSD: report.CacheSavingsMicroUSD, UnknownCostCount: report.UnknownCostCount,
	}
	// The report carries no totals for these three, so the cells stay empty
	// rather than claiming zero.
	if err := write("total", total, "", "", ""); err != nil {
		return nil, err
	}
	for _, s := range sections(report) {
		for _, r := range s.rows {
			if err := write(s.name, r, n(r.MeasuredCount), n(r.EstimatedCount), n(r.AvgLatencyMs)); err != nil {
				return nil, err
			}
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// ExportUsageJSON emits the report with labels redacted and free-text snapshot
// notes removed. The input report is not modified.
func ExportUsageJSON(report api.UsageReport) ([]byte, error) {
	clean := func(rows []api.UsageBreakdownRow) []api.UsageBreakdownRow {
		out := make([]api.UsageBreakdownRow, len(rows))
		for i, r := range rows {
			r.Key, r.Label = RedactIdentifier(r.Key), RedactIdentifier(r.Label)
			out[i] = r
		}
		return out
	}
	report.ByModel, report.ByAlias = clean(report.ByModel), clean(report.ByAlias)
	report.ByAccount, report.ByBucket = clean(report.ByAccount), clean(report.ByBucket)
	report.ByClient = clean(report.ByClient)

	buckets := make([]api.BucketStatus, len(report.Buckets))
	for i, b := range report.Buckets {
		b.Bucket.Name = RedactIdentifier(b.Bucket.Name)
		if b.LatestSnapshot != nil {
			snap := *b.LatestSnapshot
			snap.Note = ""
			b.LatestSnapshot = &snap
		}
		buckets[i] = b
	}
	report.Buckets = buckets

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// csvCell redacts and neutralises spreadsheet formula injection.
func csvCell(s string) string {
	s = RedactIdentifier(s)
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func decimalUSD(micro int64) string {
	sign := ""
	if micro < 0 {
		sign, micro = "-", -micro
	}
	return fmt.Sprintf("%s%d.%06d", sign, micro/1_000_000, micro%1_000_000)
}
