package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
)

const (
	maxCodeLen    = 128
	maxReasonLen  = 512
	maxMessageLen = 2000

	// maxClockSkew is how far ahead of this machine a snapshot time may be.
	maxClockSkew = 2 * time.Minute
)

// cleanText redacts and bounds free text. The limits also keep an accidentally
// passed error payload from being retained in full.
func cleanText(s string, limit int) string {
	s = api.RedactSecrets(s)
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// --- Snapshots ---

const snapshotCols = `id, bucket_id, remaining, captured_at, provenance, note, created_at`

func scanSnapshot(r scanner) (b api.BalanceSnapshot, err error) {
	var captured, created int64
	err = r.Scan(&b.ID, &b.BucketID, &b.ReportedRemainingMicroUSD, &captured, &b.Provenance, &b.Note, &created)
	b.CapturedAt, b.CreatedAt = fromNS(captured), fromNS(created)
	return b, err
}

// RecordSnapshot appends a balance observation. Earlier snapshots are kept as
// history; the newest one becomes the projection baseline. A capture time in the
// future would hide the spend that precedes it, so beyond clock skew it is
// rejected and within it the current time is stored instead.
func (s *Store) RecordSnapshot(snap api.BalanceSnapshot) (api.BalanceSnapshot, error) {
	if snap.ID == "" {
		snap.ID = newID("snap")
	}
	switch snap.Provenance {
	case "":
		snap.Provenance = api.SnapshotManual
	case api.SnapshotManual, api.SnapshotTAMUReported:
	default:
		return snap, invalid("unknown snapshot provenance %q", snap.Provenance)
	}
	snap.CreatedAt = time.Now()
	if snap.CapturedAt.IsZero() {
		snap.CapturedAt = snap.CreatedAt
	}
	if snap.CapturedAt.After(snap.CreatedAt.Add(maxClockSkew)) {
		return snap, invalid("snapshot time %s is in the future", snap.CapturedAt.Format(time.RFC3339))
	}
	if snap.CapturedAt.After(snap.CreatedAt) {
		snap.CapturedAt = snap.CreatedAt
	}
	snap.Note = cleanText(snap.Note, maxReasonLen)
	err := s.write(func(tx *sql.Tx) error {
		if _, err := getBucket(tx, snap.BucketID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO snapshots (`+snapshotCols+`) VALUES (?,?,?,?,?,?,?)`, snap.ID, snap.BucketID,
			snap.ReportedRemainingMicroUSD, toNS(snap.CapturedAt), snap.Provenance, snap.Note, toNS(snap.CreatedAt))
		return err
	})
	return snap, err
}

// ListSnapshots returns history newest first; an empty bucketID lists all.
func (s *Store) ListSnapshots(bucketID string) ([]api.BalanceSnapshot, error) {
	return queryAll(s.db, scanSnapshot, `SELECT `+snapshotCols+` FROM snapshots WHERE ?1='' OR bucket_id=?1
		ORDER BY captured_at DESC, rowid DESC`, bucketID)
}

// LatestSnapshot returns the newest snapshot captured from windowStart up to and
// including now, or nil, nil when there is none.
func (s *Store) LatestSnapshot(bucketID string, windowStart, now time.Time) (*api.BalanceSnapshot, error) {
	snap, err := queryOne(s.db, "snapshot", scanSnapshot, `SELECT `+snapshotCols+` FROM snapshots
		WHERE bucket_id=? AND captured_at>=? AND captured_at<=? ORDER BY captured_at DESC, rowid DESC LIMIT 1`,
		bucketID, toNS(windowStart), toNS(now))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

// --- Requests ---

const requestCols = `id, local_request_id, client_name, endpoint, requested_model, selected_model, owner_id, status,
	route_reason, fallback_used, latency_ms, created_at, completed_at`

func scanRequest(r scanner) (q api.RequestRecord, err error) {
	var created int64
	var completed sql.NullInt64
	err = r.Scan(&q.ID, &q.LocalRequestID, &q.ClientName, &q.Endpoint, &q.RequestedModel, &q.SelectedModel,
		&q.OwnerID, &q.Status, &q.RouteReason, &q.FallbackUsed, &q.LatencyMs, &created, &completed)
	q.CreatedAt, q.CompletedAt = fromNS(created), fromNullNS(completed)
	return q, err
}

// CreateRequest records a logical client request. Repeating an ID is a no-op.
func (s *Store) CreateRequest(r api.RequestRecord) error {
	if r.ID == "" {
		return invalid("request ID is required")
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	return s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO requests (`+requestCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
			r.ID, r.LocalRequestID, accounting.RedactIdentifier(r.ClientName), r.Endpoint,
			accounting.RedactIdentifier(r.RequestedModel), accounting.RedactIdentifier(r.SelectedModel), r.OwnerID,
			r.Status, cleanText(r.RouteReason, maxReasonLen), r.FallbackUsed, r.LatencyMs, toNS(r.CreatedAt), toNullNS(r.CompletedAt))
		return err
	})
}

// CompleteRequest updates the outcome fields. Blank selected model or reason
// keeps the stored value.
func (s *Store) CompleteRequest(r api.RequestRecord) error {
	if r.CompletedAt == nil || r.CompletedAt.IsZero() {
		now := time.Now()
		if !r.CreatedAt.IsZero() {
			now = r.CreatedAt.Add(time.Duration(r.LatencyMs) * time.Millisecond)
		}
		r.CompletedAt = &now
	}
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE requests SET status=?, selected_model=COALESCE(NULLIF(?,''),selected_model),
			route_reason=COALESCE(NULLIF(?,''),route_reason), fallback_used=?, latency_ms=?, completed_at=? WHERE id=?`,
			r.Status, accounting.RedactIdentifier(r.SelectedModel), cleanText(r.RouteReason, maxReasonLen),
			r.FallbackUsed, r.LatencyMs, toNullNS(r.CompletedAt), r.ID)
		return mustAffect(res, err, "request "+r.ID)
	})
}

// ListRequests returns the newest requests first. limit <= 0 means 100.
func (s *Store) ListRequests(limit int) ([]api.RequestRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	return queryAll(s.db, scanRequest, `SELECT `+requestCols+` FROM requests ORDER BY created_at DESC, rowid DESC LIMIT ?`, limit)
}

// --- Attempts ---

const attemptCols = `id, request_id, local_request_id, attempt_number, account_id, account_name, credential_id,
	credential_alias, bucket_id, bucket_key, client_name, upstream_model, status, http_status, reason_code, started_at,
	finished_at, latency_ms, input_tokens, output_tokens, cached_tokens, reasoning_tokens, token_provenance, cost,
	cache_savings, cost_provenance, reserved, finalized`

func scanAttempt(r scanner) (a api.AttemptRecord, err error) {
	var started int64
	var finished, cost sql.NullInt64
	err = r.Scan(&a.ID, &a.RequestID, &a.LocalRequestID, &a.AttemptNumber, &a.AccountID, &a.AccountName,
		&a.CredentialID, &a.CredentialAlias, &a.BucketID, &a.BucketKey, &a.ClientName, &a.UpstreamModel, &a.Status,
		&a.HTTPStatus, &a.ReasonCode, &started, &finished, &a.LatencyMs, &a.InputTokens, &a.OutputTokens,
		&a.CachedTokens, &a.ReasoningTokens, &a.TokenProvenance, &cost, &a.CacheSavingsMicroUSD, &a.CostProvenance, &a.ReservedMicroUSD, &a.Finalized)
	a.StartedAt, a.FinishedAt, a.CostMicroUSD = fromNS(started), fromNullNS(finished), fromNullInt(cost)
	return a, err
}

func normalizeAttempt(a api.AttemptRecord) (api.AttemptRecord, error) {
	if a.ID == "" {
		return a, invalid("attempt ID is required")
	}
	a.InputTokens, a.OutputTokens = max(0, a.InputTokens), max(0, a.OutputTokens)
	a.CachedTokens, a.ReasoningTokens = max(0, a.CachedTokens), max(0, a.ReasoningTokens)
	a.CacheSavingsMicroUSD = max(0, a.CacheSavingsMicroUSD)
	a.ReservedMicroUSD = max(0, a.ReservedMicroUSD)
	if a.TokenProvenance == "" {
		a.TokenProvenance = api.TokenUnknown
	}
	// A cost and its provenance must agree, so "unknown" can never carry a number.
	switch {
	case a.CostMicroUSD != nil && *a.CostMicroUSD < 0:
		return a, invalid("attempt cost cannot be negative")
	case a.CostMicroUSD == nil || a.CostProvenance == api.CostUnknown:
		a.CostMicroUSD, a.CostProvenance = nil, api.CostUnknown
	case a.CostProvenance == "":
		a.CostProvenance = api.CostEstimatedLocal
	}
	a.ReasonCode = cleanText(a.ReasonCode, maxCodeLen)
	a.AccountName = accounting.RedactIdentifier(a.AccountName)
	a.CredentialAlias = accounting.RedactIdentifier(a.CredentialAlias)
	a.ClientName = accounting.RedactIdentifier(a.ClientName)
	a.UpstreamModel = accounting.RedactIdentifier(a.UpstreamModel)
	return a, nil
}

func (s *Store) insertAttempt(tx *sql.Tx, a api.AttemptRecord) error {
	_, err := tx.Exec(`INSERT INTO attempts (`+attemptCols+`, boot_id) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.RequestID, a.LocalRequestID, a.AttemptNumber, a.AccountID, a.AccountName, a.CredentialID,
		a.CredentialAlias, a.BucketID, a.BucketKey, a.ClientName, a.UpstreamModel, a.Status, a.HTTPStatus, a.ReasonCode,
		toNS(a.StartedAt), toNullNS(a.FinishedAt), a.LatencyMs, a.InputTokens, a.OutputTokens, a.CachedTokens,
		a.ReasoningTokens, a.TokenProvenance, toNullInt(a.CostMicroUSD), a.CacheSavingsMicroUSD, a.CostProvenance, a.ReservedMicroUSD,
		a.Finalized, s.bootID)
	return err
}

