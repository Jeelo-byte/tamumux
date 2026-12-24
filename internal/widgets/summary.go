// Package widgets formats live TamuMux usage telemetry for native OS status
// surfaces such as the macOS menu bar and Atoll Dynamic Island live activities.
// No secrets, prompts, or model outputs ever appear in widget payloads.
package widgets

import (
	"fmt"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

// MenuBarSummary holds the formatted lines for the native menu bar and notch widgets.
type MenuBarSummary struct {
	Title       string   // Short menu bar title, e.g. "TMX $13.40 left" or "TMX 12.4k tok"
	Subtitle    string   // Compact secondary line for notch/tooltip
	Trailing    string   // Compact trailing metric for Atoll closed notch
	Progress    float64  // 0.0..1.0 primary budget usage/remaining progress
	HasProgress bool     // True when a primary budget limit > 0 exists
	Warning     bool     // True when any bucket triggered a warning or hard stop
	Lines       []string // Dropdown menu detail lines (buckets, tokens, accounts)
}

// FormatTokens formats token counts compactly (e.g. 950, 12.4k, 1.8M).
func FormatTokens(n int64) string {
	if n < 0 {
		n = 0
	}
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// FormatDurationCompact formats a positive duration like "4h 12m" or "18m".
func FormatDurationCompact(seconds int64) string {
	if seconds <= 0 {
		return "soon"
	}
	d := time.Duration(seconds) * time.Second
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm", m)
	}
	return "<1m"
}

// FormatSummary builds a safe, concise summary from ServiceStatus for the menu bar and Atoll.
func FormatSummary(st api.ServiceStatus) MenuBarSummary {
	if !st.Running {
		return MenuBarSummary{
			Title:    "TMX Off",
			Subtitle: "TamuMux service offline",
			Trailing: "Offline",
			Lines:    []string{"Status: Service offline", "Open TamuMux to start tamumuxd"},
		}
	}

	var primary *api.BucketStatus
	warning := false
	for i := range st.Buckets {
		b := &st.Buckets[i]
		if b.WarningTriggered || b.HardStopped {
			warning = true
		}
		if primary == nil || b.Bucket.BucketKey == api.BucketCommercialCloud {
			primary = b
		}
	}

	title := "TMX"
	trailing := FormatTokens(st.TodayTotalTokens) + " tok"
	progress := 0.0
	hasProgress := false

	if primary != nil {
		if primary.ProjectedRemainingMicroUSD != nil {
			rem := api.FormatMicroUSD(*primary.ProjectedRemainingMicroUSD)
			title = "TMX " + rem + " left"
			trailing = rem + " left"
			if primary.RemainingFraction != nil {
				progress = clamp01(1.0 - *primary.RemainingFraction)
				hasProgress = true
			}
		} else if primary.Bucket.DailyLimitMicroUSD > 0 {
			used := primary.LocalSpendWindowMicroUSD
			left := max(int64(0), primary.Bucket.DailyLimitMicroUSD-used)
			if used > 0 {
				title = fmt.Sprintf("TMX %s / %s", api.FormatMicroUSD(used), api.FormatMicroUSD(primary.Bucket.DailyLimitMicroUSD))
				trailing = api.FormatMicroUSD(left) + " est"
			} else if st.TodayTotalTokens > 0 {
				title = "TMX " + FormatTokens(st.TodayTotalTokens) + " tok"
			} else {
				title = "TMX Ready"
				trailing = api.FormatMicroUSD(primary.Bucket.DailyLimitMicroUSD) + " cap"
			}
			progress = clamp01(float64(used) / float64(primary.Bucket.DailyLimitMicroUSD))
			hasProgress = true
		}
	} else if st.TodayTotalTokens > 0 {
		title = "TMX " + FormatTokens(st.TodayTotalTokens) + " tok"
	}

	if st.ActiveInFlight > 0 {
		title = fmt.Sprintf("TMX ●%d", st.ActiveInFlight)
		trailing = fmt.Sprintf("%d live", st.ActiveInFlight)
	}

	subtitleParts := []string{
		fmt.Sprintf("%s tok today", FormatTokens(st.TodayTotalTokens)),
		fmt.Sprintf("%d req", st.TodayRequests),
	}
	if st.TodayCostMicroUSD > 0 {
		subtitleParts = append(subtitleParts, api.FormatMicroUSD(st.TodayCostMicroUSD)+" est")
	}
	if st.TodayCacheSavingsMicroUSD > 0 {
		subtitleParts = append(subtitleParts, "saved "+api.FormatMicroUSD(st.TodayCacheSavingsMicroUSD))
	}
	if primary != nil && primary.SecondsUntilReset > 0 {
		subtitleParts = append(subtitleParts, "resets "+FormatDurationCompact(primary.SecondsUntilReset))
	}

	todayLine := fmt.Sprintf("Today: %s tokens (%s in / %s out) · %d requests · %s",
		FormatTokens(st.TodayTotalTokens), FormatTokens(st.TodayInputTokens), FormatTokens(st.TodayOutputTokens),
		st.TodayRequests, api.FormatMicroUSD(st.TodayCostMicroUSD))
	if st.TodayCachedTokens > 0 && st.TodayInputTokens > 0 {
		hitPct := min(100.0, float64(st.TodayCachedTokens)*100/float64(st.TodayInputTokens))
		todayLine += fmt.Sprintf(" · %.0f%% cached", hitPct)
		if st.TodayCacheSavingsMicroUSD > 0 {
			todayLine += " (saved " + api.FormatMicroUSD(st.TodayCacheSavingsMicroUSD) + ")"
		}
	}
	lines := []string{
		fmt.Sprintf("Status: Running (%d active · %d accounts · %d keys)", st.ActiveInFlight, st.AccountsCount, st.CredentialsCount),
		todayLine,
	}
	if st.LastRouteModel != "" {
		lines = append(lines, fmt.Sprintf("Last route: %s (%s)", api.RedactSecrets(st.LastRouteModel), api.RedactSecrets(st.LastRouteAlias)))
	}
	for _, b := range st.Buckets {
		remText := "balance unverified"
		if b.ProjectedRemainingMicroUSD != nil {
			remText = api.FormatMicroUSD(*b.ProjectedRemainingMicroUSD) + " left"
		} else if b.Bucket.DailyLimitMicroUSD > 0 {
			left := max(int64(0), b.Bucket.DailyLimitMicroUSD-b.LocalSpendWindowMicroUSD)
			remText = "~" + api.FormatMicroUSD(left) + " est left"
		}
		lines = append(lines, fmt.Sprintf("%s: %s / %s (%s · reset %s)",
			b.Bucket.Name,
			api.FormatMicroUSD(b.LocalSpendWindowMicroUSD),
			api.FormatMicroUSD(b.Bucket.DailyLimitMicroUSD),
			remText,
			FormatDurationCompact(b.SecondsUntilReset),
		))
	}
	for _, acc := range st.AccountSummaries {
		state := "active"
		if !acc.Enabled {
			state = "paused"
		} else if acc.HardStopped {
			state = "capped"
		}
		lines = append(lines, fmt.Sprintf("Account %s [%s]: %s tok · %s · %d/%d keys",
			api.RedactSecrets(acc.AccountName),
			state,
			FormatTokens(acc.TotalTokensToday),
			api.FormatMicroUSD(acc.KnownCostTodayMicroUSD),
			acc.KeysHealthy,
			acc.KeysTotal,
		))
	}

	return MenuBarSummary{
		Title:       title,
		Subtitle:    strings.Join(subtitleParts, " · "),
		Trailing:    trailing,
		Progress:    progress,
		HasProgress: hasProgress,
		Warning:     warning,
		Lines:       lines,
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
