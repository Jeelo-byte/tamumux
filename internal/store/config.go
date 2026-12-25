package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// rejectSecrets stops key material pasted into a descriptive field from ever
// reaching disk.
func rejectSecrets(fields map[string]string) error {
	for name, v := range fields {
		if accounting.ContainsSecret(v) {
			return invalid("%s looks like a secret; store keys in the vault only", name)
		}
	}
	return nil
}

// --- Owners ---

const ownerCols = `id, name, kind, approval_ref, notes, created_at, local_key_vault_ref, active_credential_id`

func scanOwner(r scanner) (o api.Owner, err error) {
	var created int64
	err = r.Scan(&o.ID, &o.Name, &o.Kind, &o.InstitutionalApprovalRef, &o.Notes, &created, &o.LocalKeyVaultRef, &o.ActiveCredentialID)
	o.CreatedAt = fromNS(created)
	return o, err
}

func putOwner(tx *sql.Tx, o api.Owner) error {
	_, err := tx.Exec(`INSERT INTO owners (`+ownerCols+`) VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, kind=excluded.kind,
		approval_ref=excluded.approval_ref, notes=excluded.notes,
		local_key_vault_ref=excluded.local_key_vault_ref, active_credential_id=excluded.active_credential_id`,
		o.ID, o.Name, o.Kind, o.InstitutionalApprovalRef, o.Notes, toNS(o.CreatedAt), o.LocalKeyVaultRef, o.ActiveCredentialID)
	return err
}

func (s *Store) ListOwners() ([]api.Owner, error) {
	return queryAll(s.db, scanOwner, `SELECT `+ownerCols+` FROM owners ORDER BY created_at, id`)
}

func (s *Store) GetOwner(id string) (api.Owner, error) { return getOwner(s.db, id) }

func getOwner(q querier, id string) (api.Owner, error) {
	return queryOne(q, "owner "+id, scanOwner, `SELECT `+ownerCols+` FROM owners WHERE id=?`, id)
}

func experimentalPoolingEnabled(q querier) bool {
	p, err := getRoutingPolicy(q)
	return err == nil && p.ExperimentalMultiAccountPool
}

