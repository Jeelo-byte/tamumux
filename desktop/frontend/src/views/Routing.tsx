import { useEffect, useRef, useState, type InputHTMLAttributes } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { bucketLabel, dollarsToMicro, matchesQuery, microToDollarsInput, strategyLabel } from "../lib/format";
import type { Account, BucketStatus, ModelInfo, PoolGroupSummary, RoutingPolicy, SimulateRouteResponse } from "../lib/types";
import { Badge, ConfirmDialog, Empty } from "../ui";

function SyncedBlurInput({
  serverValue,
  onCommit,
  ...rest
}: {
  serverValue: string;
  onCommit: (next: string) => void;
} & Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "defaultValue" | "onChange" | "onBlur" | "onFocus">) {
  const [draft, setDraft] = useState(serverValue);
  const focused = useRef(false);
  const dirty = useRef(false);

  useEffect(() => {
    if (!focused.current) {
      setDraft(serverValue);
      dirty.current = false;
    }
  }, [serverValue]);

  return (
    <input
      {...rest}
      value={draft}
      onFocus={() => {
        focused.current = true;
      }}
      onChange={(e) => {
        dirty.current = true;
        setDraft(e.target.value);
      }}
      onBlur={() => {
        focused.current = false;
        const next = draft;
        const shouldSave = dirty.current && next !== serverValue;
        dirty.current = false;
        if (shouldSave) onCommit(next);
        else setDraft(serverValue);
      }}
    />
  );
}

