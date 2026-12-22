import { useMemo, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { bucketLabel, formatDateTime, matchesQuery, relativeTime } from "../lib/format";
import type { Account, BucketStatus, Credential, Owner } from "../lib/types";
import { Badge, ConfirmDialog, Empty, healthTone } from "../ui";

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
  owners,
  buckets,
  accounts,
  credentials,
  query,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  owners: Owner[];
  buckets: BucketStatus[];
  accounts: Account[];
  credentials: Credential[];
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [editing, setEditing] = useState<Account | null>(null);
  const [secretFor, setSecretFor] = useState<{ accountId: string; cred?: Credential } | null>(null);
  const [secret, setSecret] = useState("");
  const [alias, setAlias] = useState("");
  const [remove, setRemove] = useState<{ kind: "account" | "credential"; id: string; name: string } | null>(null);
  const [busy, setBusy] = useState(false);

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
              .filter((a) => matchesQuery(query, a.name, a.base_url, owner.name, bs.bucket.name))
              .sort((a, b) => a.priority - b.priority),
          })),
        };
      })
      .filter((g) => g.buckets.some((b) => b.accounts.length) || matchesQuery(query, g.owner.name));
  }, [owners, buckets, accounts, query]);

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
    void run(async () => {
      await bridge.UpsertAccount(editing);
      setEditing(null);
    }, "Account saved");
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
      <div className="banner info" role="note">
        TAMU Chat API allowances are individual. TamuMux isolates TAMU profiles by owner and never pools another person&apos;s keys or daily budget.
        Organizational pooling requires a documented shared-service credential.
      </div>
      <div className="row">
        <button
          type="button"
          className="primary"
          onClick={() => {
            const owner = owners[0];
            const bucket = buckets.find((b) => b.bucket.owner_id === owner?.id)?.bucket;
            if (!owner || !bucket) {
              onToast("error", "Create an owner and budget bucket before adding an account.");
              return;
            }
            setEditing(emptyAccount(owner.id, bucket.id));
          }}
        >
          Add account
        </button>
      </div>

      {grouped.length === 0 ? <Empty>No accounts match this search.</Empty> : null}

      {grouped.map(({ owner, buckets: ownerBuckets }) => (
        <section key={owner.id} className="card">
          <div className="row">
            <h3>{owner.name}</h3>
            <Badge>{owner.kind === "org_pool" ? "Org pool" : "Individual"}</Badge>
            {owner.institutional_approval_ref ? <Badge tone="info">{owner.institutional_approval_ref}</Badge> : null}
          </div>
          {ownerBuckets.map(({ bucket, accounts: accts }) => (
            <div key={bucket.id} className="stack" style={{ marginTop: 12 }}>
              <h4>
                {bucketLabel(bucket.bucket_key)} · {bucket.name}
              </h4>
              {accts.length === 0 ? <p className="muted">No accounts in this budget.</p> : null}
              {accts.map((acct) => {
                const keys = credentials.filter((c) => c.account_id === acct.id).sort((a, b) => a.priority - b.priority);
                return (
                  <article key={acct.id} className="card">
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
                      {acct.allowed_models?.length ? ` · allowlist ${acct.allowed_models.join(", ")}` : " · all discovered models"}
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
                              <td>{c.alias}</td>
                              <td>
                                <Badge tone={healthTone(c.state)}>{c.state}</Badge>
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

      {editing ? (
        <ConfirmDialog title={editing.id ? "Edit account" : "Add account"} confirmLabel="Save account" onCancel={() => setEditing(null)} onConfirm={saveAccount}>
          <label>
            Name
            <input value={editing.name} onChange={(e) => setEditing({ ...editing, name: e.target.value })} />
          </label>
          <label>
            Owner
            <select value={editing.owner_id} onChange={(e) => setEditing({ ...editing, owner_id: e.target.value })}>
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
            <input value={editing.base_url} onChange={(e) => setEditing({ ...editing, base_url: e.target.value })} />
          </label>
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
