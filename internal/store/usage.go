package store

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
)

const usageFrom = ` FROM attempts a
	LEFT JOIN requests r ON r.id=a.request_id
	LEFT JOIN buckets b ON b.id=a.bucket_id
	WHERE a.finalized=1 AND a.finished_at>=? AND a.finished_at<?`

const usageAgg = `COUNT(DISTINCT COALESCE(NULLIF(a.request_id,''),a.id)), COUNT(*),
	COALESCE(SUM(a.status IN ('failed','rejected','uncertain')),0),
	COALESCE(SUM(a.input_tokens),0),
	COALESCE(SUM(CASE WHEN a.input_tokens > a.cached_tokens THEN a.input_tokens - a.cached_tokens ELSE 0 END),0),
	COALESCE(SUM(a.output_tokens),0),
	COALESCE(SUM(a.cached_tokens),0), COALESCE(SUM(a.reasoning_tokens),0),
	COALESCE(SUM(a.input_tokens + a.output_tokens),0),
	COALESCE(SUM(a.cost),0), COALESCE(SUM(a.cache_savings),0),
	COALESCE(SUM(a.cost IS NULL AND a.status<>'rejected'),0),
	COALESCE(SUM(a.token_provenance IN ('estimated','partial')),0),
	COALESCE(SUM(a.token_provenance='measured'),0),
	CAST(COALESCE(ROUND(AVG(a.latency_ms)),0) AS INTEGER)`

const clientExpr = `COALESCE(NULLIF(a.client_name,''),NULLIF(r.client_name,''),'')`

func scanUsageRow(r scanner) (u api.UsageBreakdownRow, err error) {
	err = r.Scan(&u.Key, &u.Label, &u.Requests, &u.Attempts, &u.Failures, &u.InputTokens, &u.UncachedInputTokens,
		&u.OutputTokens, &u.CachedTokens, &u.ReasoningTokens, &u.ProcessedTokens, &u.KnownCostMicroUSD,
		&u.CacheSavingsMicroUSD, &u.UnknownCostCount, &u.EstimatedCount, &u.MeasuredCount, &u.AvgLatencyMs)
	return u, err
}

// usageRange resolves a query to [from, to). Named ranges use calendar days at
// the clock's reset time and end at the next reset, so 30d is today plus the 29
// previous days, whatever DST does to their lengths.
func usageRange(q api.UsageQuery, clock api.BudgetBucket, now time.Time) (from, to time.Time, err error) {
	start, reset := accounting.WindowBounds(now, clock.ResetTimezone, clock.ResetHour, clock.ResetMinute, nil)
	switch q.Range {
	case "", "today":
		return start, reset, nil
	case "month":
		return time.Date(start.Year(), start.Month(), 1, start.Hour(), start.Minute(), 0, 0, start.Location()), reset, nil
	case "30d":
		return start.AddDate(0, 0, -29), reset, nil
	case "custom":
		if q.From == nil {
			return from, to, invalid("a custom range needs a start date")
		}
		to = now
		if q.To != nil {
			to = *q.To
		}
		if !q.From.Before(to) {
			return from, to, invalid("the range start must be before its end")
		}
		return *q.From, to, nil
	}
	return from, to, invalid("unknown usage range %q (use today, month, 30d or custom)", q.Range)
}