// UpsertOwner creates or updates an owner. Budgets are not created implicitly;
// pass DefaultTAMUBuckets(owner.ID) to UpsertBucket for a new TAMU individual.
func (s *Store) UpsertOwner(o api.Owner) (api.Owner, error) {
	if o.ID == "" {
		o.ID = newID("own")
	}
	o.Name = strings.TrimSpace(o.Name)
	if o.Name == "" {
		return o, invalid("owner name is required")
	}
	if o.Kind == "" {
		o.Kind = api.OwnerIndividual
	}
	if o.Kind != api.OwnerIndividual && o.Kind != api.OwnerOrgPool {
		return o, invalid("unknown owner kind %q", o.Kind)
	}
	o.InstitutionalApprovalRef = strings.TrimSpace(o.InstitutionalApprovalRef)
	if err := rejectSecrets(map[string]string{"owner name": o.Name, "approval reference": o.InstitutionalApprovalRef, "notes": o.Notes, "local key vault reference": o.LocalKeyVaultRef}); err != nil {
		return o, err
	}
	if o.CreatedAt.IsZero() {
		o.CreatedAt = time.Now()
	}
	err := s.write(func(tx *sql.Tx) error {
		if o.Kind == api.OwnerIndividual && !experimentalPoolingEnabled(tx) {
			var bad int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM buckets WHERE owner_id=? AND provider_type=?
				GROUP BY bucket_key HAVING (bucket_key=? AND COUNT(*)>1) OR bucket_key NOT IN (?,?,?))`,
				o.ID, api.ProviderTAMU, api.BucketUnknown, api.BucketCommercialCloud, api.BucketTAMUSHosted, api.BucketUnknown).Scan(&bad); err != nil {
				return err
			}
			if bad > 0 {
				return fmt.Errorf("%w: an individual cannot have duplicate unknown or custom TAMU buckets", ErrIsolation)
			}
		}
		existing, err := getOwner(tx, o.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if o.LocalKeyVaultRef == "" {
			o.LocalKeyVaultRef = existing.LocalKeyVaultRef
			if o.LocalKeyVaultRef == "" {
				o.LocalKeyVaultRef = defaultLocalKeyVaultRef(o.ID)
			}
		}
		if o.ActiveCredentialID == "" {
			o.ActiveCredentialID = existing.ActiveCredentialID
		} else if err := validateOwnerCredential(tx, o.ID, o.ActiveCredentialID); err != nil {
			return err
		}
		if err := putOwner(tx, o); err != nil {
			return err
		}
		o, err = getOwner(tx, o.ID)
		return err
	})
	return o, err
}

// --- Buckets ---

const bucketCols = `id, owner_id, provider_type, bucket_key, name, daily_limit, reset_tz, reset_hour, reset_minute,
	exhausted_until, server_reset_override, hard_cap, warn_pct, soft_cap, created_at, updated_at`

func scanBucket(r scanner) (b api.BudgetBucket, err error) {
	var exhausted, override, soft sql.NullInt64
	var created, updated int64
	err = r.Scan(&b.ID, &b.OwnerID, &b.ProviderType, &b.BucketKey, &b.Name, &b.DailyLimitMicroUSD,
		&b.ResetTimezone, &b.ResetHour, &b.ResetMinute, &exhausted, &override, &b.HardCapEnabled,
		&b.WarnThresholdPct, &soft, &created, &updated)
	b.ExhaustedUntil, b.ServerResetOverrideAt, b.SoftCapMicroUSD = fromNullNS(exhausted), fromNullNS(override), fromNullInt(soft)
	b.CreatedAt, b.UpdatedAt = fromNS(created), fromNS(updated)
	return b, err
}

func putBucket(tx *sql.Tx, b api.BudgetBucket) error {
	_, err := tx.Exec(`INSERT INTO buckets (`+bucketCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET provider_type=excluded.provider_type, bucket_key=excluded.bucket_key,
		name=excluded.name, daily_limit=excluded.daily_limit, reset_tz=excluded.reset_tz,
		reset_hour=excluded.reset_hour, reset_minute=excluded.reset_minute, exhausted_until=excluded.exhausted_until,
		server_reset_override=excluded.server_reset_override, hard_cap=excluded.hard_cap, warn_pct=excluded.warn_pct,
		soft_cap=excluded.soft_cap, updated_at=excluded.updated_at`,
		b.ID, b.OwnerID, b.ProviderType, b.BucketKey, b.Name, b.DailyLimitMicroUSD, b.ResetTimezone, b.ResetHour,
		b.ResetMinute, toNullNS(b.ExhaustedUntil), toNullNS(b.ServerResetOverrideAt), b.HardCapEnabled,
		b.WarnThresholdPct, toNullInt(b.SoftCapMicroUSD), toNS(b.CreatedAt), toNS(b.UpdatedAt))
	return err
}

func (s *Store) ListBuckets() ([]api.BudgetBucket, error) {
	return queryAll(s.db, scanBucket, `SELECT `+bucketCols+` FROM buckets ORDER BY owner_id, created_at, rowid`)
}

func (s *Store) GetBucket(id string) (api.BudgetBucket, error) { return getBucket(s.db, id) }

func getBucket(q querier, id string) (api.BudgetBucket, error) {
	return queryOne(q, "bucket "+id, scanBucket, `SELECT `+bucketCols+` FROM buckets WHERE id=?`, id)
}

// canonicalTAMUBucket reports whether the key names an allowance TAMU grants, or
// the single placeholder for one that has not been identified yet.
func canonicalTAMUBucket(k api.BucketKey) bool {
	return k == api.BucketCommercialCloud || k == api.BucketTAMUSHosted || k == api.BucketUnknown
}

// UpsertBucket creates or updates a budget. A bucket never changes owner, nor
// provider while accounts use it. Credentials can each have their own
// commercial and hosted buckets.
func (s *Store) UpsertBucket(b api.BudgetBucket) (api.BudgetBucket, error) {
	if b.ID == "" {
		b.ID = newID("bkt")
	}
	if b.ProviderType == "" {
		b.ProviderType = api.ProviderTAMU
	}
	if b.BucketKey == "" {
		b.BucketKey = api.BucketUnknown
	}
	if b.Name = strings.TrimSpace(b.Name); b.Name == "" {
		b.Name = string(b.BucketKey)
	}
	if b.ResetTimezone == "" {
		b.ResetTimezone = "America/Chicago"
	}
	if _, err := time.LoadLocation(b.ResetTimezone); err != nil {
		return b, invalid("unknown reset timezone %q", b.ResetTimezone)
	}
	switch {
	case b.DailyLimitMicroUSD < 0:
		return b, invalid("daily limit cannot be negative")
	case b.SoftCapMicroUSD != nil && *b.SoftCapMicroUSD < 0:
		return b, invalid("soft cap cannot be negative")
	case b.ResetHour < 0 || b.ResetHour > 23 || b.ResetMinute < 0 || b.ResetMinute > 59:
		return b, invalid("reset time %02d:%02d", b.ResetHour, b.ResetMinute)
	case b.WarnThresholdPct < 0 || b.WarnThresholdPct > 100:
		return b, invalid("warning threshold must be 0 to 100")
	}
	if err := rejectSecrets(map[string]string{"bucket name": b.Name}); err != nil {
		return b, err
	}
	now := time.Now()
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now
	}
	b.UpdatedAt = now
	err := s.write(func(tx *sql.Tx) error {
		owner, err := getOwner(tx, b.OwnerID)
		if err != nil {
			return err
		}
		existing, err := getBucket(tx, b.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && existing.OwnerID != b.OwnerID {
			return fmt.Errorf("%w: bucket %s belongs to another owner", ErrIsolation, b.ID)
		}
		var mismatched int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM accounts WHERE bucket_id=? AND provider_type<>?`,
			b.ID, b.ProviderType).Scan(&mismatched); err != nil {
			return err
		}
		if mismatched > 0 {
			return fmt.Errorf("%w: accounts of another provider use bucket %s", ErrIsolation, b.ID)
		}
		if owner.Kind == api.OwnerIndividual && b.ProviderType == api.ProviderTAMU && !experimentalPoolingEnabled(tx) {
			if !canonicalTAMUBucket(b.BucketKey) {
				return fmt.Errorf("%w: an individual cannot have a TAMU %q bucket; use commercial_cloud, tamus_hosted or unknown", ErrIsolation, b.BucketKey)
			}
			if b.BucketKey == api.BucketUnknown {
				var duplicate bool
				if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM buckets WHERE owner_id=? AND provider_type=? AND bucket_key=? AND id<>?)`,
					b.OwnerID, b.ProviderType, b.BucketKey, b.ID).Scan(&duplicate); err != nil {
					return err
				}
				if duplicate {
					return fmt.Errorf("%w: this individual already has an unknown TAMU bucket", ErrIsolation)
				}
			}
		}
		var incompatible bool
		if err := tx.QueryRow(`SELECT EXISTS(
			SELECT 1 FROM credentials c JOIN accounts a ON a.id=c.account_id
			WHERE ?1 IN (c.commercial_bucket_id,c.hosted_bucket_id)
				AND (a.provider_type<>?5 OR (c.commercial_bucket_id=?1 AND ?2<>?3)
					OR (c.hosted_bucket_id=?1 AND ?2<>?4)))`,
			b.ID, b.BucketKey, api.BucketCommercialCloud, api.BucketTAMUSHosted, b.ProviderType).Scan(&incompatible); err != nil {
			return err
		}
		if incompatible {
			return fmt.Errorf("%w: bucket %s would no longer match its credential", ErrIsolation, b.ID)
		}
		if err := putBucket(tx, b); err != nil {
			return err
		}
		b, err = getBucket(tx, b.ID)
		return err
	})
	return b, err
}

