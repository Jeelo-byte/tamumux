package accounting

import (
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

const chicago = "America/Chicago"

func ptr[T any](v T) *T { return &v }

func instant(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestWindowBounds(t *testing.T) {
	cases := []struct {
		name, now, tz, override, start, reset string
		hour, minute                          int
		length                                time.Duration
	}{
		{name: "ordinary CST day", now: "2026-12-22T14:00:00-06:00", start: "2026-12-22T00:00:00-06:00", reset: "2026-12-23T00:00:00-06:00", length: 24 * time.Hour},
		{name: "exactly at reset opens new window", now: "2026-12-22T00:00:00-06:00", start: "2026-12-22T00:00:00-06:00", reset: "2026-12-23T00:00:00-06:00", length: 24 * time.Hour},
		{name: "UTC date differs from Chicago date", now: "2026-12-23T03:00:00Z", start: "2026-12-22T00:00:00-06:00", reset: "2026-12-23T00:00:00-06:00", length: 24 * time.Hour},
		{name: "spring forward is 23h", now: "2026-03-08T12:00:00-05:00", start: "2026-03-08T00:00:00-06:00", reset: "2026-03-09T00:00:00-05:00", length: 23 * time.Hour},
		{name: "spring forward before transition", now: "2026-03-08T01:30:00-06:00", start: "2026-03-08T00:00:00-06:00", reset: "2026-03-09T00:00:00-05:00", length: 23 * time.Hour},
		{name: "fall back is 25h", now: "2026-11-01T12:00:00-06:00", start: "2026-11-01T00:00:00-05:00", reset: "2026-11-02T00:00:00-06:00", length: 25 * time.Hour},
		{name: "fall back repeated hour", now: "2026-11-01T01:30:00-06:00", start: "2026-11-01T00:00:00-05:00", reset: "2026-11-02T00:00:00-06:00", length: 25 * time.Hour},
		{name: "custom time before reset", now: "2026-12-22T10:00:00-06:00", hour: 18, minute: 30, start: "2026-12-21T18:30:00-06:00", reset: "2026-12-22T18:30:00-06:00", length: 24 * time.Hour},
		{name: "reset inside skipped hour moves to end of gap", now: "2026-03-08T12:00:00-05:00", hour: 2, minute: 30, start: "2026-03-08T03:00:00-05:00", reset: "2026-03-09T02:30:00-05:00", length: 23*time.Hour + 30*time.Minute},
		{name: "zone that skips midnight", now: "2023-04-28T12:00:00+03:00", tz: "Africa/Cairo", start: "2023-04-28T01:00:00+03:00", reset: "2023-04-29T00:00:00+03:00", length: 23 * time.Hour},
		{name: "invalid zone falls back to Chicago", now: "2026-12-22T14:00:00-06:00", tz: "Mars/Olympus", start: "2026-12-22T00:00:00-06:00", reset: "2026-12-23T00:00:00-06:00", length: 24 * time.Hour},
		{name: "upcoming override wins", now: "2026-12-22T14:00:00-06:00", override: "2026-12-23T00:00:00Z", start: "2026-12-21T18:00:00-06:00", reset: "2026-12-22T18:00:00-06:00", length: 24 * time.Hour},
		{name: "passed override starts window", now: "2026-12-22T20:00:00-06:00", override: "2026-12-23T00:00:00Z", start: "2026-12-22T18:00:00-06:00", reset: "2026-12-23T00:00:00-06:00", length: 6 * time.Hour},
		{name: "stale override ignored", now: "2026-12-22T14:00:00-06:00", override: "2026-12-20T00:00:00Z", start: "2026-12-22T00:00:00-06:00", reset: "2026-12-23T00:00:00-06:00", length: 24 * time.Hour},
		{name: "implausibly distant override ignored", now: "2026-12-22T14:00:00-06:00", override: "2026-12-29T00:00:00Z", start: "2026-12-22T00:00:00-06:00", reset: "2026-12-23T00:00:00-06:00", length: 24 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tz := tc.tz
			if tz == "" {
				tz = chicago
			}
			var override *time.Time
			if tc.override != "" {
				override = ptr(instant(t, tc.override))
			}
			start, reset := WindowBounds(instant(t, tc.now), tz, tc.hour, tc.minute, override)
			if !start.Equal(instant(t, tc.start)) || !reset.Equal(instant(t, tc.reset)) {
				t.Fatalf("got [%s, %s), want [%s, %s)", start, reset, tc.start, tc.reset)
			}
			if got := reset.Sub(start); got != tc.length {
				t.Fatalf("window length %s, want %s", got, tc.length)
			}
		})
	}
}

// Every instant across both DST changes must fall in exactly one window, and
// consecutive windows must meet without gaps, including after the system clock is
// corrected into the past.
func TestWindowBoundsContiguousAcrossDSTAndClockChanges(t *testing.T) {
	for _, from := range []string{"2026-03-06T00:00:00Z", "2026-10-30T00:00:00Z"} {
		base := instant(t, from)
		var prevStart, prevReset time.Time
		for i := 0; i < 5*24*4; i++ {
			now := base.Add(time.Duration(i) * 15 * time.Minute)
			start, reset := WindowBounds(now, chicago, 0, 0, nil)
			if now.Before(start) || !now.Before(reset) {
				t.Fatalf("%s outside its window [%s, %s)", now, start, reset)
			}
			if i > 0 && !start.Equal(prevStart) && !start.Equal(prevReset) {
				t.Fatalf("gap: previous reset %s, new start %s", prevReset, start)
			}
			prevStart, prevReset = start, reset
		}
		// Clock corrected backwards by one minute from the last reset: the
		// previous window must be selected again, not a new one opened.
		back, reset := WindowBounds(prevStart.Add(-time.Minute), chicago, 0, 0, nil)
		if !reset.Equal(prevStart) || !back.Before(prevStart) {
			t.Fatalf("backwards clock change picked [%s, %s)", back, reset)
		}
	}
}

func TestEstimateTokens(t *testing.T) {
	for _, tc := range []struct {
		text     string
		min, max int64
	}{
		{"", 0, 0},
		{"hello", 1, 1},
		{"The quick brown fox jumps over the lazy dog.", 9, 12},
		{"1234567890", 3, 5},
		{"こんにちは世界", 7, 7},
		{strings.Repeat("a", 400), 90, 110},
	} {
		if got := EstimateTokens(tc.text); got < tc.min || got > tc.max {
			t.Errorf("EstimateTokens(%.20q) = %d, want %d..%d", tc.text, got, tc.min, tc.max)
		}
	}
}

func TestEstimateChatPayload(t *testing.T) {
	base := `{"model":"m","messages":[{"role":"user","content":"hello there"}]}`
	baseTok, partial := EstimateChatPayloadTokens([]byte(base))
	if partial || baseTok <= 0 {
		t.Fatalf("plain text: tokens=%d partial=%v", baseTok, partial)
	}
	for _, tc := range []struct {
		name, body string
		partial    bool
	}{
		{"history", `{"messages":[{"role":"user","content":"hello there"},{"role":"assistant","content":"a previous answer"}]}`, false},
		{"tools", `{"messages":[{"role":"user","content":"hello there"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]}`, false},
		{"tool arguments", `{"messages":[{"role":"user","content":"hello there"},{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{\"city\":\"College Station\"}"}}]}]}`, false},
		{"image", `{"messages":[{"role":"user","content":[{"type":"text","text":"hello there, look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`, true},
		{"input audio", `{"messages":[{"role":"user","content":[{"type":"text","text":"hello there, listen"},{"type":"input_audio","input_audio":{"data":"AAAA"}}]}]}`, true},
	} {
		got, partial := EstimateChatPayloadTokens([]byte(tc.body))
		if got <= baseTok || partial != tc.partial {
			t.Errorf("%s: tokens=%d (base %d) partial=%v want %v", tc.name, got, baseTok, partial, tc.partial)
		}
	}

	small := `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:,A"}}]}]}`
	large := strings.Replace(small, "data:,A", "data:,"+strings.Repeat("QUFB", 20000), 1)
	a, _ := EstimateChatPayloadTokens([]byte(small))
	b, _ := EstimateChatPayloadTokens([]byte(large))
	if a != b {
		t.Errorf("media bytes were tokenised as text: %d vs %d", a, b)
	}
	for _, bad := range []string{`not json`, `{}`, `null`} {
		if _, partial := EstimateChatPayloadTokens([]byte(bad)); !partial {
			t.Errorf("%q must be partial", bad)
		}
	}
}

func TestEstimateResponsesPayload(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		partial    bool
	}{
		{"string input", `{"input":"hello there","instructions":"be brief"}`, false},
		{"null input", `{"input":null}`, false},
		{"items", `{"input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"function_call","call_id":"c","name":"f","arguments":"{\"a\":1}"},{"type":"function_call_output","call_id":"c","output":"42"}],"tools":[{"type":"function","name":"f"}]}`, false},
		{"continuation", `{"input":"more","previous_response_id":"resp_1"}`, true},
		{"image", `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"x"}]}]}`, true},
		{"hosted tool", `{"input":"hi","tools":[{"type":"web_search"}]}`, true},
		{"item reference", `{"input":[{"type":"item_reference","id":"x"}]}`, true},
	} {
		if got, partial := EstimateResponsesPayloadTokens([]byte(tc.body)); got <= 0 || partial != tc.partial {
			t.Errorf("%s: tokens=%d partial=%v, want partial=%v", tc.name, got, partial, tc.partial)
		}
	}
}

