import { useMemo, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { bucketLabel, formatDateTime, matchesQuery, relativeTime } from "../lib/format";
import type { Account, BucketStatus, Credential, Owner, ProviderType, ServiceStatus } from "../lib/types";
import { Badge, ConfirmDialog, Empty, healthTone } from "../ui";

const PRESET_COMMERCIAL = "__new_tamu_commercial__";
const PRESET_HOSTED = "__new_tamu_hosted__";
const PRESET_OPENAI = "__new_openai_compat__";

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
  owners,
  buckets,
  accounts,
  credentials,
  query,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  status: ServiceStatus | null;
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
  const [quickOpen, setQuickOpen] = useState(false);
  const [quickTarget, setQuickTarget] = useState("");
  const [quickAlias, setQuickAlias] = useState("tamu-primary");
  const [quickSecret, setQuickSecret] = useState("");
  const [quickBaseURL, setQuickBaseURL] = useState("https://api.openai.com");
  const [quickPrefix, setQuickPrefix] = useState("/v1");
  const [quickName, setQuickName] = useState("");
  const [quickTestAfter, setQuickTestAfter] = useState(true);
  const [confirmLocalCopy, setConfirmLocalCopy] = useState(false);
  const [confirmLocalRotate, setConfirmLocalRotate] = useState(false);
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
    setQuickTarget(accounts[0]?.id ?? PRESET_COMMERCIAL);
    setQuickAlias(credentials.length === 0 ? "tamu-primary" : `key-${credentials.length + 1}`);
    setQuickSecret("");
    setQuickBaseURL("https://api.openai.com");
    setQuickPrefix("/v1");
    setQuickName("");
    setQuickTestAfter(true);
    setQuickOpen(true);
  };

  const saveQuickKey = () => {
    const trimmedSecret = quickSecret.trim();
    if (!trimmedSecret) {
      onToast("error", "Enter an API key to save in the OS vault.");
      return;
    }
    const trimmedAlias = quickAlias.trim() || "tamu-primary";
    const owner = owners[0];
    if (!owner) {
      onToast("error", "Create an owner before adding an API key.");
      return;
    }
    void run(async () => {
      let accountId = quickTarget;
      if (quickTarget === PRESET_COMMERCIAL || quickTarget === PRESET_HOSTED || quickTarget === PRESET_OPENAI) {
        const ownerBuckets = buckets.filter((b) => b.bucket.owner_id === owner.id).map((b) => b.bucket);
        let bucket =
          quickTarget === PRESET_COMMERCIAL
            ? ownerBuckets.find((b) => b.bucket_key === "commercial_cloud")
            : quickTarget === PRESET_HOSTED
              ? ownerBuckets.find((b) => b.bucket_key === "tamus_hosted")
              : ownerBuckets.find((b) => b.bucket_key === "custom") ?? ownerBuckets.find((b) => b.bucket_key === "unknown") ?? ownerBuckets[0];
        if (!bucket) bucket = ownerBuckets[0];
        if (!bucket) throw new Error("No budget bucket available for the selected owner.");
        const isOpenAI = quickTarget === PRESET_OPENAI;
        const created = await bridge.UpsertAccount({
          ...emptyAccount(owner.id, bucket.id),
          provider_type: isOpenAI ? "openai_compatible" : "tamu",
          name:
            quickName.trim() ||
            (quickTarget === PRESET_COMMERCIAL ? "TAMU Commercial" : quickTarget === PRESET_HOSTED ? "TAMU Hosted" : "OpenAI-Compatible Provider"),
          base_url: isOpenAI ? quickBaseURL.trim() || "https://api.openai.com" : "https://chat-api.tamu.ai",
          upstream_prefix: isOpenAI ? quickPrefix.trim() || "/v1" : "/openai",
          supports_tools: true,
          supports_responses: true,
          supports_streaming: true,
        });
        accountId = created.id;
      }
      const savedCred = await bridge.UpsertCredential({
        account_id: accountId,
        alias: trimmedAlias,
        secret: trimmedSecret,
        priority: credentials.filter((c) => c.account_id === accountId).length + 1,
        enabled: true,
      });
      setQuickSecret("");
      setQuickOpen(false);
      if (quickTestAfter) {
        const testRes = await bridge.TestCredential(savedCred.id);
        if (testRes.ok) {
          const mods = await bridge.ListModels(true).catch(() => []);
          onToast("success", `Key ${savedCred.alias} saved & verified (${mods.length || testRes.models_count} models, ${testRes.latency_ms} ms)`);
        } else {
          onToast("warning", `Key ${savedCred.alias} saved, but test failed: ${testRes.error || `HTTP ${testRes.http_status}`}`);
        }
      } else {
        onToast("success", `Key ${savedCred.alias} saved in OS vault`);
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
      <div className="banner info" role="note">
        TAMU Chat API allowances are individual. TamuMux isolates TAMU profiles by owner and never pools another person&apos;s keys or daily budget.
        Organizational pooling requires a documented shared-service credential.
      </div>
      <div className="row">
        <button type="button" className="primary" onClick={openQuickAdd}>
          Add API Key
        </button>
        <button
          type="button"
          onClick={() => {
            const owner = owners[0];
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
          <button type="button" onClick={() => setConfirmLocalCopy(true)}>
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
          <p className="muted">Keys are stored strictly in your OS credential vault and are never displayed again after saving.</p>
          <label>
            Account or new preset
            <select value={quickTarget} onChange={(e) => setQuickTarget(e.target.value)}>
              {accounts.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name} ({a.provider_type})
                </option>
              ))}
              <option value={PRESET_COMMERCIAL}>+ New TAMU Commercial Cloud ($20/day)</option>
              <option value={PRESET_HOSTED}>+ New TAMU Hosted ($100/day)</option>
              <option value={PRESET_OPENAI}>+ New OpenAI-compatible provider</option>
            </select>
          </label>
          {quickTarget === PRESET_COMMERCIAL || quickTarget === PRESET_HOSTED || quickTarget === PRESET_OPENAI ? (
            <label>
              Account name
              <input
                value={quickName}
                onChange={(e) => setQuickName(e.target.value)}
                placeholder={
                  quickTarget === PRESET_COMMERCIAL
                    ? "TAMU Commercial"
                    : quickTarget === PRESET_HOSTED
                      ? "TAMU Hosted"
                      : "OpenAI-Compatible Provider"
                }
              />
            </label>
          ) : null}
          {quickTarget === PRESET_OPENAI ? (
            <div className="grid two">
              <label>
                Base URL
                <input value={quickBaseURL} onChange={(e) => setQuickBaseURL(e.target.value)} placeholder="https://api.openai.com" />
              </label>
              <label>
                Upstream prefix
                <input value={quickPrefix} onChange={(e) => setQuickPrefix(e.target.value)} placeholder="/v1" />
              </label>
            </div>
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
          <div className="grid two">
            <label>
              Provider type
              <select
                value={editing.provider_type}
                onChange={(e) => {
                  const pt = e.target.value as ProviderType;
                  setEditing({
                    ...editing,
                    provider_type: pt,
                    base_url: pt === "tamu" ? "https://chat-api.tamu.ai" : editing.base_url,
                    upstream_prefix: pt === "tamu" ? "/openai" : "/v1",
                  });
                }}
              >
                <option value="tamu">TAMU</option>
                <option value="openai_compatible">OpenAI-compatible</option>
              </select>
            </label>
            <label>
              Upstream prefix
              <input value={editing.upstream_prefix} onChange={(e) => setEditing({ ...editing, upstream_prefix: e.target.value })} />
            </label>
          </div>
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

      {confirmLocalCopy ? (
        <ConfirmDialog
          title="Copy local key?"
          confirmLabel="Copy key to clipboard"
          onCancel={() => setConfirmLocalCopy(false)}
          onConfirm={() => {
            setConfirmLocalCopy(false);
            void run(async () => {
              const res = await bridge.GetLocalKey(true);
              onToast("success", `Local key copied (${res.masked}). It is not shown in this window.`);
            });
          }}
        >
          <p>The full local bearer key is placed on your clipboard and never rendered in this window.</p>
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
              onToast("warning", `Local key rotated and copied (${res.masked}). Re-sync connected IDE clients.`);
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