// fillAttemptIdentity completes blank descriptive columns without touching
// status, tokens, cost or timing.
func fillAttemptIdentity(tx *sql.Tx, a api.AttemptRecord) error {
	fill := func(col string) string { return col + `=COALESCE(NULLIF(` + col + `,''),?)` }
	_, err := tx.Exec(`UPDATE attempts SET `+strings.Join([]string{
		fill("request_id"), fill("local_request_id"), fill("account_id"), fill("account_name"), fill("credential_id"),
		fill("credential_alias"), fill("bucket_id"), fill("bucket_key"), fill("client_name"), fill("upstream_model"),
	}, ", ")+` WHERE id=?`, a.RequestID, a.LocalRequestID, a.AccountID, a.AccountName, a.CredentialID,
		a.CredentialAlias, a.BucketID, a.BucketKey, a.ClientName, a.UpstreamModel, a.ID)
	return err
}

func attemptExists(tx *sql.Tx, id string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM attempts WHERE id=?`, id).Scan(&n)
	return n > 0, err
}

// CreateAttempt persists a reservation before dispatch. Repeating an ID only
// fills in missing descriptive fields.
func (s *Store) CreateAttempt(a api.AttemptRecord) error {
	a, err := normalizeAttempt(a)
	if err != nil {
		return err
	}
	if a.Status == "" {
		a.Status = api.AttemptReserved
	}
	if a.StartedAt.IsZero() {
		a.StartedAt = time.Now()
	}
	a.Finalized = false
	return s.write(func(tx *sql.Tx) error {
		if exists, err := attemptExists(tx, a.ID); err != nil {
			return err
		} else if exists {
			return fillAttemptIdentity(tx, a)
		}
		return s.insertAttempt(tx, a)
	})
}

// FinalizeAttempt settles an attempt exactly once. The first call wins; any
// repeat, even with different numbers, changes no status, token count or cost.
// An ID never seen before is inserted already finalized.
func (s *Store) FinalizeAttempt(a api.AttemptRecord) error {
	a, err := normalizeAttempt(a)
	if err != nil {
		return err
	}
	if a.Status == "" || a.Status == api.AttemptReserved {
		a.Status = api.AttemptUncertain
	}
	if a.FinishedAt == nil || a.FinishedAt.IsZero() {
		end := time.Now()
		if !a.StartedAt.IsZero() {
			end = a.StartedAt.Add(time.Duration(a.LatencyMs) * time.Millisecond)
		}
		a.FinishedAt = &end
	}
	if a.StartedAt.IsZero() {
		a.StartedAt = *a.FinishedAt
	}
	a.Finalized = true
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE attempts SET status=?, http_status=?, reason_code=?, finished_at=?, latency_ms=?,
			input_tokens=?, output_tokens=?, cached_tokens=?, reasoning_tokens=?, token_provenance=?, cost=?,
			cache_savings=?, cost_provenance=?, finalized=1 WHERE id=? AND finalized=0`,
			a.Status, a.HTTPStatus, a.ReasonCode, toNullNS(a.FinishedAt), a.LatencyMs, a.InputTokens, a.OutputTokens,
			a.CachedTokens, a.ReasoningTokens, a.TokenProvenance, toNullInt(a.CostMicroUSD), a.CacheSavingsMicroUSD, a.CostProvenance, a.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			if exists, err := attemptExists(tx, a.ID); err != nil {
				return err
			} else if !exists {
				return s.insertAttempt(tx, a)
			}
		}
		return fillAttemptIdentity(tx, a)
	})
}

