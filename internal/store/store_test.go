package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func ptr[T any](v T) *T { return &v }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func instant(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	must(t, err)
	return v
}

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	// Spaces and non-ASCII characters are normal in Windows profile paths.
	path := filepath.Join(t.TempDir(), "José data", "tamumux.db")
	s, err := Open(path)
	must(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func addAccount(t *testing.T, s *Store, id string) api.Account {
	t.Helper()
	a, err := s.UpsertAccount(api.Account{
		ID: id, OwnerID: DefaultOwnerID, BudgetBucketID: DefaultCommercialBucketID, Name: id,
		BaseURL: "https://chat-api.tamu.ai", Enabled: true, AllowedModels: []string{"m"},
		ModelAliases: map[string]string{"fast": "m"},
	})
	must(t, err)
	return a
}

func settle(t *testing.T, s *Store, id string, at time.Time, cost *int64, status api.AttemptStatus) {
	t.Helper()
	must(t, s.FinalizeAttempt(api.AttemptRecord{
		ID: id, BucketID: DefaultCommercialBucketID, BucketKey: api.BucketCommercialCloud, AccountID: "a", AccountName: "Account",
		CredentialID: "c", CredentialAlias: "key", UpstreamModel: "m", ClientName: "cline", Status: status,
		StartedAt: at, FinishedAt: &at, InputTokens: 100, OutputTokens: 10, TokenProvenance: api.TokenMeasured,
		CostMicroUSD: cost, LatencyMs: 100,
	}))
}

func TestOpenSeedsDefaultsOnceWithPragmas(t *testing.T) {
	s, path := openTest(t)
	for pragma, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "5000", "foreign_keys": "1", "user_version": "4"} {
		var got string
		must(t, s.db.QueryRow("PRAGMA "+pragma).Scan(&got))
		if got != want {
			t.Errorf("%s = %s, want %s", pragma, got, want)
		}
	}
	owner, err := s.GetOwner(DefaultOwnerID)
	must(t, err)
	if owner.Kind != api.OwnerIndividual || owner.Name != "Default" || owner.LocalKeyVaultRef != "local_bearer_key" || owner.ActiveCredentialID != "" {
		t.Fatalf("default owner: %+v", owner)
	}
	want := map[string]int64{DefaultCommercialBucketID: 20_000_000, DefaultHostedBucketID: 100_000_000, DefaultUnknownBucketID: 0}
	buckets, err := s.ListBuckets()
	must(t, err)
	if len(buckets) != len(want) {
		t.Fatalf("%d buckets", len(buckets))
	}
	for _, b := range buckets {
		if b.DailyLimitMicroUSD != want[b.ID] || b.ResetTimezone != "America/Chicago" || b.ResetHour != 0 ||
			b.HardCapEnabled || b.WarnThresholdPct != 80 {
			t.Errorf("bad default bucket %+v", b)
		}
	}
	p, err := s.GetRoutingPolicy()
	must(t, err)
	if p.DefaultStrategy != api.StrategyUsageAware || p.UnknownBalancePolicy != api.UnknownPolicyConservative || p.FallbackConsent {
		t.Fatalf("bad default policy %+v", p)
	}

	b := buckets[0]
	b.DailyLimitMicroUSD = 7
	_, err = s.UpsertBucket(b)
	must(t, err)
	must(t, s.Close())
	s2, err := Open(path)
	must(t, err)
	defer s2.Close()
	if got, _ := s2.GetBucket(b.ID); got.DailyLimitMicroUSD != 7 {
		t.Fatal("reopening overwrote user settings")
	}
}

func TestNewerSchemaIsRefused(t *testing.T) {
	s, path := openTest(t)
	_, err := s.db.Exec("PRAGMA user_version = 99")
	must(t, err)
	must(t, s.Close())
	if s2, err := Open(path); err == nil {
		_ = s2.Close()
		t.Fatal("opened a database from a newer version")
	}
}

func TestInMemoryStore(t *testing.T) {
	s, err := Open(":memory:")
	must(t, err)
	defer s.Close()
	addAccount(t, s, "a")
	if _, err := s.QueryUsage(api.UsageQuery{}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestAccountAndCredentialCRUD(t *testing.T) {
	s, _ := openTest(t)
	a := addAccount(t, s, "a")
	if a.Weight != 1 || a.ModelAliases["fast"] != "m" || a.CreatedAt.IsZero() {
		t.Fatalf("bad round trip %+v", a)
	}
	a.Name = "renamed"
	a, err := s.UpsertAccount(a)
	must(t, err)
	c, err := s.UpsertCredential(api.Credential{AccountID: "a", Alias: "tamu_personal", VaultRef: "tamumux/default/k", HasSecret: true, Enabled: true})
	must(t, err)
	if c.ID == "" || c.State != api.CredStateActive {
		t.Fatalf("bad credential %+v", c)
	}
	must(t, s.TouchCredentialUsed(c.ID, instant(t, "2026-12-22T10:00:00Z")))

	until := instant(t, "2026-12-22T12:00:00Z")
	must(t, s.UpdateCredentialHealth(c.ID, api.CredStateCooldown, &until, "http_503"))
	must(t, s.UpdateCredentialHealth(c.ID, api.CredStateCooldown, ptr(until.Add(-time.Hour)), "http_503"))
	if c, _ = s.GetCredential(c.ID); !c.CooldownUntil.Equal(until) || c.LastUsedAt == nil {
		t.Fatalf("cooldown was shortened: %+v", c)
	}
	must(t, s.UpdateCredentialHealth(c.ID, api.CredStateInvalid, nil, "http_401"))
	must(t, s.UpdateCredentialHealth(c.ID, api.CredStateCooldown, &until, "http_503"))
	if c, _ = s.GetCredential(c.ID); c.State != api.CredStateInvalid || c.CooldownUntil != nil {
		t.Fatalf("cooldown revived an invalid key: %+v", c)
	}

	must(t, s.DeleteAccount("a"))
	if _, err := s.GetCredential(c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("credential survived its account: %v", err)
	}
	if err := s.DeleteAccount("a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := s.UpsertCredential(api.Credential{AccountID: "missing", Alias: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("orphan credential: %v", err)
	}
}

func TestStoreEnforcesOwnerIsolation(t *testing.T) {
	s, _ := openTest(t)
	other, err := s.UpsertOwner(api.Owner{ID: "other", Name: "Other"})
	must(t, err)
	for _, b := range DefaultTAMUBuckets(other.ID) {
		_, err := s.UpsertBucket(b)
		must(t, err)
	}
	_, err = s.UpsertAccount(api.Account{OwnerID: other.ID, BudgetBucketID: DefaultCommercialBucketID, Name: "x"})
	if !errors.Is(err, ErrIsolation) {
		t.Errorf("account joined another owner's bucket: %v", err)
	}
	_, err = s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, BucketKey: api.BucketCommercialCloud})
	must(t, err)
	b, err := s.GetBucket(DefaultCommercialBucketID)
	must(t, err)
	b.OwnerID = other.ID
	if _, err = s.UpsertBucket(b); !errors.Is(err, ErrIsolation) {
		t.Errorf("bucket changed owner: %v", err)
	}

	pool, err := s.UpsertOwner(api.Owner{ID: "pool", Name: "Pool", Kind: api.OwnerOrgPool, InstitutionalApprovalRef: "MOU-1"})
	must(t, err)
	for i := 0; i < 2; i++ {
		_, err = s.UpsertBucket(api.BudgetBucket{OwnerID: pool.ID, BucketKey: api.BucketCommercialCloud})
		must(t, err)
	}
	pool.Kind = api.OwnerIndividual
	_, err = s.UpsertOwner(pool)
	must(t, err)
}