// UpdateBucketExhausted records explicit upstream exhaustion until the given
// time; nil clears it.
func (s *Store) UpdateBucketExhausted(bucketID string, until *time.Time) error {
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE buckets SET exhausted_until=?, updated_at=? WHERE id=?`,
			toNullNS(until), time.Now().UnixNano(), bucketID)
		return mustAffect(res, err, "bucket "+bucketID)
	})
}

// --- Accounts ---

const accountCols = `id, owner_id, bucket_id, provider_type, name, base_url, upstream_prefix, enabled, priority, weight,
	max_concurrency, allowed_models, model_aliases, supports_responses, supports_tools, supports_streaming,
	fallback_eligible, created_at, updated_at`

func scanAccount(r scanner) (a api.Account, err error) {
	var models, aliases string
	var created, updated int64
	if err = r.Scan(&a.ID, &a.OwnerID, &a.BudgetBucketID, &a.ProviderType, &a.Name, &a.BaseURL, &a.UpstreamPrefix,
		&a.Enabled, &a.Priority, &a.Weight, &a.MaxConcurrency, &models, &aliases, &a.SupportsResponses,
		&a.SupportsTools, &a.SupportsStreaming, &a.FallbackEligible, &created, &updated); err != nil {
		return a, err
	}
	a.CreatedAt, a.UpdatedAt = fromNS(created), fromNS(updated)
	if err = json.Unmarshal([]byte(models), &a.AllowedModels); err != nil {
		return a, fmt.Errorf("account %s allowed models: %w", a.ID, err)
	}
	if err = json.Unmarshal([]byte(aliases), &a.ModelAliases); err != nil {
		return a, fmt.Errorf("account %s aliases: %w", a.ID, err)
	}
	return a, nil
}

func (s *Store) ListAccounts() ([]api.Account, error) {
	return queryAll(s.db, scanAccount, `SELECT `+accountCols+` FROM accounts ORDER BY owner_id, priority, created_at, id`)
}

func (s *Store) GetAccount(id string) (api.Account, error) { return getAccount(s.db, id) }

func getAccount(q querier, id string) (api.Account, error) {
	return queryOne(q, "account "+id, scanAccount, `SELECT `+accountCols+` FROM accounts WHERE id=?`, id)
}

// UpsertAccount creates or updates an account. Its bucket must have the same
// owner and provider. The owner never changes, and the base URL is fixed while
// any key is stored, so a key is only ever sent to the origin it was entered for.
// Lower Priority is preferred; Weight below 1 becomes 1.
func (s *Store) UpsertAccount(a api.Account) (api.Account, error) {
	if a.ID == "" {
		a.ID = newID("acct")
	}
	if a.Name = strings.TrimSpace(a.Name); a.Name == "" {
		return a, invalid("account name is required")
	}
	switch a.ProviderType {
	case "":
		a.ProviderType = api.ProviderTAMU
	case api.ProviderTAMU, api.ProviderOpenAICompatible, api.ProviderMock:
	default:
		return a, invalid("unknown provider type %q", a.ProviderType)
	}
	if u, err := url.Parse(a.BaseURL); err != nil || u.User != nil || u.RawQuery != "" {
		return a, invalid("base URL must not contain credentials or a query string")
	}
	if err := rejectSecrets(map[string]string{"account name": a.Name, "base URL": a.BaseURL, "upstream prefix": a.UpstreamPrefix}); err != nil {
		return a, err
	}
	a.Weight = max(1, a.Weight)
	a.MaxConcurrency = max(0, a.MaxConcurrency)
	models, err := json.Marshal(a.AllowedModels)
	if err != nil {
		return a, err
	}
	aliases, err := json.Marshal(a.ModelAliases)
	if err != nil {
		return a, err
	}
	now := time.Now()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	err = s.write(func(tx *sql.Tx) error {
		if _, err := getOwner(tx, a.OwnerID); err != nil {
			return err
		}
		b, err := getBucket(tx, a.BudgetBucketID)
		if err != nil {
			return err
		}
		if b.OwnerID != a.OwnerID {
			return fmt.Errorf("%w: account and budget bucket have different owners", ErrIsolation)
		}
		if b.ProviderType != a.ProviderType {
			return fmt.Errorf("%w: a %s account cannot use a %s budget bucket", ErrIsolation, a.ProviderType, b.ProviderType)
		}
		existing, err := getAccount(tx, a.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && existing.OwnerID != a.OwnerID {
			return fmt.Errorf("%w: account %s belongs to another owner", ErrIsolation, a.ID)
		}
		if err == nil && existing.BaseURL != a.BaseURL {
			var keys int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM credentials WHERE account_id=? AND has_secret=1`, a.ID).Scan(&keys); err != nil {
				return err
			}
			if keys > 0 {
				return invalid("the base URL cannot change while the account has stored keys; remove them first or add a new account")
			}
		}
		if err == nil && existing.ProviderType != a.ProviderType {
			var assigned bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM credentials WHERE account_id=?
				AND (commercial_bucket_id<>'' OR hosted_bucket_id<>''))`, a.ID).Scan(&assigned); err != nil {
				return err
			}
			if assigned {
				return fmt.Errorf("%w: account %s has credentials with provider-specific buckets", ErrIsolation, a.ID)
			}
		}
		if _, err := tx.Exec(`INSERT INTO accounts (`+accountCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET bucket_id=excluded.bucket_id,
			provider_type=excluded.provider_type, name=excluded.name, base_url=excluded.base_url,
			upstream_prefix=excluded.upstream_prefix, enabled=excluded.enabled, priority=excluded.priority,
			weight=excluded.weight, max_concurrency=excluded.max_concurrency, allowed_models=excluded.allowed_models,
			model_aliases=excluded.model_aliases, supports_responses=excluded.supports_responses,
			supports_tools=excluded.supports_tools, supports_streaming=excluded.supports_streaming,
			fallback_eligible=excluded.fallback_eligible, updated_at=excluded.updated_at`,
			a.ID, a.OwnerID, a.BudgetBucketID, a.ProviderType, a.Name, a.BaseURL, a.UpstreamPrefix, a.Enabled,
			a.Priority, a.Weight, a.MaxConcurrency, string(models), string(aliases), a.SupportsResponses,
			a.SupportsTools, a.SupportsStreaming, a.FallbackEligible, toNS(a.CreatedAt), toNS(a.UpdatedAt)); err != nil {
			return err
		}
		a, err = getAccount(tx, a.ID)
		return err
	})
	return a, err
}

