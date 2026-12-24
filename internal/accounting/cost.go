package accounting

import (
	"math/big"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

const tokensPerPriceUnit = 1_000_000

// effectiveRates selects standard or long-context tiered rates based on inputTok.
func effectiveRates(inputTok int64, price *api.ModelPrice) (inRate, outRate int64, cachedRatePtr *int64) {
	inRate = price.InputMicroUSDPerMTok
	outRate = price.OutputMicroUSDPerMTok
	cachedRatePtr = price.CachedInputMicroUSDPerMTok
	if price.LongContextThresholdTokens != nil && *price.LongContextThresholdTokens > 0 && inputTok > *price.LongContextThresholdTokens {
		if price.LongInputMicroUSDPerMTok != nil {
			inRate = *price.LongInputMicroUSDPerMTok
			// Never silently reuse a short-context cached rate when the long-context
			// input rate changed without an explicit long-context cached rate.
			cachedRatePtr = price.LongCachedInputMicroUSDPerMTok
		} else if price.LongCachedInputMicroUSDPerMTok != nil {
			cachedRatePtr = price.LongCachedInputMicroUSDPerMTok
		}
		if price.LongOutputMicroUSDPerMTok != nil {
			outRate = *price.LongOutputMicroUSDPerMTok
		}
	}
	return inRate, outRate, cachedRatePtr
}

// ComputeCost returns the cost in integer microdollars, rounded half up once
// after summing every component.
//
// OpenAI-style usage reports cached tokens inside inputTok and reasoning tokens
// inside outputTok, so both are carved out before pricing rather than added on
// top. A missing cached or reasoning rate bills those tokens at the ordinary
// input or output rate. When LongContextThresholdTokens is set and inputTok
// exceeds it, the long-context tier rates apply.
//
// A nil (or malformed) price yields nil and CostUnknown, never a zero cost.
func ComputeCost(inputTok, outputTok, cachedTok, reasoningTok int64, price *api.ModelPrice) (*int64, api.CostProvenance) {
	if price == nil {
		return nil, api.CostUnknown
	}
	inRate, outRate, cachedPtr := effectiveRates(inputTok, price)
	cachedRate, reasoningRate := inRate, outRate
	if cachedPtr != nil {
		cachedRate = *cachedPtr
	}
	if price.ReasoningMicroUSDPerMTok != nil {
		reasoningRate = *price.ReasoningMicroUSDPerMTok
	}
	if inRate < 0 || outRate < 0 || cachedRate < 0 || reasoningRate < 0 {
		return nil, api.CostUnknown
	}
	inputTok, outputTok = max(0, inputTok), max(0, outputTok)
	cachedTok, reasoningTok = max(0, cachedTok), max(0, reasoningTok)

	sum := new(big.Int)
	add := func(tok, rate int64) {
		sum.Add(sum, new(big.Int).Mul(big.NewInt(tok), big.NewInt(rate)))
	}
	add(max(0, inputTok-cachedTok), inRate)
	add(cachedTok, cachedRate)
	add(max(0, outputTok-reasoningTok), outRate)
	add(reasoningTok, reasoningRate)

	sum.Add(sum, big.NewInt(tokensPerPriceUnit/2))
	sum.Quo(sum, big.NewInt(tokensPerPriceUnit))
	if !sum.IsInt64() {
		return nil, api.CostUnknown
	}
	cost := sum.Int64()
	return &cost, api.CostEstimatedLocal
}

// ComputeCacheSavings returns the estimated microdollar savings from prompt
// caching: min(cachedTok, inputTok) * (inputRate - cachedRate) / 1_000_000,
// rounded half up. Uses long-context tier rates when inputTok exceeds the
// model's threshold. Returns 0 when no discount applies or price is unknown.
func ComputeCacheSavings(inputTok, cachedTok int64, price *api.ModelPrice) int64 {
	if price == nil {
		return 0
	}
	inRate, _, cachedPtr := effectiveRates(inputTok, price)
	if cachedPtr == nil {
		return 0
	}
	if inRate < 0 || *cachedPtr < 0 {
		return 0
	}
	discount := inRate - *cachedPtr
	if discount <= 0 || inputTok <= 0 || cachedTok <= 0 {
		return 0
	}
	effectiveCached := min(inputTok, cachedTok)
	sum := new(big.Int).Mul(big.NewInt(effectiveCached), big.NewInt(discount))
	sum.Add(sum, big.NewInt(tokensPerPriceUnit/2))
	sum.Quo(sum, big.NewInt(tokensPerPriceUnit))
	if !sum.IsInt64() {
		return 0
	}
	return sum.Int64()
}

// ComputeBucketStatus applies the TAMU_REFERENCE.md evidence hierarchy.
//
// With a balance snapshot from the current window:
//
//	projected_remaining = snapshot.reported_remaining - spendSinceSnap
//
// Spend before the snapshot is already inside the reported number, so a newer
// snapshot replaces the baseline without debiting anything twice.
//
// Without one the true balance is unknown: projected remaining stays nil and
// local spend and the configured limit are shown separately. An opted-in hard
// cap still applies to observed local spend.
//
// Active reservations are reported next to the projection, not folded into it.
func ComputeBucketStatus(bucket api.BudgetBucket, snap *api.BalanceSnapshot, windowSpend, spendSinceSnap, activeReserved int64, hasUnknown bool, activeInFlight int, now time.Time) api.BucketStatus {
	start, reset := WindowBounds(now, bucket.ResetTimezone, bucket.ResetHour, bucket.ResetMinute, bucket.ServerResetOverrideAt)
	st := api.BucketStatus{
		Bucket:                   bucket,
		WindowStart:              start,
		ResetAt:                  reset,
		SecondsUntilReset:        max(0, int64(reset.Sub(now)/time.Second)),
		LocalSpendWindowMicroUSD: windowSpend,
		ActiveReservedMicroUSD:   activeReserved,
		HasUnknownCosts:          hasUnknown,
		ActiveInFlight:           activeInFlight,
		CoverageLabel:            "Estimated local cost",
		EvidenceLabel:            "No balance snapshot in this window; local spend and configured limit shown separately",
	}
	if hasUnknown {
		st.CoverageLabel = "Partial: some requests have unknown cost"
	}

	limit := bucket.DailyLimitMicroUSD
	left := limit - windowSpend // locally observed headroom, not a balance claim
	if snap != nil && !snap.CapturedAt.Before(start) && snap.CapturedAt.Before(reset) {
		copied := *snap
		st.LatestSnapshot = &copied
		age := max(0, int64(now.Sub(snap.CapturedAt)/time.Second))
		st.SnapshotAgeSeconds = &age
		st.LocalSpendSinceSnapshotMicroUSD = spendSinceSnap

		projected := snap.ReportedRemainingMicroUSD - spendSinceSnap
		st.ProjectedRemainingMicroUSD = &projected
		left = projected
		if limit > 0 {
			frac := min(1, max(0, float64(projected)/float64(limit)))
			st.RemainingFraction = &frac
		}
		if snap.Provenance == api.SnapshotTAMUReported {
			st.EvidenceLabel = "TAMU reported as of " + snap.CapturedAt.In(start.Location()).Format("2006-01-02 15:04 MST")
		} else {
			st.EvidenceLabel = "Manual snapshot as of " + snap.CapturedAt.In(start.Location()).Format("2006-01-02 15:04 MST")
		}
	}

	if limit > 0 && bucket.WarnThresholdPct > 0 {
		used := new(big.Int).Mul(big.NewInt(limit-left), big.NewInt(100))
		threshold := new(big.Int).Mul(big.NewInt(limit), big.NewInt(int64(bucket.WarnThresholdPct)))
		st.WarningTriggered = used.Cmp(threshold) >= 0
	}
	if bucket.SoftCapMicroUSD != nil && windowSpend >= *bucket.SoftCapMicroUSD {
		st.WarningTriggered = true
	}
	exhausted := bucket.ExhaustedUntil != nil && bucket.ExhaustedUntil.After(now)
	st.HardStopped = exhausted || (bucket.HardCapEnabled && left <= 0)
	if st.HardStopped {
		st.WarningTriggered = true
	}
	return st
}