func TestComputeCost(t *testing.T) {
	price := &api.ModelPrice{InputMicroUSDPerMTok: 2_000_000, OutputMicroUSDPerMTok: 10_000_000}
	full := &api.ModelPrice{
		InputMicroUSDPerMTok: 2_000_000, OutputMicroUSDPerMTok: 10_000_000,
		CachedInputMicroUSDPerMTok: ptr(int64(500_000)), ReasoningMicroUSDPerMTok: ptr(int64(20_000_000)),
	}
	for _, tc := range []struct {
		name                     string
		in, out, cached, reasons int64
		price                    *api.ModelPrice
		want                     *int64
	}{
		{"missing price is unknown", 1000, 1000, 0, 0, nil, nil},
		{"malformed price is unknown", 1000, 1000, 0, 0, &api.ModelPrice{InputMicroUSDPerMTok: -1}, nil},
		{"one million each", 1_000_000, 1_000_000, 0, 0, price, ptr(int64(12_000_000))},
		{"included cached at input rate", 1000, 0, 400, 0, price, ptr(int64(2000))},
		{"included reasoning at output rate", 0, 1000, 0, 700, price, ptr(int64(10_000))},
		// 600*2 + 400*0.5 + 300*10 + 700*20
		{"included cached and reasoning at own rates", 1000, 1000, 400, 700, full, ptr(int64(18_400))},
		{"cached above input never goes negative", 100, 0, 400, 0, full, ptr(int64(200))},
		{"rounds half up", 1, 0, 0, 0, &api.ModelPrice{InputMicroUSDPerMTok: 500_000}, ptr(int64(1))},
		{"overflow is unknown", 1 << 62, 0, 0, 0, &api.ModelPrice{InputMicroUSDPerMTok: 1 << 62}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, prov := ComputeCost(tc.in, tc.out, tc.cached, tc.reasons, tc.price)
			if tc.want == nil {
				if got != nil || prov != api.CostUnknown {
					t.Fatalf("got %v %s, want nil unknown", got, prov)
				}
				return
			}
			if got == nil || *got != *tc.want || prov != api.CostEstimatedLocal {
				t.Fatalf("got %v %s, want %d", got, prov, *tc.want)
			}
		})
	}
}

