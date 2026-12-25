// Package router selects an eligible upstream for each request, reserves it
// atomically before dispatch and settles it once.
//
// Eligibility is decided per credential, but scoring happens per budget bucket:
// several keys on one bucket are one budget and get one share of the traffic.
package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/store"
)

const (
	// DefaultMaxConcurrency applies when an account sets no limit.
	DefaultMaxConcurrency = 8

	defaultQueueTimeout = 10 * time.Second
	defaultCooldown     = 30 * time.Second
	// queueRecheck picks up changes that do not signal the engine, such as an
	// expiring cooldown or an edited limit.
	queueRecheck = 250 * time.Millisecond
)

// Reason codes that make a credential cooldown apply to its whole bucket, so
// fair-use throttling is never dodged with a sibling key.
const (
	ReasonRateLimited = "rate_limited"
	ReasonThrottled   = "throttled"
)

var (
	ErrNoEligibleRoute = errors.New("router: no eligible route")
	ErrQueueFull       = errors.New("router: queue full")
	ErrQueueTimeout    = errors.New("router: timed out waiting for capacity")
	ErrDraining        = errors.New("router: draining, not accepting new requests")
)

// RouteError explains a failed selection. Match the cause with errors.Is.
type RouteError struct {
	Err     error
	Code    string     // dominant exclusion reason, or queue_full, queue_timeout, draining
	Message string     // safe to show to clients; names no accounts or keys
	RetryAt *time.Time // earliest known time the situation changes
}

func (e *RouteError) Error() string { return e.Message }
func (e *RouteError) Unwrap() error { return e.Err }

// RouteRequest describes one upstream attempt. The Exclude sets hold IDs already
// tried for the same logical request.
type RouteRequest struct {
	RequestID, LocalRequestID, ClientName, OwnerID, Model, Endpoint, PreviousResponseID string
	AttemptNumber                                                                       int
	Stream, NeedsTools                                                                  bool
	// AllowFallback marks a new stateless request. The policy must also consent.
	AllowFallback bool
	// InputTokens and MaxOutputTokens size the reservation. They are priced for
	// each candidate's resolved model and bucket, never for the requested name.
	// MaxOutputTokens of 0 means the client set no limit. It applies to each of
	// Choices parallel completions; fewer than 1 means 1.
	InputTokens, MaxOutputTokens, Choices int64
	// EstimatedMicroUSD is a caller-supplied cost. With token counts as well, it
	// is only a lower bound.
	EstimatedMicroUSD                                         int64
	ExcludeAccountIDs, ExcludeCredentialIDs, ExcludeBucketIDs map[string]bool
}

// Reservation is a dispatched slot. Pass it to Settle exactly when the attempt
// ends, whatever the outcome.
type Reservation struct {
	AttemptID        string
	Account          api.Account
	Credential       api.Credential
	Bucket           api.BudgetBucket
	ResolvedModel    string
	RouteReason      string
	FallbackUsed     bool
	ReservedMicroUSD int64
	StartedAt        time.Time
}

type AttemptOutcome struct {
	Status               api.AttemptStatus
	HTTPStatus           int
	ReasonCode           string
	InputTokens          int64
	OutputTokens         int64
	CachedTokens         int64
	ReasoningTokens      int64
	TokenProvenance      api.TokenProvenance
	CostMicroUSD         *int64
	CacheSavingsMicroUSD int64
	// CostProvenance left empty with a nil cost asks Settle to price the tokens.
	CostProvenance api.CostProvenance
	LatencyMs      int64
}

type activeAttempt struct {
	ownerID, bucketID, accountID, credentialID, model string
	reserved                                          int64
	// unsettled is set when the ledger write failed: the slot is free again but
	// the money stays held until a retried Settle succeeds.
	unsettled bool
}

type routeResult struct {
	res *Reservation
	sim api.SimulateRouteResponse
	err error
}