// DeleteAccount removes an account and its credential metadata. Usage history is
// kept. The caller deletes the vault entries.
func (s *Store) DeleteAccount(id string) error {
	return s.write(func(tx *sql.Tx) error {
		a, err := getAccount(tx, id)
		if err != nil {
			return err
		}
		var activeDeleted bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM owners o JOIN credentials c ON c.id=o.active_credential_id
			WHERE o.id=? AND c.account_id=?)`, a.OwnerID, id).Scan(&activeDeleted); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM accounts WHERE id=?`, id); err != nil {
			return err
		}
		if activeDeleted {
			_, err = tx.Exec(`UPDATE owners SET active_credential_id=`+firstEnabledCredentialSQL+` WHERE id=?`, a.OwnerID)
		}
		return err
	})
}

// --- Credentials ---

const credentialCols = `id, account_id, alias, vault_ref, has_secret, priority, enabled, state, cooldown_until,
	last_error_code, last_tested_at, last_used_at, created_at, updated_at, commercial_bucket_id, hosted_bucket_id`

func scanCredential(r scanner) (c api.Credential, err error) {
	var cooldown, tested, used sql.NullInt64
	var created, updated int64
	err = r.Scan(&c.ID, &c.AccountID, &c.Alias, &c.VaultRef, &c.HasSecret, &c.Priority, &c.Enabled, &c.State,
		&cooldown, &c.LastErrorCode, &tested, &used, &created, &updated, &c.CommercialBucketID, &c.HostedBucketID)
	c.CooldownUntil, c.LastTestedAt, c.LastUsedAt = fromNullNS(cooldown), fromNullNS(tested), fromNullNS(used)
	c.CreatedAt, c.UpdatedAt = fromNS(created), fromNS(updated)
	return c, err
}

func (s *Store) ListCredentials() ([]api.Credential, error) {
	return queryAll(s.db, scanCredential, `SELECT `+credentialCols+` FROM credentials ORDER BY account_id, priority, created_at, id`)
}

func (s *Store) GetCredential(id string) (api.Credential, error) { return getCredential(s.db, id) }