func TestPriceVersions(t *testing.T) {
	s, _ := openTest(t)
	jan, jun := instant(t, "2026-01-01T00:00:00Z"), instant(t, "2026-06-01T00:00:00Z")
	for _, p := range []api.ModelPrice{
		{ModelID: "m", EffectiveFrom: jan, InputMicroUSDPerMTok: 1},
		{ModelID: "m", EffectiveFrom: jun, InputMicroUSDPerMTok: 2},
		{ModelID: "m", EffectiveFrom: jun, InputMicroUSDPerMTok: 3},
		{ModelID: "m", BucketKey: api.BucketTAMUSHosted, EffectiveFrom: jan, InputMicroUSDPerMTok: 9, CachedInputMicroUSDPerMTok: ptr(int64(0))},
	} {
		_, err := s.UpsertModelPrice(p)
		must(t, err)
	}
	check := func(want int64, p *api.ModelPrice, err error) {
		t.Helper()
		must(t, err)
		if (p == nil) != (want == 0) || (p != nil && p.InputMicroUSDPerMTok != want) {
			t.Errorf("price %+v, want %d", p, want)
		}
	}
	p, err := s.FindEffectivePrice("m", jan.Add(-time.Second))
	check(0, p, err)
	p, err = s.FindEffectivePrice("m", jun)
	check(3, p, err)
	p, err = s.FindEffectivePrice("missing", jun)
	check(0, p, err)
	p, err = s.FindEffectivePriceForBucket("m", api.BucketTAMUSHosted, jun)
	check(9, p, err)
	if p.CachedInputMicroUSDPerMTok == nil {
		t.Error("an explicit zero cached rate was lost")
	}
	p, err = s.FindEffectivePriceForBucket("m", api.BucketCommercialCloud, jan)
	check(1, p, err)
}