func (s *Store) GetAttempt(id string) (api.AttemptRecord, error) {
	return queryOne(s.db, "attempt "+id, scanAttempt, `SELECT `+attemptCols+` FROM attempts WHERE id=?`, id)
}

// ListAttempts returns every upstream attempt of one logical request in order.
func (s *Store) ListAttempts(requestID string) ([]api.AttemptRecord, error) {
	return queryAll(s.db, scanAttempt, `SELECT `+attemptCols+` FROM attempts WHERE request_id=? ORDER BY attempt_number, started_at, rowid`, requestID)
}

// RecoverInterrupted settles reservations left behind by an earlier process as
// uncertain with unknown cost, dated when they started because their end was never
// seen. Reservations made through this Store are kept.
func (s *Store) RecoverInterrupted() (int64, error) {
	var n int64
	err := s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE attempts SET status=?, reason_code='daemon_interrupted', finished_at=started_at,
			cost=NULL, cost_provenance=?, finalized=1 WHERE finalized=0 AND boot_id<>?`,
			api.AttemptUncertain, api.CostUnknown, s.bootID)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// BackfillUnknownCosts prices completed attempts that settled with unknown
// cost (for example before the built-in reference catalog existed, or before a
// manual rate was saved) from their recorded token counts, using the same
// user-rate-then-catalog lookup as live settlement. Attempts whose model is
// still unpriced, and non-completed or partial-token attempts, stay unknown.
// It is idempotent: only NULL-cost rows are touched.
func (s *Store) BackfillUnknownCosts() (int64, error) {
	// Page by rowid so unpriced rows don't block later batches. Close each
	// result set before updating it, and keep the price snapshot consistent.
	const batchSize = 512
	type candidate struct {
		rowID, started, input, output, cached, reasoning int64
		model                                            string
		bucket                                           api.BucketKey
		hasRates                                         bool
	}
	scan := func(r scanner) (a candidate, err error) {
		err = r.Scan(&a.rowID, &a.started, &a.input, &a.output, &a.cached, &a.reasoning, &a.model, &a.bucket, &a.hasRates)
		return
	}
	var n int64
	err := s.write(func(tx *sql.Tx) error {
		synced, err := listCatalogPrices(tx)
		if err != nil {
			return err
		}
		var after int64
		for {
			batch, err := queryAll(tx, scan, `SELECT rowid, started_at, input_tokens, output_tokens,
				cached_tokens, reasoning_tokens, upstream_model, bucket_key,
				EXISTS(SELECT 1 FROM model_prices WHERE model_id=attempts.upstream_model)
				FROM attempts WHERE rowid>? AND finalized=1 AND (cost IS NULL OR (cached_tokens>0 AND cache_savings=0)) AND status=?
				AND token_provenance IN (?,?) ORDER BY rowid LIMIT ?`,
				after, api.AttemptCompleted, api.TokenMeasured, api.TokenEstimated, batchSize)
			if err != nil {
				return err
			}
			for _, a := range batch {
				after = a.rowID
				var price *api.ModelPrice
				if a.hasRates {
					price, err = findEffectivePriceForBucket(tx, a.model, a.bucket, fromNS(a.started))
					if err != nil {
						return err
					}
				}
				if price == nil {
					price = accounting.LookupPriceInCatalog(synced, a.model, a.bucket)
				}
				if price == nil {
					price = accounting.LookupDefaultPrice(a.model, a.bucket)
				}
				cost, prov := accounting.ComputeCost(a.input, a.output, a.cached, a.reasoning, price)
				savings := accounting.ComputeCacheSavings(a.input, a.cached, price)
				if cost == nil {
					continue
				}
				res, err := tx.Exec(`UPDATE attempts SET cost=COALESCE(cost, ?), cost_provenance=CASE WHEN cost IS NULL THEN ? ELSE cost_provenance END, cache_savings=CASE WHEN cache_savings=0 THEN ? ELSE cache_savings END WHERE rowid=? AND (cost IS NULL OR (cache_savings=0 AND ?>0))`,
					*cost, prov, savings, a.rowID, savings)
				if err != nil {
					return err
				}
				if changed, _ := res.RowsAffected(); changed > 0 {
					n++
				}
			}
			if len(batch) < batchSize {
				return nil
			}
		}
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// unknownCost selects settled attempts that may have been billed an amount we do
// not know. Rejected attempts never generated anything.
const unknownCost = `(cost IS NULL AND status<>'rejected')`

func (s *Store) sumSpend(where string, args ...any) (spend, unknown int64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(SUM(cost),0), COALESCE(SUM(`+unknownCost+`),0) FROM attempts
		WHERE finalized=1 AND `+where, args...).Scan(&spend, &unknown)
	return spend, unknown, err
}