func TestComputeCacheSavings(t *testing.T) {
	p := &api.ModelPrice{
		InputMicroUSDPerMTok:       2_000_000,
		OutputMicroUSDPerMTok:      10_000_000,
		CachedInputMicroUSDPerMTok: ptr(int64(100_000)),
	}
	// 100,000 cached tokens * ($2.00 - $0.10) / 1M = $0.19 = 190,000 microUSD.
	if got := ComputeCacheSavings(150_000, 100_000, p); got != 190_000 {
		t.Fatalf("ComputeCacheSavings = %d, want 190000", got)
	}
	// Clamped to inputTok when cached > input.
	if got := ComputeCacheSavings(50_000, 100_000, p); got != 95_000 {
		t.Fatalf("clamped ComputeCacheSavings = %d, want 95000", got)
	}
	// Nil price or missing cached rate -> 0.
	if got := ComputeCacheSavings(100_000, 50_000, nil); got != 0 {
		t.Fatalf("nil price savings = %d, want 0", got)
	}
	if got := ComputeCacheSavings(100_000, 50_000, &api.ModelPrice{InputMicroUSDPerMTok: 2_000_000}); got != 0 {
		t.Fatalf("no cached rate savings = %d, want 0", got)
	}
	// Negative rates, cached > input rate, zero/negative tokens, half-up rounding, overflow.
	if got := ComputeCacheSavings(100_000, 50_000, &api.ModelPrice{InputMicroUSDPerMTok: -1, CachedInputMicroUSDPerMTok: ptr(int64(0))}); got != 0 {
		t.Fatalf("negative input rate = %d, want 0", got)
	}
	if got := ComputeCacheSavings(100_000, 50_000, &api.ModelPrice{InputMicroUSDPerMTok: 100, CachedInputMicroUSDPerMTok: ptr(int64(200))}); got != 0 {
		t.Fatalf("cached > input rate = %d, want 0", got)
	}
	if got := ComputeCacheSavings(0, 50_000, p); got != 0 {
		t.Fatalf("zero input = %d, want 0", got)
	}
	if got := ComputeCacheSavings(1, 1, &api.ModelPrice{InputMicroUSDPerMTok: 500_000, CachedInputMicroUSDPerMTok: ptr(int64(0))}); got != 1 {
		t.Fatalf("half-up rounding = %d, want 1", got)
	}
	if got := ComputeCacheSavings(1<<62, 1<<62, &api.ModelPrice{InputMicroUSDPerMTok: 1 << 62, CachedInputMicroUSDPerMTok: ptr(int64(0))}); got != 0 {
		t.Fatalf("overflow = %d, want 0", got)
	}
}

