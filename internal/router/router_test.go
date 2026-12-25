package router

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/store"
)

func ptr[T any](v T) *T { return &v }

type harness struct {
	t  *testing.T
	st *store.Store
	e  *Engine

	mu    sync.Mutex
	clock time.Time
}

func (h *harness) now() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.clock
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clock = h.clock.Add(d)
}

func (h *harness) ok(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := &harness{t: t, st: st, clock: time.Date(2025, 12, 22, 20, 0, 0, 0, time.UTC)} // 14:00 CST
	h.e = New(st, h.now)
	return h
}

func (h *harness) policy(edit func(*api.RoutingPolicy)) {
	h.t.Helper()
	p, err := h.st.GetRoutingPolicy()
	h.ok(err)
	edit(&p)
	_, err = h.st.UpsertRoutingPolicy(p)
	h.ok(err)
}

func (h *harness) bucket(id string, edit func(*api.BudgetBucket)) {
	h.t.Helper()
	b, err := h.st.GetBucket(id)
	h.ok(err)
	edit(&b)
	_, err = h.st.UpsertBucket(b)
	h.ok(err)
}

// account adds an account with the given number of keys, named <id>-k0, <id>-k1...
func (h *harness) account(id, owner, bucket string, keys int, edit func(*api.Account)) {
	h.t.Helper()
	b, err := h.st.GetBucket(bucket)
	h.ok(err)
	a := api.Account{
		ID: id, OwnerID: owner, BudgetBucketID: bucket, Name: id, ProviderType: b.ProviderType, BaseURL: "http://127.0.0.1:1",
		Enabled: true, AllowedModels: []string{"m"}, MaxConcurrency: 100,
		SupportsResponses: true, SupportsStreaming: true, SupportsTools: true,
	}
	if edit != nil {
		edit(&a)
	}
	_, err = h.st.UpsertAccount(a)
	h.ok(err)
	for i := 0; i < keys; i++ {
		_, err := h.st.UpsertCredential(api.Credential{ID: fmt.Sprintf("%s-k%d", id, i), AccountID: id, Alias: fmt.Sprintf("%s key %d", id, i), HasSecret: true, Enabled: true})
		h.ok(err)
	}
}

// pool creates an org pool with one independent $10 bucket and one account per name.
func (h *harness) pool(names ...string) {
	h.t.Helper()
	_, err := h.st.UpsertOwner(api.Owner{ID: "pool", Name: "Pool", Kind: api.OwnerOrgPool})
	h.ok(err)
	h.policy(func(p *api.RoutingPolicy) { p.ActiveOwnerID = "pool" })
	for _, n := range names {
		_, err := h.st.UpsertBucket(api.BudgetBucket{ID: "b" + n, OwnerID: "pool", ProviderType: api.ProviderOpenAICompatible, BucketKey: api.BucketCustom, Name: n, DailyLimitMicroUSD: 10_000_000, WarnThresholdPct: 80})
		h.ok(err)
		h.account(n, "pool", "b"+n, 1, nil)
	}
}

func (h *harness) snapshot(bucket string, remaining int64) {
	h.t.Helper()
	_, err := h.st.RecordSnapshot(api.BalanceSnapshot{BucketID: bucket, ReportedRemainingMicroUSD: remaining, CapturedAt: h.now()})
	h.ok(err)
	h.advance(time.Second) // only spend strictly after a snapshot is subtracted
}

func (h *harness) reserve(req RouteRequest) *Reservation {
	h.t.Helper()
	if req.Model == "" {
		req.Model = "m"
	}
	res, _, err := h.e.SelectAndReserve(context.Background(), req)
	h.ok(err)
	return res
}

func (h *harness) reject(req RouteRequest, code string) *RouteError {
	h.t.Helper()
	if req.Model == "" {
		req.Model = "m"
	}
	res, _, err := h.e.SelectAndReserve(context.Background(), req)
	var re *RouteError
	if res != nil || !errors.As(err, &re) || re.Code != code {
		h.t.Fatalf("got reservation %+v, error %v; want code %s", res, err, code)
	}
	return re
}

func (h *harness) settle(res *Reservation, cost int64) {
	h.t.Helper()
	h.ok(h.e.Settle(context.Background(), res, AttemptOutcome{Status: api.AttemptCompleted, HTTPStatus: 200, CostMicroUSD: &cost, TokenProvenance: api.TokenMeasured}))
}

// run performs n sequential requests and counts them per account.
func (h *harness) run(n int, cost int64) map[string]int {
	h.t.Helper()
	got := map[string]int{}
	for i := 0; i < n; i++ {
		res := h.reserve(RouteRequest{})
		got[res.Account.ID]++
		h.settle(res, cost)
	}
	return got
}

func (h *harness) simulate(req api.SimulateRouteRequest) api.SimulateRouteResponse {
	h.t.Helper()
	if req.Model == "" {
		req.Model = "m"
	}
	sim, err := h.e.Simulate(context.Background(), req)
	h.ok(err)
	return sim
}

func reasonFor(sim api.SimulateRouteResponse, id string) string {
	for _, x := range sim.Exclusions {
		if x.AccountID == id || x.CredentialID == id {
			return x.ReasonCode
		}
	}
	return ""
}

func TestIndividualTAMUOwnersAreNeverPooled(t *testing.T) {
	h := newHarness(t)
	_, err := h.st.UpsertOwner(api.Owner{ID: "friend", Name: "Friend"})
	h.ok(err)
	for _, b := range store.DefaultTAMUBuckets("friend") {
		_, err := h.st.UpsertBucket(b)
		h.ok(err)
	}
	tamu := func(a *api.Account) {
		a.ProviderType, a.BaseURL, a.MaxConcurrency = api.ProviderTAMU, "https://chat-api.tamu.ai", 100
	}
	h.account("mine", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, tamu)
	h.account("theirs", "friend", "friend-commercial_cloud", 1, tamu)

	if got := h.run(30, 1000); got["mine"] != 30 {
		t.Fatalf("traffic crossed owners: %v", got)
	}
	if r := reasonFor(h.simulate(api.SimulateRouteRequest{}), "theirs"); r != CodeOwnerScope {
		t.Fatalf("reason %q", r)
	}
	// Losing every own route must fail rather than borrow the other allowance,
	// even when that account is configured as the fallback.
	h.policy(func(p *api.RoutingPolicy) {
		p.FallbackConsent, p.FallbackAccountID, p.FallbackModel = true, "theirs", "m"
	})
	h.ok(h.e.MarkBucketExhausted(store.DefaultCommercialBucketID, time.Time{}))
	h.reject(RouteRequest{AllowFallback: true}, CodeBucketExhausted)
	if res := h.reserve(RouteRequest{OwnerID: "friend"}); res.Account.ID != "theirs" {
		t.Fatal("explicit owner scope ignored")
	}
}