type waiter struct {
	ctx  context.Context
	req  RouteRequest
	done chan routeResult // buffered; written once, under Engine.mu
	last routeResult      // latest explanation, for the timeout error
}

// Engine holds live reservations. One Engine must own a Store's routing.
type Engine struct {
	st  *store.Store
	now func() time.Time

	mu        sync.Mutex
	active    map[string]*activeAttempt
	waiters   []*waiter // FIFO
	draining  bool
	recovered bool
	changed   chan struct{} // closed and replaced whenever a slot frees

	seq        uint64
	lastPicked map[string]uint64 // bucket, account and credential IDs, for tie rotation
	skipped    map[string]int    // consecutive times an eligible bucket was passed over
	wrr        map[string]float64
}

func New(st *store.Store, nowFn func() time.Time) *Engine {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Engine{
		st: st, now: nowFn,
		active: map[string]*activeAttempt{}, changed: make(chan struct{}),
		lastPicked: map[string]uint64{}, skipped: map[string]int{}, wrr: map[string]float64{},
	}
}

// SelectAndReserve picks a route and reserves it in one critical section, so
// parallel callers can never oversubscribe a slot or a hard cap. When every
// otherwise eligible route is only busy, it waits in a bounded FIFO queue.
func (e *Engine) SelectAndReserve(ctx context.Context, req RouteRequest) (*Reservation, api.SimulateRouteResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, api.SimulateRouteResponse{}, err
	}
	e.mu.Lock()
	if e.draining {
		e.mu.Unlock()
		return fail(ErrDraining, "draining", "TamuMux is shutting down or updating. Retry shortly.", nil, api.SimulateRouteResponse{})
	}
	if !e.recovered {
		if _, err := e.st.RecoverInterrupted(); err != nil {
			e.mu.Unlock()
			return nil, api.SimulateRouteResponse{}, fmt.Errorf("recover interrupted attempts: %w", err)
		}
		e.recovered = true
	}
	// Serving waiters first means capacity left over is of no use to any of them,
	// so taking it is not queue jumping.
	e.serveWaitersLocked()
	rs, err := e.loadLocked()
	if err != nil {
		e.mu.Unlock()
		return nil, api.SimulateRouteResponse{}, err
	}
	out, busy := e.tryLocked(rs, req)
	if !busy {
		e.mu.Unlock()
		return out.res, out.sim, out.err
	}
	if len(e.waiters) >= rs.policy.QueueSize {
		e.mu.Unlock()
		return fail(ErrQueueFull, "queue_full", "All eligible upstream slots are busy and the wait queue is full. Retry shortly.", nil, out.sim)
	}
	w := &waiter{ctx: ctx, req: req, done: make(chan routeResult, 1), last: out}
	e.waiters = append(e.waiters, w)
	e.mu.Unlock()

	timeout := defaultQueueTimeout
	if rs.policy.QueueTimeoutMs > 0 {
		timeout = time.Duration(rs.policy.QueueTimeoutMs) * time.Millisecond
	}
	return e.wait(w, timeout)
}

func (e *Engine) wait(w *waiter, timeout time.Duration) (*Reservation, api.SimulateRouteResponse, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	recheck := time.NewTicker(queueRecheck)
	defer recheck.Stop()
	for {
		select {
		case r := <-w.done:
			if r.res != nil && w.ctx.Err() != nil {
				return nil, r.sim, e.abandon(r.res, w.ctx.Err())
			}
			return r.res, r.sim, r.err
		case <-w.ctx.Done():
			if e.leaveQueue(w) {
				return nil, w.last.sim, w.ctx.Err()
			}
			// Granted at the same moment the client left: hand the slot back.
			r := <-w.done
			if r.res != nil {
				return nil, r.sim, e.abandon(r.res, w.ctx.Err())
			}
			return nil, r.sim, w.ctx.Err()
		case <-deadline.C:
			if e.leaveQueue(w) {
				return fail(ErrQueueTimeout, "queue_timeout", "Timed out waiting for an upstream slot. Retry shortly or raise the concurrency limit.", nil, w.last.sim)
			}
			r := <-w.done
			return r.res, r.sim, r.err
		case <-recheck.C:
			e.mu.Lock()
			if len(e.waiters) > 0 && e.waiters[0] == w { // one poller is enough
				e.serveWaitersLocked()
			}
			e.mu.Unlock()
		}
	}
}