func getCredential(q querier, id string) (api.Credential, error) {
	return queryOne(q, "credential "+id, scanCredential, `SELECT `+credentialCols+` FROM credentials WHERE id=?`, id)
}

func validState(st api.CredentialState) bool {
	switch st {
	case api.CredStateActive, api.CredStateDisabled, api.CredStateInvalid, api.CredStateCooldown:
		return true
	}
	return false
}

// UpsertCredential stores key metadata only. Values shaped like real keys are
// rejected in every field. A credential never moves to another account.
func (s *Store) UpsertCredential(c api.Credential) (api.Credential, error) {
	if c.ID == "" {
		c.ID = newID("cred")
	}
	if c.Alias = strings.TrimSpace(c.Alias); c.Alias == "" {
		return c, invalid("credential alias is required")
	}
	if c.State == "" {
		c.State = api.CredStateActive
	}
	if !validState(c.State) {
		return c, invalid("unknown credential state %q", c.State)
	}
	if err := rejectSecrets(map[string]string{"credential alias": c.Alias, "vault reference": strings.TrimPrefix(c.VaultRef, "tamu_")}); err != nil {
		return c, err
	}
	c.LastErrorCode = cleanText(c.LastErrorCode, maxCodeLen)
	now := time.Now()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	err := s.write(func(tx *sql.Tx) error {
		a, err := getAccount(tx, c.AccountID)
		if err != nil {
			return err
		}
		existing, err := getCredential(tx, c.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && existing.AccountID != c.AccountID {
			return fmt.Errorf("%w: credential %s belongs to another account", ErrIsolation, c.ID)
		}
		if c.CommercialBucketID == "" {
			c.CommercialBucketID = existing.CommercialBucketID
		}
		if c.HostedBucketID == "" {
			c.HostedBucketID = existing.HostedBucketID
		}
		for _, spec := range credentialBucketSpecs(c) {
			if spec.id != "" {
				if _, err := loadCredentialBucket(tx, c, a, spec); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`INSERT INTO credentials (`+credentialCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET alias=excluded.alias,
			vault_ref=excluded.vault_ref, has_secret=excluded.has_secret, priority=excluded.priority,
			enabled=excluded.enabled, state=excluded.state, cooldown_until=excluded.cooldown_until,
			last_error_code=excluded.last_error_code, last_tested_at=excluded.last_tested_at,
			last_used_at=excluded.last_used_at, updated_at=excluded.updated_at,
			commercial_bucket_id=excluded.commercial_bucket_id, hosted_bucket_id=excluded.hosted_bucket_id`,
			c.ID, c.AccountID, c.Alias, c.VaultRef, c.HasSecret, c.Priority, c.Enabled, c.State,
			toNullNS(c.CooldownUntil), c.LastErrorCode, toNullNS(c.LastTestedAt), toNullNS(c.LastUsedAt),
			toNS(c.CreatedAt), toNS(c.UpdatedAt), c.CommercialBucketID, c.HostedBucketID); err != nil {
			return err
		}
		c, err = getCredential(tx, c.ID)
		return err
	})
	return c, err
}

func (s *Store) DeleteCredential(id string) error {
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM credentials WHERE id=?`, id)
		if err := mustAffect(res, err, "credential "+id); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE owners SET active_credential_id=`+firstEnabledCredentialSQL+` WHERE active_credential_id=?`, id)
		return err
	})
}

// UpdateCredentialHealth records per-key health. A cooldown never downgrades an
// invalid or disabled key and never shortens a cooldown already in force, so
// concurrent failures cannot revive a key early.
func (s *Store) UpdateCredentialHealth(credID string, state api.CredentialState, cooldownUntil *time.Time, errorCode string) error {
	if !validState(state) {
		return invalid("unknown credential state %q", state)
	}
	if state == api.CredStateCooldown && (cooldownUntil == nil || cooldownUntil.IsZero()) {
		return invalid("cooldown requires an end time")
	}
	errorCode = cleanText(errorCode, maxCodeLen)
	return s.write(func(tx *sql.Tx) error {
		cur, err := getCredential(tx, credID)
		if err != nil {
			return err
		}
		if state == api.CredStateCooldown {
			if cur.State == api.CredStateInvalid || cur.State == api.CredStateDisabled {
				return nil
			}
			if cur.State == api.CredStateCooldown && cur.CooldownUntil != nil && cur.CooldownUntil.After(*cooldownUntil) {
				return nil
			}
		} else {
			cooldownUntil = nil
		}
		_, err = tx.Exec(`UPDATE credentials SET state=?, cooldown_until=?, last_error_code=?, updated_at=? WHERE id=?`,
			state, toNullNS(cooldownUntil), errorCode, time.Now().UnixNano(), credID)
		return err
	})
}

func (s *Store) TouchCredentialUsed(credID string, at time.Time) error {
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE credentials SET last_used_at=MAX(COALESCE(last_used_at,0),?) WHERE id=?`, toNS(at), credID)
		return mustAffect(res, err, "credential "+credID)
	})
}

// --- Routing policy ---

func putPolicy(tx *sql.Tx, p api.RoutingPolicy) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO routing_policy (id, body, updated_at) VALUES (?,?,?)
		ON CONFLICT(id) DO UPDATE SET body=excluded.body, updated_at=excluded.updated_at`,
		DefaultPolicyID, string(body), toNS(p.UpdatedAt))
	return err
}

func (s *Store) GetRoutingPolicy() (api.RoutingPolicy, error) {
	return getRoutingPolicy(s.db)
}

func getRoutingPolicy(q querier) (api.RoutingPolicy, error) {
	return queryOne(q, "routing policy", func(r scanner) (p api.RoutingPolicy, err error) {
		var body string
		if err = r.Scan(&body); err != nil {
			return p, err
		}
		return p, json.Unmarshal([]byte(body), &p)
	}, `SELECT body FROM routing_policy WHERE id=?`, DefaultPolicyID)
}

// UpsertRoutingPolicy replaces the single active policy. QueueSize 0 disables
// queueing.
func (s *Store) UpsertRoutingPolicy(p api.RoutingPolicy) (api.RoutingPolicy, error) {
	p.ID = DefaultPolicyID
	if p.ActiveOwnerID == "" {
		p.ActiveOwnerID = DefaultOwnerID
	}
	switch p.DefaultStrategy {
	case "":
		p.DefaultStrategy = api.StrategyUsageAware
	case api.StrategyUsageAware, api.StrategyPriority, api.StrategyWeightedRoundRobin:
	default:
		return p, invalid("unknown routing strategy %q", p.DefaultStrategy)
	}
	switch p.UnknownBalancePolicy {
	case "":
		p.UnknownBalancePolicy = api.UnknownPolicyConservative
	case api.UnknownPolicyConservative, api.UnknownPolicyAllowWithWarn, api.UnknownPolicyBlock:
	default:
		return p, invalid("unknown balance policy %q", p.UnknownBalancePolicy)
	}
	if p.QueueSize < 0 || p.QueueTimeoutMs < 0 || p.MaxAttempts < 0 {
		return p, invalid("queue and attempt limits cannot be negative")
	}
	if p.MaxAttempts == 0 {
		p.MaxAttempts = 1
	}
	if p.QueueTimeoutMs == 0 {
		p.QueueTimeoutMs = 10_000
	}
	for model, c := range p.PerModelCaps {
		if c.MaxConcurrency < 0 || (c.DailyCapMicroUSD != nil && *c.DailyCapMicroUSD < 0) {
			return p, invalid("limits for model %q cannot be negative", model)
		}
	}
	p.UpdatedAt = time.Now().UTC()
	err := s.write(func(tx *sql.Tx) error {
		if _, err := getOwner(tx, p.ActiveOwnerID); err != nil {
			return err
		}
		if p.FallbackAccountID != "" {
			if _, err := getAccount(tx, p.FallbackAccountID); err != nil {
				return fmt.Errorf("fallback: %w", err)
			}
		}
		return putPolicy(tx, p)
	})
	return p, err
}

// --- Prices ---

const priceCols = `id, model_id, bucket_key, effective_from, input_rate, output_rate, cached_rate, reasoning_rate, long_context_threshold, long_input_rate, long_output_rate, long_cached_rate, source_label, updated_at`

func scanPrice(r scanner) (p api.ModelPrice, err error) {
	var cached, reasoning, longThresh, longIn, longOut, longCached sql.NullInt64
	var from, updated int64
	err = r.Scan(&p.ID, &p.ModelID, &p.BucketKey, &from, &p.InputMicroUSDPerMTok, &p.OutputMicroUSDPerMTok,
		&cached, &reasoning, &longThresh, &longIn, &longOut, &longCached, &p.SourceLabel, &updated)
	p.CachedInputMicroUSDPerMTok, p.ReasoningMicroUSDPerMTok = fromNullInt(cached), fromNullInt(reasoning)
	p.LongContextThresholdTokens, p.LongInputMicroUSDPerMTok = fromNullInt(longThresh), fromNullInt(longIn)
	p.LongOutputMicroUSDPerMTok, p.LongCachedInputMicroUSDPerMTok = fromNullInt(longOut), fromNullInt(longCached)
	p.EffectiveFrom, p.UpdatedAt = fromNS(from), fromNS(updated)
	return p, err
}

func (s *Store) ListModelPrices() ([]api.ModelPrice, error) {
	return queryAll(s.db, scanPrice, `SELECT `+priceCols+` FROM model_prices ORDER BY model_id, bucket_key, effective_from DESC`)
}

// UpsertModelPrice stores one dated price version. Reusing a model, bucket key
// and effective date replaces that version; a new date adds one, leaving
// already recorded costs untouched.
func (s *Store) UpsertModelPrice(p api.ModelPrice) (api.ModelPrice, error) {
	if p.ModelID = strings.TrimSpace(p.ModelID); p.ModelID == "" {
		return p, invalid("price needs a model ID")
	}
	if p.InputMicroUSDPerMTok < 0 || p.OutputMicroUSDPerMTok < 0 ||
		(p.CachedInputMicroUSDPerMTok != nil && *p.CachedInputMicroUSDPerMTok < 0) ||
		(p.ReasoningMicroUSDPerMTok != nil && *p.ReasoningMicroUSDPerMTok < 0) ||
		(p.LongInputMicroUSDPerMTok != nil && *p.LongInputMicroUSDPerMTok < 0) ||
		(p.LongOutputMicroUSDPerMTok != nil && *p.LongOutputMicroUSDPerMTok < 0) ||
		(p.LongCachedInputMicroUSDPerMTok != nil && *p.LongCachedInputMicroUSDPerMTok < 0) {
		return p, invalid("prices cannot be negative")
	}
	hasLongRate := p.LongInputMicroUSDPerMTok != nil || p.LongOutputMicroUSDPerMTok != nil || p.LongCachedInputMicroUSDPerMTok != nil
	if p.LongContextThresholdTokens != nil && *p.LongContextThresholdTokens <= 0 {
		return p, invalid("long-context token threshold must be positive")
	}
	if hasLongRate && p.LongContextThresholdTokens == nil {
		return p, invalid("long-context rates require a positive token threshold")
	}
	if p.LongContextThresholdTokens != nil && !hasLongRate {
		return p, invalid("long-context threshold requires at least one long-context rate")
	}
	if err := rejectSecrets(map[string]string{"price source": p.SourceLabel}); err != nil {
		return p, err
	}
	if p.ID == "" {
		p.ID = newID("price")
	}
	p.UpdatedAt = time.Now()
	if p.EffectiveFrom.IsZero() {
		p.EffectiveFrom = p.UpdatedAt
	}
	err := s.write(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM model_prices WHERE id=? OR (model_id=? AND bucket_key=? AND effective_from=?)`,
			p.ID, p.ModelID, p.BucketKey, toNS(p.EffectiveFrom)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO model_prices (`+priceCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.ID, p.ModelID, p.BucketKey, toNS(p.EffectiveFrom), p.InputMicroUSDPerMTok, p.OutputMicroUSDPerMTok,
			toNullInt(p.CachedInputMicroUSDPerMTok), toNullInt(p.ReasoningMicroUSDPerMTok),
			toNullInt(p.LongContextThresholdTokens), toNullInt(p.LongInputMicroUSDPerMTok),
			toNullInt(p.LongOutputMicroUSDPerMTok), toNullInt(p.LongCachedInputMicroUSDPerMTok),
			p.SourceLabel, toNS(p.UpdatedAt))
		return err
	})
	return p, err
}

// FindEffectivePrice returns the newest price in force at the given time, or
// nil, nil when none exists. Nil means unknown cost, never free.
func (s *Store) FindEffectivePrice(modelID string, at time.Time) (*api.ModelPrice, error) {
	return s.FindEffectivePriceForBucket(modelID, "", at)
}

// FindEffectivePriceForBucket prefers a user-entered price recorded for the
// bucket key, then a user wildcard price, and finally a synced online catalog
// entry (if one has been cached locally). Callers fall back to the embedded
// built-in catalog when this returns nil.
func (s *Store) FindEffectivePriceForBucket(modelID string, key api.BucketKey, at time.Time) (*api.ModelPrice, error) {
	return findEffectivePriceForBucket(s.db, modelID, key, at)
}

func findEffectivePriceForBucket(q querier, modelID string, key api.BucketKey, at time.Time) (*api.ModelPrice, error) {
	p, err := queryOne(q, "price", scanPrice, `SELECT `+priceCols+` FROM model_prices
		WHERE model_id=?1 AND effective_from<=?2 AND (?3='' OR bucket_key IN (?3,'',?4))
		ORDER BY (?3<>'' AND bucket_key=?3) DESC, effective_from DESC, updated_at DESC LIMIT 1`,
		modelID, toNS(at), string(key), string(api.BucketUnknown))
	if err == nil {
		return &p, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	synced, err := listCatalogPrices(q)
	if err != nil {
		return nil, err
	}
	return accounting.LookupPriceInCatalog(synced, modelID, key), nil
}

// DeleteModelPrice removes a user-entered price override by ID so the model
// falls back to the synced online or embedded reference catalog.
func (s *Store) DeleteModelPrice(id string) error {
	if strings.TrimSpace(id) == "" {
		return invalid("price ID is required")
	}
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM model_prices WHERE id=?`, id)
		return mustAffect(res, err, "price")
	})
}