// QueryUsage aggregates settled attempts. Every breakdown is always returned, so
// GroupBy only needs to be valid; clients use it to choose what to show.
func (s *Store) QueryUsage(q api.UsageQuery, now time.Time) (api.UsageReport, error) {
	var rep api.UsageReport
	switch q.GroupBy {
	case "", "account", "alias", "model", "bucket", "client":
	default:
		return rep, invalid("unknown grouping %q", q.GroupBy)
	}
	clock := api.BudgetBucket{ResetTimezone: "America/Chicago"}
	if q.BucketID != "" {
		b, err := s.GetBucket(q.BucketID)
		if err != nil {
			return rep, err
		}
		clock = b
	}
	from, to, err := usageRange(q, clock, now)
	if err != nil {
		return rep, err
	}
	rep.Range, rep.From, rep.To = q.Range, from, to
	if rep.Range == "" {
		rep.Range = "today"
	}

	var where strings.Builder
	where.WriteString(usageFrom)
	args := []any{toNS(from), toNS(to)}
	filter := func(clause string, vals ...any) {
		where.WriteString(" AND " + clause)
		args = append(args, vals...)
	}
	if q.OwnerID != "" {
		filter(`COALESCE(b.owner_id,r.owner_id)=?`, q.OwnerID)
	}
	if q.BucketID != "" {
		filter(`a.bucket_id=?`, q.BucketID)
	}
	if q.Model != "" {
		filter(`(a.upstream_model=? OR r.requested_model=?)`, q.Model, q.Model)
	}
	if q.ClientName != "" {
		filter(clientExpr+`=?`, q.ClientName)
	}

	total, err := queryOne(s.db, "usage", scanUsageRow, `SELECT 'total','Total',`+usageAgg+where.String(), args...)
	if err != nil {
		return rep, fmt.Errorf("usage totals: %w", err)
	}
	rep.TotalRequests, rep.TotalAttempts, rep.TotalFailures = total.Requests, total.Attempts, total.Failures
	rep.InputTokens, rep.UncachedInputTokens, rep.OutputTokens = total.InputTokens, total.UncachedInputTokens, total.OutputTokens
	rep.CachedTokens, rep.ReasoningTokens, rep.ProcessedTokens = total.CachedTokens, total.ReasoningTokens, total.ProcessedTokens
	rep.KnownCostMicroUSD, rep.CacheSavingsMicroUSD, rep.UnknownCostCount = total.KnownCostMicroUSD, total.CacheSavingsMicroUSD, total.UnknownCostCount

	var rejected int64
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(a.status='rejected'),0)`+where.String(), args...).Scan(&rejected); err != nil {
		return rep, fmt.Errorf("usage coverage: %w", err)
	}
	rep.MeasuredCoverage, rep.CoverageLabel = coverage(total, total.Attempts-rejected)

	// MAX() picks one label when an account or key was renamed mid-range.
	for _, g := range []struct {
		dst        *[]api.UsageBreakdownRow
		key, label string
	}{
		{&rep.ByModel, `a.upstream_model`, `a.upstream_model`},
		{&rep.ByAlias, `a.credential_id`, `MAX(a.credential_alias)`},
		{&rep.ByAccount, `a.account_id`, `MAX(a.account_name)`},
		{&rep.ByBucket, `a.bucket_id`, `COALESCE(MAX(b.name),a.bucket_id)`},
		{&rep.ByClient, clientExpr, `COALESCE(NULLIF(` + clientExpr + `,''),'Unknown client')`},
	} {
		rows, err := queryAll(s.db, scanUsageRow, `SELECT `+g.key+` AS k, `+g.label+`, `+usageAgg+where.String()+
			` GROUP BY k ORDER BY SUM(a.cost) DESC, COUNT(*) DESC, k`, args...)
		if err != nil {
			return rep, fmt.Errorf("usage breakdown: %w", err)
		}
		*g.dst = rows
	}

	// Build chronological daily trend series in the bucket's reset timezone.
	loc, locErr := time.LoadLocation(clock.ResetTimezone)
	if locErr != nil || loc == nil {
		loc = time.UTC
	}
	dayRows, err := s.db.Query(`SELECT a.finished_at, COALESCE(NULLIF(a.request_id,''),a.id), a.status, a.input_tokens, a.output_tokens, a.cached_tokens, COALESCE(a.cost,0), COALESCE(a.cache_savings,0)`+where.String(), args...)
	if err != nil {
		return rep, fmt.Errorf("usage daily breakdown: %w", err)
	}
	defer dayRows.Close()
	type dayAccum struct {
		row  api.UsageDailyRow
		reqs map[string]struct{}
	}
	byDay := map[string]*dayAccum{}
	for dayRows.Next() {
		var finNS sql.NullInt64
		var reqID, status string
		var inTok, outTok, cachedTok, cost, savings int64
		if err := dayRows.Scan(&finNS, &reqID, &status, &inTok, &outTok, &cachedTok, &cost, &savings); err != nil {
			return rep, fmt.Errorf("usage daily scan: %w", err)
		}
		if !finNS.Valid || finNS.Int64 == 0 {
			continue
		}
		day := time.Unix(0, finNS.Int64).In(loc).Format("2006-01-02")
		acc := byDay[day]
		if acc == nil {
			acc = &dayAccum{
				row:  api.UsageDailyRow{Date: day},
				reqs: map[string]struct{}{},
			}
			byDay[day] = acc
		}
		if _, seen := acc.reqs[reqID]; !seen {
			acc.reqs[reqID] = struct{}{}
			acc.row.Requests++
		}
		if status == "failed" || status == "rejected" || status == "uncertain" {
			acc.row.Failures++
		}
		acc.row.InputTokens += inTok
		acc.row.OutputTokens += outTok
		acc.row.CachedTokens += cachedTok
		acc.row.KnownCostMicroUSD += cost
		acc.row.CacheSavingsMicroUSD += savings
	}
	if err := dayRows.Err(); err != nil {
		return rep, fmt.Errorf("usage daily rows: %w", err)
	}
	rep.ByDay = make([]api.UsageDailyRow, 0, len(byDay))
	for _, acc := range byDay {
		rep.ByDay = append(rep.ByDay, acc.row)
	}
	sort.Slice(rep.ByDay, func(i, j int) bool { return rep.ByDay[i].Date < rep.ByDay[j].Date })

	buckets, err := s.ListBuckets()
	if err != nil {
		return rep, err
	}
	rep.Buckets = []api.BucketStatus{}
	for _, b := range buckets {
		if (q.OwnerID != "" && b.OwnerID != q.OwnerID) || (q.BucketID != "" && b.ID != q.BucketID) {
			continue
		}
		var reserved int64
		var inFlight int
		if err := s.db.QueryRow(`SELECT COALESCE(SUM(reserved),0), COUNT(*) FROM attempts
			WHERE finalized=0 AND bucket_id=? AND boot_id=?`, b.ID, s.bootID).Scan(&reserved, &inFlight); err != nil {
			return rep, err
		}
		st, err := s.BucketStatus(b, reserved, inFlight, now)
		if err != nil {
			return rep, err
		}
		rep.Buckets = append(rep.Buckets, st)
	}
	return rep, nil
}

// coverage reports the share of attempts that reached a model and returned
// provider-measured token counts.
func coverage(total api.UsageBreakdownRow, relevant int64) (float64, string) {
	if relevant <= 0 {
		return 0, "No usage recorded"
	}
	pct := math.Min(100, math.Round(float64(total.MeasuredCount)*1000/float64(relevant))/10)
	label := fmt.Sprintf("%g%% measured; the rest is estimated or unknown", pct)
	if total.MeasuredCount >= relevant {
		label = "Fully measured"
	}
	if total.UnknownCostCount > 0 {
		label += fmt.Sprintf("; %d with unknown cost", total.UnknownCostCount)
	}
	return pct, label
}
