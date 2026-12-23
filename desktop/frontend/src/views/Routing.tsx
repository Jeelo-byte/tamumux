import { useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { bucketLabel, dollarsToMicro, matchesQuery, microToDollarsInput, strategyLabel } from "../lib/format";
import type { Account, BucketStatus, ModelInfo, RoutingPolicy, SimulateRouteResponse } from "../lib/types";
import { Badge, Empty } from "../ui";

export function RoutingView({
  query,
  bridge,
  policy,
  accounts,
  buckets,
  models,
  onToast,
  onRefresh,
}: {
  query: string;
  bridge: Bridge;
  policy: RoutingPolicy | null;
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
                    <input type="number" defaultValue={a.priority} aria-label={`${a.name} priority`} onBlur={(e) => void saveAccount({ ...a, priority: Number(e.target.value) })} />
                  </td>
                  <td>
                    <input type="number" defaultValue={a.weight} aria-label={`${a.name} weight`} onBlur={(e) => void saveAccount({ ...a, weight: Number(e.target.value) })} />
                  </td>
                  <td>
                    <input type="number" defaultValue={a.max_concurrency} aria-label={`${a.name} concurrency`} onBlur={(e) => void saveAccount({ ...a, max_concurrency: Number(e.target.value) })} />
                  </td>
                  <td>
                    <input
                      defaultValue={(a.allowed_models ?? []).join(", ")}
                      aria-label={`${a.name} allowlist`}
                      onBlur={(e) =>
                        void saveAccount({
                          ...a,
                          allowed_models: e.target.value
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
              <input
                type="number"
                defaultValue={bs.bucket.warn_threshold_pct}
                onBlur={(e) => void saveBucket(bs, { warn_threshold_pct: Number(e.target.value) })}
              />
            </label>
            <label>
              Soft cap $
              <input
                defaultValue={microToDollarsInput(bs.bucket.soft_cap_microusd ?? undefined)}
                onBlur={(e) => void saveBucket(bs, { soft_cap_microusd: e.target.value ? dollarsToMicro(e.target.value) : null })}
              />
            </label>
            <label className="inline">
              <input type="checkbox" defaultChecked={bs.bucket.hard_cap_enabled} onChange={(e) => void saveBucket(bs, { hard_cap_enabled: e.target.checked })} />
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
                <input
                  defaultValue={microToDollarsInput(cap.daily_cap_microusd ?? undefined)}
                  onBlur={(e) => {
                    const next = { ...caps, [m.id]: { ...cap, model_id: m.id, daily_cap_microusd: e.target.value ? dollarsToMicro(e.target.value) : null } };
                    setDraft({ ...p, per_model_caps: next });
                  }}
                />
              </label>
              <label>
                Max concurrency
                <input
                  type="number"
                  defaultValue={cap.max_concurrency ?? ""}
                  onBlur={(e) => {
                    const next = { ...caps, [m.id]: { ...cap, model_id: m.id, max_concurrency: e.target.value ? Number(e.target.value) : undefined } };
                    setDraft({ ...p, per_model_caps: next });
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
    </div>
  );
}
