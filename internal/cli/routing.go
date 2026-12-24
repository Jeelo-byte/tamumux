package cli

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func (a *app) models(args []string) error {
	op, args, err := subcommand("models", args, "list", "refresh", "price-set", "price-list", "price-sync", "price-reset")
	if err != nil {
		return err
	}
	f := options("models " + op)
	switch op {
	case "list", "refresh":
		if _, err := parse(f, args, 0, ""); err != nil {
			return err
		}
		items, err := a.client.ListModels(a.ctx, op == "refresh")
		if err := a.control(err, api.ExitRouteFailed); err != nil {
			return err
		}
		var lines []string
		for _, item := range items {
			line := fmt.Sprintf("%s  [%s]", item.ID, item.BucketKey)
			if item.Stale {
				line += "  [STALE]"
			}
			if !item.HasKnownPrice {
				line += "  [UNPRICED]"
			}
			lines = append(lines, line)
		}
		return a.emit(items, nonemptyLines(lines, "No models available. Check the configured keys and run tamumux models refresh."))
	case "price-list":
		if _, err := parse(f, args, 0, ""); err != nil {
			return err
		}
		prices, err := a.client.ListModelPrices(a.ctx)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		var lines []string
		for _, p := range prices {
			cached := "—"
			if p.CachedInputMicroUSDPerMTok != nil {
				cached = api.FormatMicroUSD(*p.CachedInputMicroUSDPerMTok)
			}
			idSuffix := ""
			if !strings.HasPrefix(p.ID, "catalog:") && !strings.HasPrefix(p.ID, "online:") && p.ID != "" {
				idSuffix = "  id=" + p.ID
			}
			lines = append(lines, fmt.Sprintf("%s  [%s]  in=%s  cached=%s  out=%s  (%s)%s",
				p.ModelID, p.BucketKey, api.FormatMicroUSD(p.InputMicroUSDPerMTok), cached, api.FormatMicroUSD(p.OutputMicroUSDPerMTok), p.SourceLabel, idSuffix))
		}
		return a.emit(prices, nonemptyLines(lines, "No effective model prices found."))
	case "price-sync":
		if _, err := parse(f, args, 0, ""); err != nil {
			return err
		}
		st, err := a.client.SyncPricingCatalog(a.ctx)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		return a.emit(st, fmt.Sprintf("Synced %d online model prices from %s (updated %s)", st.SyncedCount, st.SourceURL, st.CatalogUpdatedAt))
	case "price-reset":
		pos, err := parse(f, args, 1, "PRICE_ID")
		if err != nil {
			return err
		}
		if err := a.control(a.client.DeleteModelPrice(a.ctx, pos[0]), api.ExitError); err != nil {
			return err
		}
		return a.emit(map[string]any{"deleted": true, "id": pos[0]}, "Removed custom model price override: "+pos[0])
	}
	var price api.ModelPrice
	var cached, reasoning int64
	var bucket, effective string
	f.StringVar(&bucket, "bucket", "", "billing bucket key")
	f.StringVar(&price.SourceLabel, "source", "manual", "rate source")
	f.StringVar(&effective, "effective", "", "effective time (RFC3339)")
	f.Int64Var(&price.InputMicroUSDPerMTok, "input", -1, "input microdollars per million tokens")
	f.Int64Var(&price.OutputMicroUSDPerMTok, "output", -1, "output microdollars per million tokens")
	f.Int64Var(&cached, "cached", -1, "cached-input microdollars per million tokens")
	f.Int64Var(&reasoning, "reasoning", -1, "reasoning microdollars per million tokens")
	pos, err := parse(f, args, 1, "MODEL --input MICROUSD --output MICROUSD")
	if err != nil {
		return err
	}
	switch api.BucketKey(bucket) {
	case "", api.BucketCommercialCloud, api.BucketTAMUSHosted, api.BucketCustom, api.BucketUnknown:
	default:
		return failure(api.ExitUsage, "unknown bucket key")
	}
	if price.InputMicroUSDPerMTok < 0 || price.OutputMicroUSDPerMTok < 0 || (flagSetHas(f, "cached") && cached < 0) || (flagSetHas(f, "reasoning") && reasoning < 0) {
		return failure(api.ExitUsage, "input and output rates are required and rates must be non-negative")
	}
	price.ModelID, price.BucketKey, price.EffectiveFrom = pos[0], api.BucketKey(bucket), time.Now().UTC()
	if cached >= 0 {
		price.CachedInputMicroUSDPerMTok = &cached
	}
	if reasoning >= 0 {
		price.ReasoningMicroUSDPerMTok = &reasoning
	}
	if effective != "" {
		price.EffectiveFrom, err = dateTime(effective)
		if err != nil {
			return err
		}
	}
	result, err := a.client.UpsertModelPrice(a.ctx, price)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	return a.emit(result, "Local model price saved: "+price.ModelID)
}

