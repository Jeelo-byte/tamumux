package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/gateway"
	"github.com/jeelo-byte/tamumux/internal/integrations"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/store"
	"github.com/jeelo-byte/tamumux/internal/updater"
	"github.com/jeelo-byte/tamumux/internal/vault"
	"github.com/jeelo-byte/tamumux/internal/version"
)

func (d *Daemon) controlMux() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/control/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "version": version.Version, "profile": d.paths.Profile})
	})

	mux.HandleFunc("/control/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, d.buildStatus(r.Context()))
	})

	mux.HandleFunc("/control/v1/service/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Drain bool `json:"drain"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		go func() {
			time.Sleep(50 * time.Millisecond)
			_ = d.Shutdown(context.Background(), req.Drain)
		}()
	})

	mux.HandleFunc("/control/v1/settings", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			d.mu.RLock()
			s := d.settings
			d.mu.RUnlock()
			s.InferencePort = d.InferencePort()
			writeJSON(w, http.StatusOK, s)
		case http.MethodPut:
			var next config.Settings
			if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid settings JSON")
				return
			}
			if next.InferencePort <= 0 || next.InferencePort > 65535 {
				writeErr(w, http.StatusBadRequest, "inference_port must be 1..65535")
				return
			}
			if next.DefaultResetTimezone == "" {
				next.DefaultResetTimezone = config.DefaultResetTimezone
			}
			if _, err := time.LoadLocation(next.DefaultResetTimezone); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid timezone: "+next.DefaultResetTimezone)
				return
			}
			livePort := d.InferencePort()
			var pendingLn net.Listener
			if next.InferencePort != livePort {
				ln, err := gateway.Listen(next.InferencePort)
				if err != nil {
					writeErr(w, http.StatusConflict, err.Error())
					return
				}
				pendingLn = ln
			}
			d.mu.Lock()
			prev := d.settings
			prevAutostart := prev.StartAtLogin
			d.settings = next
			d.mu.Unlock()
			if err := config.SaveSettings(d.paths, next); err != nil {
				if pendingLn != nil {
					_ = pendingLn.Close()
				}
				d.mu.Lock()
				d.settings = prev
				d.mu.Unlock()
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			gwSettings := next
			if pendingLn != nil {
				if tcp, ok := pendingLn.Addr().(*net.TCPAddr); ok && tcp.Port > 0 {
					gwSettings.InferencePort = tcp.Port
				}
			} else {
				gwSettings.InferencePort = livePort
			}
			d.gateway.UpdateSettings(gwSettings)
			if pendingLn != nil {
				d.activateInference(pendingLn)
			}
			if prevAutostart != next.StartAtLogin {
				if err := d.applyAutostart(next.StartAtLogin); err != nil {
					writeErr(w, http.StatusInternalServerError, err.Error())
					return
				}
			}
			d.bus.Publish("settings", "settings updated", nil)
			writeJSON(w, http.StatusOK, next)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/local-key/reveal", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Confirm {
			writeErr(w, http.StatusBadRequest, "explicit confirmation required to reveal local key")
			return
		}
		key, err := d.vault.Get(localKeyVaultRef)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "local key unavailable in vault")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"local_key": key})
	})

	mux.HandleFunc("/control/v1/local-key/rotate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Confirm {
			writeErr(w, http.StatusBadRequest, "explicit confirmation required to rotate local key")
			return
		}
		key, err := vault.GenerateLocalBearerKey()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := d.vault.Set(localKeyVaultRef, key); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		_ = d.store.AppendAudit(api.AuditEvent{
			Level:           "warn",
			Category:        "security",
			ReasonCode:      "local_key_rotated",
			MessageRedacted: "local bearer key rotated; update connected IDE clients",
		})
		d.bus.Publish("status", "local bearer key rotated", nil)
		writeJSON(w, http.StatusOK, map[string]string{"local_key": key})
	})

	mux.HandleFunc("/control/v1/owners", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := d.store.ListOwners()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, list)
		case http.MethodPost:
			var o api.Owner
			if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid owner JSON")
				return
			}
			saved, err := d.store.UpsertOwner(o)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			// Ensure individual owners get their isolated TAMU budget buckets without overwriting existing ones.
			if saved.Kind == api.OwnerIndividual {
				existing, _ := d.store.ListBuckets()
				hasKey := map[api.BucketKey]bool{}
				for _, b := range existing {
					if b.OwnerID == saved.ID && b.ProviderType == api.ProviderTAMU {
						hasKey[b.BucketKey] = true
					}
				}
				for _, b := range store.DefaultTAMUBuckets(saved.ID) {
					if !hasKey[b.BucketKey] {
						_, _ = d.store.UpsertBucket(b)
					}
				}
			}
			d.bus.Publish("owner", "owner saved: "+saved.Name, saved)
			writeJSON(w, http.StatusOK, saved)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/groups", d.handleGroups)
	mux.HandleFunc("/control/v1/groups/", d.handleGroupSubroutes)

	mux.HandleFunc("/control/v1/buckets", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := d.router.BucketStatuses(r.Context())
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, list)
		case http.MethodPut:
			var b api.BudgetBucket
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid bucket JSON")
				return
			}
			saved, err := d.store.UpsertBucket(b)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			d.bus.Publish("bucket", "budget updated: "+saved.Name, saved)
			writeJSON(w, http.StatusOK, saved)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/accounts", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := d.store.ListAccounts()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, list)
		case http.MethodPut:
			var a api.Account
			if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid account JSON")
				return
			}
			saved, err := d.store.UpsertAccount(a)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			d.bus.Publish("account", "account saved: "+saved.Name, saved)
			writeJSON(w, http.StatusOK, saved)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/accounts/", func(w http.ResponseWriter, r *http.Request) {
		id, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/control/v1/accounts/"))
		if err != nil || id == "" {
			writeErr(w, http.StatusBadRequest, "missing account id")
			return
		}
		if r.Method != http.MethodDelete {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		// Collect credential vault refs before DB delete; remove from vault only after DB delete succeeds.
		var vaultRefs []string
		if creds, err := d.store.ListCredentials(); err == nil {
			for _, c := range creds {
				if c.AccountID == id && c.VaultRef != "" {
					vaultRefs = append(vaultRefs, c.VaultRef)
				}
			}
		}
		if err := d.store.DeleteAccount(id); err != nil {
			writeStoreErr(w, err)
			return
		}
		for _, ref := range vaultRefs {
			_ = d.vault.Delete(ref)
		}
		d.bus.Publish("account", "account removed: "+id, map[string]string{"id": id})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	mux.HandleFunc("/control/v1/credentials", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := d.store.ListCredentials()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, list)
		case http.MethodPut:
			var req ipc.UpsertCredentialRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid credential JSON")
				return
			}
			cred := api.Credential{
				ID:        req.ID,
				AccountID: req.AccountID,
				Alias:     req.Alias,
				Priority:  req.Priority,
				Enabled:   req.Enabled,
			}
			var existingCred *api.Credential
			if cred.ID != "" {
				if existing, err := d.store.GetCredential(cred.ID); err == nil {
					existingCred = &existing
					if cred.AccountID != "" && cred.AccountID != existing.AccountID {
						writeErr(w, http.StatusBadRequest, "credential account association is immutable; create a new credential on the target account")
						return
					}
					cred.AccountID = existing.AccountID
					cred.VaultRef = existing.VaultRef
					cred.HasSecret = existing.HasSecret
					cred.State = existing.State
					cred.CooldownUntil = existing.CooldownUntil
					cred.LastErrorCode = existing.LastErrorCode
					cred.LastTestedAt = existing.LastTestedAt
					cred.LastUsedAt = existing.LastUsedAt
					cred.CreatedAt = existing.CreatedAt
				}
			} else {
				cred.ID = newCredentialID()
			}
			// Verify account exists before touching the OS vault.
			if _, err := d.store.GetAccount(cred.AccountID); err != nil {
				writeStoreErr(w, err)
				return
			}
			if cred.VaultRef == "" {
				cred.VaultRef = "cred_" + cred.ID
			}
			newSecret := strings.TrimSpace(req.Secret)
			var prevSecret string
			var hadPrevSecret bool
			if newSecret != "" {
				if existingCred != nil {
					if old, gerr := d.vault.Get(cred.VaultRef); gerr == nil {
						prevSecret = old
						hadPrevSecret = true
					}
				}
				cred.HasSecret = true
				if cred.State == api.CredStateInvalid || cred.State == api.CredStateCooldown || cred.State == "" {
					cred.State = api.CredStateActive
					cred.CooldownUntil = nil
					cred.LastErrorCode = ""
				}
			} else {
				cred.HasSecret = d.vault.Has(cred.VaultRef)
			}
			if !cred.Enabled {
				cred.State = api.CredStateDisabled
			} else if cred.State == "" || cred.State == api.CredStateDisabled {
				cred.State = api.CredStateActive
			}
			// Write SQLite metadata first (validates alias/secrets/constraints), then write vault; rollback on failure.
			saved, err := d.store.UpsertCredential(cred)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			if newSecret != "" {
				if err := d.vault.Set(cred.VaultRef, newSecret); err != nil {
					if existingCred == nil {
						_ = d.store.DeleteCredential(saved.ID)
					} else if hadPrevSecret {
						_ = d.vault.Set(cred.VaultRef, prevSecret)
					}
					writeErr(w, http.StatusInternalServerError, "vault write failed: "+err.Error())
					return
				}
			}
			if existingCred == nil {
				if acct, aerr := d.store.GetAccount(saved.AccountID); aerr == nil && acct.ProviderType == api.ProviderTAMU {
					if _, _, err := d.store.EnsureCredentialBuckets(saved.ID); err != nil {
						writeStoreErr(w, err)
						return
					}
					if reloaded, gerr := d.store.GetCredential(saved.ID); gerr == nil {
						saved = reloaded
					}
				}
			}
			_ = d.store.AppendAudit(api.AuditEvent{
				Level:           "info",
				Category:        "credential",
				CredentialAlias: saved.Alias,
				ReasonCode:      "credential_saved",
				MessageRedacted: "credential saved: " + saved.Alias,
			})
			d.bus.Publish("credential", "credential saved: "+saved.Alias, saved)
			writeJSON(w, http.StatusOK, saved)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/credentials/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/control/v1/credentials/")
		if strings.HasSuffix(rest, "/test") {
			if r.Method != http.MethodPost {
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			id, err := url.PathUnescape(strings.TrimSuffix(rest, "/test"))
			if err != nil || id == "" {
				writeErr(w, http.StatusBadRequest, "missing credential id")
				return
			}
			res, err := d.gateway.TestCredential(r.Context(), id)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			if cred, gerr := d.store.GetCredential(id); gerr == nil {
				now := time.Now().UTC()
				cred.LastTestedAt = &now
				if res.OK && cred.State == api.CredStateInvalid {
					cred.State = api.CredStateActive
					cred.LastErrorCode = ""
				}
				_, _ = d.store.UpsertCredential(cred)
			}
			d.bus.Publish("credential", "credential tested: "+id, res)
			writeJSON(w, http.StatusOK, res)
			return
		}
		if r.Method != http.MethodDelete {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		id, err := url.PathUnescape(rest)
		if err != nil || id == "" {
			writeErr(w, http.StatusBadRequest, "missing credential id")
			return
		}
		var vaultRef string
		if cred, gerr := d.store.GetCredential(id); gerr == nil {
			vaultRef = cred.VaultRef
		}
		if err := d.store.DeleteCredential(id); err != nil {
			writeStoreErr(w, err)
			return
		}
		if vaultRef != "" {
			_ = d.vault.Delete(vaultRef)
		}
		d.bus.Publish("credential", "credential removed locally: "+id, map[string]string{"id": id})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	mux.HandleFunc("/control/v1/routing/policy", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			p, err := d.store.GetRoutingPolicy()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, p)
		case http.MethodPut:
			var p api.RoutingPolicy
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid policy JSON")
				return
			}
			prev, prevErr := d.store.GetRoutingPolicy()
			saved, err := d.store.UpsertRoutingPolicy(p)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			if prevErr == nil && prev.ExperimentalMultiAccountPool != saved.ExperimentalMultiAccountPool {
				if saved.ExperimentalMultiAccountPool {
					_ = d.store.AppendAudit(api.AuditEvent{
						Level:           "warn",
						Category:        "policy",
						ReasonCode:      "experimental_multi_account_pool_enabled",
						MessageRedacted: "experimental multi-account/key pooling enabled (experimental; pooling multiple individual TAMU accounts or keys may violate TAMU policies)",
					})
				} else {
					_ = d.store.AppendAudit(api.AuditEvent{
						Level:           "info",
						Category:        "policy",
						ReasonCode:      "experimental_multi_account_pool_disabled",
						MessageRedacted: "experimental multi-account/key pooling disabled; single-owner isolation restored",
					})
				}
			}
			d.bus.Publish("policy", "routing policy updated", saved)
			writeJSON(w, http.StatusOK, saved)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/routing/simulate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req api.SimulateRouteRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid simulate JSON")
			return
		}
		res, err := d.router.Simulate(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("/control/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		refresh := r.URL.Query().Get("refresh") == "true"
		models, stale := d.gateway.CachedModels()
		if refresh || len(models) == 0 {
			if fresh, err := d.gateway.RefreshModels(r.Context()); err == nil {
				models = fresh
				stale = false
			}
		}
		// Mark whether each model has a known price (user override or built-in reference rate).
		now := time.Now().UTC()
		for i := range models {
			p, _ := d.store.FindEffectivePriceForBucket(models[i].ID, models[i].BucketKey, now)
			if p == nil {
				p = accounting.LookupDefaultPrice(models[i].ID, models[i].BucketKey)
			}
			models[i].HasKnownPrice = p != nil
			models[i].Stale = stale
		}
		writeJSON(w, http.StatusOK, models)
	})

	mux.HandleFunc("/control/v1/prices", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := d.store.ListModelPrices()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			synced, _ := d.store.ListCatalogPrices()
			models, _ := d.gateway.CachedModels()
			if len(models) == 0 {
				// Match /control/v1/models: a cold cache must not make every
				// built-in reference price look missing.
				if fresh, err := d.gateway.RefreshModels(r.Context()); err == nil {
					models = fresh
				}
			}
			writeJSON(w, http.StatusOK, accounting.MergeEffectivePricesWithCatalog(list, synced, models))
		case http.MethodPut:
			var p api.ModelPrice
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid price JSON")
				return
			}
			saved, err := d.store.UpsertModelPrice(p)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			d.bus.Publish("price", "price saved for "+saved.ModelID, saved)
			writeJSON(w, http.StatusOK, saved)
		case http.MethodDelete:
			id := strings.TrimSpace(r.URL.Query().Get("id"))
			if id == "" {
				writeErr(w, http.StatusBadRequest, "price id is required")
				return
			}
			if err := d.store.DeleteModelPrice(id); err != nil {
				writeStoreErr(w, err)
				return
			}
			d.bus.Publish("price", "price override removed", map[string]string{"id": id})
			writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/prices/catalog", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		st, err := d.store.GetCatalogStatus(d.pricingCatalogURL())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("/control/v1/prices/sync", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		st, err := d.SyncPricingCatalog(r.Context())
		if err != nil {
			writeErr(w, http.StatusBadGateway, api.RedactSecrets(err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("/control/v1/snapshots", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := d.store.ListSnapshots(r.URL.Query().Get("bucket_id"))
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, list)
		case http.MethodPost:
			var snap api.BalanceSnapshot
			if err := json.NewDecoder(r.Body).Decode(&snap); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid snapshot JSON")
				return
			}
			saved, err := d.store.RecordSnapshot(snap)
			if err != nil {
				writeStoreErr(w, err)
				return
			}
			d.bus.Publish("snapshot", "balance snapshot recorded", saved)
			writeJSON(w, http.StatusOK, saved)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	})

	mux.HandleFunc("/control/v1/usage/report", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var q api.UsageQuery
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid usage query")
			return
		}
		rep, err := d.store.QueryUsage(q, time.Now().UTC())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		// Merge live active reservations ONLY into the filtered buckets already in rep.Buckets.
		if bs, err := d.router.BucketStatuses(r.Context()); err == nil {
			byID := make(map[string]api.BucketStatus, len(bs))
			for _, b := range bs {
				byID[b.Bucket.ID] = b
			}
			for i := range rep.Buckets {
				if live, ok := byID[rep.Buckets[i].Bucket.ID]; ok {
					rep.Buckets[i] = live
				}
			}
		}
		writeJSON(w, http.StatusOK, rep)
	})

	mux.HandleFunc("/control/v1/usage/export", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Query  api.UsageQuery `json:"query"`
			Format string         `json:"format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid export request")
			return
		}
		rep, err := d.store.QueryUsage(req.Query, time.Now().UTC())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		switch strings.ToLower(req.Format) {
		case "csv":
			data, err := accounting.ExportUsageCSV(rep)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		default:
			data, err := accounting.ExportUsageJSON(rep)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		}
	})

	mux.HandleFunc("/control/v1/audit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		events, err := d.store.ListAudit(limit, r.URL.Query().Get("q"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, events)
	})

	mux.HandleFunc("/control/v1/requests", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		reqs, err := d.store.ListRequests(limit)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, reqs)
	})

	mux.HandleFunc("/control/v1/doctor", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, d.runDoctor(r.Context()))
	})

	redactIntegrationStatus := func(status *api.IntegrationStatus, key string) {
		status.ID = api.RedactSecrets(status.ID, key)
		status.ConfigPath = api.RedactSecrets(status.ConfigPath, key)
		status.PluginPath = api.RedactSecrets(status.PluginPath, key)
		status.Version = api.RedactSecrets(status.Version, key)
		status.Notes = api.RedactSecrets(status.Notes, key)
		status.Limitation = api.RedactSecrets(status.Limitation, key)
	}
	redactIntegrationResult := func(res *ipc.IntegrationActionResult, key string) {
		redactIntegrationStatus(&res.Status, key)
		res.Diff = api.RedactSecrets(res.Diff, key)
		res.Message = api.RedactSecrets(res.Message, key)
		res.BackupPath = api.RedactSecrets(res.BackupPath, key)
	}

	mux.HandleFunc("/control/v1/integrations", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		list := d.integrations.List(r.Context())
		seen := d.gateway.ConfirmedClients()
		for i := range list {
			for label, ts := range seen {
				l := strings.ToLower(strings.TrimSpace(label))
				matched := l == list[i].ID || l == list[i].ID+"-tamumux"
				switch list[i].ID {
				case "claude-code":
					matched = matched || l == "claude" || l == "anthropic"
				case "roo-code":
					matched = matched || l == "kilo-code"
				case "generic":
					matched = matched || l == "openai-python" || l == "openai-node" || l == "curl"
				}
				if matched && (!list[i].ClientTrafficSeen || ts.After(*list[i].LastClientTrafficAt)) {
					list[i].ClientTrafficSeen = true
					t := ts
					list[i].LastClientTrafficAt = &t
				}
			}
		}
		for i := range list {
			redactIntegrationStatus(&list[i], "")
		}
		writeJSON(w, http.StatusOK, list)
	})

	mux.HandleFunc("/control/v1/integrations/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/control/v1/integrations/")
		parts := strings.Split(rest, "/")
		if len(parts) != 2 {
			writeErr(w, http.StatusNotFound, "unknown integration action")
			return
		}
		id, _ := url.PathUnescape(parts[0])
		id = strings.ToLower(id)
		action := parts[1]
		switch action {
		case "install":
			var req ipc.IntegrationActionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			// Claude Code also fills when only half the selection is set: an
			// explicit model still needs the full picker list, and a supplied
			// list still needs a default model.
			fillModels := req.ModelID == "" && len(req.ModelIDs) == 0
			if id == "claude-code" {
				fillModels = req.ModelID == "" || len(req.ModelIDs) == 0
			}
			if integrations.FileBacked(id) && fillModels {
				models, _ := d.gateway.CachedModels()
				if len(models) == 0 && len(req.ModelIDs) == 0 && !req.DryRun {
					rctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
					models, _ = d.gateway.RefreshModels(rctx)
					cancel()
				}
				integrations.FillModelSelection(id, &req, models)
			}
			var localKey string
			if !req.DryRun && req.SyncServiceEnv && integrations.FileBacked(id) {
				var err error
				localKey, err = d.vault.Get(localKeyVaultRef)
				if err != nil || localKey == "" {
					writeErr(w, http.StatusServiceUnavailable, "The local bearer key is unavailable from the vault.")
					return
				}
			}
			res, err := d.integrations.InstallWithLocalKey(r.Context(), id, req, localKey, d.InferencePort())
			if err != nil {
				writeErr(w, http.StatusBadRequest, api.RedactSecrets(err.Error(), localKey))
				return
			}
			if !req.DryRun && id == "opencode" && res.Status.Configured {
				if note := d.integrations.ReloadOpenCode(r.Context(), localKey != ""); note != "" {
					res.Message += " " + note
				}
			}
			redactIntegrationResult(&res, localKey)
			if !req.DryRun {
				d.bus.Publish("integration", "integration configured: "+id, res.Status)
			}
			writeJSON(w, http.StatusOK, res)
		case "remove":
			var req ipc.IntegrationActionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			res, err := d.integrations.Remove(r.Context(), id, req)
			if err != nil {
				writeErr(w, http.StatusBadRequest, api.RedactSecrets(err.Error()))
				return
			}
			if !req.DryRun && id == "opencode" && res.Changed {
				if note := d.integrations.ReloadOpenCode(r.Context(), true); note != "" {
					res.Message += " " + note
				}
			}
			redactIntegrationResult(&res, "")
			if !req.DryRun {
				d.bus.Publish("integration", "integration removed: "+id, res.Status)
			}
			writeJSON(w, http.StatusOK, res)
		case "verify":
			localKey, _ := d.vault.Get(localKeyVaultRef)
			st, err := d.integrations.Verify(r.Context(), id, integrations.VerifyOptions{
				LocalKey:      localKey,
				InferencePort: d.InferencePort(),
				ClientTraffic: d.gateway.ConfirmedClients(),
			})
			if err != nil {
				writeErr(w, http.StatusBadRequest, api.RedactSecrets(err.Error(), localKey))
				return
			}
			redactIntegrationStatus(&st, localKey)
			d.bus.Publish("integration", "integration verified: "+id, st)
			writeJSON(w, http.StatusOK, st)
		default:
			writeErr(w, http.StatusNotFound, "unknown integration action")
		}
	})

	mux.HandleFunc("/control/v1/update/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		res, err := d.updater.Check(r.Context())
		if err != nil && res.CurrentVersion == "" {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("/control/v1/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ipc.UpdateApplyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid update request")
			return
		}
		if !d.updating.CompareAndSwap(false, true) {
			writeErr(w, http.StatusConflict, "TamuMux is already updating. Wait for it to restart.")
			return
		}
		d.refreshUpdaterLifecycle()
		handoff := d.updater.HandoffPending()
		reopen := d.updater.ReopensDesktop(req.DesktopPID)
		if err := d.updater.ApplyVersion(r.Context(), req.Version, req.DesktopPID); err != nil {
			d.updating.Store(false)
			status := http.StatusBadRequest
			if errors.Is(err, updater.ErrTrustUnconfigured) || errors.Is(err, updater.ErrManagedExternally) {
				status = http.StatusPreconditionFailed
			}
			writeErr(w, status, err.Error())
			return
		}
		if handoff {
			d.bus.Publish("update", "update staged; restarting", nil)
			writeJSON(w, http.StatusOK, ipc.UpdateActionResult{OK: true, RestartPending: true, ReopenDesktop: reopen, Version: req.Version, Message: "Update verified. Installing all components and restarting the service. Reopen any other TamuMux windows after it restarts."})
			d.scheduleRestart()
			return
		}
		d.updating.Store(false)
		d.bus.Publish("update", "update applied", nil)
		writeJSON(w, http.StatusOK, ipc.UpdateActionResult{OK: true, Message: "update applied"})
	})

	mux.HandleFunc("/control/v1/update/rollback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ipc.UpdateRollbackRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid rollback request")
			return
		}
		if !d.updating.CompareAndSwap(false, true) {
			writeErr(w, http.StatusConflict, "TamuMux is already updating. Wait for it to restart.")
			return
		}
		d.refreshUpdaterLifecycle()
		handoff := d.updater.HandoffPending()
		reopen := d.updater.ReopensDesktop(req.DesktopPID)
		if err := d.updater.RollbackDesktop(r.Context(), req.ConfirmDataLoss, req.DesktopPID); err != nil {
			d.updating.Store(false)
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if handoff {
			d.bus.Publish("update", "rollback staged; restarting", nil)
			writeJSON(w, http.StatusOK, ipc.UpdateActionResult{OK: true, RestartPending: true, ReopenDesktop: reopen, Message: "Rollback staged; restarting TamuMux service to apply..."})
			d.scheduleRestart()
			return
		}
		d.updating.Store(false)
		d.bus.Publish("update", "rollback completed", nil)
		writeJSON(w, http.StatusOK, ipc.UpdateActionResult{OK: true, Message: "rollback completed"})
	})

	mux.HandleFunc("/control/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeErr(w, http.StatusInternalServerError, "streaming unsupported")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		ch, unsub := d.bus.Subscribe()
		defer unsub()
		keepalive := time.NewTicker(20 * time.Second)
		defer keepalive.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-d.shutdownCh:
				return
			case <-keepalive.C:
				_, _ = w.Write([]byte(": keepalive\n\n"))
				flusher.Flush()
			case ev, ok := <-ch:
				if !ok {
					return
				}
				raw, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
				flusher.Flush()
			}
		}
	})

	return mux
}

func (d *Daemon) runDoctor(ctx context.Context) api.DoctorReport {
	checks := []api.DoctorCheck{}
	okAll := true
	add := func(name, status, detail, res string) {
		if status == "fail" {
			okAll = false
		}
		checks = append(checks, api.DoctorCheck{Name: name, Status: status, Detail: detail, Resolution: res})
	}

	add("inference_listener", "pass", fmt.Sprintf("Listening on 127.0.0.1:%d (loopback only)", d.InferencePort()), "")
	add("control_ipc", "pass", "Authenticated user-only IPC at "+d.paths.ControlSocket, "")
	add("vault_backend", "pass", "Secret vault backend: "+d.vault.BackendName(), "")

	if d.vault.Has(localKeyVaultRef) {
		add("local_bearer_key", "pass", "Persistent local bearer key present in OS vault", "")
	} else {
		add("local_bearer_key", "fail", "Local bearer key missing from vault", "Run tamumux keys rotate-local or restart tamumuxd")
	}

	if _, err := time.LoadLocation("America/Chicago"); err == nil {
		add("timezone_data", "pass", "America/Chicago DST rules available", "")
	} else {
		add("timezone_data", "fail", "America/Chicago timezone missing", "Rebuild with embedded time/tzdata")
	}

	creds, err := d.store.ListCredentials()
	if err != nil {
		add("database", "fail", "Database query error: "+err.Error(), "Check permissions on "+d.paths.DatabaseFile)
	} else {
		add("database", "pass", fmt.Sprintf("SQLite WAL healthy (%d credentials configured)", len(creds)), "")
		activeWithSecret := 0
		for _, c := range creds {
			if c.Enabled && c.HasSecret && c.State == api.CredStateActive {
				activeWithSecret++
			}
		}
		if activeWithSecret == 0 {
			add("upstream_credentials", "warn", "No active upstream credentials configured yet", "Add an account and API key via GUI, TUI, or `tamumux keys add`")
		} else {
			add("upstream_credentials", "pass", fmt.Sprintf("%d active credential(s) ready", activeWithSecret), "")
		}
	}

	updRes, _ := d.updater.Check(ctx)
	if updRes.TrustConfigured {
		add("update_trust", "pass", "Signed release public key pinned", "")
	} else {
		add("update_trust", "warn", "Update signing public key not configured (development build)", "Official signed releases pin an Ed25519 public key at build time")
	}

	return api.DoctorReport{OK: okAll, CheckedAt: time.Now().UTC(), Checks: checks}
}

func (d *Daemon) handleGroups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		groups, _, _ := d.buildGroupSummaries(r.Context())
		if groups == nil {
			groups = []api.PoolGroupSummary{}
		}
		writeJSON(w, http.StatusOK, groups)
	case http.MethodPost:
		var o api.Owner
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid group JSON")
			return
		}
		if o.Kind == "" {
			o.Kind = api.OwnerIndividual
		}
		saved, err := d.store.UpsertOwner(o)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		if _, err := ensureGroupLocalKey(d.vault, saved); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not provision group local key")
			return
		}
		if err := d.ensureOwnerTAMUBuckets(saved.ID); err != nil {
			writeStoreErr(w, err)
			return
		}
		if err := d.ensureOwnerTAMUAccount(saved); err != nil {
			writeStoreErr(w, err)
			return
		}
		d.bus.Publish("owner", "group saved: "+saved.Name, saved)
		summary, ok := d.groupSummaryByID(r.Context(), saved.ID)
		if !ok {
			writeErr(w, http.StatusInternalServerError, "group summary unavailable")
			return
		}
		writeJSON(w, http.StatusOK, summary)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (d *Daemon) handleGroupSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/control/v1/groups/")
	if rest == "" {
		writeErr(w, http.StatusNotFound, "missing group id")
		return
	}
	parts := strings.Split(rest, "/")
	id, err := url.PathUnescape(parts[0])
	if err != nil || id == "" {
		writeErr(w, http.StatusBadRequest, "missing group id")
		return
	}
	action := ""
	if len(parts) > 1 {
		action = strings.Join(parts[1:], "/")
	}
	switch {
	case action == "" && r.Method == http.MethodDelete:
		d.deleteGroup(w, id)
	case action == "local-key/reveal" && r.Method == http.MethodPost:
		d.revealGroupLocalKey(w, r, id)
	case action == "local-key/rotate" && r.Method == http.MethodPost:
		d.rotateGroupLocalKey(w, r, id)
	case action == "active-key" && r.Method == http.MethodPut:
		d.setGroupActiveKey(w, r, id)
	case action == "keys" && r.Method == http.MethodPost:
		d.addGroupKey(w, r, id)
	case action == "limits" && r.Method == http.MethodPut:
		d.updateGroupLimits(w, r, id)
	default:
		if action == "" || action == "local-key/reveal" || action == "local-key/rotate" || action == "active-key" || action == "keys" || action == "limits" {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeErr(w, http.StatusNotFound, "unknown group action")
	}
}

func (d *Daemon) deleteGroup(w http.ResponseWriter, id string) {
	owner, err := d.store.GetOwner(id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	accountIDs := map[string]bool{}
	if accounts, lerr := d.store.ListAccounts(); lerr == nil {
		for _, acc := range accounts {
			if acc.OwnerID == id {
				accountIDs[acc.ID] = true
			}
		}
	}
	var vaultRefs []string
	if creds, lerr := d.store.ListCredentials(); lerr == nil {
		for _, c := range creds {
			if accountIDs[c.AccountID] && c.VaultRef != "" {
				vaultRefs = append(vaultRefs, c.VaultRef)
			}
		}
	}
	if err := d.store.DeleteOwner(id); err != nil {
		writeStoreErr(w, err)
		return
	}
	if ref := groupLocalKeyRef(owner); ref != "" && ref != localKeyVaultRef {
		_ = d.vault.Delete(ref)
	}
	for _, ref := range vaultRefs {
		_ = d.vault.Delete(ref)
	}
	d.bus.Publish("owner", "group removed: "+id, map[string]string{"id": id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func decodeConfirm(w http.ResponseWriter, r *http.Request, action string) bool {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Confirm {
		writeErr(w, http.StatusBadRequest, "explicit confirmation required to "+action)
		return false
	}
	return true
}

func (d *Daemon) revealGroupLocalKey(w http.ResponseWriter, r *http.Request, id string) {
	if !decodeConfirm(w, r, "reveal local key") {
		return
	}
	owner, err := d.store.GetOwner(id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	key, err := ensureGroupLocalKey(d.vault, owner)
	if err != nil || key == "" {
		writeErr(w, http.StatusInternalServerError, "local key unavailable in vault")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"local_key": key})
}

func (d *Daemon) rotateGroupLocalKey(w http.ResponseWriter, r *http.Request, id string) {
	if !decodeConfirm(w, r, "rotate local key") {
		return
	}
	owner, err := d.store.GetOwner(id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	key, err := vault.GenerateLocalBearerKey()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := d.vault.Set(groupLocalKeyRef(owner), key); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = d.store.AppendAudit(api.AuditEvent{
		Level:           "warn",
		Category:        "security",
		ReasonCode:      "group_local_key_rotated",
		MessageRedacted: "local API key rotated for group " + owner.Name + "; update connected IDE clients",
	})
	d.bus.Publish("status", "group local key rotated", map[string]string{"id": id})
	writeJSON(w, http.StatusOK, map[string]string{"local_key": key})
}

func (d *Daemon) setGroupActiveKey(w http.ResponseWriter, r *http.Request, id string) {
	var req struct {
		CredentialID string `json:"credential_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid active key JSON")
		return
	}
	if err := d.store.SetOwnerActiveCredential(id, req.CredentialID); err != nil {
		writeStoreErr(w, err)
		return
	}
	d.bus.Publish("owner", "group active key updated: "+id, map[string]string{"id": id, "credential_id": req.CredentialID})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (d *Daemon) addGroupKey(w http.ResponseWriter, r *http.Request, id string) {
	var req ipc.AddGroupKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid group key JSON")
		return
	}
	req.Secret = strings.TrimSpace(req.Secret)
	if req.Secret == "" {
		writeErr(w, http.StatusBadRequest, "secret is required")
		return
	}
	req.Alias = strings.TrimSpace(req.Alias)
	if req.Alias == "" {
		req.Alias = "tamu-primary"
	}
	owner, err := d.store.GetOwner(id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	acct, err := d.findOrCreateGroupTAMUAccount(owner)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	existingOwnerCreds := 0
	accounts, _ := d.store.ListAccounts()
	accountIDs := map[string]bool{}
	for _, a := range accounts {
		if a.OwnerID == id {
			accountIDs[a.ID] = true
		}
	}
	if creds, lerr := d.store.ListCredentials(); lerr == nil {
		for _, c := range creds {
			if accountIDs[c.AccountID] {
				existingOwnerCreds++
			}
		}
	}
	credID := newCredentialID()
	cred := api.Credential{
		ID:        credID,
		AccountID: acct.ID,
		Alias:     req.Alias,
		VaultRef:  "cred_" + credID,
		HasSecret: true,
		Priority:  existingOwnerCreds + 1,
		Enabled:   true,
		State:     api.CredStateActive,
	}
	saved, err := d.store.UpsertCredential(cred)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if err := d.vault.Set(saved.VaultRef, req.Secret); err != nil {
		_ = d.store.DeleteCredential(saved.ID)
		writeErr(w, http.StatusInternalServerError, "vault write failed: "+err.Error())
		return
	}
	comm, host, err := d.store.EnsureCredentialBuckets(saved.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if reloaded, gerr := d.store.GetCredential(saved.ID); gerr == nil {
		saved = reloaded
	}
	result := ipc.AddGroupKeyResult{Credential: saved, Commercial: comm, Hosted: host}
	if req.TestAfter {
		res, terr := d.gateway.TestCredential(r.Context(), saved.ID)
		if terr != nil {
			writeStoreErr(w, terr)
			return
		}
		now := time.Now().UTC()
		saved.LastTestedAt = &now
		if res.OK && saved.State == api.CredStateInvalid {
			saved.State = api.CredStateActive
			saved.LastErrorCode = ""
		}
		if updated, uerr := d.store.UpsertCredential(saved); uerr == nil {
			saved = updated
			result.Credential = saved
		}
		result.Test = &res
	}
	_ = d.store.AppendAudit(api.AuditEvent{
		Level:           "info",
		Category:        "credential",
		CredentialAlias: saved.Alias,
		ReasonCode:      "group_key_added",
		MessageRedacted: "group key saved: " + saved.Alias,
	})
	d.bus.Publish("credential", "credential saved: "+saved.Alias, saved)
	writeJSON(w, http.StatusOK, result)
}

func (d *Daemon) updateGroupLimits(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := d.store.GetOwner(id); err != nil {
		writeStoreErr(w, err)
		return
	}
	var req ipc.GroupLimitsUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid group limits JSON")
		return
	}
	buckets, err := d.store.ListBuckets()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, b := range buckets {
		if b.OwnerID != id {
			continue
		}
		switch b.BucketKey {
		case api.BucketCommercialCloud, api.BucketTAMUSHosted:
		default:
			continue
		}
		changed := false
		if b.BucketKey == api.BucketCommercialCloud && req.CommercialDailyLimitMicroUSD != nil {
			b.DailyLimitMicroUSD = *req.CommercialDailyLimitMicroUSD
			changed = true
		}
		if b.BucketKey == api.BucketTAMUSHosted && req.HostedDailyLimitMicroUSD != nil {
			b.DailyLimitMicroUSD = *req.HostedDailyLimitMicroUSD
			changed = true
		}
		if req.WarnThresholdPct != nil {
			b.WarnThresholdPct = *req.WarnThresholdPct
			changed = true
		}
		if req.HardCapEnabled != nil {
			b.HardCapEnabled = *req.HardCapEnabled
			changed = true
		}
		if !changed {
			continue
		}
		saved, uerr := d.store.UpsertBucket(b)
		if uerr != nil {
			writeStoreErr(w, uerr)
			return
		}
		d.bus.Publish("bucket", "budget updated: "+saved.Name, saved)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (d *Daemon) ensureOwnerTAMUBuckets(ownerID string) error {
	existing, err := d.store.ListBuckets()
	if err != nil {
		return err
	}
	hasKey := map[api.BucketKey]bool{}
	any := false
	for _, b := range existing {
		if b.OwnerID == ownerID && b.ProviderType == api.ProviderTAMU {
			any = true
			hasKey[b.BucketKey] = true
		}
	}
	if any {
		for _, b := range store.DefaultTAMUBuckets(ownerID) {
			if b.BucketKey == api.BucketCommercialCloud || b.BucketKey == api.BucketTAMUSHosted {
				if !hasKey[b.BucketKey] {
					if _, err := d.store.UpsertBucket(b); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	for _, b := range store.DefaultTAMUBuckets(ownerID) {
		if _, err := d.store.UpsertBucket(b); err != nil {
			return err
		}
	}
	return nil
}

func (d *Daemon) ownerCommercialBucketID(ownerID string) (string, error) {
	buckets, err := d.store.ListBuckets()
	if err != nil {
		return "", err
	}
	for _, b := range buckets {
		if b.OwnerID == ownerID && b.ProviderType == api.ProviderTAMU && b.BucketKey == api.BucketCommercialCloud {
			return b.ID, nil
		}
	}
	return "", fmt.Errorf("%w: commercial bucket for owner %s", store.ErrNotFound, ownerID)
}

func (d *Daemon) ensureOwnerTAMUAccount(owner api.Owner) error {
	accounts, err := d.store.ListAccounts()
	if err != nil {
		return err
	}
	for _, acc := range accounts {
		if acc.OwnerID == owner.ID {
			return nil
		}
	}
	if err := d.ensureOwnerTAMUBuckets(owner.ID); err != nil {
		return err
	}
	bucketID, err := d.ownerCommercialBucketID(owner.ID)
	if err != nil {
		return err
	}
	_, err = d.store.UpsertAccount(api.Account{
		OwnerID:           owner.ID,
		BudgetBucketID:    bucketID,
		ProviderType:      api.ProviderTAMU,
		Name:              owner.Name,
		BaseURL:           "https://chat-api.tamu.ai",
		UpstreamPrefix:    "/openai",
		Enabled:           true,
		Priority:          1,
		Weight:            1,
		MaxConcurrency:    4,
		SupportsResponses: true,
		SupportsTools:     true,
		SupportsStreaming: true,
		FallbackEligible:  true,
	})
	return err
}

func (d *Daemon) findOrCreateGroupTAMUAccount(owner api.Owner) (api.Account, error) {
	accounts, err := d.store.ListAccounts()
	if err != nil {
		return api.Account{}, err
	}
	buckets, err := d.store.ListBuckets()
	if err != nil {
		return api.Account{}, err
	}
	bucketByID := make(map[string]api.BudgetBucket, len(buckets))
	for _, b := range buckets {
		bucketByID[b.ID] = b
	}
	var commercialMatch, enabledMatch, anyTamu *api.Account
	for i := range accounts {
		acc := accounts[i]
		if acc.OwnerID != owner.ID || acc.ProviderType != api.ProviderTAMU {
			continue
		}
		copy := acc
		if anyTamu == nil {
			anyTamu = &copy
		}
		if acc.Enabled && enabledMatch == nil {
			enabledMatch = &copy
		}
		if b, ok := bucketByID[acc.BudgetBucketID]; ok && b.BucketKey == api.BucketCommercialCloud {
			if commercialMatch == nil || (acc.Enabled && !commercialMatch.Enabled) {
				commercialMatch = &copy
			}
		}
	}
	switch {
	case commercialMatch != nil:
		return *commercialMatch, nil
	case enabledMatch != nil:
		return *enabledMatch, nil
	case anyTamu != nil:
		return *anyTamu, nil
	}
	if err := d.ensureOwnerTAMUBuckets(owner.ID); err != nil {
		return api.Account{}, err
	}
	bucketID, err := d.ownerCommercialBucketID(owner.ID)
	if err != nil {
		return api.Account{}, err
	}
	return d.store.UpsertAccount(api.Account{
		OwnerID:           owner.ID,
		BudgetBucketID:    bucketID,
		ProviderType:      api.ProviderTAMU,
		Name:              owner.Name,
		BaseURL:           "https://chat-api.tamu.ai",
		UpstreamPrefix:    "/openai",
		Enabled:           true,
		Priority:          1,
		Weight:            1,
		MaxConcurrency:    4,
		SupportsResponses: true,
		SupportsTools:     true,
		SupportsStreaming: true,
		FallbackEligible:  true,
	})
}

func (d *Daemon) groupSummaryByID(ctx context.Context, id string) (api.PoolGroupSummary, bool) {
	groups, _, _ := d.buildGroupSummaries(ctx)
	for _, g := range groups {
		if g.Owner.ID == id {
			return g, true
		}
	}
	return api.PoolGroupSummary{}, false
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": api.RedactSecrets(msg)})
}

func writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrIsolation), errors.Is(err, store.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}
