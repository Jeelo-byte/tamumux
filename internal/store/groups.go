package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func defaultLocalKeyVaultRef(ownerID string) string {
	if ownerID == DefaultOwnerID {
		return "local_bearer_key"
	}
	return "local_key_group_" + ownerID
}

const firstEnabledCredentialSQL = `COALESCE((
	SELECT c.id FROM credentials c JOIN accounts a ON a.id=c.account_id
	WHERE a.owner_id=owners.id AND c.enabled=1
	ORDER BY c.priority, c.created_at, c.id LIMIT 1
), '')`

func validateOwnerCredential(tx *sql.Tx, ownerID, credID string) error {
	c, err := getCredential(tx, credID)
	if err != nil {
		return err
	}
	a, err := getAccount(tx, c.AccountID)
	if err != nil {
		return err
	}
	if a.OwnerID != ownerID {
		return fmt.Errorf("%w: credential %s belongs to another owner", ErrIsolation, credID)
	}
	return nil
}

// SetOwnerActiveCredential selects a group's credential or clears its selection.
func (s *Store) SetOwnerActiveCredential(ownerID, credID string) error {
	return s.write(func(tx *sql.Tx) error {
		if _, err := getOwner(tx, ownerID); err != nil {
			return err
		}
		if credID != "" {
			if err := validateOwnerCredential(tx, ownerID, credID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`UPDATE owners SET active_credential_id=? WHERE id=?`, credID, ownerID)
		return err
	})
}

// DeleteOwner removes group configuration and snapshots. The caller manages vault entries.
func (s *Store) DeleteOwner(id string) error {
	if id == DefaultOwnerID {
		return invalid("the default group cannot be deleted")
	}
	return s.write(func(tx *sql.Tx) error {
		if _, err := getOwner(tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE routing_policy SET body=json_set(body, '$.fallback_account_id', '')
			WHERE json_extract(body, '$.fallback_account_id') IN (SELECT id FROM accounts WHERE owner_id=?)`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE routing_policy SET body=json_set(body, '$.active_owner_id', ?)
			WHERE json_extract(body, '$.active_owner_id')=?`, DefaultOwnerID, id); err != nil {
			return err
		}
		for _, statement := range []string{
			`DELETE FROM snapshots WHERE bucket_id IN (SELECT id FROM buckets WHERE owner_id=?)`,
			`DELETE FROM accounts WHERE owner_id=?`,
			`DELETE FROM buckets WHERE owner_id=?`,
			`DELETE FROM owners WHERE id=?`,
		} {
			if _, err := tx.Exec(statement, id); err != nil {
				return err
			}
		}
		return nil
	})
}

type credentialBucketSpec struct {
	id    string
	key   api.BucketKey
	name  string
	limit int64
}

func credentialBucketSpecs(c api.Credential) [2]credentialBucketSpec {
	return [2]credentialBucketSpec{
		{c.CommercialBucketID, api.BucketCommercialCloud, "Commercial cloud", 20_000_000},
		{c.HostedBucketID, api.BucketTAMUSHosted, "TAMUS hosted", 100_000_000},
	}
}

func loadCredentialBucket(tx *sql.Tx, c api.Credential, a api.Account, spec credentialBucketSpec) (api.BudgetBucket, error) {
	b, err := getBucket(tx, spec.id)
	if err != nil {
		return b, err
	}
	if b.OwnerID != a.OwnerID || b.ProviderType != a.ProviderType || b.BucketKey != spec.key {
		return b, fmt.Errorf("%w: bucket %s does not match the credential's owner, provider or category", ErrIsolation, b.ID)
	}
	var claimed bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM credentials WHERE id<>? AND ? IN (commercial_bucket_id, hosted_bucket_id))`,
		c.ID, b.ID).Scan(&claimed)
	if err == nil && claimed {
		err = fmt.Errorf("%w: bucket %s already belongs to another credential", ErrIsolation, b.ID)
	}
	return b, err
}

func ensureCredentialBucket(tx *sql.Tx, c api.Credential, a api.Account, spec credentialBucketSpec, preferredID string) (api.BudgetBucket, error) {
	if spec.id != "" {
		b, err := loadCredentialBucket(tx, c, a, spec)
		if !errors.Is(err, ErrNotFound) {
			return b, err
		}
	}
	b, err := queryOne(tx, "unclaimed bucket", scanBucket, `SELECT `+bucketCols+` FROM buckets
		WHERE owner_id=? AND provider_type=? AND bucket_key=?
		AND NOT EXISTS(SELECT 1 FROM credentials c WHERE buckets.id IN (c.commercial_bucket_id,c.hosted_bucket_id))
		ORDER BY (id=?) DESC, created_at, id LIMIT 1`, a.OwnerID, a.ProviderType, spec.key, preferredID)
	if !errors.Is(err, ErrNotFound) {
		return b, err
	}
	now := time.Now().UTC()
	b = api.BudgetBucket{
		ID: newID("bkt"), OwnerID: a.OwnerID, ProviderType: a.ProviderType, BucketKey: spec.key,
		Name: fmt.Sprintf("%s · %s", c.Alias, spec.name), DailyLimitMicroUSD: spec.limit,
		ResetTimezone: "America/Chicago", WarnThresholdPct: 80, CreatedAt: now, UpdatedAt: now,
	}
	return b, putBucket(tx, b)
}

func ensureCredentialBuckets(tx *sql.Tx, c api.Credential, a api.Account, preferredHostedID string) (commercial, hosted api.BudgetBucket, err error) {
	specs := credentialBucketSpecs(c)
	commercial, err = ensureCredentialBucket(tx, c, a, specs[0], a.BudgetBucketID)
	if err != nil {
		return
	}
	hosted, err = ensureCredentialBucket(tx, c, a, specs[1], preferredHostedID)
	if err != nil {
		return
	}
	if c.CommercialBucketID != commercial.ID || c.HostedBucketID != hosted.ID {
		_, err = tx.Exec(`UPDATE credentials SET commercial_bucket_id=?, hosted_bucket_id=?, updated_at=? WHERE id=?`,
			commercial.ID, hosted.ID, toNS(time.Now()), c.ID)
	}
	return
}

// EnsureCredentialBuckets assigns dedicated budget buckets to a credential.
func (s *Store) EnsureCredentialBuckets(credID string) (commercial, hosted api.BudgetBucket, err error) {
	err = s.write(func(tx *sql.Tx) error {
		c, err := getCredential(tx, credID)
		if err != nil {
			return err
		}
		a, err := getAccount(tx, c.AccountID)
		if err != nil {
			return err
		}
		commercial, hosted, err = ensureCredentialBuckets(tx, c, a, a.BudgetBucketID)
		if err != nil {
			return err
		}
		if c.Enabled {
			_, err = tx.Exec(`UPDATE owners SET active_credential_id=? WHERE id=? AND active_credential_id=''`, c.ID, a.OwnerID)
		}
		return err
	})
	if err != nil {
		return api.BudgetBucket{}, api.BudgetBucket{}, err
	}
	return
}