func (a *app) routes(args []string) error {
	op, args, err := subcommand("routes", args, "show", "set", "simulate")
	if err != nil {
		return err
	}
	f := options("routes " + op)
	switch op {
	case "show":
		if _, err := parse(f, args, 0, ""); err != nil {
			return err
		}
		r, err := a.client.GetRoutingPolicy(a.ctx)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		poolState := "disabled"
		if r.ExperimentalMultiAccountPool {
			poolState = "ENABLED (experimental; may violate TAMU policies)"
		}
		fallback := "disabled"
		if r.FallbackConsent {
			fallback = fmt.Sprintf("enabled (%s / %s)", r.FallbackAccountID, r.FallbackModel)
		}
		human := strings.Join([]string{
			fmt.Sprintf("Strategy: %s  |  Unknown balance: %s  |  Owner: %s", r.DefaultStrategy, r.UnknownBalancePolicy, r.ActiveOwnerID),
			fmt.Sprintf("Fallback: %s  |  Max attempts: %d  |  Queue: %d (%d ms)", fallback, r.MaxAttempts, r.QueueSize, r.QueueTimeoutMs),
			fmt.Sprintf("Experimental multi-account pool: %s", poolState),
		}, "\n")
		return a.emit(r, human)
	case "simulate":
		req := api.SimulateRouteRequest{}
		f.StringVar(&req.OwnerID, "owner", "", "owner ID")
		f.StringVar(&req.Endpoint, "endpoint", "/v1/chat/completions", "inference endpoint")
		f.StringVar(&req.PreviousResponseID, "previous-response", "", "response ID")
		f.BoolVar(&req.Stream, "stream", false, "simulate a stream")
		f.BoolVar(&req.NeedsTools, "tools", false, "require tools")
		f.Int64Var(&req.EstimatedMicroUSD, "estimate-microusd", 0, "estimated microdollars")
		pos, err := parse(f, args, 1, "MODEL")
		if err != nil {
			return err
		}
		if req.EstimatedMicroUSD < 0 || (req.Endpoint != "/v1/chat/completions" && req.Endpoint != "/v1/responses") {
			return failure(api.ExitUsage, "choose /v1/chat/completions or /v1/responses and a non-negative estimate")
		}
		req.Model = pos[0]
		out, err := a.client.SimulateRoute(a.ctx, req)
		if err := a.control(err, api.ExitRouteFailed); err != nil {
			return err
		}
		if err := a.emit(out, ""); err != nil {
			return err
		}
		if out.Selected == nil {
			return failure(api.ExitRouteFailed, "no eligible route: %s", out.Reason)
		}
		return nil
	default:
		return a.setRoutes(f, args)
	}
}

