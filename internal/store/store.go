// Package store is the single-writer SQLite ledger and configuration database.
//
// It holds metadata only. Upstream secrets live in the OS vault (rows carry a
// vault reference), and no API here accepts prompt or model output text.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/jeelo-byte/tamumux/internal/api"
)

const (
	DefaultOwnerID  = "default"
	DefaultPolicyID = "default"

	// IDs of the budget buckets seeded for the default owner.
	DefaultCommercialBucketID = "commercial_cloud"
	DefaultHostedBucketID     = "tamus_hosted"
	DefaultUnknownBucketID    = "unknown"

	schemaVersion = 4
)

var (
	ErrNotFound = errors.New("store: not found")
	// ErrIsolation rejects configuration that would mix owner or credential budgets.
	ErrIsolation = errors.New("store: owner isolation violation")
	ErrInvalid   = errors.New("store: invalid value")
)

// Store serialises writes through mu. Reads may run concurrently under WAL.
type Store struct {
	mu     sync.Mutex
	db     *sql.DB
	path   string
	bootID string // identifies reservations made by this process
}

// Times are INTEGER unix nanoseconds (UTC). NULL or 0 means unset.
//
// attempts and session_pins deliberately have no foreign keys to accounts or
// credentials: usage history must outlive a deleted key, and a pin to a deleted
// account must fail visibly rather than disappear and be rerouted.
const schema = `
CREATE TABLE owners (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL,
  approval_ref TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
  local_key_vault_ref TEXT NOT NULL DEFAULT '', active_credential_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE buckets (
  id TEXT PRIMARY KEY, owner_id TEXT NOT NULL REFERENCES owners(id),
  provider_type TEXT NOT NULL, bucket_key TEXT NOT NULL, name TEXT NOT NULL,
  daily_limit INTEGER NOT NULL, reset_tz TEXT NOT NULL, reset_hour INTEGER NOT NULL, reset_minute INTEGER NOT NULL,
  exhausted_until INTEGER, server_reset_override INTEGER,
  hard_cap INTEGER NOT NULL, warn_pct INTEGER NOT NULL, soft_cap INTEGER,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE INDEX buckets_owner ON buckets(owner_id);
CREATE TABLE accounts (
  id TEXT PRIMARY KEY, owner_id TEXT NOT NULL REFERENCES owners(id),
  bucket_id TEXT NOT NULL REFERENCES buckets(id), provider_type TEXT NOT NULL,
  name TEXT NOT NULL, base_url TEXT NOT NULL, upstream_prefix TEXT NOT NULL,
  enabled INTEGER NOT NULL, priority INTEGER NOT NULL, weight INTEGER NOT NULL, max_concurrency INTEGER NOT NULL,
  allowed_models TEXT NOT NULL, model_aliases TEXT NOT NULL,
  supports_responses INTEGER NOT NULL, supports_tools INTEGER NOT NULL, supports_streaming INTEGER NOT NULL,
  fallback_eligible INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE INDEX accounts_bucket ON accounts(bucket_id);
CREATE TABLE credentials (
  id TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  alias TEXT NOT NULL, vault_ref TEXT NOT NULL, has_secret INTEGER NOT NULL,
  priority INTEGER NOT NULL, enabled INTEGER NOT NULL, state TEXT NOT NULL,
  cooldown_until INTEGER, last_error_code TEXT NOT NULL DEFAULT '',
  last_tested_at INTEGER, last_used_at INTEGER, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  commercial_bucket_id TEXT NOT NULL DEFAULT '', hosted_bucket_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX credentials_account ON credentials(account_id);
CREATE TABLE routing_policy (id TEXT PRIMARY KEY, body TEXT NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE model_prices (
  id TEXT PRIMARY KEY, model_id TEXT NOT NULL, bucket_key TEXT NOT NULL, effective_from INTEGER NOT NULL,
  input_rate INTEGER NOT NULL, output_rate INTEGER NOT NULL, cached_rate INTEGER, reasoning_rate INTEGER,
  long_context_threshold INTEGER, long_input_rate INTEGER, long_output_rate INTEGER, long_cached_rate INTEGER,
  source_label TEXT NOT NULL, updated_at INTEGER NOT NULL,
  UNIQUE (model_id, bucket_key, effective_from)
);
CREATE TABLE snapshots (
  id TEXT PRIMARY KEY, bucket_id TEXT NOT NULL REFERENCES buckets(id),
  remaining INTEGER NOT NULL, captured_at INTEGER NOT NULL,
  provenance TEXT NOT NULL, note TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX snapshots_bucket ON snapshots(bucket_id, captured_at);
CREATE TABLE requests (
  id TEXT PRIMARY KEY, local_request_id TEXT NOT NULL, client_name TEXT NOT NULL, endpoint TEXT NOT NULL,
  requested_model TEXT NOT NULL, selected_model TEXT NOT NULL, owner_id TEXT NOT NULL, status TEXT NOT NULL,
  route_reason TEXT NOT NULL, fallback_used INTEGER NOT NULL, latency_ms INTEGER NOT NULL,
  created_at INTEGER NOT NULL, completed_at INTEGER
);
CREATE INDEX requests_created ON requests(created_at);
CREATE TABLE attempts (
  id TEXT PRIMARY KEY, request_id TEXT NOT NULL, local_request_id TEXT NOT NULL, attempt_number INTEGER NOT NULL,
  account_id TEXT NOT NULL, account_name TEXT NOT NULL, credential_id TEXT NOT NULL, credential_alias TEXT NOT NULL,
  bucket_id TEXT NOT NULL, bucket_key TEXT NOT NULL, client_name TEXT NOT NULL, upstream_model TEXT NOT NULL,
  status TEXT NOT NULL, http_status INTEGER NOT NULL, reason_code TEXT NOT NULL,
  started_at INTEGER NOT NULL, finished_at INTEGER, latency_ms INTEGER NOT NULL,
  input_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL, cached_tokens INTEGER NOT NULL, reasoning_tokens INTEGER NOT NULL,
  token_provenance TEXT NOT NULL, cost INTEGER, cache_savings INTEGER NOT NULL DEFAULT 0, cost_provenance TEXT NOT NULL,
  reserved INTEGER NOT NULL, finalized INTEGER NOT NULL, boot_id TEXT NOT NULL
);
CREATE INDEX attempts_ledger ON attempts(bucket_id, finalized, finished_at);
CREATE INDEX attempts_finished ON attempts(finalized, finished_at);
CREATE INDEX attempts_request ON attempts(request_id);
CREATE TABLE catalog_prices (
  model_id TEXT PRIMARY KEY, bucket_key TEXT NOT NULL,
  input_rate INTEGER NOT NULL, output_rate INTEGER NOT NULL, cached_rate INTEGER, reasoning_rate INTEGER,
  long_context_threshold INTEGER, long_input_rate INTEGER, long_output_rate INTEGER, long_cached_rate INTEGER,
  source_label TEXT NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE catalog_meta (
  id TEXT PRIMARY KEY, source_url TEXT NOT NULL, etag TEXT NOT NULL,
  catalog_updated_at TEXT NOT NULL, last_synced_at INTEGER, last_error TEXT NOT NULL
);
CREATE TABLE session_pins (
  response_id TEXT PRIMARY KEY, account_id TEXT NOT NULL, credential_id TEXT NOT NULL,
  model TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE TABLE audit_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, level TEXT NOT NULL, category TEXT NOT NULL,
  local_request_id TEXT NOT NULL, attempt_id TEXT NOT NULL, credential_alias TEXT NOT NULL, model TEXT NOT NULL,
  http_status INTEGER NOT NULL, latency_ms INTEGER NOT NULL, reason_code TEXT NOT NULL, message TEXT NOT NULL
);
CREATE INDEX audit_ts ON audit_events(ts);
`