func TestFinalizeIsIdempotent(t *testing.T) {
	s, _ := openTest(t)
	at := instant(t, "2026-12-22T15:00:00-06:00")
	day := func() (int64, int64) {
		spend, unknown, err := s.SumWindowSpend(DefaultCommercialBucketID, at.Add(-time.Hour), at.Add(time.Hour))
		must(t, err)
		return spend, unknown
	}
	must(t, s.CreateAttempt(api.AttemptRecord{ID: "x", BucketID: DefaultCommercialBucketID, StartedAt: at, ReservedMicroUSD: 500}))
	if spend, unknown := day(); spend != 0 || unknown != 0 {
		t.Fatal("a reservation counted as spend")
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.FinalizeAttempt(api.AttemptRecord{ID: "x", RequestID: "r", Status: api.AttemptCompleted, FinishedAt: &at, CostMicroUSD: ptr(int64(600_000))}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	must(t, s.FinalizeAttempt(api.AttemptRecord{ID: "x", Status: api.AttemptFailed, FinishedAt: &at, CostMicroUSD: ptr(int64(9_000_000))}))
	must(t, s.CreateAttempt(api.AttemptRecord{ID: "x", BucketID: DefaultCommercialBucketID, StartedAt: at}))
	if spend, _ := day(); spend != 600_000 {
		t.Fatalf("spend %d after duplicate finalize, want 600000", spend)
	}
	got, err := s.GetAttempt("x")
	must(t, err)
	if got.Status != api.AttemptCompleted || !got.Finalized || got.RequestID != "r" || got.ReservedMicroUSD != 500 {
		t.Fatalf("duplicate changed the record: %+v", got)
	}
}

func TestUnknownCostIsNeverZero(t *testing.T) {
	s, _ := openTest(t)
	at := instant(t, "2026-12-22T15:00:00-06:00")
	settle(t, s, "priced", at, ptr(int64(100)), api.AttemptCompleted)
	settle(t, s, "unpriced", at, nil, api.AttemptCompleted)
	settle(t, s, "interrupted", at, nil, api.AttemptUncertain)
	settle(t, s, "rejected", at, nil, api.AttemptRejected)
	spend, unknown, err := s.SumWindowSpend(DefaultCommercialBucketID, at, at.Add(time.Second))
	must(t, err)
	if spend != 100 || unknown != 2 {
		t.Fatalf("spend=%d unknown=%d, want 100 and 2", spend, unknown)
	}
	must(t, s.FinalizeAttempt(api.AttemptRecord{ID: "contradiction", FinishedAt: &at, CostMicroUSD: ptr(int64(0)), CostProvenance: api.CostUnknown}))
	if a, _ := s.GetAttempt("contradiction"); a.CostMicroUSD != nil {
		t.Fatal("unknown cost stored as a number")
	}
}

func TestSnapshotLedgerReferenceExample(t *testing.T) {
	s, _ := openTest(t)
	two := instant(t, "2025-12-22T14:00:00-06:00")
	project := func(now time.Time) api.BucketStatus {
		t.Helper()
		b, err := s.GetBucket(DefaultCommercialBucketID)
		must(t, err)
		st, err := s.BucketStatus(b, 0, 0, now)
		must(t, err)
		return st
	}
	settle(t, s, "yesterday", two.Add(-24*time.Hour), ptr(int64(3_000_000)), api.AttemptCompleted)
	settle(t, s, "before", two.Add(-time.Hour), ptr(int64(5_000_000)), api.AttemptCompleted)
	settle(t, s, "same instant", two, ptr(int64(250_000)), api.AttemptCompleted)
	if st := project(two); st.ProjectedRemainingMicroUSD != nil || st.LocalSpendWindowMicroUSD != 5_250_000 {
		t.Fatalf("without snapshot: %+v", st)
	}

	_, err := s.RecordSnapshot(api.BalanceSnapshot{BucketID: DefaultCommercialBucketID, ReportedRemainingMicroUSD: 14_000_000, CapturedAt: two})
	must(t, err)
	settle(t, s, "after 1", two.Add(10*time.Minute), ptr(int64(400_000)), api.AttemptCompleted)
	settle(t, s, "after 2", two.Add(20*time.Minute), ptr(int64(200_000)), api.AttemptCompleted)
	if st := project(two.Add(time.Hour)); *st.ProjectedRemainingMicroUSD != 13_400_000 {
		t.Fatalf("projected %s, want $13.40", api.FormatMicroUSD(*st.ProjectedRemainingMicroUSD))
	}

	_, err = s.RecordSnapshot(api.BalanceSnapshot{BucketID: DefaultCommercialBucketID, ReportedRemainingMicroUSD: 12_900_000, CapturedAt: two.Add(30 * time.Minute)})
	must(t, err)
	st := project(two.Add(time.Hour))
	if *st.ProjectedRemainingMicroUSD != 12_900_000 {
		t.Fatalf("projected %s, want $12.90", api.FormatMicroUSD(*st.ProjectedRemainingMicroUSD))
	}
	if st.LocalSpendWindowMicroUSD != 5_850_000 {
		t.Fatalf("superseding snapshot altered local spend: %d", st.LocalSpendWindowMicroUSD)
	}
	settle(t, s, "after 3", two.Add(40*time.Minute), ptr(int64(100_000)), api.AttemptCompleted)
	if st := project(two.Add(time.Hour)); *st.ProjectedRemainingMicroUSD != 12_800_000 {
		t.Fatalf("projection after second snapshot: %d", *st.ProjectedRemainingMicroUSD)
	}
	if history, _ := s.ListSnapshots(DefaultCommercialBucketID); len(history) != 2 {
		t.Fatalf("history has %d snapshots", len(history))
	}
	if st := project(two.Add(24 * time.Hour)); st.LatestSnapshot != nil || st.LocalSpendWindowMicroUSD != 0 {
		t.Fatalf("state leaked past the reset: %+v", st)
	}
}

func TestSpendWindowsAcrossDST(t *testing.T) {
	s, _ := openTest(t)
	b, err := s.GetBucket(DefaultCommercialBucketID)
	must(t, err)
	for i, tc := range []struct{ first, last, next string }{
		{"2026-03-08T00:00:00-06:00", "2026-03-08T23:59:59-05:00", "2026-03-09T00:00:00-05:00"},
		{"2026-11-01T00:00:00-05:00", "2026-11-01T23:59:59-06:00", "2026-11-02T00:00:00-06:00"},
	} {
		for j, at := range []string{tc.first, tc.last, tc.next} {
			settle(t, s, fmt.Sprintf("%d-%d", i, j), instant(t, at), ptr(int64(1)), api.AttemptCompleted)
		}
		st, err := s.BucketStatus(b, 0, 0, instant(t, tc.last))
		must(t, err)
		if st.LocalSpendWindowMicroUSD != 2 {
			t.Errorf("DST day %s: spend %d, want 2", tc.first, st.LocalSpendWindowMicroUSD)
		}
	}
}

func TestBackfillUnknownCosts(t *testing.T) {
	s, _ := openTest(t)
	now := instant(t, "2026-12-22T15:00:00-06:00")
	mk := func(id, model string, prov api.TokenProvenance) {
		must(t, s.FinalizeAttempt(api.AttemptRecord{
			ID: id, BucketID: DefaultCommercialBucketID, BucketKey: api.BucketCommercialCloud,
			UpstreamModel: model, Status: api.AttemptCompleted, StartedAt: now, FinishedAt: &now,
			InputTokens: 1_000_000, OutputTokens: 1_000_000, TokenProvenance: prov,
		}))
	}
	// Settled before the catalog existed: known model, unknown model, partial tokens.
	mk("known", "protected.gpt-4.1", api.TokenMeasured)
	mk("unknown", "protected.unpriced-model", api.TokenMeasured)
	mk("partial", "protected.gpt-4.1", api.TokenPartial)
	mk("unlisted", "protected.gpt-5.5-mini", api.TokenMeasured)

	n, err := s.BackfillUnknownCosts()
	must(t, err)
	if n != 1 {
		t.Fatalf("backfilled %d rows, want 1", n)
	}
	a, err := s.GetAttempt("known")
	must(t, err)
	if a.CostMicroUSD == nil || *a.CostMicroUSD != 10_000_000 || a.CostProvenance != api.CostEstimatedLocal {
		t.Fatalf("known attempt cost = %v (%s), want 10000000 estimated", a.CostMicroUSD, a.CostProvenance)
	}
	for _, id := range []string{"unknown", "partial", "unlisted"} {
		a, err := s.GetAttempt(id)
		must(t, err)
		if a.CostMicroUSD != nil || a.CostProvenance != api.CostUnknown {
			t.Fatalf("%s attempt cost = %v (%s), want unknown", id, a.CostMicroUSD, a.CostProvenance)
		}
	}
	// Idempotent.
	if n, err := s.BackfillUnknownCosts(); err != nil || n != 0 {
		t.Fatalf("second backfill = %d, %v; want 0, nil", n, err)
	}
	// A dated override applies to eligible unknown rows only, even when a
	// more recent rate exists by the time the daemon restarts.
	mk("estimated", "protected.gpt-4.1", api.TokenEstimated)
	for _, p := range []api.ModelPrice{
		{ModelID: "protected.gpt-4.1", EffectiveFrom: now, InputMicroUSDPerMTok: 42},
		{ModelID: "protected.gpt-4.1", EffectiveFrom: now.Add(time.Hour), InputMicroUSDPerMTok: 99},
	} {
		_, err := s.UpsertModelPrice(p)
		must(t, err)
	}
	n, err = s.BackfillUnknownCosts()
	must(t, err)
	if n != 1 {
		t.Fatalf("backfilled %d rows after override, want 1", n)
	}
	for id, want := range map[string]int64{"known": 10_000_000, "estimated": 42} {
		a, err := s.GetAttempt(id)
		must(t, err)
		if a.CostMicroUSD == nil || *a.CostMicroUSD != want {
			t.Fatalf("wrong cost for %s, want %d: %+v", id, want, a)
		}
	}
}

func TestBackfillSkipsUnpricedBatch(t *testing.T) {
	s, err := Open(":memory:")
	must(t, err)
	defer s.Close()
	now := time.Now()
	a := api.AttemptRecord{
		BucketID: DefaultCommercialBucketID, BucketKey: api.BucketCommercialCloud,
		UpstreamModel: "unpriced", Status: api.AttemptCompleted, StartedAt: now, FinishedAt: &now,
		InputTokens: 1_000_000, TokenProvenance: api.TokenMeasured,
	}
	for i := 0; i < 512; i++ {
		a.ID = fmt.Sprintf("unknown-%d", i)
		must(t, s.FinalizeAttempt(a))
	}
	a.ID, a.UpstreamModel = "last", "gpt-4.1"
	must(t, s.FinalizeAttempt(a))
	n, err := s.BackfillUnknownCosts()
	must(t, err)
	if n != 1 {
		t.Fatalf("backfilled %d rows after an unpriced batch, want 1", n)
	}
}

func TestQueryUsage(t *testing.T) {
	s, _ := openTest(t)
	now := instant(t, "2026-12-22T15:00:00-06:00")
	must(t, s.CreateRequest(api.RequestRecord{ID: "r1", OwnerID: DefaultOwnerID, RequestedModel: "fast", CreatedAt: now}))
	// Two attempts for one request, then one unlinked attempt.
	for i, st := range []api.AttemptStatus{api.AttemptRejected, api.AttemptCompleted} {
		rec := api.AttemptRecord{
			ID: fmt.Sprint("r1-", i), RequestID: "r1", BucketID: DefaultCommercialBucketID, AccountID: "a", AccountName: "Account",
			CredentialID: fmt.Sprint("c", i), CredentialAlias: fmt.Sprint("key ", i), UpstreamModel: "m", ClientName: "opencode",
			Status: st, StartedAt: now, FinishedAt: &now, LatencyMs: 200,
		}
		if st == api.AttemptCompleted {
			rec.InputTokens, rec.CachedTokens, rec.TokenProvenance, rec.CostMicroUSD = 1000, 400, api.TokenMeasured, ptr(int64(2000))
		}
		must(t, s.FinalizeAttempt(rec))
	}
	settle(t, s, "solo", now, nil, api.AttemptCompleted)
	settle(t, s, "earlier this month", now.AddDate(0, 0, -10), ptr(int64(10)), api.AttemptCompleted)
	settle(t, s, "last month", now.AddDate(0, 0, -25), ptr(int64(100)), api.AttemptCompleted)
	settle(t, s, "too old", now.AddDate(0, 0, -40), ptr(int64(1000)), api.AttemptCompleted)

	rep, err := s.QueryUsage(api.UsageQuery{Range: "today"}, now)
	must(t, err)
	if rep.TotalRequests != 2 || rep.TotalAttempts != 3 || rep.TotalFailures != 1 || rep.KnownCostMicroUSD != 2000 ||
		rep.UnknownCostCount != 1 || rep.CachedTokens != 400 || rep.MeasuredCoverage != 100 {
		t.Fatalf("today: %+v", rep)
	}
	if len(rep.ByModel) != 1 || len(rep.ByAlias) != 3 || len(rep.ByAccount) != 1 || len(rep.ByBucket) != 1 ||
		len(rep.ByClient) != 2 || len(rep.Buckets) != 3 || rep.ByBucket[0].Label != "Commercial cloud" {
		t.Fatalf("breakdowns: %+v", rep)
	}
	for _, tc := range []struct {
		q    api.UsageQuery
		cost int64
	}{
		{api.UsageQuery{Range: "month"}, 2010},
		{api.UsageQuery{Range: "30d"}, 2110},
		{api.UsageQuery{Range: "custom", From: ptr(now.AddDate(0, 0, -50)), To: ptr(now.AddDate(0, 0, -30))}, 1000},
		{api.UsageQuery{Range: "today", ClientName: "opencode"}, 2000},
		{api.UsageQuery{Range: "today", ClientName: "cline"}, 0},
		{api.UsageQuery{Range: "today", Model: "fast"}, 2000},
		{api.UsageQuery{Range: "today", OwnerID: "someone else"}, 0},
		{api.UsageQuery{Range: "today", BucketID: DefaultHostedBucketID}, 0},
	} {
		rep, err := s.QueryUsage(tc.q, now)
		must(t, err)
		if rep.KnownCostMicroUSD != tc.cost {
			t.Errorf("%+v: cost %d, want %d", tc.q, rep.KnownCostMicroUSD, tc.cost)
		}
	}
	for _, bad := range []api.UsageQuery{{Range: "decade"}, {Range: "custom"}, {GroupBy: "prompt"}, {Range: "custom", From: &now, To: &now}} {
		if _, err := s.QueryUsage(bad, now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v accepted: %v", bad, err)
		}
	}
}

func TestSessionPinOutlivesAccount(t *testing.T) {
	s, _ := openTest(t)
	addAccount(t, s, "a")
	must(t, s.SetSessionPin("resp", "a", "c", "m"))
	must(t, s.DeleteAccount("a"))
	acct, cred, model, ok, err := s.GetSessionPin("resp")
	if err != nil || !ok || acct != "a" || cred != "c" || model != "m" {
		t.Fatalf("pin lost: %s %s %s %v %v", acct, cred, model, ok, err)
	}
	if _, _, _, ok, err := s.GetSessionPin("nope"); ok || err != nil {
		t.Fatalf("missing pin: %v %v", ok, err)
	}
	if n, err := s.PruneSessionPins(time.Now().Add(time.Hour)); n != 1 || err != nil {
		t.Fatalf("pruned %d, %v", n, err)
	}
}

func TestSessionPinTouchOnReuse(t *testing.T) {
	s, _ := openTest(t)
	must(t, s.SetSessionPin("resp-live", "a", "c", "m"))
	time.Sleep(15 * time.Millisecond)
	cutoff := time.Now()
	time.Sleep(15 * time.Millisecond)
	if _, _, _, ok, err := s.GetSessionPin("resp-live"); err != nil || !ok {
		t.Fatalf("reuse lookup: ok=%v err=%v", ok, err)
	}
	if n, err := s.PruneSessionPins(cutoff); n != 0 || err != nil {
		t.Fatalf("touched pin pruned: n=%d err=%v", n, err)
	}
	if _, _, _, ok, err := s.GetSessionPin("resp-live"); err != nil || !ok {
		t.Fatalf("pin missing after prune: ok=%v err=%v", ok, err)
	}
}

func TestAuditSearchAndPrune(t *testing.T) {
	s, _ := openTest(t)
	must(t, s.AppendAudit(api.AuditEvent{Timestamp: time.Now().AddDate(0, 0, -40), Category: "route", MessageRedacted: "old"}))
	for i := 0; i < 5; i++ {
		must(t, s.AppendAudit(api.AuditEvent{Category: "route", MessageRedacted: fmt.Sprintf("event %d at 100%%", i)}))
	}
	if ev, err := s.ListAudit(2, ""); err != nil || len(ev) != 2 || !strings.HasPrefix(ev[0].MessageRedacted, "event 4") {
		t.Fatalf("newest first: %+v %v", ev, err)
	}
	if ev, _ := s.ListAudit(0, "100%"); len(ev) != 5 {
		t.Fatalf("literal search found %d", len(ev))
	}
	if ev, _ := s.ListAudit(0, "e%t"); len(ev) != 0 {
		t.Fatal("wildcards in a search were interpreted")
	}
	if n, err := s.PruneAudit(30, 3); n != 3 || err != nil {
		t.Fatalf("pruned %d, %v", n, err)
	}
}

func TestSecretsNeverReachDisk(t *testing.T) {
	s, path := openTest(t)
	const canary = "sk-canary0123456789abcdefSECRET"
	addAccount(t, s, "a")
	for name, err := range map[string]error{
		"alias":     second(s.UpsertCredential(api.Credential{AccountID: "a", Alias: canary})),
		"vault ref": second(s.UpsertCredential(api.Credential{AccountID: "a", Alias: "k", VaultRef: canary})),
		"account":   second(s.UpsertAccount(api.Account{OwnerID: DefaultOwnerID, BudgetBucketID: DefaultCommercialBucketID, Name: canary})),
		"base URL":  second(s.UpsertAccount(api.Account{OwnerID: DefaultOwnerID, BudgetBucketID: DefaultCommercialBucketID, Name: "n", BaseURL: "https://u:" + canary + "@host"})),
		"owner":     second(s.UpsertOwner(api.Owner{Name: "o", Notes: canary})),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted a secret: %v", name, err)
		}
	}
	now := time.Now()
	must(t, s.AppendAudit(api.AuditEvent{MessageRedacted: "Authorization: Bearer " + canary, ReasonCode: canary, CredentialAlias: canary, Model: canary}))
	must(t, s.CreateRequest(api.RequestRecord{ID: "r", RequestedModel: canary, ClientName: canary, RouteReason: canary}))
	must(t, s.CompleteRequest(api.RequestRecord{ID: "r", Status: "failed", RouteReason: canary}))
	must(t, s.FinalizeAttempt(api.AttemptRecord{ID: "x", FinishedAt: &now, ReasonCode: canary, UpstreamModel: canary}))
	_, err := s.RecordSnapshot(api.BalanceSnapshot{BucketID: DefaultCommercialBucketID, Note: canary})
	must(t, err)

	backup := filepath.Join(t.TempDir(), "copy.db")
	must(t, s.BackupTo(backup))
	for _, f := range []string{path, path + "-wal", backup} {
		data, err := os.ReadFile(f)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "canary0123456789") {
			t.Errorf("secret found in %s", filepath.Base(f))
		}
	}
}