// SumWindowSpend totals known cost settled in [start, end). Costs belong to the
// moment an attempt finished. unknownCount is the number of attempts whose cost
// is missing from the total.
func (s *Store) SumWindowSpend(bucketID string, start, end time.Time) (spend int64, unknownCount int64, err error) {
	return s.sumSpend(`bucket_id=? AND finished_at>=? AND finished_at<?`, bucketID, toNS(start), toNS(end))
}

// SumSpendAfter totals known cost settled strictly after a snapshot instant and
// before end.
func (s *Store) SumSpendAfter(bucketID string, after, end time.Time) (spend int64, unknownCount int64, err error) {
	return s.sumSpend(`bucket_id=? AND finished_at>? AND finished_at<?`, bucketID, toNS(after), toNS(end))
}

// SumModelSpend totals one owner's known cost for an upstream model in [start, end).
func (s *Store) SumModelSpend(ownerID, model string, start, end time.Time) (int64, error) {
	spend, _, err := s.sumSpend(`upstream_model=? AND finished_at>=? AND finished_at<?
		AND bucket_id IN (SELECT id FROM buckets WHERE owner_id=?)`, model, toNS(start), toNS(end), ownerID)
	return spend, err
}

// SumUnknownReserved totals what was reserved for attempts whose real cost is
// unknown, a conservative stand-in for hard cap decisions only.
func (s *Store) SumUnknownReserved(bucketID string, after, end time.Time) (int64, error) {
	var sum int64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(reserved),0) FROM attempts WHERE finalized=1 AND `+unknownCost+`
		AND bucket_id=? AND finished_at>? AND finished_at<?`, bucketID, toNS(after), toNS(end)).Scan(&sum)
	return sum, err
}

// BucketStatus combines the ledger, the latest snapshot and caller-supplied live
// reservations into the current status.
func (s *Store) BucketStatus(b api.BudgetBucket, activeReserved int64, activeInFlight int, now time.Time) (api.BucketStatus, error) {
	start, reset := accounting.WindowBounds(now, b.ResetTimezone, b.ResetHour, b.ResetMinute, b.ServerResetOverrideAt)
	fail := func(err error) (api.BucketStatus, error) {
		return api.BucketStatus{}, fmt.Errorf("bucket %s status: %w", b.ID, err)
	}
	spend, unknown, err := s.SumWindowSpend(b.ID, start, reset)
	if err != nil {
		return fail(err)
	}
	snap, err := s.LatestSnapshot(b.ID, start, now)
	if err != nil {
		return fail(err)
	}
	var since int64
	if snap != nil {
		if since, unknown, err = s.SumSpendAfter(b.ID, snap.CapturedAt, reset); err != nil {
			return fail(err)
		}
	}
	return accounting.ComputeBucketStatus(b, snap, spend, since, activeReserved, unknown > 0, activeInFlight, now), nil
}

// --- Session pins ---

// SetSessionPin binds a stateful response to the upstream identity that owns it.
func (s *Store) SetSessionPin(responseID, accountID, credID, model string) error {
	if responseID == "" || accountID == "" || credID == "" {
		return invalid("session pin needs a response, account and credential")
	}
	return s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO session_pins (response_id, account_id, credential_id, model, created_at) VALUES (?,?,?,?,?)
			ON CONFLICT(response_id) DO UPDATE SET account_id=excluded.account_id, credential_id=excluded.credential_id, model=excluded.model`,
			responseID, accountID, credID, model, time.Now().UnixNano())
		return err
	})
}