// leaveQueue reports false when the waiter was already answered.
func (e *Engine) leaveQueue(w *waiter) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, x := range e.waiters {
		if x == w {
			e.waiters = append(e.waiters[:i:i], e.waiters[i+1:]...)
			return true
		}
	}
	return false
}

// abandon settles a reservation that was never dispatched and so cost nothing.
func (e *Engine) abandon(res *Reservation, cause error) error {
	zero := int64(0)
	err := e.Settle(context.Background(), res, AttemptOutcome{
		Status: api.AttemptCancelled, ReasonCode: "cancelled_before_dispatch",
		CostMicroUSD: &zero, CostProvenance: api.CostEstimatedLocal,
	})
	return errors.Join(cause, err)
}

// serveWaitersLocked offers capacity in arrival order. A waiter that still
// cannot run does not block later ones that need a different route.
func (e *Engine) serveWaitersLocked() {
	if len(e.waiters) == 0 {
		return
	}
	rs, err := e.loadLocked()
	if err != nil {
		return // transient storage failure: waiters retry on the next recheck
	}
	kept := e.waiters[:0:0]
	for _, w := range e.waiters {
		if w.ctx.Err() != nil {
			kept = append(kept, w) // its own goroutine is about to remove it
			continue
		}
		out, busy := e.tryLocked(rs, w.req)
		if busy {
			w.last = out
			kept = append(kept, w)
			continue
		}
		w.done <- out
	}
	e.waiters = kept
}

// tryLocked decides and, on success, persists and activates the reservation.
// busy means the request may succeed once something in flight finishes.
func (e *Engine) tryLocked(rs *routingState, req RouteRequest) (out routeResult, busy bool) {
	d, err := e.decide(rs, req)
	if err != nil {
		return routeResult{err: err}, false
	}
	if d.pick == nil {
		if d.busy {
			return routeResult{sim: d.sim}, true
		}
		_, sim, err := fail(ErrNoEligibleRoute, d.code, d.sim.ErrorMessage, d.retryAt, d.sim)
		return routeResult{sim: sim, err: err}, false
	}
	p := d.pick
	res := &Reservation{
		AttemptID: newAttemptID(), Account: p.account, Credential: p.cred, Bucket: p.bucket,
		ResolvedModel: p.model, RouteReason: d.sim.Reason, FallbackUsed: d.sim.FallbackUsed,
		ReservedMicroUSD: p.estimate, StartedAt: rs.now,
	}
	if err := e.st.CreateAttempt(api.AttemptRecord{
		ID: res.AttemptID, RequestID: req.RequestID, LocalRequestID: req.LocalRequestID, AttemptNumber: req.AttemptNumber,
		AccountID: p.account.ID, AccountName: p.account.Name, CredentialID: p.cred.ID, CredentialAlias: p.cred.Alias,
		BucketID: p.bucket.ID, BucketKey: p.bucket.BucketKey, ClientName: req.ClientName, UpstreamModel: p.model,
		Status: api.AttemptReserved, StartedAt: res.StartedAt, ReservedMicroUSD: res.ReservedMicroUSD,
	}); err != nil {
		return routeResult{sim: d.sim, err: fmt.Errorf("persist reservation: %w", err)}, false
	}
	e.active[res.AttemptID] = &activeAttempt{
		ownerID: p.account.OwnerID, bucketID: p.bucket.ID, accountID: p.account.ID,
		credentialID: p.cred.ID, model: p.model, reserved: res.ReservedMicroUSD,
	}
	e.recordPick(d)
	return routeResult{res: res, sim: d.sim}, false
}