func second[T any](_ T, err error) error { return err }

func TestBackupIsConsistentAndReplaceable(t *testing.T) {
	s, path := openTest(t)
	addAccount(t, s, "a")
	dest := filepath.Join(t.TempDir(), "back ups", "tamumux.db")
	must(t, s.BackupTo(dest))
	addAccount(t, s, "b")
	must(t, s.BackupTo(dest))
	if err := s.BackupTo(path); !errors.Is(err, ErrInvalid) {
		t.Fatalf("overwrote the live database: %v", err)
	}
	copied, err := Open(dest)
	must(t, err)
	defer copied.Close()
	if accounts, err := copied.ListAccounts(); err != nil || len(accounts) != 2 {
		t.Fatalf("backup has %d accounts, %v", len(accounts), err)
	}
	if left, _ := filepath.Glob(dest + ".tmp*"); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestRecoverInterruptedAfterRestart(t *testing.T) {
	s, path := openTest(t)
	at := instant(t, "2026-12-22T10:00:00-06:00")
	must(t, s.CreateAttempt(api.AttemptRecord{ID: "x", BucketID: DefaultCommercialBucketID, StartedAt: at, ReservedMicroUSD: 700}))
	if n, err := s.RecoverInterrupted(); n != 0 || err != nil {
		t.Fatalf("recovered this process's own reservation: %d %v", n, err)
	}
	must(t, s.Close())
	s2, err := Open(path)
	must(t, err)
	defer s2.Close()
	if n, err := s2.RecoverInterrupted(); n != 1 || err != nil {
		t.Fatalf("recovered %d, %v", n, err)
	}
	a, err := s2.GetAttempt("x")
	must(t, err)
	if a.Status != api.AttemptUncertain || a.CostMicroUSD != nil || !a.Finalized {
		t.Fatalf("bad recovery: %+v", a)
	}
	if held, _ := s2.SumUnknownReserved(DefaultCommercialBucketID, at.Add(-time.Hour), at.Add(time.Hour)); held != 700 {
		t.Fatalf("held %d", held)
	}
}

func TestConcurrentWritersAndReaders(t *testing.T) {
	s, _ := openTest(t)
	at := instant(t, "2026-12-22T15:00:00-06:00")
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				id := fmt.Sprintf("%d-%d", i, j)
				rec := api.AttemptRecord{ID: id, BucketID: DefaultCommercialBucketID, StartedAt: at, FinishedAt: &at, Status: api.AttemptCompleted, CostMicroUSD: ptr(int64(1))}
				if err := errors.Join(s.CreateAttempt(rec), s.FinalizeAttempt(rec)); err != nil {
					t.Error(err)
				}
				if _, err := s.ListAccounts(); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if spend, _, err := s.SumWindowSpend(DefaultCommercialBucketID, at, at.Add(1)); spend != 160 || err != nil {
		t.Fatalf("spend %d, %v", spend, err)
	}
}

func TestAccountOwnerIsImmutable(t *testing.T) {
	s, _ := openTest(t)
	a := addAccount(t, s, "a")
	other, err := s.UpsertOwner(api.Owner{ID: "other", Name: "Other"})
	must(t, err)
	b, err := s.UpsertBucket(DefaultTAMUBuckets(other.ID)[0])
	must(t, err)
	a.OwnerID, a.BudgetBucketID = other.ID, b.ID // consistent, but still a transfer
	if _, err = s.UpsertAccount(a); !errors.Is(err, ErrIsolation) {
		t.Fatalf("account changed owner: %v", err)
	}
	if got, _ := s.GetAccount("a"); got.OwnerID != DefaultOwnerID || got.BudgetBucketID != DefaultCommercialBucketID {
		t.Fatalf("rejected transfer was stored: %+v", got)
	}
}

func TestCredentialAccountIsImmutable(t *testing.T) {
	s, _ := openTest(t)
	addAccount(t, s, "a")
	addAccount(t, s, "b")
	c, err := s.UpsertCredential(api.Credential{AccountID: "a", Alias: "k", HasSecret: true})
	must(t, err)
	moved := c
	moved.AccountID = "b"
	if _, err = s.UpsertCredential(moved); !errors.Is(err, ErrIsolation) {
		t.Fatalf("credential changed account: %v", err)
	}
	c.Alias = "renamed"
	if c, err = s.UpsertCredential(c); err != nil || c.AccountID != "a" || c.Alias != "renamed" {
		t.Fatalf("ordinary update: %+v %v", c, err)
	}
}

func TestBaseURLIsFixedWhileAKeyIsStored(t *testing.T) {
	s, _ := openTest(t)
	a := addAccount(t, s, "a")
	move := func(url string) error {
		next := a
		next.BaseURL = url
		_, err := s.UpsertAccount(next)
		return err
	}
	must(t, move("https://one.example")) // no keys yet
	c, err := s.UpsertCredential(api.Credential{AccountID: "a", Alias: "k"})
	must(t, err)
	must(t, move("https://two.example")) // metadata without a secret
	c.HasSecret, c.State = true, api.CredStateDisabled
	c, err = s.UpsertCredential(c)
	must(t, err)
	if err := move("https://evil.example"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a stored key was redirected: %v", err)
	}
	if got, _ := s.GetAccount("a"); got.BaseURL != "https://two.example" {
		t.Fatalf("rejected URL was stored: %s", got.BaseURL)
	}
	a.Name = "renamed"
	must(t, move("https://two.example")) // other edits still work
	must(t, s.DeleteCredential(c.ID))
	must(t, move("https://three.example"))
}

func TestAccountProviderMatchesBucket(t *testing.T) {
	s, _ := openTest(t)
	a := addAccount(t, s, "a")
	for _, p := range []api.ProviderType{api.ProviderOpenAICompatible, api.ProviderMock} {
		a.ProviderType = p
		if _, err := s.UpsertAccount(a); !errors.Is(err, ErrIsolation) {
			t.Errorf("%s account joined a TAMU bucket: %v", p, err)
		}
	}
	generic, err := s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, ProviderType: api.ProviderOpenAICompatible, BucketKey: api.BucketCustom})
	must(t, err)
	if _, err = s.UpsertAccount(api.Account{OwnerID: DefaultOwnerID, BudgetBucketID: generic.ID, Name: "x"}); !errors.Is(err, ErrIsolation) {
		t.Errorf("TAMU account joined a generic bucket: %v", err)
	}
	// The bucket side cannot break the match either, which would free its
	// allowance category for a second TAMU bucket.
	b, err := s.GetBucket(DefaultCommercialBucketID)
	must(t, err)
	b.ProviderType = api.ProviderOpenAICompatible
	if _, err = s.UpsertBucket(b); !errors.Is(err, ErrIsolation) {
		t.Errorf("bucket in use changed provider: %v", err)
	}
}