func (s *Store) GetSessionPin(responseID string) (accountID, credID, model string, ok bool, err error) {
	err = s.db.QueryRow(`SELECT account_id, credential_id, model FROM session_pins WHERE response_id=?`, responseID).
		Scan(&accountID, &credID, &model)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", false, nil
	}
	if err != nil {
		return "", "", "", false, err
	}
	_ = s.TouchSessionPin(responseID)
	return accountID, credID, model, true, nil
}

// TouchSessionPin refreshes created_at so an active session is not pruned while
// the client is still reusing the pin.
func (s *Store) TouchSessionPin(responseID string) error {
	if responseID == "" {
		return invalid("session pin needs a response")
	}
	return s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE session_pins SET created_at=? WHERE response_id=?`, time.Now().UnixNano(), responseID)
		return err
	})
}

// PruneSessionPins drops pins created before the cutoff.
func (s *Store) PruneSessionPins(before time.Time) (int64, error) {
	var n int64
	err := s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM session_pins WHERE created_at<?`, toNS(before))
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// --- Audit ---

const auditCols = `id, ts, level, category, local_request_id, attempt_id, credential_alias, model, http_status, latency_ms, reason_code, message`

func scanAudit(r scanner) (e api.AuditEvent, err error) {
	var ts int64
	err = r.Scan(&e.ID, &ts, &e.Level, &e.Category, &e.LocalRequestID, &e.AttemptID, &e.CredentialAlias, &e.Model,
		&e.HTTPStatus, &e.LatencyMs, &e.ReasonCode, &e.MessageRedacted)
	e.Timestamp = fromNS(ts)
	return e, err
}