export function RoutingView({
  query,
  bridge,
  policy,
  groups: _groups,
  accounts,
  buckets,
  models,
  onToast,
  onRefresh,
}: {
  query: string;
  bridge: Bridge;
  policy: RoutingPolicy | null;
  groups?: PoolGroupSummary[];
  accounts: Account[];
  buckets: BucketStatus[];
  models: ModelInfo[];
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [draft, setDraft] = useState<RoutingPolicy | null>(null);
  const [simModel, setSimModel] = useState(models[0]?.id ?? "gpt-5.5");
  const [endpoint, setEndpoint] = useState("/v1/chat/completions");
  const [stream, setStream] = useState(true);
  const [tools, setTools] = useState(false);
  const [sim, setSim] = useState<SimulateRouteResponse | null>(null);
  const [confirmPoolEnable, setConfirmPoolEnable] = useState(false);
  const [busy, setBusy] = useState(false);

  const p = draft ?? policy;
  if (!p) return <Empty>Routing policy is unavailable while the service is stopped.</Empty>;

  const savePolicy = async () => {
    setBusy(true);
    try {
      await bridge.UpdateRoutingPolicy(p);
      setDraft(null);
      onToast("success", "Routing policy saved");
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const toggleMultiAccountPool = async (enabled: boolean) => {
    setBusy(true);
    try {
      await bridge.UpdateRoutingPolicy({ ...p, experimental_multi_account_pool: enabled });
      setDraft(null);
      onToast(
        enabled ? "warning" : "success",
        enabled ? "Experimental Multi-Account Pooling enabled" : "Experimental Multi-Account Pooling disabled",
      );
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const saveAccount = async (a: Account) => {
    try {
      await bridge.UpsertAccount(a);
      onToast("success", `Updated ${a.name}`);
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    }
  };

  const saveBucket = async (b: BucketStatus, patch: Partial<BucketStatus["bucket"]>) => {
    try {
      await bridge.UpsertBucket({ ...b.bucket, ...patch });
      onToast("success", `Updated ${b.bucket.name}`);
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    }
  };

  const runSim = async () => {
    setBusy(true);
    try {
      const res = await bridge.SimulateRoute({ model: simModel, endpoint, stream, needs_tools: tools, owner_id: p.active_owner_id });
      setSim(res);
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const caps = p.per_model_caps ?? {};

  return (
    <div className="stack">
      <section className="card">
        <h3>Strategy</h3>
        <div className="grid three">
          <label>
            Default strategy
            <select value={p.default_strategy} onChange={(e) => setDraft({ ...p, default_strategy: e.target.value as RoutingPolicy["default_strategy"] })}>
              <option value="usage_aware">{strategyLabel("usage_aware")}</option>
              <option value="priority">{strategyLabel("priority")}</option>
              <option value="weighted_round_robin">{strategyLabel("weighted_round_robin")}</option>
            </select>
          </label>
          <label>
            Unknown-balance policy
            <select value={p.unknown_balance_policy} onChange={(e) => setDraft({ ...p, unknown_balance_policy: e.target.value as RoutingPolicy["unknown_balance_policy"] })}>
              <option value="conservative">Conservative</option>
              <option value="allow_with_warning">Allow with warning</option>
              <option value="block">Block</option>
            </select>
          </label>
          <label>
            Max attempts
            <input type="number" min={1} max={8} value={p.max_attempts} onChange={(e) => setDraft({ ...p, max_attempts: Number(e.target.value) })} />
          </label>
        </div>
        <label className="inline" style={{ marginTop: 10 }}>
          <input type="checkbox" checked={p.fallback_consent} onChange={(e) => setDraft({ ...p, fallback_consent: e.target.checked })} />
          Explicit fallback consent (never silent model/provider changes)
        </label>
        {p.fallback_consent ? (
          <div className="grid two" style={{ marginTop: 8 }}>
            <label>
              Fallback account
              <select value={p.fallback_account_id || ""} onChange={(e) => setDraft({ ...p, fallback_account_id: e.target.value })}>
                <option value="">Select account</option>
                {accounts
                  .filter((a) => a.fallback_eligible)
                  .map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name}
                    </option>
                  ))}
              </select>
            </label>
            <label>
              Fallback model
              <select value={p.fallback_model || ""} onChange={(e) => setDraft({ ...p, fallback_model: e.target.value })}>
                <option value="">Select model</option>
                {models.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.id}
                  </option>
                ))}
              </select>
            </label>
          </div>
        ) : null}
        <div className="row" style={{ marginTop: 10 }}>
          <button type="button" className="primary" disabled={busy} onClick={() => void savePolicy()}>
            Save routing policy
          </button>
        </div>
      </section>

      <section className="card" data-testid="experimental-pooling">
        <div className="row">
          <h3>Experimental features</h3>
          <Badge tone={p.experimental_multi_account_pool ? "warn" : "default"}>Experimental</Badge>
          {p.experimental_multi_account_pool ? <Badge tone="warn">Pooling active</Badge> : null}
        </div>
        <label className="switch" style={{ marginTop: 12 }}>
          <span>
            Experimental: Multi-Account &amp; Multi-Key Pooling
            <small>
              When enabled, TamuMux automatically routes and fails over across enabled TAMU keys within each group when a key hits rate limiting,
              API errors, or a daily budget limit, while preserving per-group local key isolation.
            </small>
          </span>
          <input
            type="checkbox"
            role="switch"
            aria-label="Experimental: Multi-Account & Multi-Key Pooling"
            checked={!!p.experimental_multi_account_pool}
            disabled={busy}
            onChange={(e) => {
              if (e.target.checked) {
                setConfirmPoolEnable(true);
              } else {
                void toggleMultiAccountPool(false);
              }
            }}
          />
        </label>
        {p.experimental_multi_account_pool ? (
          <div className="banner warn" role="status" style={{ marginTop: 12 }}>
            <div>
              <strong>Policy warning:</strong> Pooling API keys across multiple Texas A&amp;M accounts is an experimental feature and may violate
              Texas A&amp;M University AI acceptable-use policies. TAMU Chat API allowances are intended for individual use; you are solely
              responsible for complying with institutional policies.
            </div>
          </div>
        ) : (
          <p className="muted">
            Disabled by default. Each group uses its selected active TAMU key unless you explicitly enable pooling.
          </p>
        )}
      </section>

      <section className="card">
        <h3>Account routing</h3>
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>Account</th>
                <th>Priority</th>
                <th>Weight</th>
                <th>Concurrency</th>
                <th>Allowlist</th>
              </tr>
            </thead>
            <tbody>
              {accounts.filter((a) => matchesQuery(query, a.name, ...(a.allowed_models ?? []))).map((a) => (
                <tr key={a.id}>
                  <td>{a.name}</td>
                  <td>
                    <SyncedBlurInput
                      type="number"
                      serverValue={String(a.priority)}
                      aria-label={`${a.name} priority`}
                      onCommit={(next) => void saveAccount({ ...a, priority: Number(next) })}
                    />
                  </td>
                  <td>
                    <SyncedBlurInput
                      type="number"
                      serverValue={String(a.weight)}
                      aria-label={`${a.name} weight`}
                      onCommit={(next) => void saveAccount({ ...a, weight: Number(next) })}
                    />
                  </td>
                  <td>
                    <SyncedBlurInput
                      type="number"
                      serverValue={String(a.max_concurrency)}
                      aria-label={`${a.name} concurrency`}
                      onCommit={(next) => void saveAccount({ ...a, max_concurrency: Number(next) })}
                    />
                  </td>
                  <td>
                    <SyncedBlurInput
                      serverValue={(a.allowed_models ?? []).join(", ")}
                      aria-label={`${a.name} allowlist`}
                      onCommit={(next) =>
                        void saveAccount({
                          ...a,
                          allowed_models: next
                            .split(",")
                            .map((s) => s.trim())
                            .filter(Boolean),
                        })
                      }
                    />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card">
        <h3>Bucket caps and alert thresholds</h3>
        <p className="muted">Soft warnings are the default. Hard local caps are opt-in and stop routing when projected remaining hits zero.</p>
        {buckets.filter((b) => matchesQuery(query, b.bucket.name, bucketLabel(b.bucket.bucket_key))).map((bs) => (
          <div key={bs.bucket.id} className="grid four setting-line">
            <strong>
              {bs.bucket.name || bucketLabel(bs.bucket.bucket_key)}
            </strong>
            <label>
              Warn at %
              <SyncedBlurInput
                type="number"
                serverValue={String(bs.bucket.warn_threshold_pct)}
                onCommit={(next) => void saveBucket(bs, { warn_threshold_pct: Number(next) })}
              />
            </label>
            <label>
              Soft cap $
              <SyncedBlurInput
                serverValue={microToDollarsInput(bs.bucket.soft_cap_microusd ?? undefined)}
                onCommit={(next) => void saveBucket(bs, { soft_cap_microusd: next ? dollarsToMicro(next) : null })}
              />
            </label>
            <label className="inline">
              <input type="checkbox" checked={bs.bucket.hard_cap_enabled} onChange={(e) => void saveBucket(bs, { hard_cap_enabled: e.target.checked })} />
              Opt-in hard cap
            </label>
          </div>
        ))}
      </section>

      <section className="card">
        <h3>Per-model caps</h3>
        {models.filter((m) => matchesQuery(query, m.id, bucketLabel(m.bucket_key))).map((m) => {
          const cap = caps[m.id] ?? { model_id: m.id, hard_cap_enabled: false };
          return (
            <div key={m.id} className="grid four setting-line">
              <span>
                {m.id} <Badge>{bucketLabel(m.bucket_key)}</Badge>
              </span>
              <label>
                Daily cap $
                <SyncedBlurInput
                  serverValue={microToDollarsInput(cap.daily_cap_microusd ?? undefined)}
                  onCommit={(next) => {
                    const updated = { ...caps, [m.id]: { ...cap, model_id: m.id, daily_cap_microusd: next ? dollarsToMicro(next) : null } };
                    setDraft({ ...p, per_model_caps: updated });
                  }}
                />
              </label>
              <label>
                Max concurrency
                <SyncedBlurInput
                  type="number"
                  serverValue={cap.max_concurrency == null ? "" : String(cap.max_concurrency)}
                  onCommit={(next) => {
                    const updated = { ...caps, [m.id]: { ...cap, model_id: m.id, max_concurrency: next ? Number(next) : undefined } };
                    setDraft({ ...p, per_model_caps: updated });
                  }}
                />
              </label>
              <label className="inline">
                <input
                  type="checkbox"
                  checked={!!cap.hard_cap_enabled}
                  onChange={(e) => {
                    const next = { ...caps, [m.id]: { ...cap, model_id: m.id, hard_cap_enabled: e.target.checked } };
                    setDraft({ ...p, per_model_caps: next });
                  }}
                />
                Hard cap
              </label>
            </div>
          );
        })}
        <button type="button" className="primary" disabled={busy} onClick={() => void savePolicy()}>Save model caps and policy</button>
      </section>

      <section className="card" data-testid="route-simulator">
        <h3>Dry-run route simulator</h3>
        <p className="muted">Scores eligible candidates and lists exclusion reasons. No upstream request is sent.</p>
        <div className="grid four">
          <label>
            Model
            <select value={simModel} onChange={(e) => setSimModel(e.target.value)}>
              {models.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.id}
                </option>
              ))}
            </select>
          </label>
          <label>
            Endpoint
            <select value={endpoint} onChange={(e) => setEndpoint(e.target.value)}>
              <option value="/v1/chat/completions">/v1/chat/completions</option>
              <option value="/v1/responses">/v1/responses</option>
            </select>
          </label>
          <label className="inline">
            <input type="checkbox" checked={stream} onChange={(e) => setStream(e.target.checked)} /> Stream
          </label>
          <label className="inline">
            <input type="checkbox" checked={tools} onChange={(e) => setTools(e.target.checked)} /> Needs tools
          </label>
        </div>
        <div className="row" style={{ marginTop: 8 }}>
          <button type="button" className="primary" disabled={busy} onClick={() => void runSim()}>
            Simulate route
          </button>
        </div>
        {sim ? (
          <div className="stack" style={{ marginTop: 12 }}>
            <p>
              Selected:{" "}
              {sim.selected ? (
                <>
                  <strong>
                    {sim.selected.account_name}/{sim.selected.credential_alias}
                  </strong>{" "}
                  score {sim.selected.score} · {sim.reason}
                </>
              ) : (
                sim.error_message || "No eligible route"
              )}
            </p>
            {sim.warning_message ? <Badge tone="warn">{sim.warning_message}</Badge> : null}
            <h4>Candidate scores</h4>
            {(sim.candidates ?? []).length === 0 ? <Empty>No eligible candidates.</Empty> : null}
            <ul>
              {(sim.candidates ?? []).map((c) => (
                <li key={`${c.account_id}-${c.credential_id}`}>
                  {c.account_name}/{c.credential_alias} · score {c.score} · remaining {c.remaining_fraction ?? "unknown"} · weight {c.weight} · priority {c.priority}
                </li>
              ))}
            </ul>
            <h4>Exclusion reasons</h4>
            <ul>
              {(sim.exclusions ?? []).map((ex, i) => (
                <li key={`${ex.account_id}-${ex.reason_code}-${i}`}>
                  <Badge tone="warn">{ex.reason_code}</Badge> {ex.account_name}
                  {ex.credential_alias ? `/${ex.credential_alias}` : ""}: {ex.detail}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
      </section>
      {confirmPoolEnable ? (
        <ConfirmDialog
          title="Enable Experimental Multi-Account Pooling?"
          confirmLabel="I understand, enable pooling"
          danger
          onCancel={() => setConfirmPoolEnable(false)}
          onConfirm={() => {
            setConfirmPoolEnable(false);
            void toggleMultiAccountPool(true);
          }}
        >
          <p>
            <strong>Policy warning:</strong> Pooling API keys across multiple Texas A&amp;M accounts is an experimental feature and may violate Texas
            A&amp;M University AI acceptable-use policies. TAMU Chat API allowances are intended for individual use; you are solely responsible for
            complying with institutional policies.
          </p>
          <p className="muted">
            When enabled, TamuMux automatically routes and fails over across enabled TAMU keys within each group when a key hits rate limiting, API
            errors, or a daily budget limit, while keeping each group&apos;s local API key isolated.
          </p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