func (a *app) setRoutes(f *flag.FlagSet, args []string) error {
	var strategy, unknown string
	var next api.RoutingPolicy
	f.StringVar(&strategy, "strategy", "", "routing strategy")
	f.StringVar(&unknown, "unknown", "", "unknown balance or price policy")
	f.StringVar(&next.ActiveOwnerID, "owner", "", "active owner ID")
	f.BoolVar(&next.FallbackConsent, "fallback-consent", false, "allow selected fallback")
	f.StringVar(&next.FallbackAccountID, "fallback-account", "", "fallback account ID")
	f.StringVar(&next.FallbackModel, "fallback-model", "", "fallback model ID")
	f.IntVar(&next.MaxAttempts, "max-attempts", 1, "maximum upstream attempts")
	f.IntVar(&next.QueueSize, "queue-size", 0, "queue capacity")
	f.IntVar(&next.QueueTimeoutMs, "queue-timeout-ms", 0, "queue wait in milliseconds")
	f.BoolVar(&next.ExperimentalMultiAccountPool, "experimental-pool", false, "experimental multi-account/key pooling; experimental and may violate TAMU policies")
	if _, err := parse(f, args, 0, ""); err != nil {
		return err
	}
	if f.NFlag() == 0 {
		return failure(api.ExitUsage, "routes set requires at least one option")
	}
	switch api.RoutingStrategy(strategy) {
	case "", api.StrategyUsageAware, api.StrategyPriority, api.StrategyWeightedRoundRobin:
	default:
		return failure(api.ExitUsage, "strategy must be usage_aware, priority or weighted_round_robin")
	}
	switch api.UnknownBalancePolicy(unknown) {
	case "", api.UnknownPolicyConservative, api.UnknownPolicyAllowWithWarn, api.UnknownPolicyBlock:
	default:
		return failure(api.ExitUsage, "unknown policy must be conservative, allow_with_warning or block")
	}
	if next.MaxAttempts < 1 || next.QueueSize < 0 || next.QueueTimeoutMs < 0 {
		return failure(api.ExitUsage, "attempts must be positive and queue limits must be non-negative")
	}
	current, err := a.client.GetRoutingPolicy(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	f.Visit(func(item *flag.Flag) {
		switch item.Name {
		case "strategy":
			current.DefaultStrategy = api.RoutingStrategy(strategy)
		case "unknown":
			current.UnknownBalancePolicy = api.UnknownBalancePolicy(unknown)
		case "owner":
			current.ActiveOwnerID = next.ActiveOwnerID
		case "fallback-consent":
			current.FallbackConsent = next.FallbackConsent
		case "fallback-account":
			current.FallbackAccountID = next.FallbackAccountID
		case "fallback-model":
			current.FallbackModel = next.FallbackModel
		case "max-attempts":
			current.MaxAttempts = next.MaxAttempts
		case "queue-size":
			current.QueueSize = next.QueueSize
		case "queue-timeout-ms":
			current.QueueTimeoutMs = next.QueueTimeoutMs
		case "experimental-pool":
			current.ExperimentalMultiAccountPool = next.ExperimentalMultiAccountPool
		}
	})
	if current.FallbackConsent && (current.FallbackAccountID == "" || current.FallbackModel == "") {
		return failure(api.ExitUsage, "fallback consent requires an account and model")
	}
	result, err := a.client.UpdateRoutingPolicy(a.ctx, current)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	msg := "Routing policy updated."
	if flagSetHas(f, "experimental-pool") {
		if result.ExperimentalMultiAccountPool {
			msg = "Routing policy updated. WARNING: Experimental multi-account/key pooling is ENABLED. This feature is experimental and may violate TAMU policies."
		} else {
			msg = "Routing policy updated. Experimental multi-account/key pooling is disabled."
		}
	}
	return a.emit(result, msg)
}

func (a *app) limits(args []string) error {
	op, args, err := subcommand("limits", args, "show", "set", "snapshot")
	if err != nil {
		return err
	}
	f := options("limits " + op)
	if op == "snapshot" {
		return a.snapshot(f, args)
	}
	count, usage := 0, ""
	var settings api.BudgetBucket
	var soft int64
	if op == "set" {
		count, usage = 1, "BUCKET"
		f.Int64Var(&settings.DailyLimitMicroUSD, "daily-microusd", 0, "daily limit in microdollars")
		f.Int64Var(&soft, "soft-microusd", -1, "soft cap in microdollars (-1 clears)")
		f.BoolVar(&settings.HardCapEnabled, "hard", false, "enforce local hard cap")
		f.IntVar(&settings.WarnThresholdPct, "warn-pct", 0, "warning threshold percentage")
		f.StringVar(&settings.ResetTimezone, "timezone", "", "IANA reset timezone")
		f.IntVar(&settings.ResetHour, "hour", 0, "reset hour (0–23)")
		f.IntVar(&settings.ResetMinute, "minute", 0, "reset minute (0–59)")
	}
	pos, err := parse(f, args, count, usage)
	if err != nil {
		return err
	}
	if op == "set" {
		if f.NFlag() == 0 {
			return failure(api.ExitUsage, "limits set requires at least one option")
		}
		if settings.DailyLimitMicroUSD < 0 || soft < -1 || settings.WarnThresholdPct < 0 || settings.WarnThresholdPct > 100 ||
			settings.ResetHour < 0 || settings.ResetHour > 23 || settings.ResetMinute < 0 || settings.ResetMinute > 59 {
			return failure(api.ExitUsage, "invalid budget amount, warning percentage or reset time")
		}
		if flagSetHas(f, "timezone") {
			if _, err := time.LoadLocation(settings.ResetTimezone); err != nil {
				return failure(api.ExitUsage, "use an IANA timezone such as America/Chicago")
			}
		}
	}
	buckets, err := a.client.ListBuckets(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	if op == "show" {
		return a.emit(buckets, "")
	}
	for _, item := range buckets {
		b := item.Bucket
		if b.ID != pos[0] {
			continue
		}
		f.Visit(func(option *flag.Flag) {
			switch option.Name {
			case "daily-microusd":
				b.DailyLimitMicroUSD = settings.DailyLimitMicroUSD
			case "soft-microusd":
				b.SoftCapMicroUSD = nil
				if soft >= 0 {
					b.SoftCapMicroUSD = &soft
				}
			case "hard":
				b.HardCapEnabled = settings.HardCapEnabled
			case "warn-pct":
				b.WarnThresholdPct = settings.WarnThresholdPct
			case "timezone":
				b.ResetTimezone = settings.ResetTimezone
			case "hour":
				b.ResetHour = settings.ResetHour
			case "minute":
				b.ResetMinute = settings.ResetMinute
			}
		})
		out, err := a.client.UpsertBucket(a.ctx, b)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		return a.emit(out, "Budget settings saved: "+out.Name)
	}
	return failure(api.ExitUsage, "unknown bucket ID %q", pos[0])
}

func (a *app) snapshot(f *flag.FlagSet, args []string) error {
	var note, captured string
	f.StringVar(&note, "note", "", "optional snapshot note")
	f.StringVar(&captured, "at", "", "capture time in RFC3339")
	pos, err := parse(f, args, 2, "BUCKET MICROUSD")
	if err != nil {
		return err
	}
	micro, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil || micro < 0 {
		return failure(api.ExitUsage, "remaining balance must be a non-negative integer in microdollars")
	}
	at := time.Now().UTC()
	if captured != "" {
		at, err = dateTime(captured)
		if err != nil {
			return err
		}
	}
	out, err := a.client.RecordSnapshot(a.ctx, api.BalanceSnapshot{BucketID: pos[0],
		CapturedAt: at, ReportedRemainingMicroUSD: micro, Provenance: api.SnapshotManual, Note: api.RedactSecrets(note)})
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	return a.emit(out, "Manual balance snapshot recorded: "+api.FormatMicroUSD(micro))
}

func flagSetHas(f *flag.FlagSet, name string) bool {
	var present bool
	f.Visit(func(item *flag.Flag) {
		if item.Name == name {
			present = true
		}
	})
	return present
}

func dateTime(val string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if parsed, err := time.Parse(layout, val); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, failure(api.ExitUsage, "expected an RFC3339 timestamp or YYYY-MM-DD")
}

func (a *app) usage(args []string) error {
	op, args, err := subcommand("usage", args, "show", "reconcile", "export")
	if err != nil {
		return err
	}
	f := options("usage " + op)
	if op == "reconcile" {
		return a.snapshot(f, args)
	}
	var q api.UsageQuery
	var from, to string
	format := "csv"
	if a.machine {
		format = "json"
	}
	f.StringVar(&q.Range, "range", "today", "today, month, 30d or custom")
	f.StringVar(&from, "from", "", "start time")
	f.StringVar(&to, "to", "", "end time")
	f.StringVar(&q.GroupBy, "group-by", "", "account, alias, model, bucket or client")
	f.StringVar(&q.OwnerID, "owner", "", "owner ID")
	f.StringVar(&q.BucketID, "bucket", "", "bucket ID")
	f.StringVar(&q.Model, "model", "", "model ID")
	f.StringVar(&q.ClientName, "client", "", "client name")
	if op == "export" {
		f.StringVar(&format, "format", format, "csv or json")
	}
	if _, err := parse(f, args, 0, ""); err != nil {
		return err
	}
	if q.Range == "custom" {
		first, err := dateTime(from)
		if err != nil {
			return err
		}
		last, err := dateTime(to)
		if err != nil {
			return err
		}
		if !first.Before(last) {
			return failure(api.ExitUsage, "the starting date must precede the ending date")
		}
		q.From, q.To = &first, &last
	} else if (q.Range != "today" && q.Range != "month" && q.Range != "30d") || from != "" || to != "" {
		return failure(api.ExitUsage, "use today, month, 30d, or custom with --from and --to")
	}
	switch q.GroupBy {
	case "", "account", "alias", "model", "bucket", "client":
	default:
		return failure(api.ExitUsage, "group by account, alias, model, bucket or client")
	}
	if op == "export" {
		if format != "csv" && format != "json" {
			return failure(api.ExitUsage, "export format must be csv or json")
		}
		data, err := a.client.ExportUsage(a.ctx, q, format)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		_, err = a.out.Write(data)
		return err
	}
	report, err := a.client.UsageReport(a.ctx, q)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	hitPct := 0.0
	if report.InputTokens > 0 {
		hitPct = float64(report.CachedTokens) * 100 / float64(report.InputTokens)
	}
	lines := []string{
		fmt.Sprintf("%s  %d requests, %d attempts, %d failures", report.Range, report.TotalRequests, report.TotalAttempts, report.TotalFailures),
		fmt.Sprintf("Estimated local cost %s  |  Est. cache savings %s  |  %d unknown  |  %s",
			api.FormatMicroUSD(report.KnownCostMicroUSD), api.FormatMicroUSD(report.CacheSavingsMicroUSD), report.UnknownCostCount, report.CoverageLabel),
		fmt.Sprintf("Processed %d  (Uncached In %d  |  Cached In %d [%.1f%% hit]  |  Output %d  |  Reasoning %d)",
			report.ProcessedTokens, report.UncachedInputTokens, report.CachedTokens, hitPct, report.OutputTokens, report.ReasoningTokens),
	}
	var breakdown []api.UsageBreakdownRow
	switch q.GroupBy {
	case "account":
		breakdown = report.ByAccount
	case "alias":
		breakdown = report.ByAlias
	case "bucket":
		breakdown = report.ByBucket
	case "client":
		breakdown = report.ByClient
	default:
		breakdown = report.ByModel
	}
	for _, row := range breakdown {
		lines = append(lines, fmt.Sprintf("%s  %d requests  %s  %d unknown  %d ms average", row.Label, row.Requests,
			api.FormatMicroUSD(row.KnownCostMicroUSD), row.UnknownCostCount, row.AvgLatencyMs))
	}
	return a.emit(report, strings.Join(lines, "\n"))
}