// Open opens or creates the database. ":memory:" is supported for tests.
func Open(dbPath string) (*Store, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("%w: empty database path", ErrInvalid)
	}
	memory := dbPath == ":memory:"
	if !memory {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
		// Create the file first so it never exists with broader permissions.
		f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create database: %w", err)
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath+"?_txlock=immediate"+
		"&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if memory {
		db.SetMaxOpenConns(1) // each connection would otherwise see its own database
		db.SetConnMaxLifetime(0)
	} else {
		db.SetMaxOpenConns(8)
	}
	s := &Store{db: db, path: dbPath, bootID: newID("boot")}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	return s.write(func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
			return fmt.Errorf("read schema version: %w", err)
		}
		if version > schemaVersion {
			return fmt.Errorf("database schema %d is newer than this build supports (%d); update TamuMux or restore a backup", version, schemaVersion)
		}
		if version == schemaVersion {
			return nil
		}
		if version == 0 {
			if _, err := tx.Exec(schema); err != nil {
				return fmt.Errorf("create schema: %w", err)
			}
			if err := seed(tx); err != nil {
				return fmt.Errorf("seed defaults: %w", err)
			}
		} else {
			if version < 2 {
				if err := migrateV1ToV2(tx); err != nil {
					return fmt.Errorf("migrate v1->v2: %w", err)
				}
			}
			if version < 3 {
				if err := migrateV2ToV3(tx); err != nil {
					return fmt.Errorf("migrate v2->v3: %w", err)
				}
			}
			if err := migrateV3ToV4(tx); err != nil {
				return fmt.Errorf("migrate v3->v4: %w", err)
			}
		}
		_, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))
		return err
	})
}