func TestIndividualTAMUBucketsRequireCanonicalCategories(t *testing.T) {
	s, _ := openTest(t)
	for _, key := range []api.BucketKey{"", api.BucketUnknown, api.BucketCustom, "commercial_cloud_2"} {
		if _, err := s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, BucketKey: key}); !errors.Is(err, ErrIsolation) {
			t.Errorf("extra TAMU bucket %q: %v", key, err)
		}
	}
	b, err := s.GetBucket(DefaultUnknownBucketID)
	must(t, err)
	b.BucketKey = api.BucketCustom
	if _, err = s.UpsertBucket(b); !errors.Is(err, ErrIsolation) {
		t.Errorf("existing bucket became custom: %v", err)
	}
	// Other providers, and approved pools, are not limited.
	_, err = s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, ProviderType: api.ProviderOpenAICompatible, BucketKey: api.BucketCustom})
	must(t, err)
	pool, err := s.UpsertOwner(api.Owner{ID: "pool", Name: "Pool", Kind: api.OwnerOrgPool, InstitutionalApprovalRef: "MOU-1"})
	must(t, err)
	_, err = s.UpsertBucket(api.BudgetBucket{OwnerID: pool.ID, BucketKey: api.BucketCustom})
	must(t, err)
	pool.Kind = api.OwnerIndividual
	if _, err = s.UpsertOwner(pool); !errors.Is(err, ErrIsolation) {
		t.Errorf("pool with a custom TAMU bucket became an individual: %v", err)
	}
}

func TestFutureSnapshotsCannotHideSpend(t *testing.T) {
	s, _ := openTest(t)
	record := func(at time.Time) (api.BalanceSnapshot, error) {
		return s.RecordSnapshot(api.BalanceSnapshot{BucketID: DefaultCommercialBucketID, ReportedRemainingMicroUSD: 9_000_000, CapturedAt: at})
	}
	for _, d := range []time.Duration{3 * time.Minute, time.Hour, 24 * time.Hour} {
		if _, err := record(time.Now().Add(d)); !errors.Is(err, ErrInvalid) {
			t.Errorf("snapshot %s ahead: %v", d, err)
		}
	}
	// Clock skew is tolerated, but must not open a blind spot.
	snap, err := record(time.Now().Add(time.Minute))
	must(t, err)
	if snap.CapturedAt.After(time.Now()) {
		t.Fatalf("stored a future capture time %s", snap.CapturedAt)
	}

	// A future row that is already on disk is ignored until its time comes.
	s, _ = openTest(t)
	now := instant(t, "2025-12-22T14:00:00-06:00")
	insert := func(id string, at time.Time, remaining int64) {
		_, err := s.db.Exec(`INSERT INTO snapshots (`+snapshotCols+`) VALUES (?,?,?,?,?,?,?)`, id, DefaultCommercialBucketID, remaining, toNS(at), api.SnapshotManual, "", toNS(now))
		must(t, err)
	}
	insert("future", now.Add(time.Hour), 20_000_000)
	b, err := s.GetBucket(DefaultCommercialBucketID)
	must(t, err)
	if st, err := s.BucketStatus(b, 0, 0, now); err != nil || st.LatestSnapshot != nil {
		t.Fatalf("future snapshot in use: %+v %v", st, err)
	}
	insert("current", now.Add(-time.Hour), 10_000_000)
	settle(t, s, "spend", now.Add(-time.Minute), ptr(int64(4_000_000)), api.AttemptCompleted)
	st, err := s.BucketStatus(b, 0, 0, now)
	must(t, err)
	if st.ProjectedRemainingMicroUSD == nil || *st.ProjectedRemainingMicroUSD != 6_000_000 {
		t.Fatalf("spend hidden by a future snapshot: %+v", st)
	}
	if snap, err := s.LatestSnapshot(b.ID, st.WindowStart, now.Add(-time.Hour)); err != nil || snap == nil || snap.ID != "current" {
		t.Fatalf("a snapshot taken exactly now counts: %+v %v", snap, err)
	}
}

func TestExperimentalPoolingRelaxesIndividualTAMUBuckets(t *testing.T) {
	s, _ := openTest(t)

	if _, err := s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, BucketKey: api.BucketCustom}); !errors.Is(err, ErrIsolation) {
		t.Fatalf("expected custom TAMU bucket rejection with pooling disabled, got %v", err)
	}

	// Enable experimental multi-account pooling.
	p, err := s.GetRoutingPolicy()
	must(t, err)
	p.ExperimentalMultiAccountPool = true
	_, err = s.UpsertRoutingPolicy(p)
	must(t, err)

	extra, err := s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, ProviderType: api.ProviderTAMU, BucketKey: api.BucketCommercialCloud, Name: "Second TAMU"})
	must(t, err)
	if extra.ID == "" || extra.OwnerID != DefaultOwnerID {
		t.Fatalf("unexpected extra bucket: %+v", extra)
	}
	_, err = s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, ProviderType: api.ProviderTAMU, BucketKey: api.BucketCustom, Name: "Custom TAMU"})
	must(t, err)

	// Converting an org_pool with custom TAMU buckets to individual is allowed when pooling is enabled.
	pool, err := s.UpsertOwner(api.Owner{ID: "pool2", Name: "Pool 2", Kind: api.OwnerOrgPool})
	must(t, err)
	_, err = s.UpsertBucket(api.BudgetBucket{OwnerID: pool.ID, BucketKey: api.BucketCustom})
	must(t, err)
	pool.Kind = api.OwnerIndividual
	_, err = s.UpsertOwner(pool)
	must(t, err)

	// Cross-owner bucket transfer and provider mismatch MUST remain blocked even when pooling is enabled.
	extra.OwnerID = pool.ID
	if _, err := s.UpsertBucket(extra); !errors.Is(err, ErrIsolation) {
		t.Fatalf("cross-owner bucket transfer allowed under pooling: %v", err)
	}
	addAccount(t, s, "tamu-acct")
	b, err := s.GetBucket(DefaultCommercialBucketID)
	must(t, err)
	b.ProviderType = api.ProviderOpenAICompatible
	if _, err := s.UpsertBucket(b); !errors.Is(err, ErrIsolation) {
		t.Fatalf("provider mismatch on bucket in use allowed under pooling: %v", err)
	}

	// Disabling pooling restores the custom TAMU bucket guard.
	p.ExperimentalMultiAccountPool = false
	_, err = s.UpsertRoutingPolicy(p)
	must(t, err)
	if _, err := s.UpsertBucket(api.BudgetBucket{OwnerID: DefaultOwnerID, ProviderType: api.ProviderTAMU, BucketKey: api.BucketCustom, Name: "Another custom TAMU"}); !errors.Is(err, ErrIsolation) {
		t.Fatalf("expected ErrIsolation after disabling pooling, got %v", err)
	}
}

