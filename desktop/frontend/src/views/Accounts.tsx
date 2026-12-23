import { useMemo, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { bucketLabel, formatDateTime, matchesQuery, relativeTime } from "../lib/format";
import type { Account, BucketStatus, Credential, Owner, RoutingPolicy, ServiceStatus } from "../lib/types";
import type { Destination, ViewId } from "../App";
import { Badge, ConfirmDialog, Empty, healthTone, Icon } from "../ui";

const PRESET_BOTH = "__new_tamu_both__";
const PRESET_NEW_POOLED_OWNER = "__new_tamu_pooled_owner__";
const PRESET_COMMERCIAL = "__new_tamu_commercial__";
const PRESET_HOSTED = "__new_tamu_hosted__";

const emptyAccount = (ownerId: string, bucketId: string): Account => ({
  id: "",
  owner_id: ownerId,
  budget_bucket_id: bucketId,
  provider_type: "tamu",
  name: "",
  base_url: "https://chat-api.tamu.ai",
  upstream_prefix: "/openai",
  enabled: true,
  priority: 1,
  weight: 1,
  max_concurrency: 4,
  allowed_models: [],
  supports_responses: true,
  supports_tools: true,
  supports_streaming: true,
  fallback_eligible: false,
});

export function AccountsView({
  bridge,
  status,
  policy,
  quickAdd,
  onCopyKey,
  onNavigate: _onNavigate,
  owners,
  buckets,
  accounts,
  credentials,
  query,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  quickAdd?: boolean;
  onCopyKey: () => void;
  onNavigate?: (id: ViewId, target?: Destination) => void;
  status: ServiceStatus | null;
  policy: RoutingPolicy | null;
  owners: Owner[];
  buckets: BucketStatus[];
  accounts: Account[];
  credentials: Credential[];
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [editing, setEditing] = useState<Account | null>(null);
  const [inlineKeyAlias, setInlineKeyAlias] = useState("");
  const [inlineKeySecret, setInlineKeySecret] = useState("");
  const [secretFor, setSecretFor] = useState<{ accountId: string; cred?: Credential } | null>(null);
  const [secret, setSecret] = useState("");
  const [alias, setAlias] = useState("");
  const activeOwner = owners.find((o) => o.id === status?.active_owner_id) ?? owners[0];
  const activeOwnerBuckets = activeOwner
    ? buckets.filter((b) => b.bucket.owner_id === activeOwner.id).map((b) => b.bucket)
    : [];
  const commercialBucket = activeOwnerBuckets.find((b) => b.bucket_key === "commercial_cloud");
  const hostedBucket = activeOwnerBuckets.find((b) => b.bucket_key === "tamus_hosted");
  const hasBothTamuBuckets = Boolean(commercialBucket && hostedBucket);
  const existingCommercial = activeOwner && commercialBucket
    ? accounts.find((a) => a.owner_id === activeOwner.id && a.budget_bucket_id === commercialBucket.id && a.provider_type === "tamu")
    : undefined;
  const existingHosted = activeOwner && hostedBucket
    ? accounts.find((a) => a.owner_id === activeOwner.id && a.budget_bucket_id === hostedBucket.id && a.provider_type === "tamu")
    : undefined;
  const defaultQuickTarget = accounts.length === 0 || hasBothTamuBuckets ? PRESET_BOTH : (accounts[0]?.id ?? PRESET_COMMERCIAL);

  const [quickOpen, setQuickOpen] = useState(!!quickAdd);
  const [quickTarget, setQuickTarget] = useState(defaultQuickTarget);
  const [quickAlias, setQuickAlias] = useState(credentials.length ? `key-${credentials.length + 1}` : "tamu-primary");
  const [quickSecret, setQuickSecret] = useState("");
  const [quickName, setQuickName] = useState("");
  const [quickOwnerName, setQuickOwnerName] = useState("");
  const [quickTestAfter, setQuickTestAfter] = useState(true);
  const [confirmLocalRotate, setConfirmLocalRotate] = useState(false);
  const [confirmPoolEnable, setConfirmPoolEnable] = useState(false);
  const [remove, setRemove] = useState<{ kind: "account" | "credential"; id: string; name: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const poolingEnabled = Boolean(policy?.experimental_multi_account_pool);
  const nextPoolIndex = owners.filter((o) => o.kind === "individual").length + 1;

  const grouped = useMemo(() => {
    return owners
      .map((owner) => {
        const ownerBuckets = buckets.filter((b) => b.bucket.owner_id === owner.id);
        return {
          owner,
          buckets: ownerBuckets.map((bs) => ({
            bucket: bs.bucket,
            accounts: accounts
              .filter((a) => a.owner_id === owner.id && a.budget_bucket_id === bs.bucket.id)
              .filter((a) => matchesQuery(query, a.name, a.base_url, owner.name, bs.bucket.name, ...credentials.filter((c) => c.account_id === a.id).map((c) => c.alias)))
              .sort((a, b) => a.priority - b.priority),
          })),
        };
      })
      .filter((g) => g.buckets.some((b) => b.accounts.length) || matchesQuery(query, g.owner.name));
  }, [owners, buckets, accounts, credentials, query]);

  const run = async (fn: () => Promise<void>, ok?: string) => {
    setBusy(true);
    try {
      await fn();
      if (ok) onToast("success", ok);
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const saveAccount = () => {
    if (!editing) return;
    const isNew = !editing.id;
    const trimmedSecret = inlineKeySecret.trim();
    const trimmedAlias = inlineKeyAlias.trim() || "tamu-primary";
    void run(async () => {
      const saved = await bridge.UpsertAccount(editing);
      if (isNew && trimmedSecret) {
        await bridge.UpsertCredential({
          account_id: saved.id,
          alias: trimmedAlias,
          secret: trimmedSecret,
          priority: 1,
          enabled: true,
        });
      }
      setEditing(null);
      setInlineKeyAlias("");
      setInlineKeySecret("");
    }, isNew && trimmedSecret ? "Account and key saved" : "Account saved");
  };

  const openQuickAdd = () => {
    setQuickTarget(defaultQuickTarget);
    setQuickAlias(credentials.length === 0 ? "tamu-primary" : `key-${credentials.length + 1}`);
    setQuickSecret("");
    setQuickName("");
    setQuickOwnerName("");
    setQuickTestAfter(true);
    setQuickOpen(true);
  };

  const setMultiAccountPool = (enabled: boolean) => {
    if (!policy) return;
    void run(async () => {
      await bridge.UpdateRoutingPolicy({ ...policy, experimental_multi_account_pool: enabled });
      onToast(
        enabled ? "warning" : "success",
        enabled ? "Experimental Multi-Account Pooling enabled" : "Experimental Multi-Account Pooling disabled",
      );
    });
  };

  const saveQuickKey = () => {
    const trimmedSecret = quickSecret.trim();
    if (!trimmedSecret) {
      onToast("error", "Enter an API key to save in the OS vault.");
      return;
    }
    const trimmedAlias = quickAlias.trim() || "tamu-primary";
    const owner = owners.find((o) => o.id === status?.active_owner_id) ?? owners[0];
    if (!owner && quickTarget !== PRESET_NEW_POOLED_OWNER) {
      onToast("error", "Create an owner before adding an API key.");
      return;
    }
    void run(async () => {
      const targetAccountIds: string[] = [];

      if (quickTarget === PRESET_NEW_POOLED_OWNER) {
        const ownerName = quickOwnerName.trim() || `Account ${nextPoolIndex}`;
        const createdOwner = await bridge.CreateOwner({
          id: "",
          name: ownerName,
          kind: "individual",
        });
        const refreshedBuckets = await bridge.ListBuckets();
        const newOwnerBuckets = (refreshedBuckets ?? [])
          .filter((b) => b.bucket.owner_id === createdOwner.id)
          .map((b) => b.bucket);
        const commercialBkt = newOwnerBuckets.find((b) => b.bucket_key === "commercial_cloud");
        const hostedBkt = newOwnerBuckets.find((b) => b.bucket_key === "tamus_hosted");
        if (!commercialBkt || !hostedBkt) {
          throw new Error("New pooled owner needs both Commercial Cloud and TAMUS Hosted budget buckets.");
        }
        const createdCommercial = await bridge.UpsertAccount({
          ...emptyAccount(createdOwner.id, commercialBkt.id),
          name: `TAMU Commercial (${ownerName})`,
        });
        const createdHosted = await bridge.UpsertAccount({
          ...emptyAccount(createdOwner.id, hostedBkt.id),
          name: `TAMU Hosted (${ownerName})`,
          supports_responses: false,
          fallback_eligible: true,
        });
        targetAccountIds.push(createdCommercial.id, createdHosted.id);
      } else if (quickTarget === PRESET_BOTH) {
        const ownerBuckets = buckets.filter((b) => b.bucket.owner_id === owner!.id).map((b) => b.bucket);
        const commercialBkt = ownerBuckets.find((b) => b.bucket_key === "commercial_cloud");
        const hostedBkt = ownerBuckets.find((b) => b.bucket_key === "tamus_hosted");
        if (!commercialBkt || !hostedBkt) {
          throw new Error("This owner needs both Commercial Cloud and TAMUS Hosted budget buckets.");
        }
        const specs = [
          { bucket: commercialBkt, name: "TAMU Commercial" },
          { bucket: hostedBkt, name: "TAMU Hosted" },
        ];
        for (const spec of specs) {
          const existing = accounts.find(
            (a) => a.owner_id === owner!.id && a.budget_bucket_id === spec.bucket.id && a.provider_type === "tamu",
          );
          if (existing) {
            targetAccountIds.push(existing.id);
          } else {
            const created = await bridge.UpsertAccount({
              ...emptyAccount(owner!.id, spec.bucket.id),
              name: spec.name,
            });
            targetAccountIds.push(created.id);
          }
        }
      } else if (quickTarget === PRESET_COMMERCIAL || quickTarget === PRESET_HOSTED) {
        const ownerBuckets = buckets.filter((b) => b.bucket.owner_id === owner!.id).map((b) => b.bucket);
        const commercial = quickTarget === PRESET_COMMERCIAL;
        const bucket = ownerBuckets.find((b) => b.bucket_key === (commercial ? "commercial_cloud" : "tamus_hosted"));
        if (!bucket) throw new Error("This owner has no matching TAMU budget bucket.");
        const created = await bridge.UpsertAccount({
          ...emptyAccount(owner!.id, bucket.id),
          name: quickName.trim() || (commercial ? "TAMU Commercial" : "TAMU Hosted"),
        });
        targetAccountIds.push(created.id);
      } else {
        targetAccountIds.push(quickTarget);
      }

      const savedCreds: Credential[] = [];
      for (const accountId of targetAccountIds) {
        const savedCred = await bridge.UpsertCredential({
          account_id: accountId,
          alias: trimmedAlias,
          secret: trimmedSecret,
          priority: credentials.filter((c) => c.account_id === accountId).length + 1,
          enabled: true,
        });
        savedCreds.push(savedCred);
      }

      setQuickSecret("");
      setQuickOwnerName("");
      setQuickOpen(false);

      const both = savedCreds.length > 1;
      if (quickTestAfter) {
        const results = [];
        for (const cred of savedCreds) {
          results.push(await bridge.TestCredential(cred.id));
        }
        const failed = results.find((r) => !r.ok);
        if (!failed) {
          const mods = await bridge.ListModels(true).catch(() => []);
          const first = results[0];
          onToast(
            "success",
            both
              ? `Key ${trimmedAlias} saved to Commercial Cloud & TAMUS Hosted and verified (${mods.length || first.models_count} models, ${first.latency_ms} ms)`
              : `Key ${savedCreds[0].alias} saved & verified (${mods.length || first.models_count} models, ${first.latency_ms} ms)`,
          );
        } else {
          onToast(
            "warning",
            both
              ? `Key ${trimmedAlias} saved to both TAMU buckets, but test failed: ${failed.error || `HTTP ${failed.http_status}`}`
              : `Key ${savedCreds[0].alias} saved, but test failed: ${failed.error || `HTTP ${failed.http_status}`}`,
          );
        }
      } else {
        onToast(
          "success",
          both
            ? `Key ${trimmedAlias} saved to Commercial Cloud & TAMUS Hosted in OS vault`
            : `Key ${savedCreds[0].alias} saved in OS vault`,
        );
      }
    });
  };

  const testAllKeys = () => {
    const enabledKeys = credentials.filter((c) => c.enabled && c.has_secret);
    if (enabledKeys.length === 0) {
      onToast("info", "No enabled keys with secrets to test.");
      return;
    }
    void run(async () => {
      let passed = 0;
      let failed = 0;
      for (const c of enabledKeys) {
        const res = await bridge.TestCredential(c.id);
        if (res.ok) passed++;
        else failed++;
      }
      onToast(failed === 0 ? "success" : "warning", `Tested ${enabledKeys.length} key(s): ${passed} passed, ${failed} failed`);
    });
  };

  const saveSecret = () => {
    if (!secretFor) return;
    void run(async () => {
      await bridge.UpsertCredential({
        id: secretFor.cred?.id,
        account_id: secretFor.accountId,
        alias: alias || secretFor.cred?.alias || "key",
        secret: secret || undefined,
        priority: secretFor.cred?.priority ?? 1,
        enabled: secretFor.cred?.enabled ?? true,
      });
      setSecret("");
      setAlias("");
      setSecretFor(null);
    }, secretFor.cred ? "Key updated" : "Key added");
  };

  const reorder = (cred: Credential, dir: -1 | 1) => {
    const siblings = credentials.filter((c) => c.account_id === cred.account_id).sort((a, b) => a.priority - b.priority);
    const idx = siblings.findIndex((c) => c.id === cred.id);
    const swap = siblings[idx + dir];
    if (!swap) return;
    void run(async () => {
      await bridge.UpsertCredential({ id: cred.id, account_id: cred.account_id, alias: cred.alias, priority: swap.priority, enabled: cred.enabled });
      await bridge.UpsertCredential({ id: swap.id, account_id: swap.account_id, alias: swap.alias, priority: cred.priority, enabled: swap.enabled });
    }, "Key order updated");
  };

  return (
    <div className="stack">
      {poolingEnabled ? (
        <div className="banner warn" role="status" data-testid="experimental-pool-banner">
          <div className="stack" style={{ gap: 6 }}>
            <div>
              <strong>Experimental Multi-Account Pooling is enabled.</strong> TamuMux will simultaneously load-balance and swap across all enabled
              accounts, buckets, and keys in the pool (including across multiple owners) if one hits a rate limit or daily quota.
            </div>
            <div>
              Pooling API keys across multiple Texas A&amp;M accounts is an experimental feature and may violate Texas A&amp;M University AI
              acceptable-use policies. You are solely responsible for complying with institutional policies.
            </div>
          </div>
          <button type="button" disabled={busy} onClick={() => setMultiAccountPool(false)}>
            Disable pooling
          </button>
        </div>
      ) : null}
      <div className="banner info" role="note">
        <div className="stack" style={{ gap: 6 }}>
          {!poolingEnabled ? (
            <div>
              Single-owner isolation is active by default: TamuMux isolates TAMU profiles by owner and never pools another person&apos;s keys or daily
              budget unless Experimental Multi-Account Pooling is enabled.
            </div>
          ) : null}
          <div>
            One TAMU API key grants access to both <strong>Commercial Cloud</strong> ($20/day) and <strong>TAMUS Hosted</strong> ($100/day) models.
            TamuMux creates one account per bucket using the same key so it can track and enforce the two daily budgets separately.
          </div>
        </div>
        {!poolingEnabled && policy ? (
          <button type="button" disabled={busy} onClick={() => setConfirmPoolEnable(true)}>
            Enable Experimental Pooling…
          </button>
        ) : null}
      </div>
      <div className="row">
        <button type="button" className="primary" onClick={openQuickAdd}>
          <Icon name="plus" size={15} />Add API Key
        </button>
        <button
          type="button"
          onClick={() => {
            const owner = owners.find((o) => o.id === status?.active_owner_id) ?? owners[0];
            const bucket = buckets.find((b) => b.bucket.owner_id === owner?.id)?.bucket;
            if (!owner || !bucket) {
              onToast("error", "Create an owner and budget bucket before adding an account.");
              return;
            }
            setInlineKeyAlias("");
            setInlineKeySecret("");
            setEditing(emptyAccount(owner.id, bucket.id));
          }}
        >
          Add account
        </button>
        <button type="button" disabled={busy || credentials.length === 0} onClick={testAllKeys}>
          Test all keys
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={() =>
            run(async () => {
              const mods = await bridge.ListModels(true);
              onToast("success", `Refreshed ${mods.length} model(s)`);
            })
          }
        >
          Refresh models
        </button>
      </div>

      {grouped.length === 0 ? <Empty>No accounts match this search.</Empty> : null}

      {grouped.map(({ owner, buckets: ownerBuckets }) => (
        <section key={owner.id} className="owner">
          <div className="row">
            <h3>{owner.name}</h3>
            <Badge>{owner.kind === "org_pool" ? "Org pool" : "Individual"}</Badge>
            {owner.institutional_approval_ref ? <Badge tone="info">{owner.institutional_approval_ref}</Badge> : null}
          </div>
          {ownerBuckets.map(({ bucket, accounts: accts }) => (
            <div key={bucket.id} className="stack owner-group">
              <h4>
                {bucket.name || bucketLabel(bucket.bucket_key)}
              </h4>
              {accts.length === 0 ? (
                <p className="muted">
                  {bucket.bucket_key === "commercial_cloud" || bucket.bucket_key === "tamus_hosted"
                    ? "No account configured for this budget yet. One TAMU API key covers both Commercial Cloud and TAMUS Hosted — use Add API Key to set up both budgets with the same key."
                    : "No accounts in this budget."}
                </p>
              ) : null}
              {accts.map((acct) => {
                const keys = credentials.filter((c) => c.account_id === acct.id).sort((a, b) => a.priority - b.priority);
                return (
                  <article key={acct.id} className="card keys">
                    <div className="row">
                      <strong>{acct.name}</strong>
                      <Badge tone={acct.enabled ? "ok" : "default"}>{acct.enabled ? "enabled" : "paused"}</Badge>
                      <span className="muted">
                        priority {acct.priority} · weight {acct.weight} · concurrency {acct.max_concurrency}
                      </span>
                      <span className="spacer" />
                      <button type="button" onClick={() => setEditing({ ...acct })}>
                        Rename / edit
                      </button>
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => run(() => bridge.UpsertAccount({ ...acct, enabled: !acct.enabled }).then(() => undefined), acct.enabled ? "Account paused" : "Account enabled")}
                      >
                        {acct.enabled ? "Pause" : "Enable"}
                      </button>
                      <button type="button" onClick={() => { setSecretFor({ accountId: acct.id }); setAlias(""); setSecret(""); }}>
                        Add key
                      </button>
                      <button type="button" className="danger" onClick={() => setRemove({ kind: "account", id: acct.id, name: acct.name })}>
                        Remove
                      </button>
                    </div>
                    <p className="muted">
                      {acct.provider_type} · {acct.base_url}
                      {acct.allowed_models?.length ? ` · allowlist ${acct.allowed_models.join(", ")}` : " · discovered models in this budget"}
                    </p>
                    {keys.length === 0 ? <Empty>No keys on this account.</Empty> : null}
                    <div className="table-wrap">
                      <table>
                        <thead>
                          <tr>
                            <th>Alias</th>
                            <th>Health</th>
                            <th>Last used</th>
                            <th>Last tested</th>
                            <th>Secret</th>
                            <th>Actions</th>
                          </tr>
                        </thead>
                        <tbody>
                          {keys.map((c) => (
                            <tr key={c.id}>
                              <td>
                                <div>{c.alias}</div>
                                <div className="muted" style={{ fontSize: 12 }}>
                                  {c.id}
                                </div>
                              </td>
                              <td>
                                <div className="row">
                                  <Badge tone={healthTone(c.state)}>{c.state}</Badge>
                                  {c.last_error_code ? <Badge tone="warn">{c.last_error_code}</Badge> : null}
                                </div>
                              </td>
                              <td>{c.last_used_at ? `${relativeTime(c.last_used_at)} (${formatDateTime(c.last_used_at)})` : "never"}</td>
                              <td>{c.last_tested_at ? formatDateTime(c.last_tested_at) : "never"}</td>
                              <td className="secret-mask">{c.has_secret ? "•••••••• saved in OS vault" : "no secret"}</td>
                              <td>
                                <div className="row">
                                  <button type="button" disabled={busy} onClick={() => run(async () => { const r = await bridge.TestCredential(c.id); onToast(r.ok ? "success" : "error", r.ok ? `Key ${c.alias} ok (${r.latency_ms} ms)` : r.error || "test failed"); })}>
                                    Test
                                  </button>
                                  <button type="button" onClick={() => { setSecretFor({ accountId: acct.id, cred: c }); setAlias(c.alias); setSecret(""); }}>
                                    Replace
                                  </button>
                                  <button
                                    type="button"
                                    disabled={busy}
                                    onClick={() =>
                                      run(
                                        () => bridge.UpsertCredential({ id: c.id, account_id: c.account_id, alias: c.alias, priority: c.priority, enabled: !c.enabled }).then(() => undefined),
                                        c.enabled ? "Key paused" : "Key enabled",
                                      )
                                    }
                                  >
                                    {c.enabled ? "Pause" : "Enable"}
                                  </button>
                                  <button type="button" disabled={busy} onClick={() => reorder(c, -1)}>
                                    Up
                                  </button>
                                  <button type="button" disabled={busy} onClick={() => reorder(c, 1)}>
                                    Down
                                  </button>
                                  <button type="button" className="danger" onClick={() => setRemove({ kind: "credential", id: c.id, name: c.alias })}>
                                    Remove
                                  </button>
                                </div>
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </article>
                );
              })}
            </div>
          ))}
        </section>
      ))}

      <section className="card" data-testid="local-gateway-key">
        <h3>Local Gateway Key</h3>
        <p className="muted">
          Endpoint <strong>{status?.inference_url || "http://127.0.0.1:4000/v1"}</strong> · Vault {status?.vault_backend || "OS vault"}. Use this local
          key (never your upstream TAMU key) when connecting IDEs.
        </p>
        <div className="row">
          <button type="button" onClick={onCopyKey}>
            Copy Local Key
          </button>
          <button type="button" onClick={() => setConfirmLocalRotate(true)}>
            Rotate Local Key
          </button>
        </div>
      </section>

      {quickOpen ? (
        <ConfirmDialog
          title="Quick Add API Key"
          confirmLabel="Save API Key"
          onCancel={() => {
            setQuickSecret("");
            setQuickOpen(false);
          }}
          onConfirm={saveQuickKey}
        >
          <p className="muted">
            One TAMU API key gives access to both <strong>Commercial Cloud</strong> ($20/day) and <strong>TAMUS Hosted</strong> ($100/day)
            allowances. TamuMux creates one account per bucket so it can track and enforce each daily budget separately. Keys are stored strictly in
            your OS credential vault and are never displayed again after saving.
          </p>
          <label>
            Account or new preset
            <select value={quickTarget} onChange={(e) => setQuickTarget(e.target.value)}>
              <option value={PRESET_BOTH}>+ New TAMU key (Commercial Cloud $20/day + TAMUS Hosted $100/day)</option>
              {poolingEnabled ? (
                <option value={PRESET_NEW_POOLED_OWNER}>+ Add another TAMU account to pool (new owner + separate $20/$100 budgets)</option>
              ) : null}
              {accounts.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name} ({a.provider_type})
                </option>
              ))}
              <option value={PRESET_COMMERCIAL}>+ New TAMU Commercial Cloud only ($20/day)</option>
              <option value={PRESET_HOSTED}>+ New TAMU Hosted only ($100/day)</option>
            </select>
          </label>
          {quickTarget === PRESET_NEW_POOLED_OWNER ? (
            <>
              <p className="muted">
                Creates a new individual owner with separate Commercial Cloud ($20/day) and TAMUS Hosted ($100/day) budgets, creates TAMU Commercial
                and TAMU Hosted accounts under it, and saves this key to both in the OS vault.
              </p>
              <label>
                Profile / Owner name
                <input
                  value={quickOwnerName}
                  onChange={(e) => setQuickOwnerName(e.target.value)}
                  placeholder={`Account ${nextPoolIndex}`}
                  autoComplete="off"
                />
              </label>
            </>
          ) : null}
          {quickTarget === PRESET_BOTH ? (
            <p className="muted">
              {existingCommercial && existingHosted
                ? `Saves this key to your existing ${existingCommercial.name} and ${existingHosted.name} accounts.`
                : existingCommercial || existingHosted
                  ? `Reuses ${existingCommercial ? existingCommercial.name : existingHosted!.name}, creates ${existingCommercial ? "TAMU Hosted" : "TAMU Commercial"}, and saves this key to both.`
                  : "Creates TAMU Commercial and TAMU Hosted accounts and saves this key to both."}
            </p>
          ) : null}
          {quickTarget === PRESET_COMMERCIAL || quickTarget === PRESET_HOSTED ? (
            <label>
              Account name
              <input
                value={quickName}
                onChange={(e) => setQuickName(e.target.value)}
                placeholder={quickTarget === PRESET_COMMERCIAL ? "TAMU Commercial" : "TAMU Hosted"}
              />
            </label>
          ) : null}
          <label>
            Key alias
            <input value={quickAlias} onChange={(e) => setQuickAlias(e.target.value)} autoComplete="off" />
          </label>
          <label>
            API key
            <input
              type="password"
              value={quickSecret}
              onChange={(e) => setQuickSecret(e.target.value)}
              autoComplete="new-password"
              placeholder="Paste API key (stored in OS vault only)"
            />
          </label>
          <label className="inline">
            <input type="checkbox" checked={quickTestAfter} onChange={(e) => setQuickTestAfter(e.target.checked)} />
            Test key &amp; refresh models after saving
          </label>
        </ConfirmDialog>
      ) : null}

      {editing ? (
        <ConfirmDialog
          title={editing.id ? "Edit account" : "Add account"}
          confirmLabel="Save account"
          onCancel={() => {
            setEditing(null);
            setInlineKeyAlias("");
            setInlineKeySecret("");
          }}
          onConfirm={saveAccount}
        >
          <label>
            Name
            <input value={editing.name} onChange={(e) => setEditing({ ...editing, name: e.target.value })} />
          </label>
          <label>
            Owner
            <select value={editing.owner_id} onChange={(e) => setEditing({
              ...editing, owner_id: e.target.value,
              budget_bucket_id: buckets.find((b) => b.bucket.owner_id === e.target.value)?.bucket.id ?? "",
            })}>
              {owners.map((o) => (
                <option key={o.id} value={o.id}>
                  {o.name}
                </option>
              ))}
            </select>
          </label>
          <label>
            Budget bucket
            <select value={editing.budget_bucket_id} onChange={(e) => setEditing({ ...editing, budget_bucket_id: e.target.value })}>
              {buckets
                .filter((b) => b.bucket.owner_id === editing.owner_id)
                .map((b) => (
                  <option key={b.bucket.id} value={b.bucket.id}>
                    {b.bucket.name}
                  </option>
                ))}
            </select>
          </label>
          <label>
            Base URL
            <input value={editing.base_url} readOnly />
          </label>
          <div className="grid three">
            <label>
              Priority
              <input type="number" min={0} value={editing.priority} onChange={(e) => setEditing({ ...editing, priority: Number(e.target.value) })} />
            </label>
            <label>
              Weight
              <input type="number" min={1} value={editing.weight} onChange={(e) => setEditing({ ...editing, weight: Number(e.target.value) })} />
            </label>
            <label>
              Max concurrency
              <input
                type="number"
                min={0}
                value={editing.max_concurrency}
                onChange={(e) => setEditing({ ...editing, max_concurrency: Number(e.target.value) })}
              />
            </label>
          </div>
          <div className="grid two">
            <label className="inline">
              <input
                type="checkbox"
                checked={editing.supports_tools}
                onChange={(e) => setEditing({ ...editing, supports_tools: e.target.checked })}
              />
              Supports tool calls
            </label>
            <label className="inline">
              <input
                type="checkbox"
                checked={editing.supports_responses}
                onChange={(e) => setEditing({ ...editing, supports_responses: e.target.checked })}
              />
              Supports /v1/responses
            </label>
            <label className="inline">
              <input
                type="checkbox"
                checked={editing.supports_streaming}
                onChange={(e) => setEditing({ ...editing, supports_streaming: e.target.checked })}
              />
              Supports streaming
            </label>
            <label className="inline">
              <input
                type="checkbox"
                checked={editing.fallback_eligible}
                onChange={(e) => setEditing({ ...editing, fallback_eligible: e.target.checked })}
              />
              Fallback eligible
            </label>
          </div>
          <label>
            Model allowlist (comma separated, empty = all)
            <input
              value={(editing.allowed_models ?? []).join(", ")}
              onChange={(e) =>
                setEditing({
                  ...editing,
                  allowed_models: e.target.value
                    .split(",")
                    .map((s) => s.trim())
                    .filter(Boolean),
                })
              }
            />
          </label>
          {!editing.id ? (
            <div className="stack" style={{ marginTop: 8 }}>
              <h4>Optional API Key</h4>
              <label>
                Key alias
                <input value={inlineKeyAlias} onChange={(e) => setInlineKeyAlias(e.target.value)} autoComplete="off" placeholder="tamu-primary" />
              </label>
              <label>
                API key secret
                <input
                  type="password"
                  value={inlineKeySecret}
                  onChange={(e) => setInlineKeySecret(e.target.value)}
                  autoComplete="new-password"
                  placeholder="Optional — paste upstream key to save immediately"
                />
              </label>
            </div>
          ) : null}
        </ConfirmDialog>
      ) : null}

      {confirmLocalRotate ? (
        <ConfirmDialog
          title="Rotate local gateway key?"
          confirmLabel="Rotate key"
          danger
          onCancel={() => setConfirmLocalRotate(false)}
          onConfirm={() => {
            setConfirmLocalRotate(false);
            void run(async () => {
              const res = await bridge.RotateLocalKey(true);
              if (res.copied) {
                onToast("warning", `Local key rotated and copied (${res.masked}). Update connected IDE clients.`);
              } else {
                onToast("warning", `Local key rotated (${res.masked}), but clipboard copy failed. Use Copy Local Key to copy it.`);
              }
            });
          }}
        >
          <p>Rotating invalidates the current local bearer key. Connected clients (OpenCode, Continue, Cline) will need the new key.</p>
        </ConfirmDialog>
      ) : null}

      {secretFor ? (
        <ConfirmDialog
          title={secretFor.cred ? `Replace key ${secretFor.cred.alias}` : "Add key"}
          confirmLabel={secretFor.cred ? "Replace secret" : "Save key"}
          onCancel={() => {
            setSecret("");
            setSecretFor(null);
          }}
          onConfirm={saveSecret}
        >
          <p className="muted">Saved upstream secrets are never shown again. Enter a new secret only when adding or replacing a key.</p>
          <label>
            Alias
            <input value={alias} onChange={(e) => setAlias(e.target.value)} autoComplete="off" />
          </label>
          <label>
            Secret
            <input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} autoComplete="new-password" placeholder={secretFor.cred ? "Leave blank to keep the saved secret" : "Paste upstream API key"} />
          </label>
        </ConfirmDialog>
      ) : null}

      {confirmPoolEnable ? (
        <ConfirmDialog
          title="Enable Experimental Multi-Account Pooling?"
          confirmLabel="I understand, enable pooling"
          danger
          onCancel={() => setConfirmPoolEnable(false)}
          onConfirm={() => {
            setConfirmPoolEnable(false);
            setMultiAccountPool(true);
          }}
        >
          <p>
            <strong>Policy warning:</strong> Pooling API keys across multiple Texas A&amp;M accounts is an experimental feature and may violate Texas
            A&amp;M University AI acceptable-use policies. TAMU Chat API allowances are intended for individual use; you are solely responsible for
            complying with institutional policies.
          </p>
          <p className="muted">
            When enabled, TamuMux routes and load-balances simultaneously across all enabled accounts, buckets, and keys (including across multiple
            owners), and automatically swaps to another pooled account if one hits a rate limit or daily quota.
          </p>
        </ConfirmDialog>
      ) : null}

      {remove ? (
        <ConfirmDialog
          title={`Remove ${remove.name} locally?`}
          confirmLabel="Remove locally"
          danger
          onCancel={() => setRemove(null)}
          onConfirm={() => {
            const target = remove;
            setRemove(null);
            void run(
              () => (target.kind === "account" ? bridge.DeleteAccount(target.id) : bridge.DeleteCredential(target.id)),
              `${target.name} removed from TamuMux`,
            );
          }}
        >
          <p>
            This removes the {remove.kind} from TamuMux and the local OS vault only. It does <strong>not</strong> revoke the key at TAMU or any
            upstream provider. Revoke compromised keys in the provider console separately.
          </p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