// Settle finalizes an attempt and frees its slot. Repeating it has no effect. It
// ignores cancellation of ctx, because a disconnected client must still be
// accounted for. After a storage error, call it again with the same outcome.
func (e *Engine) Settle(_ context.Context, res *Reservation, out AttemptOutcome) error {
	if res == nil || res.AttemptID == "" {
		return errors.New("router: settle needs a reservation")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.active[res.AttemptID]
	if a == nil {
		// Already settled, or reserved by an earlier Engine; the ledger decides.
		return e.finalize(res, out, e.now())
	}
	finished := e.now()
	err := e.finalize(res, out, finished)
	if err != nil {
		a.unsettled = true
	} else {
		delete(e.active, res.AttemptID)
		if terr := e.st.TouchCredentialUsed(res.Credential.ID, finished); terr != nil && !errors.Is(terr, store.ErrNotFound) {
			err = terr
		}
	}
	close(e.changed)
	e.changed = make(chan struct{})
	e.serveWaitersLocked()
	return err
}

func (e *Engine) finalize(res *Reservation, out AttemptOutcome, finished time.Time) error {
	if out.CostMicroUSD == nil && out.CostProvenance == "" &&
		(out.TokenProvenance == api.TokenMeasured || out.TokenProvenance == api.TokenEstimated) {
		price, err := e.st.FindEffectivePriceForBucket(res.ResolvedModel, res.Bucket.BucketKey, res.StartedAt)
		if err != nil {
			return err
		}
		if price == nil {
			price = accounting.LookupDefaultPrice(res.ResolvedModel, res.Bucket.BucketKey)
		}
		out.CostMicroUSD, out.CostProvenance = accounting.ComputeCost(out.InputTokens, out.OutputTokens, out.CachedTokens, out.ReasoningTokens, price)
		out.CacheSavingsMicroUSD = accounting.ComputeCacheSavings(out.InputTokens, out.CachedTokens, price)
	}
	return e.st.FinalizeAttempt(api.AttemptRecord{
		ID: res.AttemptID, Status: out.Status, HTTPStatus: out.HTTPStatus, ReasonCode: out.ReasonCode,
		StartedAt: res.StartedAt, FinishedAt: &finished, LatencyMs: out.LatencyMs,
		InputTokens: out.InputTokens, OutputTokens: out.OutputTokens, CachedTokens: out.CachedTokens,
		ReasoningTokens: out.ReasoningTokens, TokenProvenance: out.TokenProvenance,
		CostMicroUSD: out.CostMicroUSD, CacheSavingsMicroUSD: out.CacheSavingsMicroUSD, CostProvenance: out.CostProvenance, ReservedMicroUSD: res.ReservedMicroUSD,
	})
}

// Simulate explains the current decision without reserving, queueing or moving
// any rotation state.
func (e *Engine) Simulate(ctx context.Context, req api.SimulateRouteRequest) (api.SimulateRouteResponse, error) {
	if err := ctx.Err(); err != nil {
		return api.SimulateRouteResponse{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	rs, err := e.loadLocked()
	if err != nil {
		return api.SimulateRouteResponse{}, err
	}
	d, err := e.decide(rs, RouteRequest{
		OwnerID: req.OwnerID, Model: req.Model, Endpoint: req.Endpoint, Stream: req.Stream, NeedsTools: req.NeedsTools,
		PreviousResponseID: req.PreviousResponseID, EstimatedMicroUSD: req.EstimatedMicroUSD,
		AllowFallback: req.PreviousResponseID == "",
	})
	return d.sim, err
}

// MarkCredentialInvalid takes one key out of rotation until it is replaced or
// re-enabled. Its bucket is unaffected.
func (e *Engine) MarkCredentialInvalid(credentialID, code string) error {
	return e.st.UpdateCredentialHealth(credentialID, api.CredStateInvalid, nil, code)
}

// MarkCredentialCooldown pauses one key. With a throttling code the pause covers
// every key of the bucket.
func (e *Engine) MarkCredentialCooldown(credentialID string, until time.Time, code string) error {
	if now := e.now(); !until.After(now) {
		until = now.Add(defaultCooldown)
	}
	return e.st.UpdateCredentialHealth(credentialID, api.CredStateCooldown, &until, code)
}

// MarkBucketExhausted stops one budget after explicit quota evidence. A zero,
// past or implausibly distant time falls back to the bucket's own next reset.
func (e *Engine) MarkBucketExhausted(bucketID string, until time.Time) error {
	b, err := e.st.GetBucket(bucketID)
	if err != nil {
		return err
	}
	if now := e.now(); !until.After(now) || until.After(now.Add(25*time.Hour)) {
		_, until = accounting.WindowBounds(now, b.ResetTimezone, b.ResetHour, b.ResetMinute, b.ServerResetOverrideAt)
	}
	return e.st.UpdateBucketExhausted(bucketID, &until)
}

// PinSession binds a stateful response to its upstream identity and model.
func (e *Engine) PinSession(responseID, accountID, credentialID, model string) error {
	return e.st.SetSessionPin(responseID, accountID, credentialID, model)
}

// BucketStatuses returns every bucket with live reservations applied.
func (e *Engine) BucketStatuses(ctx context.Context) ([]api.BucketStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	buckets, err := e.st.ListBuckets()
	if err != nil {
		return nil, err
	}
	now := e.now()
	out := make([]api.BucketStatus, 0, len(buckets))
	for _, b := range buckets {
		u := e.usage(func(a *activeAttempt) bool { return a.bucketID == b.ID })
		st, err := e.st.BucketStatus(b, u.reserved, u.inFlight, now)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// ActiveInFlight counts dispatched attempts that have not ended.
func (e *Engine) ActiveInFlight() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.usage(func(*activeAttempt) bool { return true }).inFlight
}

// Drain rejects new and queued requests, then waits for in-flight attempts. If
// ctx ends first the engine stays closed; call Resume to reopen it.
func (e *Engine) Drain(ctx context.Context) error {
	e.mu.Lock()
	e.draining = true
	for _, w := range e.waiters {
		_, sim, err := fail(ErrDraining, "draining", "TamuMux is shutting down or updating. Retry shortly.", nil, w.last.sim)
		w.done <- routeResult{sim: sim, err: err}
	}
	e.waiters = nil
	for {
		n := e.usage(func(*activeAttempt) bool { return true }).inFlight
		changed := e.changed
		e.mu.Unlock()
		if n == 0 {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return fmt.Errorf("drain: %d attempts still in flight: %w", n, ctx.Err())
		}
		e.mu.Lock()
	}
}

// Resume accepts requests again after an aborted drain.
func (e *Engine) Resume() {
	e.mu.Lock()
	e.draining = false
	e.mu.Unlock()
}

type liveUsage struct {
	inFlight int
	reserved int64
}

func (e *Engine) usage(match func(*activeAttempt) bool) (u liveUsage) {
	for _, a := range e.active {
		if match(a) {
			u.reserved += a.reserved
			if !a.unsettled {
				u.inFlight++
			}
		}
	}
	return u
}

func fail(cause error, code, msg string, retryAt *time.Time, sim api.SimulateRouteResponse) (*Reservation, api.SimulateRouteResponse, error) {
	sim.Selected, sim.FallbackUsed = nil, false
	sim.ErrorMessage = msg
	if sim.Reason == "" {
		sim.Reason = code
	}
	return nil, sim, &RouteError{Err: cause, Code: code, Message: msg, RetryAt: retryAt}
}

func newAttemptID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("router: system randomness unavailable: " + err.Error())
	}
	return "att_" + hex.EncodeToString(b[:])
}

func isThrottle(code string) bool {
	code = strings.ToLower(code)
	return strings.Contains(code, "429") || strings.Contains(code, "rate_limit") || strings.Contains(code, "throttl")
}
