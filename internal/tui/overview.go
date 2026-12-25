package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func (m *Model) overviewHeader() []string {
	s := m.data.status
	openAI, anthropic := s.InferenceURL, s.AnthropicURL
	if openAI == "" {
		openAI = "unavailable"
	}
	if anthropic == "" {
		anthropic = "unavailable"
	}
	accounts := max(s.AccountsCount, len(m.data.accounts), len(s.AccountSummaries))
	costLine := fmt.Sprintf("Cost: %s · Requests: %d", api.FormatMicroUSD(s.TodayCostMicroUSD), s.TodayRequests)
	if s.TodayCacheSavingsMicroUSD > 0 {
		costLine += fmt.Sprintf(" · Saved %s from cache", api.FormatMicroUSD(s.TodayCacheSavingsMicroUSD))
	}
	tokLine := tokenLine(s.TodayInputTokens, s.TodayOutputTokens, s.TodayTotalTokens)
	if s.TodayCachedTokens > 0 && s.TodayInputTokens > 0 {
		hitPct := min(100.0, float64(s.TodayCachedTokens)*100/float64(s.TodayInputTokens))
		tokLine += fmt.Sprintf(" · %d cached (%.0f%%)", s.TodayCachedTokens, hitPct)
	}
	lines := []string{
		"OpenAI: " + openAI + "   Anthropic: " + anthropic,
		fmt.Sprintf("%d in flight · %d accounts · %d keys · %d models", s.ActiveInFlight, accounts, s.CredentialsCount, s.ModelsCachedCount),
		tokLine,
		costLine,
	}
	if s.LastRouteModel != "" {
		lines = append(lines, "Last route: "+s.LastRouteModel+"  "+s.LastRouteReason)
	}
	return lines
}

func tokenLine(input, output, total int64) string {
	return fmt.Sprintf("Tokens today: %d in · %d out · %d total", input, output, total)
}

func (m *Model) overviewRows() []row {
	s := m.data.status
	now := time.Now()
	totals := make(map[string]api.AccountUsageSummary)
	for _, a := range s.AccountSummaries {
		b := totals[a.BucketID]
		b.RequestsToday += a.RequestsToday
		b.InputTokensToday += a.InputTokensToday
		b.OutputTokensToday += a.OutputTokensToday
		b.TotalTokensToday += a.TotalTokensToday
		b.KnownCostTodayMicroUSD += a.KnownCostTodayMicroUSD
		b.UnknownCostTodayCount += a.UnknownCostTodayCount
		totals[a.BucketID] = b
	}

	var rows []row
	if s.GlobalCommercial != nil {
		rows = append(rows, globalPoolRow("Commercial", *s.GlobalCommercial, now))
	}
	if s.GlobalHosted != nil {
		rows = append(rows, globalPoolRow("TAMUS Hosted", *s.GlobalHosted, now))
	}
	for _, group := range orderedGroups(m.data.groups) {
		rows = append(rows, groupRow(group, now))
	}
	buckets := make(map[string]api.BucketStatus, len(s.Buckets))
	for _, b := range s.Buckets {
		buckets[b.Bucket.ID] = b
		usage, known := totals[b.Bucket.ID]
		rows = append(rows, overviewBudgetRow(b, usage, known, now))
	}
	for _, a := range s.AccountSummaries {
		rows = append(rows, overviewAccountRow(a, true, now))
	}
	if len(s.AccountSummaries) == 0 {
		for _, a := range m.data.accounts {
			b := buckets[a.BudgetBucketID]
			rows = append(rows, overviewAccountRow(api.AccountUsageSummary{
				AccountID: a.ID, AccountName: a.Name, Enabled: a.Enabled,
				BucketID: a.BudgetBucketID, BucketName: b.Bucket.Name,
				DailyLimitMicroUSD: b.Bucket.DailyLimitMicroUSD, ResetAt: b.ResetAt,
				ProjectedRemainingMicroUSD: b.ProjectedRemainingMicroUSD,
				WarningTriggered:           b.WarningTriggered, HardStopped: b.HardStopped,
			}, false, now))
		}
	}
	return rows
}

func globalPoolRow(name string, pool api.GlobalBucketPoolSummary, now time.Time) row {
	line := fmt.Sprintf("Global Pool · %s  %s", name, poolUsage(pool.ObservedSpendMicroUSD, pool.DailyLimitMicroUSD))
	health := fmt.Sprintf("%d healthy · %d rate limited · %d limit reached",
		pool.KeysHealthy, pool.KeysRateLimited, pool.KeysLimitReached)
	reset := "Resets in " + resetCountdown(pool.ResetAt, now)
	return row{text: line, secondary: reset + " · " + health, id: "global:" + name,
		detail: line + "\n" + reset + " · " + resetTimestamp(pool.ResetAt) + "\n" + health}
}