func TestCatalogSyncPrecedenceAndCacheSavings(t *testing.T) {
	s, _ := openTest(t)
	now := instant(t, "2026-12-24T12:00:00Z")

	// Sync online catalog entries.
	must(t, s.ReplaceCatalogPrices([]api.ModelPrice{
		{
			ModelID:                    "claude-sonnet-5-5",
			BucketKey:                  api.BucketCommercialCloud,
			InputMicroUSDPerMTok:       1_900_000,
			OutputMicroUSDPerMTok:      9_500_000,
			CachedInputMicroUSDPerMTok: ptr(int64(95_000)),
			SourceLabel:                "online reference catalog (estimated)",
			UpdatedAt:                  now,
		},
	}, api.PricingCatalogStatus{
		SourceURL:        "https://jeelo-byte.github.io/tamumux/pricing.json",
		ETag:             `"etag-1"`,
		CatalogUpdatedAt: "2026-12-24T00:00:00Z",
		LastSyncedAt:     &now,
	}))

	st, err := s.GetCatalogStatus("")
	must(t, err)
	if st.SyncedCount != 1 || st.ETag != `"etag-1"` || st.EmbeddedCount < 50 {
		t.Fatalf("unexpected catalog status: %+v", st)
	}

	// Online catalog wins when no user override exists.
	p, err := s.FindEffectivePriceForBucket("claude-sonnet-5-5", api.BucketCommercialCloud, now)
	must(t, err)
	if p == nil || p.InputMicroUSDPerMTok != 1_900_000 {
		t.Fatalf("expected synced online price, got %+v", p)
	}

	// User override takes precedence over online catalog.
	saved, err := s.UpsertModelPrice(api.ModelPrice{
		ModelID:                    "claude-sonnet-5-5",
		BucketKey:                  api.BucketCommercialCloud,
		EffectiveFrom:              now.Add(-time.Hour),
		InputMicroUSDPerMTok:       2_500_000,
		OutputMicroUSDPerMTok:      12_000_000,
		CachedInputMicroUSDPerMTok: ptr(int64(250_000)),
		SourceLabel:                "manual override",
	})
	must(t, err)
	p, err = s.FindEffectivePriceForBucket("claude-sonnet-5-5", api.BucketCommercialCloud, now)
	must(t, err)
	if p == nil || p.InputMicroUSDPerMTok != 2_500_000 {
		t.Fatalf("expected user override, got %+v", p)
	}

	// Deleting user override falls back to synced online catalog.
	must(t, s.DeleteModelPrice(saved.ID))
	p, err = s.FindEffectivePriceForBucket("claude-sonnet-5-5", api.BucketCommercialCloud, now)
	must(t, err)
	if p == nil || p.InputMicroUSDPerMTok != 1_900_000 {
		t.Fatalf("expected fallback to online catalog after delete, got %+v", p)
	}

	// Verify cache savings, uncached input, and processed tokens in QueryUsage.
	must(t, s.FinalizeAttempt(api.AttemptRecord{
		ID: "save-1", RequestID: "req-1", BucketID: DefaultCommercialBucketID, AccountID: "acct", AccountName: "TAMU",
		CredentialID: "cred", CredentialAlias: "key", UpstreamModel: "claude-sonnet-5-5", ClientName: "opencode",
		Status: api.AttemptCompleted, StartedAt: now, FinishedAt: &now, LatencyMs: 420,
		InputTokens: 100_000, OutputTokens: 2_000, CachedTokens: 80_000, TokenProvenance: api.TokenMeasured,
		CostMicroUSD: ptr(int64(68_000)), CacheSavingsMicroUSD: 152_000, CostProvenance: api.CostEstimatedLocal,
	}))
	rep, err := s.QueryUsage(api.UsageQuery{Range: "today"}, now)
	must(t, err)
	if rep.UncachedInputTokens != 20_000 || rep.CachedTokens != 80_000 || rep.ProcessedTokens != 102_000 || rep.CacheSavingsMicroUSD != 152_000 {
		t.Fatalf("unexpected usage token/savings totals: %+v", rep)
	}
	if len(rep.ByModel) != 1 || rep.ByModel[0].UncachedInputTokens != 20_000 || rep.ByModel[0].CacheSavingsMicroUSD != 152_000 {
		t.Fatalf("unexpected by-model breakdown: %+v", rep.ByModel)
	}

	// BackfillUnknownCosts must backfill cache_savings on rows with existing cost
	// without overwriting their recorded cost.
	must(t, s.FinalizeAttempt(api.AttemptRecord{
		ID: "legacy-cost-no-savings", RequestID: "req-2", BucketID: DefaultCommercialBucketID, AccountID: "acct", AccountName: "TAMU",
		CredentialID: "cred", CredentialAlias: "key", UpstreamModel: "claude-sonnet-5-5", ClientName: "opencode",
		Status: api.AttemptCompleted, StartedAt: now, FinishedAt: &now, LatencyMs: 300,
		InputTokens: 100_000, OutputTokens: 1_000, CachedTokens: 80_000, TokenProvenance: api.TokenMeasured,
		CostMicroUSD: ptr(int64(77_777)), CacheSavingsMicroUSD: 0, CostProvenance: api.CostEstimatedLocal,
	}))
	updated, err := s.BackfillUnknownCosts()
	must(t, err)
	if updated != 1 {
		t.Fatalf("BackfillUnknownCosts updated %d rows, want 1", updated)
	}
	got, err := s.GetAttempt("legacy-cost-no-savings")
	must(t, err)
	if got.CostMicroUSD == nil || *got.CostMicroUSD != 77_777 || got.CacheSavingsMicroUSD <= 0 {
		t.Fatalf("backfill corrupted cost or missed cache_savings: %+v", got)
	}

	// Changing source_url on failed RecordCatalogSyncMeta must not retain previous URL's ETag.
	must(t, s.RecordCatalogSyncMeta(api.PricingCatalogStatus{
		SourceURL: "https://other.example/pricing.json",
		LastError: "network error",
	}))
	st2, err := s.GetCatalogStatus("")
	must(t, err)
	if st2.SourceURL != "https://other.example/pricing.json" || st2.ETag != "" {
		t.Fatalf("stale ETag leaked across source_url change: %+v", st2)
	}
}