const catalogPriceCols = `model_id, bucket_key, input_rate, output_rate, cached_rate, reasoning_rate, long_context_threshold, long_input_rate, long_output_rate, long_cached_rate, source_label, updated_at`

func scanCatalogPrice(r scanner) (p api.ModelPrice, err error) {
	var cached, reasoning, longThresh, longIn, longOut, longCached sql.NullInt64
	var updated int64
	err = r.Scan(&p.ModelID, &p.BucketKey, &p.InputMicroUSDPerMTok, &p.OutputMicroUSDPerMTok,
		&cached, &reasoning, &longThresh, &longIn, &longOut, &longCached, &p.SourceLabel, &updated)
	p.ID = "online:" + p.ModelID
	p.CachedInputMicroUSDPerMTok, p.ReasoningMicroUSDPerMTok = fromNullInt(cached), fromNullInt(reasoning)
	p.LongContextThresholdTokens, p.LongInputMicroUSDPerMTok = fromNullInt(longThresh), fromNullInt(longIn)
	p.LongOutputMicroUSDPerMTok, p.LongCachedInputMicroUSDPerMTok = fromNullInt(longOut), fromNullInt(longCached)
	p.UpdatedAt = fromNS(updated)
	p.EffectiveFrom = p.UpdatedAt
	return p, err
}