func overviewBudgetRow(b api.BucketStatus, usage api.AccountUsageSummary, usageKnown bool, now time.Time) row {
	state := "ACTIVE"
	switch {
	case b.HardStopped, b.Bucket.ExhaustedUntil != nil && b.Bucket.ExhaustedUntil.After(now):
		state = "EXHAUSTED"
	case b.WarningTriggered, b.HasUnknownCosts:
		state = "WARN"
	}
	name := b.Bucket.Name
	if name == "" {
		switch b.Bucket.BucketKey {
		case api.BucketCommercialCloud:
			name = "Commercial Cloud"
		case api.BucketTAMUSHosted:
			name = "TAMUS Hosted"
		default:
			name = b.Bucket.ID
		}
	}
	limit, spend := b.Bucket.DailyLimitMicroUSD, b.LocalSpendWindowMicroUSD
	spendLimit := api.FormatMicroUSD(spend) + " / " + displayLimit(limit)
	projected := "Projected remaining: " + displayProjected(b.ProjectedRemainingMicroUSD)
	reset := "Resets in " + resetCountdown(b.ResetAt, now)
	lines := []string{
		fmt.Sprintf("[%s] %s", state, name),
		"Bucket ID: " + b.Bucket.ID, "",
		fmt.Sprintf("Budget window spend: %s", spendLimit),
		"Reserved for in-flight requests: " + api.FormatMicroUSD(b.ActiveReservedMicroUSD),
		projected, reset + " · " + resetTimestamp(b.ResetAt),
		fmt.Sprintf("In flight: %d · Unknown costs in window: %t", b.ActiveInFlight, b.HasUnknownCosts),
	}
	if usageKnown {
		lines = append(lines, "",
			tokenLine(usage.InputTokensToday, usage.OutputTokensToday, usage.TotalTokensToday),
			fmt.Sprintf("Today's requests: %d · Known cost: %s · Unpriced: %d", usage.RequestsToday,
				api.FormatMicroUSD(usage.KnownCostTodayMicroUSD), usage.UnknownCostTodayCount))
	} else {
		lines = append(lines, "", "Today's bucket requests and tokens are unavailable.")
	}
	if b.EvidenceLabel != "" {
		lines = append(lines, "Budget evidence: "+b.EvidenceLabel)
	}
	if b.CoverageLabel != "" {
		lines = append(lines, "Cost coverage: "+b.CoverageLabel)
	}
	return row{
		text:      fmt.Sprintf("[%s] %s  %s %s", state, name, budgetBar(spend, limit), spendLimit),
		secondary: projected + " · " + reset,
		id:        "bucket:" + b.Bucket.ID,
		detail:    strings.Join(lines, "\n"),
		payload:   b,
	}
}

func overviewAccountRow(a api.AccountUsageSummary, known bool, now time.Time) row {
	state := "PAUSED"
	if a.Enabled {
		state = "ACTIVE"
	}
	bucket := a.BucketName
	if bucket == "" {
		bucket = a.BucketID
	}
	budgetState := ""
	switch {
	case a.HardStopped:
		budgetState = " · Budget exhausted"
	case a.WarningTriggered:
		budgetState = " · Budget warning"
	}
	keyCount, usage := "?/? keys", "Today's requests and tokens unavailable"
	spend := "?"
	if known {
		keyCount = fmt.Sprintf("%d/%d keys", a.KeysHealthy, a.KeysTotal)
		usage = fmt.Sprintf("%d req · %d tokens", a.RequestsToday, a.TotalTokensToday)
		spend = api.FormatMicroUSD(a.KnownCostTodayMicroUSD)
	}
	spendLimit := spend + " / " + displayLimit(a.DailyLimitMicroUSD)
	reset := "Resets in " + resetCountdown(a.ResetAt, now)
	lines := []string{
		fmt.Sprintf("[%s] %s", state, a.AccountName),
		"Account ID: " + a.AccountID,
		"Budget: " + bucket + budgetState,
		"Healthy keys: " + keyCount, "",
	}
	if known {
		lines = append(lines, tokenLine(a.InputTokensToday, a.OutputTokensToday, a.TotalTokensToday),
			fmt.Sprintf("Today's requests: %d · Unpriced: %d", a.RequestsToday, a.UnknownCostTodayCount))
	} else {
		lines = append(lines, usage)
	}
	lines = append(lines, "Today's account spend / bucket daily limit: "+spendLimit,
		"Projected bucket remaining: "+displayProjected(a.ProjectedRemainingMicroUSD), reset+" · "+resetTimestamp(a.ResetAt))
	return row{
		text:      fmt.Sprintf("[%s] %s  %s%s", state, a.AccountName, keyCount, budgetState),
		secondary: usage + " · " + spendLimit + " · " + reset,
		id:        "account:" + a.AccountID,
		detail:    strings.Join(lines, "\n"),
		payload:   a,
	}
}

func budgetBar(spend, limit int64) string {
	const cells = 10
	fill := 0
	if limit > 0 {
		fill = int(min(1, max(0, float64(spend)/float64(limit)))*cells + 0.5)
	}
	return "[" + strings.Repeat("#", fill) + strings.Repeat("-", cells-fill) + "]"
}

func displayLimit(limit int64) string {
	if limit <= 0 {
		return "n/a"
	}
	return api.FormatMicroUSD(limit)
}

func displayProjected(remaining *int64) string {
	if remaining == nil {
		return "unknown"
	}
	return api.FormatMicroUSD(*remaining)
}

func resetCountdown(resetAt, now time.Time) string {
	if resetAt.IsZero() {
		return "unknown"
	}
	seconds := int64(max(0, resetAt.Sub(now)).Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

func resetTimestamp(resetAt time.Time) string {
	if resetAt.IsZero() {
		return "Reset time unavailable"
	}
	return resetAt.Local().Format(time.RFC3339)
}