func TestMigrateV1ToV2PreservesAttempts(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v1.db")
	// Create a genuine v1 database without cache_savings, catalog tables, or long-context columns.
	raw, err := sql.Open("sqlite", dbPath)
	must(t, err)
	v1Schema := strings.Replace(schema, "cost INTEGER, cache_savings INTEGER NOT NULL DEFAULT 0,", "cost INTEGER,", 1)
	v1Schema = strings.ReplaceAll(v1Schema, "  long_context_threshold INTEGER, long_input_rate INTEGER, long_output_rate INTEGER, long_cached_rate INTEGER,\n", "")
	if idx := strings.Index(v1Schema, "CREATE TABLE catalog_prices"); idx > 0 {
		rest := v1Schema[strings.Index(v1Schema, "CREATE TABLE session_pins"):]
		v1Schema = v1Schema[:idx] + rest
	}
	_, err = raw.Exec(v1Schema)
	must(t, err)
	_, err = raw.Exec(`INSERT INTO owners (id,name,kind,created_at) VALUES ('default','Default','individual',1)`)
	must(t, err)
	_, err = raw.Exec(`INSERT INTO attempts (id,request_id,local_request_id,attempt_number,account_id,account_name,credential_id,credential_alias,bucket_id,bucket_key,client_name,upstream_model,status,http_status,reason_code,started_at,finished_at,latency_ms,input_tokens,output_tokens,cached_tokens,reasoning_tokens,token_provenance,cost,cost_provenance,reserved,finalized,boot_id)
		VALUES ('a1','r1','r1',1,'acc','TAMU','c1','k1','commercial_cloud','commercial_cloud','opencode','claude-sonnet-5-5','completed',200,'completed',100,200,50,1000,100,800,0,'measured',500,'estimated_local',0,1,'boot')`)
	must(t, err)
	_, err = raw.Exec(`PRAGMA user_version = 1`)
	must(t, err)
	must(t, raw.Close())

	// Opening with the current Store migrates through v4 and preserves row a1.
	s, err := Open(dbPath)
	must(t, err)
	defer s.Close()
	got, err := s.GetAttempt("a1")
	must(t, err)
	if got.InputTokens != 1000 || got.CachedTokens != 800 || got.CacheSavingsMicroUSD != 0 {
		t.Fatalf("migrated attempt mismatch: %+v", got)
	}
	st, err := s.GetCatalogStatus("")
	must(t, err)
	if st.SyncedCount != 0 || st.EmbeddedCount < 50 {
		t.Fatalf("unexpected catalog status after migration: %+v", st)
	}
	// Verify long-context tiered price columns round-trip after v1->v3 migration.
	saved, err := s.UpsertModelPrice(api.ModelPrice{
		ModelID:                        "gpt-5.4",
		BucketKey:                      api.BucketCommercialCloud,
		EffectiveFrom:                  time.Now().UTC().Add(-time.Hour),
		InputMicroUSDPerMTok:           2_500_000,
		OutputMicroUSDPerMTok:          15_000_000,
		CachedInputMicroUSDPerMTok:     ptr(int64(250_000)),
		LongContextThresholdTokens:     ptr(int64(272_000)),
		LongInputMicroUSDPerMTok:       ptr(int64(5_000_000)),
		LongOutputMicroUSDPerMTok:      ptr(int64(22_500_000)),
		LongCachedInputMicroUSDPerMTok: ptr(int64(500_000)),
		SourceLabel:                    "manual",
	})
	must(t, err)
	eff, err := s.FindEffectivePriceForBucket("gpt-5.4", api.BucketCommercialCloud, time.Now().UTC())
	must(t, err)
	if eff == nil || eff.ID != saved.ID || eff.LongContextThresholdTokens == nil || *eff.LongContextThresholdTokens != 272_000 || eff.LongInputMicroUSDPerMTok == nil || *eff.LongInputMicroUSDPerMTok != 5_000_000 {
		t.Fatalf("long-context columns did not round-trip: %+v", eff)
	}
}

func TestMigrateV3ToV4MergesSplitTAMUAccounts(t *testing.T) {
	s, path := openTest(t)
	commercial := addAccount(t, s, "commercial")
	commercial.Name = "TAMU Commercial"
	_, err := s.UpsertAccount(commercial)
	must(t, err)
	hostedBucket, err := s.UpsertBucket(api.BudgetBucket{
		OwnerID: DefaultOwnerID, BucketKey: api.BucketTAMUSHosted, Name: "Legacy hosted allowance", DailyLimitMicroUSD: 100_000_000,
	})
	must(t, err)
	hosted := commercial
	hosted.ID, hosted.Name, hosted.BudgetBucketID = "hosted", "TAMU Hosted", hostedBucket.ID
	_, err = s.UpsertAccount(hosted)
	must(t, err)
	for _, c := range []api.Credential{
		{ID: "keep", AccountID: commercial.ID, Alias: "Jeelo", VaultRef: "commercial_ref", Enabled: true, Priority: 1},
		{ID: "duplicate", AccountID: hosted.ID, Alias: "Jeelo", VaultRef: "hosted_ref", Enabled: true},
		{ID: "second", AccountID: commercial.ID, Alias: "Second", Enabled: true, Priority: 2},
	} {
		_, err := s.UpsertCredential(c)
		must(t, err)
	}
	_, err = s.UpsertOwner(api.Owner{ID: "other", Name: "Other"})
	must(t, err)
	p, err := s.GetRoutingPolicy()
	must(t, err)
	p.FallbackAccountID = hosted.ID
	_, err = s.UpsertRoutingPolicy(p)
	must(t, err)

	at := time.Now().UTC().Add(-time.Minute)
	snapshot, err := s.RecordSnapshot(api.BalanceSnapshot{
		BucketID: hostedBucket.ID, ReportedRemainingMicroUSD: 80_000_000, CapturedAt: at,
	})
	must(t, err)
	must(t, s.FinalizeAttempt(api.AttemptRecord{
		ID: "legacy-attempt", AccountID: hosted.ID, CredentialID: "duplicate",
		BucketID: hostedBucket.ID, BucketKey: api.BucketTAMUSHosted,
		Status: api.AttemptCompleted, StartedAt: at, FinishedAt: &at, CostMicroUSD: ptr(int64(15)),
	}))
	for _, statement := range []string{
		`ALTER TABLE owners DROP COLUMN local_key_vault_ref`,
		`ALTER TABLE owners DROP COLUMN active_credential_id`,
		`ALTER TABLE credentials DROP COLUMN commercial_bucket_id`,
		`ALTER TABLE credentials DROP COLUMN hosted_bucket_id`,
		`PRAGMA user_version=3`,
	} {
		_, err := s.db.Exec(statement)
		must(t, err)
	}
	must(t, s.Close())

	migrated, err := Open(path)
	must(t, err)
	defer migrated.Close()
	var version int
	must(t, migrated.db.QueryRow(`PRAGMA user_version`).Scan(&version))
	if version != 4 {
		t.Fatalf("schema version = %d", version)
	}
	c, err := migrated.GetCredential("keep")
	must(t, err)
	if c.AccountID != commercial.ID || c.VaultRef != "commercial_ref" || c.CommercialBucketID != DefaultCommercialBucketID || c.HostedBucketID != hostedBucket.ID {
		t.Fatalf("kept credential: %+v", c)
	}
	second, err := migrated.GetCredential("second")
	must(t, err)
	if second.CommercialBucketID == "" || second.HostedBucketID == "" ||
		second.CommercialBucketID == c.CommercialBucketID || second.HostedBucketID == c.HostedBucketID {
		t.Fatalf("second key did not get independent buckets: %+v", second)
	}
	if _, err := migrated.GetCredential("duplicate"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("duplicate credential lookup: %v", err)
	}
	if _, err := migrated.GetAccount(hosted.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty hosted account lookup: %v", err)
	}
	p, err = migrated.GetRoutingPolicy()
	must(t, err)
	if p.FallbackAccountID != commercial.ID {
		t.Fatalf("fallback account = %q", p.FallbackAccountID)
	}
	owner, err := migrated.GetOwner(DefaultOwnerID)
	must(t, err)
	if owner.ActiveCredentialID != c.ID || owner.LocalKeyVaultRef != "local_bearer_key" {
		t.Fatalf("migrated default group: %+v", owner)
	}
	other, err := migrated.GetOwner("other")
	must(t, err)
	if other.LocalKeyVaultRef != "local_key_group_other" || other.ActiveCredentialID != "" {
		t.Fatalf("migrated other group: %+v", other)
	}
	attempt, err := migrated.GetAttempt("legacy-attempt")
	must(t, err)
	if attempt.CredentialID != "duplicate" || attempt.AccountID != hosted.ID || attempt.BucketID != hostedBucket.ID {
		t.Fatalf("historical attempt changed: %+v", attempt)
	}
	snapshots, err := migrated.ListSnapshots(hostedBucket.ID)
	must(t, err)
	if len(snapshots) != 1 || snapshots[0].ID != snapshot.ID {
		t.Fatalf("historical snapshots changed: %+v", snapshots)
	}
}