func listCatalogPrices(q querier) ([]api.ModelPrice, error) {
	return queryAll(q, scanCatalogPrice, `SELECT `+catalogPriceCols+` FROM catalog_prices ORDER BY model_id`)
}

func (s *Store) ListCatalogPrices() ([]api.ModelPrice, error) {
	return listCatalogPrices(s.db)
}

// ReplaceCatalogPrices atomically updates the locally cached online reference
// catalog without touching user-entered overrides in model_prices.
func (s *Store) ReplaceCatalogPrices(prices []api.ModelPrice, meta api.PricingCatalogStatus) error {
	now := time.Now().UTC()
	if meta.LastSyncedAt == nil || meta.LastSyncedAt.IsZero() {
		meta.LastSyncedAt = &now
	}
	return s.write(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM catalog_prices`); err != nil {
			return err
		}
		for _, p := range prices {
			if strings.TrimSpace(p.ModelID) == "" {
				continue
			}
			upd := p.UpdatedAt
			if upd.IsZero() {
				upd = now
			}
			src := p.SourceLabel
			if src == "" {
				src = accounting.OnlineCatalogPriceSourceLabel
			}
			if _, err := tx.Exec(`INSERT INTO catalog_prices (`+catalogPriceCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
				p.ModelID, p.BucketKey, p.InputMicroUSDPerMTok, p.OutputMicroUSDPerMTok,
				toNullInt(p.CachedInputMicroUSDPerMTok), toNullInt(p.ReasoningMicroUSDPerMTok),
				toNullInt(p.LongContextThresholdTokens), toNullInt(p.LongInputMicroUSDPerMTok),
				toNullInt(p.LongOutputMicroUSDPerMTok), toNullInt(p.LongCachedInputMicroUSDPerMTok),
				src, toNS(upd)); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT INTO catalog_meta (id, source_url, etag, catalog_updated_at, last_synced_at, last_error)
			VALUES ('default', ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET source_url=excluded.source_url, etag=excluded.etag,
			catalog_updated_at=excluded.catalog_updated_at, last_synced_at=excluded.last_synced_at, last_error=excluded.last_error`,
			meta.SourceURL, meta.ETag, meta.CatalogUpdatedAt, toNullNS(meta.LastSyncedAt), cleanText(meta.LastError, maxReasonLen))
		return err
	})
}