func TestTAMUPoolRequiresApproval(t *testing.T) {
	h := newHarness(t)
	h.pool("a", "b")
	for _, id := range []string{"a", "b"} {
		h.ok(h.st.DeleteAccount(id)) // the URL is fixed while a key is stored
		// Labelled as a generic provider, but still a TAMU host.
		h.account(id, "pool", "b"+id, 1, func(a *api.Account) { a.BaseURL = "https://chat-api.tamu.ai" })
	}
	h.reject(RouteRequest{}, CodeApprovalRequired)
	_, err := h.st.UpsertOwner(api.Owner{ID: "pool", Name: "Pool", Kind: api.OwnerOrgPool, InstitutionalApprovalRef: "MOU-2026-1"})
	h.ok(err)
	if got := h.run(10, 0); got["a"] != 5 || got["b"] != 5 {
		t.Fatalf("approved pool distribution %v", got)
	}
}

func TestOrgPoolDistributesByStrategy(t *testing.T) {
	t.Run("usage aware evens out spend", func(t *testing.T) {
		h := newHarness(t)
		h.pool("a", "b", "c")
		if got := h.run(30, 100_000); got["a"] != 10 || got["b"] != 10 || got["c"] != 10 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("usage aware prefers more remaining", func(t *testing.T) {
		h := newHarness(t)
		h.pool("a", "b")
		h.snapshot("ba", 2_500_000)
		h.snapshot("bb", 9_000_000)
		sim := h.simulate(api.SimulateRouteRequest{})
		if sim.Selected == nil || sim.Selected.AccountID != "b" || *sim.Selected.RemainingFrac != 0.9 || len(sim.Candidates) != 2 {
			t.Fatalf("%+v", sim)
		}
		// $6.50 brings b down to a's level, after which they share.
		if got := h.run(8, 1_000_000); got["b"] != 7 || got["a"] != 1 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("weighted round robin", func(t *testing.T) {
		h := newHarness(t)
		h.pool("a", "b")
		acct, _ := h.st.GetAccount("a")
		acct.Weight = 3
		_, err := h.st.UpsertAccount(acct)
		h.ok(err)
		h.policy(func(p *api.RoutingPolicy) { p.DefaultStrategy = api.StrategyWeightedRoundRobin })
		if got := h.run(40, 0); got["a"] != 30 || got["b"] != 10 {
			t.Fatalf("%v", got)
		}
	})
	t.Run("priority uses the next account only when needed", func(t *testing.T) {
		h := newHarness(t)
		h.pool("a", "b")
		acct, _ := h.st.GetAccount("a")
		acct.Priority, acct.MaxConcurrency = 1, 1
		_, err := h.st.UpsertAccount(acct)
		h.ok(err)
		acct, _ = h.st.GetAccount("b")
		acct.Priority = 2
		_, err = h.st.UpsertAccount(acct)
		h.ok(err)
		h.policy(func(p *api.RoutingPolicy) { p.DefaultStrategy = api.StrategyPriority })
		if got := h.run(5, 0); got["a"] != 5 {
			t.Fatalf("%v", got)
		}
		h.reserve(RouteRequest{})
		if res := h.reserve(RouteRequest{}); res.Account.ID != "b" {
			t.Fatal("did not spill to the next priority")
		}
	})
}

func TestKeysAreGroupedByBucketBeforeScoring(t *testing.T) {
	for _, strategy := range []api.RoutingStrategy{api.StrategyUsageAware, api.StrategyWeightedRoundRobin} {
		t.Run(string(strategy), func(t *testing.T) {
			h := newHarness(t)
			h.pool("a", "b")
			h.policy(func(p *api.RoutingPolicy) { p.DefaultStrategy = strategy })
			before := h.simulate(api.SimulateRouteRequest{})
			for i := 1; i <= 3; i++ {
				_, err := h.st.UpsertCredential(api.Credential{ID: fmt.Sprintf("a-extra%d", i), AccountID: "a", Alias: fmt.Sprint("extra ", i), HasSecret: true, Enabled: true})
				h.ok(err)
			}
			h.account("a2", "pool", "ba", 2, nil) // a second profile on the same budget

			after := h.simulate(api.SimulateRouteRequest{})
			if len(before.Candidates) != 2 || len(after.Candidates) != 7 {
				t.Fatalf("candidates %d then %d", len(before.Candidates), len(after.Candidates))
			}
			for _, c := range after.Candidates {
				if c.Score != before.Candidates[0].Score || c.Weight != 1 {
					t.Fatalf("extra keys changed the score: %+v", c)
				}
			}
			got := h.run(20, 1000)
			if got["b"] != 10 {
				t.Fatalf("a bucket with 6 keys took more than its share: %v", got)
			}
			statuses, err := h.e.BucketStatuses(context.Background())
			h.ok(err)
			for _, s := range statuses {
				if s.Bucket.ID == "ba" && (s.Bucket.DailyLimitMicroUSD != 10_000_000 || s.LocalSpendWindowMicroUSD != 10_000) {
					t.Fatalf("shared ledger wrong: %+v", s)
				}
			}
		})
	}
}

func TestStarvationGuard(t *testing.T) {
	h := newHarness(t)
	h.pool("a", "b", "c")
	h.snapshot("ba", 9_000_000)
	h.snapshot("bb", 5_000_000)
	h.snapshot("bc", 1_000_000) // 90% used: deliberately left alone
	got := map[string]int{}
	for i := 0; i < 100; i++ {
		res := h.reserve(RouteRequest{})
		got[res.Account.ID]++
		// Unknown cost: a's balance never visibly drops.
		h.ok(h.e.Settle(context.Background(), res, AttemptOutcome{Status: api.AttemptCompleted, CostProvenance: api.CostUnknown}))
	}
	if got["b"] < 4 || got["b"] > 10 || got["c"] != 0 {
		t.Fatalf("distribution %v", got)
	}
}

func TestParallelConcurrencyCapIsNeverExceeded(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 3, func(a *api.Account) { a.MaxConcurrency = 4 })
	h.policy(func(p *api.RoutingPolicy) { p.QueueSize, p.QueueTimeoutMs = 100, 20_000 })
	var mu sync.Mutex
	var running, peak int
	full := make(chan struct{}) // holds the first slots until all four are in use
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, _, err := h.e.SelectAndReserve(context.Background(), RouteRequest{Model: "m"})
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			running++
			if peak = max(peak, running); running == 4 {
				select {
				case <-full:
				default:
					close(full)
				}
			}
			mu.Unlock()
			select {
			case <-full:
			case <-time.After(10 * time.Second):
				t.Error("free slots were not handed out")
			}
			time.Sleep(time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
			if err := h.e.Settle(context.Background(), res, AttemptOutcome{Status: api.AttemptCompleted, CostMicroUSD: ptr(int64(10))}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if peak != 4 {
		t.Errorf("peak concurrency %d, want 4", peak)
	}
	if n := h.e.ActiveInFlight(); n != 0 {
		t.Errorf("%d slots leaked", n)
	}
	b, _ := h.st.GetBucket(store.DefaultCommercialBucketID)
	if st, err := h.st.BucketStatus(b, 0, 0, h.now()); err != nil || st.LocalSpendWindowMicroUSD != 600 {
		t.Errorf("spend %d, %v", st.LocalSpendWindowMicroUSD, err)
	}
}

func TestQueueBoundsOrderAndCancellation(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, func(a *api.Account) { a.MaxConcurrency = 1 })
	h.policy(func(p *api.RoutingPolicy) { p.QueueSize, p.QueueTimeoutMs = 3, 150 })
	held := h.reserve(RouteRequest{})

	start := time.Now()
	if _, _, err := h.e.SelectAndReserve(context.Background(), RouteRequest{Model: "m"}); !errors.Is(err, ErrQueueTimeout) {
		t.Fatalf("want queue timeout, got %v", err)
	}
	if d := time.Since(start); d < 140*time.Millisecond || d > 3*time.Second {
		t.Fatalf("waited %s", d)
	}

	h.policy(func(p *api.RoutingPolicy) { p.QueueTimeoutMs = 20_000 })
	queued := func(n int) {
		t.Helper()
		for i := 0; i < 500; i++ {
			h.e.mu.Lock()
			got := len(h.e.waiters)
			h.e.mu.Unlock()
			if got == n {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("queue never reached %d", n)
	}
	order := make(chan int, 3)
	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan error, 1)
	for i := 0; i < 3; i++ {
		ctx := context.Background()
		if i == 1 {
			ctx = cancelCtx
		}
		go func() {
			res, _, err := h.e.SelectAndReserve(ctx, RouteRequest{Model: "m"})
			if i == 1 {
				cancelled <- err
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			order <- i
			_ = h.e.Settle(context.Background(), res, AttemptOutcome{Status: api.AttemptCompleted})
		}()
		queued(i + 1)
	}
	if _, _, err := h.e.SelectAndReserve(context.Background(), RouteRequest{Model: "m"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("want queue full, got %v", err)
	}
	cancel()
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter: %v", err)
	}
	h.settle(held, 0)
	if a, b := <-order, <-order; a != 0 || b != 2 {
		t.Fatalf("served %d then %d, want FIFO", a, b)
	}

	h.policy(func(p *api.RoutingPolicy) { p.QueueSize = 0 })
	for h.e.ActiveInFlight() > 0 {
		time.Sleep(time.Millisecond)
	}
	h.reserve(RouteRequest{})
	h.reject(RouteRequest{}, "queue_full")
}

func TestSettleIsIdempotent(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	res := h.reserve(RouteRequest{RequestID: "r1", ClientName: "cline", AttemptNumber: 1, EstimatedMicroUSD: 900_000})
	status := func() api.BucketStatus {
		all, err := h.e.BucketStatuses(context.Background())
		h.ok(err)
		return all[slices.IndexFunc(all, func(s api.BucketStatus) bool { return s.Bucket.ID == store.DefaultCommercialBucketID })]
	}
	if s := status(); s.ActiveReservedMicroUSD != 900_000 || s.ActiveInFlight != 1 || s.LocalSpendWindowMicroUSD != 0 {
		t.Fatalf("while reserved: %+v", s)
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = h.e.Settle(context.Background(), res, AttemptOutcome{Status: api.AttemptCompleted, CostMicroUSD: ptr(int64(600_000))})
		}()
	}
	wg.Wait()
	h.settle(res, 5_000_000)
	if s := status(); s.ActiveReservedMicroUSD != 0 || s.ActiveInFlight != 0 || s.LocalSpendWindowMicroUSD != 600_000 {
		t.Fatalf("after duplicates: %+v", s)
	}
	attempts, err := h.st.ListAttempts("r1")
	if err != nil || len(attempts) != 1 || attempts[0].ClientName != "cline" || attempts[0].AccountName != "a" {
		t.Fatalf("%+v %v", attempts, err)
	}
	// A client that has gone away must still be accounted for.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	res = h.reserve(RouteRequest{})
	h.ok(h.e.Settle(gone, res, AttemptOutcome{Status: api.AttemptCancelled, CostProvenance: api.CostUnknown}))
	if h.e.ActiveInFlight() != 0 {
		t.Fatal("slot leaked after disconnect")
	}
}

func TestSettlePricesOnlyWithAPrice(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	outcome := AttemptOutcome{Status: api.AttemptCompleted, InputTokens: 1000, OutputTokens: 100, CachedTokens: 400, TokenProvenance: api.TokenMeasured}
	res := h.reserve(RouteRequest{})
	h.ok(h.e.Settle(context.Background(), res, outcome))
	if a, _ := h.st.GetAttempt(res.AttemptID); a.CostMicroUSD != nil || a.CostProvenance != api.CostUnknown {
		t.Fatalf("missing price became %v", a.CostMicroUSD)
	}
	_, err := h.st.UpsertModelPrice(api.ModelPrice{ModelID: "m", EffectiveFrom: h.now().Add(-time.Hour), InputMicroUSDPerMTok: 1_000_000, OutputMicroUSDPerMTok: 10_000_000, CachedInputMicroUSDPerMTok: ptr(int64(100_000))})
	h.ok(err)
	res = h.reserve(RouteRequest{})
	h.ok(h.e.Settle(context.Background(), res, outcome))
	if a, _ := h.st.GetAttempt(res.AttemptID); a.CostMicroUSD == nil || *a.CostMicroUSD != 600+40+1000 {
		t.Fatalf("cost %v", a.CostMicroUSD)
	}
}

func TestExhaustionStopsOneBucketAndResets(t *testing.T) {
	h := newHarness(t)
	h.account("commercial", store.DefaultOwnerID, store.DefaultCommercialBucketID, 2, nil)
	h.account("hosted", store.DefaultOwnerID, store.DefaultHostedBucketID, 1, func(a *api.Account) { a.AllowedModels = []string{"h"} })
	h.ok(h.e.MarkBucketExhausted(store.DefaultCommercialBucketID, time.Time{}))
	re := h.reject(RouteRequest{}, CodeBucketExhausted)
	midnight := time.Date(2025, 12, 23, 6, 0, 0, 0, time.UTC)
	if re.RetryAt == nil || !re.RetryAt.Equal(midnight) || !errors.Is(re, ErrNoEligibleRoute) {
		t.Fatalf("retry at %v", re.RetryAt)
	}
	h.settle(h.reserve(RouteRequest{Model: "h"}), 0) // the other budget is untouched
	h.advance(10*time.Hour - time.Second)
	h.reject(RouteRequest{}, CodeBucketExhausted)
	h.advance(time.Second)
	h.reserve(RouteRequest{})
}

func TestFallbackConsent(t *testing.T) {
	h := newHarness(t)
	h.account("commercial", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	h.account("hosted", store.DefaultOwnerID, store.DefaultHostedBucketID, 1, func(a *api.Account) {
		a.AllowedModels, a.FallbackEligible = nil, true
	})
	h.policy(func(p *api.RoutingPolicy) { p.FallbackAccountID, p.FallbackModel = "hosted", "hosted-model" })
	h.ok(h.st.SetSessionPin("resp", "commercial", "commercial-k0", "m"))

	// With budget available the fallback account never competes.
	if got := h.run(5, 0); got["commercial"] != 5 {
		t.Fatalf("%v", got)
	}
	h.ok(h.e.MarkBucketExhausted(store.DefaultCommercialBucketID, time.Time{}))

	re := h.reject(RouteRequest{AllowFallback: true}, CodeBucketExhausted)
	if !strings.Contains(re.Message, "No fallback is enabled") {
		t.Fatal(re.Message)
	}
	h.policy(func(p *api.RoutingPolicy) { p.FallbackConsent = true })
	h.reject(RouteRequest{}, CodeBucketExhausted)
	h.reject(RouteRequest{AllowFallback: true, PreviousResponseID: "resp"}, CodeBucketExhausted)

	res := h.reserve(RouteRequest{AllowFallback: true})
	if !res.FallbackUsed || res.Account.ID != "hosted" || res.ResolvedModel != "hosted-model" || !strings.Contains(res.RouteReason, "fallback") {
		t.Fatalf("%+v", res)
	}
	if sim := h.simulate(api.SimulateRouteRequest{}); !sim.FallbackUsed || sim.Selected == nil || reasonFor(sim, "commercial") != CodeBucketExhausted {
		t.Fatalf("%+v", sim)
	}
	h.bucket(store.DefaultHostedBucketID, func(b *api.BudgetBucket) { b.ExhaustedUntil = ptr(h.now().Add(time.Hour)) })
	h.reject(RouteRequest{AllowFallback: true}, CodeBucketExhausted)
}

func TestFallbackIsNotUsedForKeyFailuresOrThrottling(t *testing.T) {
	h := newHarness(t)
	h.account("commercial", store.DefaultOwnerID, store.DefaultCommercialBucketID, 2, nil)
	h.account("hosted", store.DefaultOwnerID, store.DefaultHostedBucketID, 1, func(a *api.Account) {
		a.AllowedModels, a.FallbackEligible = []string{"h"}, true
	})
	h.policy(func(p *api.RoutingPolicy) {
		p.FallbackConsent, p.FallbackAccountID, p.FallbackModel = true, "hosted", "h"
	})
	// One throttled key pauses its sibling on the same budget.
	h.ok(h.e.MarkCredentialCooldown("commercial-k0", h.now().Add(time.Minute), ReasonRateLimited))
	h.reject(RouteRequest{AllowFallback: true}, CodeBucketThrottled)
	h.advance(time.Minute)
	h.settle(h.reserve(RouteRequest{}), 0)

	// A key-specific failure moves on to the next key.
	h.ok(h.e.MarkCredentialInvalid("commercial-k0", "http_401"))
	if res := h.reserve(RouteRequest{}); res.Credential.ID != "commercial-k1" {
		t.Fatal("did not use the next key")
	}
	h.ok(h.e.MarkCredentialInvalid("commercial-k1", "http_401"))
	h.reject(RouteRequest{AllowFallback: true}, CodeCredentialInvalid)
}

func TestSessionAffinity(t *testing.T) {
	h := newHarness(t)
	h.pool("a", "b")
	h.ok(h.e.PinSession("resp", "b", "b-k0", "m"))
	for i := 0; i < 5; i++ {
		res := h.reserve(RouteRequest{PreviousResponseID: "resp", Endpoint: "/v1/responses"})
		if res.Account.ID != "b" || res.Credential.ID != "b-k0" {
			t.Fatalf("continuation moved to %s", res.Account.ID)
		}
		h.settle(res, 1_000_000)
	}
	h.reject(RouteRequest{PreviousResponseID: "never seen"}, CodeSessionUnknown)
	h.ok(h.e.MarkCredentialInvalid("b-k0", "http_401"))
	h.reject(RouteRequest{PreviousResponseID: "resp"}, CodeCredentialInvalid)
	h.ok(h.st.DeleteAccount("b"))
	h.reject(RouteRequest{PreviousResponseID: "resp"}, CodeSessionPinned)
}

func TestFiltersReportReasons(t *testing.T) {
	h := newHarness(t)
	add := func(id string, edit func(*api.Account)) {
		h.account(id, store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, edit)
	}
	add("good", func(a *api.Account) { a.ModelAliases = map[string]string{"fast": "m"} })
	add("disabled", func(a *api.Account) { a.Enabled = false })
	add("wrongmodel", func(a *api.Account) { a.AllowedModels = []string{"M"} })
	add("nostream", func(a *api.Account) { a.SupportsStreaming = false })
	add("notools", func(a *api.Account) { a.SupportsTools = false })
	add("noresponses", func(a *api.Account) { a.SupportsResponses = false })
	h.account("nokeys", store.DefaultOwnerID, store.DefaultCommercialBucketID, 0, nil)
	add("cooling", nil)
	h.ok(h.e.MarkCredentialCooldown("cooling-k0", h.now().Add(time.Hour), "http_503"))
	c, _ := h.st.GetCredential("nostream-k0")
	c.HasSecret = false
	_, err := h.st.UpsertCredential(c)
	h.ok(err)

	sim := h.simulate(api.SimulateRouteRequest{Endpoint: "/v1/responses", Stream: true, NeedsTools: true})
	for id, want := range map[string]string{
		"disabled": CodeAccountDisabled, "wrongmodel": CodeModelNotAllowed, "nostream": CodeUnsupportedStreaming,
		"notools": CodeUnsupportedTools, "noresponses": CodeUnsupportedResponses, "nokeys": CodeNoCredentials,
		"cooling": CodeCredentialCooldown,
	} {
		if got := reasonFor(sim, id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if sim.Selected == nil || sim.Selected.AccountID != "good" || len(sim.Candidates) != 1 {
		t.Fatalf("selected %+v", sim.Selected)
	}
	if got := reasonFor(h.simulate(api.SimulateRouteRequest{}), "nostream-k0"); got != CodeMissingSecret {
		t.Errorf("missing secret reported as %q", got)
	}
	if res := h.reserve(RouteRequest{Model: "fast"}); res.ResolvedModel != "m" || res.Account.ID != "good" {
		t.Fatalf("alias resolved to %+v", res)
	}
	h.reject(RouteRequest{Endpoint: "/v1/embeddings"}, CodeUnsupportedEndpoint)
	h.reject(RouteRequest{Model: "nope"}, CodeAccountDisabled)
}

func TestExcludedKeysAreNotRetried(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 2, nil)
	tried := map[string]bool{}
	for i := 0; i < 2; i++ {
		res := h.reserve(RouteRequest{ExcludeCredentialIDs: tried})
		if tried[res.Credential.ID] {
			t.Fatal("same key tried twice")
		}
		tried[res.Credential.ID] = true
		h.settle(res, 0)
	}
	h.reject(RouteRequest{ExcludeCredentialIDs: tried}, CodeExcluded)
	h.reject(RouteRequest{ExcludeAccountIDs: map[string]bool{"a": true}}, CodeExcluded)
	h.reject(RouteRequest{ExcludeBucketIDs: map[string]bool{store.DefaultCommercialBucketID: true}}, CodeExcluded)
}

func TestHardCapIsOptInAndReservesAtomically(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	h.policy(func(p *api.RoutingPolicy) { p.QueueSize = 0 })
	h.snapshot(store.DefaultCommercialBucketID, 1_000_000)
	h.settle(h.reserve(RouteRequest{EstimatedMicroUSD: 5_000_000}), 0) // estimates only warn by default

	h.bucket(store.DefaultCommercialBucketID, func(b *api.BudgetBucket) { b.HardCapEnabled = true })
	h.reject(RouteRequest{EstimatedMicroUSD: 1_000_001}, CodeHardCap)

	var wg sync.WaitGroup
	var mu sync.Mutex
	var got []*Reservation
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, _, err := h.e.SelectAndReserve(context.Background(), RouteRequest{Model: "m", EstimatedMicroUSD: 300_000})
			if err == nil {
				mu.Lock()
				got = append(got, res)
				mu.Unlock()
			} else if !errors.Is(err, ErrQueueFull) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(got) != 3 {
		t.Fatalf("%d reservations of $0.30 fit in $1.00, want 3", len(got))
	}
	h.advance(time.Second)
	for _, res := range got {
		h.settle(res, 100_000)
	}
	h.settle(h.reserve(RouteRequest{EstimatedMicroUSD: 700_000}), 700_000)
	h.reject(RouteRequest{EstimatedMicroUSD: 1}, CodeHardCap)
}

func TestUnknownBalancePolicies(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	set := func(p api.UnknownBalancePolicy) {
		h.policy(func(rp *api.RoutingPolicy) { rp.UnknownBalancePolicy = p })
	}
	sim := h.simulate(api.SimulateRouteRequest{})
	if sim.Selected == nil || sim.Selected.RemainingFrac != nil || !strings.Contains(sim.WarningMessage, "unknown") {
		t.Fatalf("conservative: %+v", sim)
	}
	set(api.UnknownPolicyBlock)
	h.reject(RouteRequest{}, CodeUnknownBlocked)
	h.snapshot(store.DefaultCommercialBucketID, 10_000_000)
	h.reject(RouteRequest{}, CodeUnknownBlocked) // the price is still unknown
	h.settle(h.reserve(RouteRequest{EstimatedMicroUSD: 10}), 10)

	set(api.UnknownPolicyConservative)
	h.bucket(store.DefaultCommercialBucketID, func(b *api.BudgetBucket) { b.HardCapEnabled = true })
	h.reject(RouteRequest{}, CodeUnknownCostHardCap)
	set(api.UnknownPolicyAllowWithWarn)
	h.reserve(RouteRequest{})
}

func TestConservativePolicyPrefersKnownBalances(t *testing.T) {
	h := newHarness(t)
	h.pool("a", "b")
	h.snapshot("bb", 6_000_000)
	if sim := h.simulate(api.SimulateRouteRequest{}); sim.Selected.AccountID != "b" {
		t.Fatalf("%+v", sim.Selected)
	}
	h.policy(func(p *api.RoutingPolicy) { p.UnknownBalancePolicy = api.UnknownPolicyAllowWithWarn })
	if sim := h.simulate(api.SimulateRouteRequest{}); sim.Selected.AccountID != "a" {
		t.Fatalf("%+v", sim.Selected)
	}
}

func TestPerModelCaps(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, func(a *api.Account) { a.AllowedModels = []string{"m", "n"} })
	h.policy(func(p *api.RoutingPolicy) {
		p.QueueSize = 0
		p.PerModelCaps = map[string]api.PerModelCap{"m": {ModelID: "m", DailyCapMicroUSD: ptr(int64(1_000_000)), HardCapEnabled: true, MaxConcurrency: 1}}
	})
	res := h.reserve(RouteRequest{EstimatedMicroUSD: 1000})
	h.reject(RouteRequest{EstimatedMicroUSD: 1000}, "queue_full")
	h.settle(h.reserve(RouteRequest{Model: "n"}), 0)
	h.settle(res, 1_000_000)
	h.reject(RouteRequest{EstimatedMicroUSD: 1000}, CodeModelCap)
	h.reserve(RouteRequest{Model: "n"})
	h.policy(func(p *api.RoutingPolicy) {
		p.PerModelCaps = map[string]api.PerModelCap{"m": {AllowedAccountIDs: []string{"other"}}}
	})
	h.reject(RouteRequest{}, CodeModelAccount)
}

func TestSimulateHasNoSideEffects(t *testing.T) {
	h := newHarness(t)
	h.pool("a", "b")
	first := h.simulate(api.SimulateRouteRequest{})
	for i := 0; i < 50; i++ {
		if s := h.simulate(api.SimulateRouteRequest{}); s.Selected.AccountID != first.Selected.AccountID {
			t.Fatal("simulation advanced the rotation")
		}
	}
	if res := h.reserve(RouteRequest{}); res.Account.ID != first.Selected.AccountID {
		t.Fatal("simulation did not predict the real choice")
	}
	if h.e.ActiveInFlight() != 1 {
		t.Fatal("simulation reserved capacity")
	}
}

func TestDrain(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, func(a *api.Account) { a.MaxConcurrency = 1 })
	res := h.reserve(RouteRequest{})
	queued := make(chan error, 1)
	go func() {
		_, _, err := h.e.SelectAndReserve(context.Background(), RouteRequest{Model: "m"})
		queued <- err
	}()
	for n := 0; n == 0; time.Sleep(time.Millisecond) {
		h.e.mu.Lock()
		n = len(h.e.waiters)
		h.e.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := h.e.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain returned %v with work in flight", err)
	}
	if err := <-queued; !errors.Is(err, ErrDraining) {
		t.Fatalf("queued request got %v", err)
	}
	h.reject(RouteRequest{}, "draining")

	done := make(chan error, 1)
	go func() { done <- h.e.Drain(context.Background()) }()
	h.settle(res, 5)
	select {
	case err := <-done:
		h.ok(err)
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not notice the last attempt ending")
	}
	h.e.Resume()
	h.reserve(RouteRequest{})
}

func TestRestartRecoversInterruptedAttempts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, st: st, clock: time.Date(2025, 12, 22, 20, 0, 0, 0, time.UTC)}
	h.e = New(st, h.now)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, func(a *api.Account) { a.MaxConcurrency = 1 })
	lost := h.reserve(RouteRequest{})
	h.ok(st.Close())

	h.st, err = store.Open(path)
	h.ok(err)
	defer h.st.Close()
	h.e = New(h.st, h.now)
	h.reserve(RouteRequest{}) // the slot is not held by a dead process
	if a, _ := h.st.GetAttempt(lost.AttemptID); a.Status != api.AttemptUncertain || a.CostMicroUSD != nil {
		t.Fatalf("%+v", a)
	}
}

func (h *harness) price(model string, key api.BucketKey, in, out int64, reasoning *int64) {
	h.t.Helper()
	_, err := h.st.UpsertModelPrice(api.ModelPrice{ModelID: model, BucketKey: key, EffectiveFrom: h.now().Add(-time.Hour), InputMicroUSDPerMTok: in, OutputMicroUSDPerMTok: out, ReasoningMicroUSDPerMTok: reasoning})
	h.ok(err)
}

func (h *harness) hardCap(remaining int64) {
	h.t.Helper()
	h.policy(func(p *api.RoutingPolicy) { p.QueueSize = 0 })
	h.bucket(store.DefaultCommercialBucketID, func(b *api.BudgetBucket) { b.HardCapEnabled = true })
	h.snapshot(store.DefaultCommercialBucketID, remaining)
}

func TestReservationPricesTheResolvedCandidate(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, func(a *api.Account) {
		a.AllowedModels = []string{"dear", "unpriced"}
		a.ModelAliases = map[string]string{"cheap": "dear", "free": "unpriced", "plain": "dear"}
	})
	// The requested names have prices of their own, which must not be used.
	h.price("cheap", "", 1, 1, nil)
	h.price("free", "", 1, 1, nil)
	h.price("dear", "", 1, 1, nil) // superseded by the price for this bucket
	h.price("dear", api.BucketCommercialCloud, 1_000_000, 10_000_000, nil)
	h.hardCap(1_000_000)

	for _, model := range []string{"cheap", "plain", "dear"} {
		res := h.reserve(RouteRequest{Model: model, InputTokens: 1000, MaxOutputTokens: 5000})
		if res.ReservedMicroUSD != 51_000 {
			t.Fatalf("%s reserved %d, want 51000", model, res.ReservedMicroUSD)
		}
		if a, err := h.st.GetAttempt(res.AttemptID); err != nil || a.ReservedMicroUSD != 51_000 {
			t.Fatalf("%s persisted %d, %v", model, a.ReservedMicroUSD, err)
		}
		h.settle(res, 0)
		h.reject(RouteRequest{Model: model, InputTokens: 1000, MaxOutputTokens: 100_000}, CodeHardCap)
	}
	h.reject(RouteRequest{Model: "free", InputTokens: 1000, MaxOutputTokens: 10}, CodeUnknownCostHardCap)
	// A caller's own figure cannot stand in for a missing price once tokens are given.
	h.reject(RouteRequest{Model: "free", InputTokens: 1000, EstimatedMicroUSD: 1}, CodeUnknownCostHardCap)
}

func TestHardCapReservesOutputWithoutALimit(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	h.price("m", "", 1_000_000, 10_000_000, nil)
	const open = 1_000 + defaultOutputReserve*10

	// Without a hard cap nothing is assumed about the output.
	res := h.reserve(RouteRequest{InputTokens: 1000})
	if res.ReservedMicroUSD != 1000 {
		t.Fatalf("soft reservation %d", res.ReservedMicroUSD)
	}
	h.settle(res, 0)

	h.hardCap(2*open + 1)
	first := h.reserve(RouteRequest{InputTokens: 1000})
	if first.ReservedMicroUSD != open {
		t.Fatalf("reserved %d, want %d", first.ReservedMicroUSD, open)
	}
	second := h.reserve(RouteRequest{InputTokens: 1000})
	h.reject(RouteRequest{InputTokens: 1000}, "queue_full") // all of it is held
	h.settle(first, 0)
	h.settle(second, 0)

	h.reject(RouteRequest{InputTokens: 1000, Choices: 3}, CodeHardCap)
	h.reject(RouteRequest{InputTokens: 1000, MaxOutputTokens: 1 << 62, Choices: 1 << 62}, CodeHardCap)
	if sim := h.simulate(api.SimulateRouteRequest{}); sim.Selected == nil {
		t.Fatalf("%+v", sim)
	}
	h.snapshot(store.DefaultCommercialBucketID, open-1001)
	h.reject(RouteRequest{InputTokens: 1000}, CodeHardCap)
	if sim := h.simulate(api.SimulateRouteRequest{}); reasonFor(sim, "a") != CodeHardCap {
		t.Fatalf("simulation disagrees with routing: %+v", sim)
	}
	h.settle(h.reserve(RouteRequest{InputTokens: 1000, MaxOutputTokens: 100}), 0)
}

func TestPerModelHardCapReservesOutputWithoutALimit(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	h.price("m", "", 0, 10_000_000, ptr(int64(20_000_000)))
	h.policy(func(p *api.RoutingPolicy) {
		p.PerModelCaps = map[string]api.PerModelCap{"m": {DailyCapMicroUSD: ptr(int64(defaultOutputReserve * 15)), HardCapEnabled: true}}
	})
	// Reasoning tokens cost more here, and all of the output might be reasoning.
	h.reject(RouteRequest{InputTokens: 1}, CodeModelCap)
	if res := h.reserve(RouteRequest{InputTokens: 1, MaxOutputTokens: 1000}); res.ReservedMicroUSD != 20_000 {
		t.Fatalf("reserved %d", res.ReservedMicroUSD)
	}
}

func TestFallbackReservationUsesTheFallbackPrice(t *testing.T) {
	h := newHarness(t)
	h.account("commercial", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	h.account("hosted", store.DefaultOwnerID, store.DefaultHostedBucketID, 1, func(a *api.Account) {
		a.AllowedModels, a.FallbackEligible = []string{"h"}, true
	})
	h.price("m", "", 1_000_000, 1_000_000, nil)
	h.price("h", api.BucketTAMUSHosted, 3_000_000, 3_000_000, nil)
	h.policy(func(p *api.RoutingPolicy) {
		p.FallbackConsent, p.FallbackAccountID, p.FallbackModel = true, "hosted", "h"
	})
	h.ok(h.e.MarkBucketExhausted(store.DefaultCommercialBucketID, time.Time{}))
	res := h.reserve(RouteRequest{AllowFallback: true, InputTokens: 100, MaxOutputTokens: 100})
	if !res.FallbackUsed || res.ReservedMicroUSD != 600 {
		t.Fatalf("%+v", res)
	}
}

func TestAnthropicMessagesEndpointIsRouted(t *testing.T) {
	h := newHarness(t)
	h.account("a", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, nil)
	sim := h.simulate(api.SimulateRouteRequest{Model: "m", Endpoint: "/v1/messages", Stream: true, NeedsTools: true})
	if sim.Selected == nil || sim.Selected.AccountID != "a" {
		t.Fatalf("expected /v1/messages to route to account a, got %+v", sim)
	}
	res := h.reserve(RouteRequest{Model: "m", Endpoint: "/v1/messages", Stream: true, NeedsTools: true})
	if res == nil || res.Account.ID != "a" {
		t.Fatalf("expected reservation on /v1/messages, got %+v", res)
	}
	h.settle(res, 100)
}

func TestExperimentalMultiAccountPoolRoutesAcrossOwners(t *testing.T) {
	h := newHarness(t)
	_, err := h.st.UpsertOwner(api.Owner{ID: "friend", Name: "Friend"})
	h.ok(err)
	for _, b := range store.DefaultTAMUBuckets("friend") {
		_, err := h.st.UpsertBucket(b)
		h.ok(err)
	}
	tamu := func(a *api.Account) {
		a.ProviderType, a.BaseURL, a.MaxConcurrency = api.ProviderTAMU, "https://chat-api.tamu.ai", 100
	}
	h.account("mine", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, tamu)
	h.account("theirs", "friend", "friend-commercial_cloud", 1, tamu)

	// Disabled by default: strict single-owner isolation.
	if got := h.run(10, 1000); got["mine"] != 10 || got["theirs"] != 0 {
		t.Fatalf("expected single-owner routing when disabled, got %v", got)
	}
	if r := reasonFor(h.simulate(api.SimulateRouteRequest{}), "theirs"); r != CodeOwnerScope {
		t.Fatalf("expected CodeOwnerScope when disabled, got %q", r)
	}

	// Enable experimental multi-account pooling.
	h.policy(func(p *api.RoutingPolicy) { p.ExperimentalMultiAccountPool = true })

	// usage_aware distributes evenly across both owners' buckets.
	if got := h.run(20, 100_000); got["mine"] != 10 || got["theirs"] != 10 {
		t.Fatalf("expected even usage_aware split across pooled owners, got %v", got)
	}

	// weighted_round_robin shares WRR state smoothly across pooled owners.
	acct, err := h.st.GetAccount("mine")
	h.ok(err)
	acct.Weight = 3
	_, err = h.st.UpsertAccount(acct)
	h.ok(err)
	h.policy(func(p *api.RoutingPolicy) { p.DefaultStrategy = api.StrategyWeightedRoundRobin })
	if got := h.run(40, 0); got["mine"] != 30 || got["theirs"] != 10 {
		t.Fatalf("expected 30/10 WRR split across pooled owners, got %v", got)
	}

	// Explicit non-active OwnerID still restricts to that owner.
	for i := 0; i < 4; i++ {
		res := h.reserve(RouteRequest{OwnerID: "friend"})
		if res.Account.ID != "theirs" {
			t.Fatalf("explicit owner scope ignored under pooling: got %s", res.Account.ID)
		}
		h.settle(res, 0)
	}

	// Exhausting primary owner's bucket routes directly to the other pooled owner without fallback.
	h.ok(h.e.MarkBucketExhausted(store.DefaultCommercialBucketID, time.Time{}))
	res := h.reserve(RouteRequest{})
	if res.Account.ID != "theirs" || res.FallbackUsed {
		t.Fatalf("expected direct pooled failover to theirs, got %+v", res)
	}
	h.settle(res, 0)

	// Unapproved org_pool TAMU account skips CodeApprovalRequired when experimental pooling is enabled.
	_, err = h.st.UpsertOwner(api.Owner{ID: "unapproved", Name: "Unapproved Pool", Kind: api.OwnerOrgPool})
	h.ok(err)
	_, err = h.st.UpsertBucket(api.BudgetBucket{ID: "b-unapproved", OwnerID: "unapproved", ProviderType: api.ProviderTAMU, BucketKey: api.BucketCommercialCloud, Name: "Unapproved", DailyLimitMicroUSD: 10_000_000, WarnThresholdPct: 80})
	h.ok(err)
	h.account("pool-acct", "unapproved", "b-unapproved", 1, tamu)
	if r := reasonFor(h.simulate(api.SimulateRouteRequest{OwnerID: "unapproved"}), "pool-acct"); r != "" {
		t.Fatalf("expected unapproved TAMU pool account to be eligible when experimental pooling is enabled, excluded for %q", r)
	}

	// Disabling restores strict owner isolation and approval requirement.
	h.policy(func(p *api.RoutingPolicy) {
		p.ExperimentalMultiAccountPool = false
		p.DefaultStrategy = api.StrategyUsageAware
	})
	h.reject(RouteRequest{OwnerID: "unapproved"}, CodeApprovalRequired)
	if r := reasonFor(h.simulate(api.SimulateRouteRequest{}), "theirs"); r != CodeOwnerScope {
		t.Fatalf("expected CodeOwnerScope after disabling pooling, got %q", r)
	}
}

func TestCredentialBucketsRouteAndChargeByModel(t *testing.T) {
	h := newHarness(t)
	models := []struct {
		id  string
		key api.BucketKey
	}{
		{"claude-opus-5-5", api.BucketCommercialCloud},
		{"protected.claude-opus-5-5", api.BucketCommercialCloud},
		{"meta-models/Muse-Glimmer-30B", api.BucketTAMUSHosted},
		{"ornith-ai/Ornith-1.5-397B", api.BucketTAMUSHosted},
	}
	h.account("legacy-hosted", store.DefaultOwnerID, store.DefaultHostedBucketID, 1, func(a *api.Account) {
		a.AllowedModels = nil
	})
	h.account("unified", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, func(a *api.Account) {
		a.AllowedModels = nil
	})
	commercial, hosted, err := h.st.EnsureCredentialBuckets("unified-k0")
	h.ok(err)
	h.policy(func(p *api.RoutingPolicy) { p.ExperimentalMultiAccountPool = true })
	h.snapshot(commercial.ID, 5_000_000)
	h.snapshot(hosted.ID, 100_000_000)

	const cost = 250_000
	for _, m := range models {
		res := h.reserve(RouteRequest{Model: m.id, OwnerID: store.DefaultOwnerID, EstimatedMicroUSD: cost})
		want := commercial
		if m.key == api.BucketTAMUSHosted {
			want = hosted
		}
		if res.Bucket.ID != want.ID || res.Bucket.BucketKey != m.key || res.ReservedMicroUSD != cost {
			t.Fatalf("%s reserved %d in %s (%s), want %d in %s (%s)", m.id, res.ReservedMicroUSD, res.Bucket.ID, res.Bucket.BucketKey, cost, want.ID, m.key)
		}
		h.settle(res, cost)
	}
	for _, bucket := range []api.BudgetBucket{commercial, hosted} {
		status, err := h.st.BucketStatus(bucket, 0, 0, h.now())
		h.ok(err)
		if status.LocalSpendWindowMicroUSD != 2*cost {
			t.Fatalf("%s charged %d, want %d", bucket.BucketKey, status.LocalSpendWindowMicroUSD, 2*cost)
		}
	}
	h.ok(h.e.MarkBucketExhausted(commercial.ID, time.Time{}))
	h.reject(RouteRequest{Model: models[0].id, OwnerID: store.DefaultOwnerID}, CodeBucketExhausted)
}

func TestActiveCredentialAndScopedPoolFailover(t *testing.T) {
	h := newHarness(t)
	h.account("mine", store.DefaultOwnerID, store.DefaultCommercialBucketID, 2, nil)
	first, firstHosted, err := h.st.EnsureCredentialBuckets("mine-k0")
	h.ok(err)
	second, _, err := h.st.EnsureCredentialBuckets("mine-k1")
	h.ok(err)
	h.ok(h.st.SetOwnerActiveCredential(store.DefaultOwnerID, "mine-k1"))
	_, err = h.st.UpsertOwner(api.Owner{ID: "other", Name: "Other group"})
	h.ok(err)
	for _, b := range store.DefaultTAMUBuckets("other") {
		_, err := h.st.UpsertBucket(b)
		h.ok(err)
	}
	h.account("theirs", "other", "other-commercial_cloud", 1, nil)

	model := "claude-opus-5-5"
	for _, id := range []string{"mine", "theirs"} {
		a, err := h.st.GetAccount(id)
		h.ok(err)
		a.AllowedModels = []string{model}
		_, err = h.st.UpsertAccount(a)
		h.ok(err)
	}
	req := RouteRequest{OwnerID: store.DefaultOwnerID, Model: model, EstimatedMicroUSD: 100}
	pick := func(id string, cost int64) {
		t.Helper()
		res := h.reserve(req)
		if res.Account.OwnerID != req.OwnerID || res.Credential.ID != id {
			t.Fatalf("wanted %s in %s, routed to %s in %s", id, req.OwnerID, res.Credential.ID, res.Account.OwnerID)
		}
		h.settle(res, cost)
	}
	pick("mine-k1", 0)
	sim := h.simulate(api.SimulateRouteRequest{Model: model, OwnerID: req.OwnerID})
	if !slices.ContainsFunc(sim.Exclusions, func(ex api.CandidateExclusion) bool {
		return ex.ReasonCode == CodeNotActiveKey && ex.CredentialID == "mine-k0"
	}) {
		t.Fatalf("missing inactive key exclusion: %+v", sim.Exclusions)
	}

	h.policy(func(p *api.RoutingPolicy) { p.ExperimentalMultiAccountPool = true })
	h.ok(h.e.MarkCredentialCooldown("mine-k0", h.now().Add(time.Minute), "rate_limited"))
	pick("mine-k1", 0)
	h.e.mu.Lock()
	rs, err := h.e.loadLocked()
	h.e.mu.Unlock()
	h.ok(err)
	if rs.throttled[first.ID].IsZero() || rs.throttled[firstHosted.ID].IsZero() || !rs.throttled[second.ID].IsZero() {
		t.Fatalf("rate limit did not stay within the key's buckets: %v", rs.throttled)
	}
	h.advance(2 * time.Minute)
	h.bucket(first.ID, func(b *api.BudgetBucket) { b.DailyLimitMicroUSD = 100 })
	h.snapshot(second.ID, 1)
	pick("mine-k0", 100)
	pick("mine-k1", 0)
	h.ok(h.e.MarkBucketExhausted(second.ID, time.Time{}))
	h.reject(req, CodeBucketExhausted)
	req.OwnerID = "other"
	pick("theirs-k0", 0)
}

func TestHostedFallbackWithoutConfiguredAccount(t *testing.T) {
	h := newHarness(t)
	const commercialModel = "claude-opus-5-5"
	const hostedModel = "meta-models/Muse-Glimmer-30B"
	h.account("unified", store.DefaultOwnerID, store.DefaultCommercialBucketID, 1, func(a *api.Account) {
		a.AllowedModels, a.FallbackEligible = []string{commercialModel, hostedModel}, true
	})
	commercial, hosted, err := h.st.EnsureCredentialBuckets("unified-k0")
	h.ok(err)
	h.policy(func(p *api.RoutingPolicy) {
		p.FallbackConsent, p.FallbackModel = true, hostedModel
	})
	h.ok(h.e.MarkBucketExhausted(commercial.ID, time.Time{}))

	res := h.reserve(RouteRequest{OwnerID: store.DefaultOwnerID, Model: commercialModel, AllowFallback: true})
	if !res.FallbackUsed || res.ResolvedModel != hostedModel || res.Bucket.ID != hosted.ID {
		t.Fatalf("expected fallback in the active credential's hosted bucket, got %+v", res)
	}
	h.settle(res, 0)
}