func TestLongContextTieredPricing(t *testing.T) {
	p := LookupDefaultPrice("gpt-5.4", api.BucketCommercialCloud)
	if p == nil || p.LongContextThresholdTokens == nil || *p.LongContextThresholdTokens != 272_000 {
		t.Fatalf("expected gpt-5.4 long-context threshold 272000, got %+v", p)
	}
	// At threshold (272k): standard rates ($2.50 in / $0.25 cached / $15 out).
	shortCost, _ := ComputeCost(272_000, 1_000, 200_000, 0, p)
	// 72k * $2.50 + 200k * $0.25 + 1k * $15 = 180_000 + 50_000 + 15_000 = 245_000
	if shortCost == nil || *shortCost != 245_000 {
		t.Fatalf("at-threshold cost = %v, want 245000", shortCost)
	}
	// Above threshold (300k): long rates ($5.00 in / $0.50 cached / $22.50 out).
	longCost, _ := ComputeCost(300_000, 1_000, 200_000, 0, p)
	// 100k * $5.00 + 200k * $0.50 + 1k * $22.50 = 500_000 + 100_000 + 22_500 = 622_500
	if longCost == nil || *longCost != 622_500 {
		t.Fatalf("long-context cost = %v, want 622500", longCost)
	}
	// Cache savings above threshold: 200k * ($5.00 - $0.50) = 900_000.
	if saved := ComputeCacheSavings(300_000, 200_000, p); saved != 900_000 {
		t.Fatalf("long-context cache savings = %d, want 900000", saved)
	}
}

func testBucket() api.BudgetBucket {
	return api.BudgetBucket{ID: "b", DailyLimitMicroUSD: 20_000_000, ResetTimezone: chicago, WarnThresholdPct: 80}
}

func TestSnapshotProjectionReferenceExample(t *testing.T) {
	now := instant(t, "2026-12-22T16:00:00-06:00")
	first := &api.BalanceSnapshot{ReportedRemainingMicroUSD: 14_000_000, CapturedAt: instant(t, "2026-12-22T14:00:00-06:00"), Provenance: api.SnapshotManual}
	// $5 of window spend includes $4.40 from before the snapshot.
	st := ComputeBucketStatus(testBucket(), first, 5_000_000, 600_000, 250_000, false, 1, now)
	if st.ProjectedRemainingMicroUSD == nil || *st.ProjectedRemainingMicroUSD != 13_400_000 {
		t.Fatalf("projected %v, want 13400000", st.ProjectedRemainingMicroUSD)
	}
	if api.FormatMicroUSD(*st.ProjectedRemainingMicroUSD) != "$13.40" {
		t.Fatal("wrong display value")
	}
	if *st.SnapshotAgeSeconds != 7200 || !strings.HasPrefix(st.EvidenceLabel, "Manual snapshot") || st.ActiveReservedMicroUSD != 250_000 {
		t.Fatalf("bad evidence: %+v", st)
	}

	second := &api.BalanceSnapshot{ReportedRemainingMicroUSD: 12_900_000, CapturedAt: instant(t, "2026-12-22T15:30:00-06:00"), Provenance: api.SnapshotTAMUReported}
	st = ComputeBucketStatus(testBucket(), second, 5_000_000, 0, 0, false, 0, now)
	if *st.ProjectedRemainingMicroUSD != 12_900_000 || st.LocalSpendWindowMicroUSD != 5_000_000 {
		t.Fatalf("superseding snapshot double-debited: %+v", st)
	}
	if !strings.HasPrefix(st.EvidenceLabel, "TAMU reported as of") {
		t.Fatal(st.EvidenceLabel)
	}
}