// RecordCatalogSyncMeta updates catalog sync metadata (e.g. HTTP 304 or error)
// while preserving any previously synced catalog_prices rows.
func (s *Store) RecordCatalogSyncMeta(meta api.PricingCatalogStatus) error {
	return s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO catalog_meta (id, source_url, etag, catalog_updated_at, last_synced_at, last_error)
			VALUES ('default', ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				source_url=excluded.source_url,
				etag=CASE WHEN catalog_meta.source_url=excluded.source_url THEN COALESCE(NULLIF(excluded.etag,''), catalog_meta.etag) ELSE excluded.etag END,
				catalog_updated_at=CASE WHEN catalog_meta.source_url=excluded.source_url THEN COALESCE(NULLIF(excluded.catalog_updated_at,''), catalog_meta.catalog_updated_at) ELSE excluded.catalog_updated_at END,
				last_synced_at=COALESCE(excluded.last_synced_at, catalog_meta.last_synced_at),
				last_error=excluded.last_error`,
			meta.SourceURL, meta.ETag, meta.CatalogUpdatedAt, toNullNS(meta.LastSyncedAt), cleanText(meta.LastError, maxReasonLen))
		return err
	})
}

func (s *Store) GetCatalogStatus(defaultURL string) (api.PricingCatalogStatus, error) {
	st := api.PricingCatalogStatus{
		SourceURL:     defaultURL,
		EmbeddedCount: accounting.EmbeddedCatalogCount(),
	}
	if st.SourceURL == "" {
		st.SourceURL = accounting.DefaultPricingCatalogURL
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM catalog_prices`).Scan(&count); err != nil {
		return st, err
	}
	st.SyncedCount = count
	var sourceURL, etag, catUpdated, lastErr string
	var lastSynced sql.NullInt64
	err := s.db.QueryRow(`SELECT source_url, etag, catalog_updated_at, last_synced_at, last_error FROM catalog_meta WHERE id='default'`).
		Scan(&sourceURL, &etag, &catUpdated, &lastSynced, &lastErr)
	if errors.Is(err, sql.ErrNoRows) {
		st.CatalogUpdatedAt = accounting.EmbeddedCatalogUpdatedAt()
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if sourceURL != "" {
		st.SourceURL = sourceURL
	}
	st.ETag = etag
	st.CatalogUpdatedAt = catUpdated
	if st.CatalogUpdatedAt == "" {
		st.CatalogUpdatedAt = accounting.EmbeddedCatalogUpdatedAt()
	}
	st.LastSyncedAt = fromNullNS(lastSynced)
	st.LastError = lastErr
	return st, nil
}
