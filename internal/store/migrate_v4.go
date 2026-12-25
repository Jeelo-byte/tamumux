package store

import (
	"database/sql"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func migrateV3ToV4(tx *sql.Tx) error {
	for _, table := range []struct {
		name    string
		columns [2]string
	}{
		{"owners", [2]string{"local_key_vault_ref", "active_credential_id"}},
		{"credentials", [2]string{"commercial_bucket_id", "hosted_bucket_id"}},
	} {
		columns, err := queryAll(tx, func(r scanner) (name string, err error) {
			var cid, notNull, pk int
			var typ string
			var defaultValue sql.NullString
			err = r.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk)
			return
		}, `PRAGMA table_info(`+table.name+`)`)
		if err != nil {
			return err
		}
		present := make(map[string]bool, len(columns))
		for _, name := range columns {
			present[name] = true
		}
		for _, column := range table.columns {
			if !present[column] {
				if _, err := tx.Exec(`ALTER TABLE ` + table.name + ` ADD COLUMN ` + column + ` TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
			}
		}
	}
	if _, err := tx.Exec(`UPDATE owners SET local_key_vault_ref=
		CASE WHEN id=? THEN ? ELSE 'local_key_group_' || id END WHERE local_key_vault_ref=''`,
		DefaultOwnerID, defaultLocalKeyVaultRef(DefaultOwnerID)); err != nil {
		return err
	}
	// Prefer the hosted bucket used by a split credential's matching alias,
	// so its snapshots and attempts keep contributing to that key's allowance.
	type preference struct{ credentialID, hostedBucketID string }
	preferences, err := queryAll(tx, func(r scanner) (p preference, err error) {
		err = r.Scan(&p.credentialID, &p.hostedBucketID)
		return
	}, `WITH candidates AS (
		SELECT c.id, h.bucket_id, ROW_NUMBER() OVER (PARTITION BY c.id ORDER BY
			EXISTS(SELECT 1 FROM credentials hc WHERE hc.account_id=h.id AND hc.alias=c.alias) DESC,
			h.priority, h.created_at, h.id) AS preference
		FROM credentials c JOIN accounts a ON a.id=c.account_id JOIN buckets b ON b.id=a.bucket_id
		JOIN accounts h ON h.owner_id=a.owner_id JOIN buckets hb ON hb.id=h.bucket_id
		WHERE a.provider_type=?1 AND h.provider_type=?1 AND b.bucket_key=?3 AND hb.bucket_key=?2
	)
	SELECT id, bucket_id FROM candidates WHERE preference=1`,
		api.ProviderTAMU, api.BucketTAMUSHosted, api.BucketCommercialCloud)
	if err != nil {
		return err
	}
	preferredHosted := make(map[string]string, len(preferences))
	for _, p := range preferences {
		preferredHosted[p.credentialID] = p.hostedBucketID
	}
	if err := mergeLegacySplitAccounts(tx); err != nil {
		return err
	}

	// Allocate the legacy buckets to commercial credentials first. Additional
	// credentials get their own allowances when the legacy buckets are claimed.
	ids, err := queryAll(tx, func(r scanner) (id string, err error) {
		err = r.Scan(&id)
		return
	}, `SELECT c.id FROM credentials c JOIN accounts a ON a.id=c.account_id
		JOIN buckets b ON b.id=a.bucket_id WHERE a.provider_type=?
		ORDER BY (b.bucket_key=?) DESC, c.priority, c.created_at, c.id`, api.ProviderTAMU, api.BucketCommercialCloud)
	if err != nil {
		return err
	}
	for _, id := range ids {
		c, err := getCredential(tx, id)
		if err != nil {
			return err
		}
		a, err := getAccount(tx, c.AccountID)
		if err != nil {
			return err
		}
		preferred := preferredHosted[c.ID]
		if preferred == "" {
			preferred = a.BudgetBucketID
		}
		if _, _, err := ensureCredentialBuckets(tx, c, a, preferred); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE owners SET active_credential_id=` + firstEnabledCredentialSQL + ` WHERE active_credential_id=''
		OR NOT EXISTS(SELECT 1 FROM credentials c JOIN accounts a ON a.id=c.account_id
			WHERE c.id=owners.active_credential_id AND a.owner_id=owners.id)`)
	return err
}

func mergeLegacySplitAccounts(tx *sql.Tx) error {
	type accountPair struct{ hosted, commercial string }
	pairs, err := queryAll(tx, func(r scanner) (pair accountPair, err error) {
		err = r.Scan(&pair.hosted, &pair.commercial)
		return
	}, `SELECT h.id, (SELECT c.id FROM accounts c JOIN buckets cb ON cb.id=c.bucket_id
			WHERE c.owner_id=h.owner_id AND c.provider_type=?1 AND cb.bucket_key=?2
			ORDER BY c.priority, c.created_at, c.id LIMIT 1) AS commercial_id
		FROM accounts h JOIN buckets hb ON hb.id=h.bucket_id
		WHERE h.provider_type=?1 AND hb.bucket_key=?3 AND commercial_id IS NOT NULL
		ORDER BY h.priority, h.created_at, h.id`, api.ProviderTAMU, api.BucketCommercialCloud, api.BucketTAMUSHosted)
	if err != nil {
		return err
	}
	for _, pair := range pairs {
		if _, err := tx.Exec(`DELETE FROM credentials AS duplicate WHERE account_id=?1 AND EXISTS(
			SELECT 1 FROM credentials c JOIN accounts a ON a.id=c.account_id JOIN buckets b ON b.id=a.bucket_id
			WHERE a.owner_id=(SELECT owner_id FROM accounts WHERE id=?1)
				AND a.provider_type=?2 AND b.bucket_key=?3 AND c.alias=duplicate.alias)`,
			pair.hosted, api.ProviderTAMU, api.BucketCommercialCloud); err != nil {
			return err
		}
		result, err := tx.Exec(`DELETE FROM accounts WHERE id=?1 AND NOT EXISTS(
			SELECT 1 FROM credentials WHERE account_id=?1)`, pair.hosted)
		if err != nil {
			return err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if deleted > 0 {
			if _, err := tx.Exec(`UPDATE routing_policy SET body=json_set(body,'$.fallback_account_id',?)
				WHERE json_extract(body,'$.fallback_account_id')=?`, pair.commercial, pair.hosted); err != nil {
				return err
			}
		}
	}
	return nil
}