func TestBucketStatusEvidenceAndLimits(t *testing.T) {
	now := instant(t, "2026-12-22T16:00:00-06:00")

	st := ComputeBucketStatus(testBucket(), nil, 3_000_000, 0, 0, true, 0, now)
	if st.ProjectedRemainingMicroUSD != nil || st.RemainingFraction != nil || st.LocalSpendWindowMicroUSD != 3_000_000 {
		t.Fatalf("balance claimed without evidence: %+v", st)
	}
	if !st.HasUnknownCosts || !strings.HasPrefix(st.CoverageLabel, "Partial") || st.WarningTriggered || st.HardStopped {
		t.Fatalf("bad labels: %+v", st)
	}

	yesterday := &api.BalanceSnapshot{ReportedRemainingMicroUSD: 1, CapturedAt: now.Add(-24 * time.Hour)}
	if st = ComputeBucketStatus(testBucket(), yesterday, 0, 0, 0, false, 0, now); st.LatestSnapshot != nil {
		t.Fatal("snapshot from a previous window survived the reset")
	}

	if st = ComputeBucketStatus(testBucket(), nil, 25_000_000, 0, 0, false, 0, now); !st.WarningTriggered || st.HardStopped {
		t.Fatalf("estimated limits must warn, not stop, by default: %+v", st)
	}
	hard := testBucket()
	hard.HardCapEnabled = true
	if st = ComputeBucketStatus(hard, nil, 20_000_000, 0, 0, false, 0, now); !st.HardStopped {
		t.Fatal("opted-in hard cap ignored")
	}
	if st = ComputeBucketStatus(testBucket(), nil, 16_000_000, 0, 0, false, 0, now); !st.WarningTriggered {
		t.Fatal("80% threshold missed")
	}
	soft := testBucket()
	soft.SoftCapMicroUSD = ptr(int64(1_000_000))
	if st = ComputeBucketStatus(soft, nil, 1_000_000, 0, 0, false, 0, now); !st.WarningTriggered || st.HardStopped {
		t.Fatal("soft cap must warn only")
	}

	exhausted := testBucket()
	exhausted.ExhaustedUntil = ptr(now.Add(time.Hour))
	if !ComputeBucketStatus(exhausted, nil, 0, 0, 0, false, 0, now).HardStopped {
		t.Fatal("explicit exhaustion ignored")
	}
	if ComputeBucketStatus(exhausted, nil, 0, 0, 0, false, 0, now.Add(time.Hour)).HardStopped {
		t.Fatal("bucket did not re-enable at its reset")
	}
}

func TestExportsAreSanitized(t *testing.T) {
	const canary = "sk-canary-0123456789abcdef"
	rep := api.UsageReport{
		Range: "today", TotalRequests: 2, KnownCostMicroUSD: 1_234_567, UnknownCostCount: 1,
		Buckets: []api.BucketStatus{{LatestSnapshot: &api.BalanceSnapshot{Note: "private note " + canary}}},
		ByModel: []api.UsageBreakdownRow{{Key: "=HYPERLINK(1)", Label: "model"}},
		ByAlias: []api.UsageBreakdownRow{{Key: "k", Label: canary}, {Key: "k2", Label: "desk-laptop"}},
	}
	csvData, err := ExportUsageCSV(rep)
	if err != nil {
		t.Fatal(err)
	}
	jsonData, err := ExportUsageJSON(rep)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"csv": string(csvData), "json": string(jsonData)} {
		if strings.Contains(data, "canary") || strings.Contains(data, "private note") {
			t.Errorf("%s export leaked: %s", name, data)
		}
		if !strings.Contains(data, "desk-laptop") {
			t.Errorf("%s export mangled an ordinary alias", name)
		}
	}
	rows, err := csv.NewReader(strings.NewReader(string(csvData))).ReadAll()
	if err != nil || len(rows) != 5 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	if rows[1][14] != "1.234567" || rows[2][4] != "'=HYPERLINK(1)" {
		t.Fatalf("bad cells: %v / %v", rows[1], rows[2])
	}
	if len(rows[0]) != 23 || rows[0][19] != "uncached_input_tokens" || rows[0][20] != "processed_tokens" || rows[0][21] != "cache_savings_microusd" || rows[0][22] != "cache_savings_usd" {
		t.Fatalf("unexpected extended CSV headers: %v", rows[0])
	}
	if !json.Valid(jsonData) || rep.ByAlias[0].Label != canary || rep.Buckets[0].LatestSnapshot.Note == "" {
		t.Fatal("export produced invalid JSON or modified its input")
	}
}