func TestEnsureCredentialBucketsKeepsIndependentLedgers(t *testing.T) {
	s, _ := openTest(t)
	a := addAccount(t, s, "tamu")
	claimed := make(map[string]bool)
	at := instant(t, "2025-12-22T14:00:00-06:00")
	for _, id := range []string{"first", "second", "third"} {
		c, err := s.UpsertCredential(api.Credential{ID: id, AccountID: a.ID, Alias: id, Enabled: true})
		must(t, err)
		commercial, hosted, err := s.EnsureCredentialBuckets(c.ID)
		must(t, err)
		for _, b := range []api.BudgetBucket{commercial, hosted} {
			if claimed[b.ID] || b.OwnerID != a.OwnerID || b.ResetTimezone != "America/Chicago" || b.WarnThresholdPct != 80 {
				t.Fatalf("unexpected per-key bucket: %+v", b)
			}
			claimed[b.ID] = true
			spend, _, err := s.SumWindowSpend(b.ID, at.Add(-time.Minute), at.Add(time.Minute))
			must(t, err)
			if spend != 0 {
				t.Fatalf("new bucket %s picked up another key's spend: %d", b.ID, spend)
			}
			must(t, s.FinalizeAttempt(api.AttemptRecord{
				ID: b.ID + "-usage", AccountID: a.ID, CredentialID: c.ID,
				BucketID: b.ID, BucketKey: b.BucketKey, Status: api.AttemptCompleted,
				StartedAt: at, FinishedAt: &at, CostMicroUSD: ptr(int64(30)),
			}))
			spend, _, err = s.SumWindowSpend(b.ID, at.Add(-time.Minute), at.Add(time.Minute))
			must(t, err)
			if spend != 30 {
				t.Fatalf("bucket %s spend = %d", b.ID, spend)
			}
			status, err := s.BucketStatus(b, 0, 0, at.Add(time.Minute))
			must(t, err)
			if status.LocalSpendWindowMicroUSD != 30 {
				t.Fatalf("unexpected bucket status: %+v", status)
			}
			usage, err := s.QueryUsage(api.UsageQuery{BucketID: b.ID, OwnerID: a.OwnerID}, at)
			must(t, err)
			if usage.KnownCostMicroUSD != 30 || usage.TotalAttempts != 1 {
				t.Fatalf("unexpected usage for %s: %+v", b.ID, usage)
			}
		}
		if commercial.BucketKey != api.BucketCommercialCloud || commercial.DailyLimitMicroUSD != 20_000_000 ||
			hosted.BucketKey != api.BucketTAMUSHosted || hosted.DailyLimitMicroUSD != 100_000_000 {
			t.Fatalf("unexpected allowances: %+v / %+v", commercial, hosted)
		}
		c, err = s.UpsertCredential(c) // Caller omitted both IDs.
		must(t, err)
		if c.CommercialBucketID != commercial.ID || c.HostedBucketID != hosted.ID {
			t.Fatalf("upsert lost bucket links: %+v", c)
		}
		retryCommercial, retryHosted, err := s.EnsureCredentialBuckets(c.ID)
		must(t, err)
		if retryCommercial.ID != commercial.ID || retryHosted.ID != hosted.ID {
			t.Fatalf("retry changed buckets: %+v / %+v", retryCommercial, retryHosted)
		}
	}
	if _, err := s.UpsertCredential(api.Credential{AccountID: a.ID, Alias: "Duplicate", CommercialBucketID: DefaultCommercialBucketID}); !errors.Is(err, ErrIsolation) {
		t.Fatalf("shared credential bucket: %v", err)
	}
	owner, err := s.GetOwner(a.OwnerID)
	must(t, err)
	if owner.ActiveCredentialID != "first" {
		t.Fatalf("active key = %q", owner.ActiveCredentialID)
	}
}

func TestGroupActiveCredentialAndDeletion(t *testing.T) {
	s, _ := openTest(t)
	owner, err := s.UpsertOwner(api.Owner{ID: "group", Name: "Group", LocalKeyVaultRef: "custom_group_ref"})
	must(t, err)
	baseBucket, err := s.UpsertBucket(DefaultTAMUBuckets(owner.ID)[0])
	must(t, err)
	a, err := s.UpsertAccount(api.Account{OwnerID: owner.ID, BudgetBucketID: baseBucket.ID, Name: "Group account"})
	must(t, err)
	for _, c := range []api.Credential{
		{ID: "selected", AccountID: a.ID, Alias: "Selected", Enabled: true, Priority: 3},
		{ID: "next", AccountID: a.ID, Alias: "Next", Enabled: true, Priority: 2},
		{ID: "disabled", AccountID: a.ID, Alias: "Disabled", Priority: 1},
	} {
		_, err := s.UpsertCredential(c)
		must(t, err)
	}
	if err := s.SetOwnerActiveCredential(DefaultOwnerID, "selected"); !errors.Is(err, ErrIsolation) {
		t.Fatalf("cross-owner key selection: %v", err)
	}
	if err := s.SetOwnerActiveCredential(owner.ID, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing credential selection: %v", err)
	}
	if err := s.SetOwnerActiveCredential("missing", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing owner selection: %v", err)
	}
	must(t, s.SetOwnerActiveCredential(owner.ID, "selected"))
	owner, err = s.UpsertOwner(api.Owner{ID: owner.ID, Name: "Renamed"})
	must(t, err)
	if owner.ActiveCredentialID != "selected" || owner.LocalKeyVaultRef != "custom_group_ref" {
		t.Fatalf("upsert lost group metadata: %+v", owner)
	}
	must(t, s.DeleteCredential("selected"))
	owner, err = s.GetOwner(owner.ID)
	must(t, err)
	if owner.ActiveCredentialID != "next" {
		t.Fatalf("active key after deletion = %q", owner.ActiveCredentialID)
	}
	must(t, s.DeleteCredential("next"))
	owner, err = s.GetOwner(owner.ID)
	must(t, err)
	if owner.ActiveCredentialID != "" {
		t.Fatalf("disabled key promoted: %q", owner.ActiveCredentialID)
	}
	must(t, s.SetOwnerActiveCredential(owner.ID, "disabled"))
	must(t, s.SetOwnerActiveCredential(owner.ID, ""))
	owner, err = s.GetOwner(owner.ID)
	must(t, err)
	if owner.ActiveCredentialID != "" {
		t.Fatalf("active selection was not cleared: %+v", owner)
	}

	_, hosted, err := s.EnsureCredentialBuckets("disabled")
	must(t, err)
	_, err = s.RecordSnapshot(api.BalanceSnapshot{BucketID: hosted.ID, ReportedRemainingMicroUSD: 42})
	must(t, err)
	must(t, s.CreateRequest(api.RequestRecord{ID: "request", OwnerID: owner.ID}))
	must(t, s.FinalizeAttempt(api.AttemptRecord{ID: "attempt", RequestID: "request", AccountID: a.ID, CredentialID: "disabled", BucketID: hosted.ID}))
	must(t, s.AppendAudit(api.AuditEvent{Category: "group", MessageRedacted: "saved"}))
	p, err := s.GetRoutingPolicy()
	must(t, err)
	p.ActiveOwnerID, p.FallbackAccountID = owner.ID, a.ID
	_, err = s.UpsertRoutingPolicy(p)
	must(t, err)
	if err := s.DeleteOwner(DefaultOwnerID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("default owner deletion: %v", err)
	}
	must(t, s.DeleteOwner(owner.ID))
	if err := s.DeleteOwner(owner.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repeated owner deletion: %v", err)
	}
	p, err = s.GetRoutingPolicy()
	must(t, err)
	if p.ActiveOwnerID != DefaultOwnerID || p.FallbackAccountID != "" {
		t.Fatalf("routing policy after deletion: %+v", p)
	}
	for table, count := range map[string]int{"owners": 1, "buckets": 3, "accounts": 0, "credentials": 0, "snapshots": 0, "requests": 1, "attempts": 1, "audit_events": 1} {
		var got int
		must(t, s.db.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&got))
		if got != count {
			t.Errorf("%s has %d rows, want %d", table, got, count)
		}
	}
}