// AppendAudit stores one event after redaction. Callers must still never pass
// prompt or output text; redaction only recognises secrets.
func (s *Store) AppendAudit(e api.AuditEvent) error {
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now()
	}
	if e.Level == "" {
		e.Level = "info"
	}
	return s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO audit_events (ts, level, category, local_request_id, attempt_id, credential_alias,
			model, http_status, latency_ms, reason_code, message) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			toNS(e.Timestamp), cleanText(e.Level, maxCodeLen), cleanText(e.Category, maxCodeLen),
			cleanText(e.LocalRequestID, maxCodeLen), cleanText(e.AttemptID, maxCodeLen),
			accounting.RedactIdentifier(e.CredentialAlias), accounting.RedactIdentifier(e.Model),
			e.HTTPStatus, e.LatencyMs, cleanText(e.ReasonCode, maxCodeLen), cleanText(e.MessageRedacted, maxMessageLen))
		return err
	})
}

// ListAudit returns the newest events first, optionally filtered by a literal,
// case-insensitive substring. limit <= 0 means 200.
func (s *Store) ListAudit(limit int, search string) ([]api.AuditEvent, error) {
	if limit <= 0 {
		limit = 200
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
	return queryAll(s.db, scanAudit, `SELECT `+auditCols+` FROM audit_events WHERE ?1='' OR
		(message||' '||category||' '||level||' '||credential_alias||' '||model||' '||reason_code||' '||local_request_id||' '||attempt_id)
		LIKE ?2 ESCAPE '\' ORDER BY id DESC LIMIT ?3`, search, like, limit)
}

// PruneAudit enforces retention by age and row count. A non-positive argument
// disables that bound.
func (s *Store) PruneAudit(retentionDays, maxRows int) (int64, error) {
	var total int64
	err := s.write(func(tx *sql.Tx) error {
		del := func(query string, arg any) error {
			res, err := tx.Exec(query, arg)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			total += n
			return err
		}
		if retentionDays > 0 {
			if err := del(`DELETE FROM audit_events WHERE ts<?`, time.Now().AddDate(0, 0, -retentionDays).UnixNano()); err != nil {
				return err
			}
		}
		if maxRows > 0 {
			return del(`DELETE FROM audit_events WHERE id NOT IN (SELECT id FROM audit_events ORDER BY id DESC LIMIT ?)`, maxRows)
		}
		return nil
	})
	return total, err
}