func migrateV1ToV2(tx *sql.Tx) error {
	var hasSavings bool
	rows, err := tx.Query(`PRAGMA table_info(attempts)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == "cache_savings" {
			hasSavings = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !hasSavings {
		if _, err := tx.Exec(`ALTER TABLE attempts ADD COLUMN cache_savings INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`
CREATE TABLE IF NOT EXISTS catalog_prices (
  model_id TEXT PRIMARY KEY, bucket_key TEXT NOT NULL,
  input_rate INTEGER NOT NULL, output_rate INTEGER NOT NULL, cached_rate INTEGER, reasoning_rate INTEGER,
  source_label TEXT NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS catalog_meta (
  id TEXT PRIMARY KEY, source_url TEXT NOT NULL, etag TEXT NOT NULL,
  catalog_updated_at TEXT NOT NULL, last_synced_at INTEGER, last_error TEXT NOT NULL
);`)
	return err
}

func migrateV2ToV3(tx *sql.Tx) error {
	for _, table := range []string{"model_prices", "catalog_prices"} {
		cols := map[string]bool{}
		rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var cid int
			var name, typ string
			var notnull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
				_ = rows.Close()
				return err
			}
			cols[name] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, col := range []string{"long_context_threshold", "long_input_rate", "long_output_rate", "long_cached_rate"} {
			if !cols[col] {
				if _, err := tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` INTEGER`); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func seed(tx *sql.Tx) error {
	now := time.Now()
	if err := putOwner(tx, api.Owner{ID: DefaultOwnerID, Name: "Default", LocalKeyVaultRef: defaultLocalKeyVaultRef(DefaultOwnerID), Kind: api.OwnerIndividual, CreatedAt: now}); err != nil {
		return err
	}
	for _, b := range DefaultTAMUBuckets(DefaultOwnerID) {
		b.CreatedAt, b.UpdatedAt = now, now
		if err := putBucket(tx, b); err != nil {
			return err
		}
	}
	return putPolicy(tx, api.RoutingPolicy{
		ID: DefaultPolicyID, ActiveOwnerID: DefaultOwnerID,
		DefaultStrategy: api.StrategyUsageAware, UnknownBalancePolicy: api.UnknownPolicyConservative,
		MaxAttempts: 3, QueueSize: 64, QueueTimeoutMs: 10_000, UpdatedAt: now,
	})
}

// DefaultTAMUBuckets returns the standard TAMU allowances for an owner. The
// default owner uses the bare bucket key as ID; others are prefixed.
func DefaultTAMUBuckets(ownerID string) []api.BudgetBucket {
	mk := func(key api.BucketKey, name string, limit int64) api.BudgetBucket {
		id := string(key)
		if ownerID != DefaultOwnerID {
			id = ownerID + "-" + id
		}
		return api.BudgetBucket{
			ID: id, OwnerID: ownerID, ProviderType: api.ProviderTAMU, BucketKey: key, Name: name,
			DailyLimitMicroUSD: limit, ResetTimezone: "America/Chicago", WarnThresholdPct: 80,
		}
	}
	return []api.BudgetBucket{
		mk(api.BucketCommercialCloud, "Commercial cloud", 20_000_000),
		mk(api.BucketTAMUSHosted, "TAMUS hosted", 100_000_000),
		mk(api.BucketUnknown, "Unknown", 0),
	}
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

// write runs fn in one immediate transaction while holding the writer lock.
func (s *Store) write(fn func(*sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// BackupTo writes a consistent, compacted copy while the store stays online. The
// destination appears atomically and only once the copy is complete.
func (s *Store) BackupTo(destPath string) error {
	if destPath == "" {
		return fmt.Errorf("%w: empty backup path", ErrInvalid)
	}
	dest, err := filepath.Abs(destPath)
	if err != nil {
		return err
	}
	if src, err := os.Stat(s.path); err == nil {
		if dst, err := os.Stat(dest); err == nil && os.SameFile(src, dst) {
			return fmt.Errorf("%w: backup path is the live database", ErrInvalid)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}
	tmp := dest + "." + newID("tmp")
	defer func() { _ = os.Remove(tmp) }()

	s.mu.Lock()
	_, err = s.db.Exec(`VACUUM INTO ?`, tmp)
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("backup database: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("publish backup: %w", err)
	}
	return nil
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("store: system randomness unavailable: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

func toNS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func toNullNS(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UnixNano()
}

func fromNS(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

func fromNullNS(ns sql.NullInt64) *time.Time {
	if !ns.Valid || ns.Int64 == 0 {
		return nil
	}
	t := fromNS(ns.Int64)
	return &t
}

func fromNullInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func toNullInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

type scanner interface{ Scan(...any) error }

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func queryAll[T any](q querier, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func queryOne[T any](q querier, what string, scan func(scanner) (T, error), query string, args ...any) (T, error) {
	v, err := scan(q.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return v, fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return v, err
}

func mustAffect(res sql.Result, err error, what string) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return nil
}
