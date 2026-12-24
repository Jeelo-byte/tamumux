import { useEffect, useState } from "react";
import type { Destination, ViewId } from "../App";
import { copyToClipboard, toError, type Bridge } from "../lib/bridge";
import {
  anthropicURL,
  bucketLabel,
  formatDateTime,
  formatDuration,
  formatInt,
  formatMicroUSD,
  formatReset,
  formatTokens,
  matchesQuery,
  pct,
  resetClockLabel,
  strategyLabel,
  todayTokens,
} from "../lib/format";
import type {
  Account,
  AccountUsageSummary,
  BucketStatus,
  Credential,
  IntegrationStatus,
  ModelInfo,
  RequestRecord,
  ServiceStatus,
} from "../lib/types";
import { Badge, ConfirmDialog, Empty, Icon, provenanceBadge } from "../ui";

type Navigate = (view: ViewId, target?: Destination) => void;

function Meter({ name, used, warning, stopped }: { name: string; used: number; warning: boolean; stopped: boolean }) {
  const value = Math.min(100, Math.max(0, used * 100));
  return (
    <div
      className={`budget-bar ${stopped ? "stop" : warning ? "warn" : ""}`}
      role="meter"
      aria-label={name}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(value)}
    >
      <span style={{ width: `${value}%` }} />
    </div>
  );
}

function BudgetCard({ status, now }: { status: BucketStatus; now: number }) {
  const b = status.bucket;
  const name = bucketLabel(b.bucket_key);
  const remaining = status.projected_remaining_microusd;
  const local = status.local_spend_window_microusd;
  const limit = b.daily_limit_microusd;
  const used =
    status.remaining_fraction != null
      ? 1 - status.remaining_fraction
      : limit > 0
        ? (remaining == null ? local : limit - remaining) / limit
        : 0;
  const evidence = provenanceBadge(status.evidence_label, status.has_unknown_costs, remaining);
  return (
    <article className="card budget stack" data-testid={`budget-${b.bucket_key}`}>
      <div className="row">
        <Icon name={b.bucket_key === "commercial_cloud" ? "cloud" : "server"} size={19} />
        <h4>{name}</h4>
        <span className="spacer" />
        <Badge tone={evidence === "Unknown/partial" ? "warn" : "info"}>{evidence}</Badge>
        {status.has_unknown_costs && evidence !== "Unknown/partial" && <Badge tone="warn">Unknown/partial</Badge>}
      </div>
      <div className="row baseline">
        <strong className="amount">{formatMicroUSD(remaining ?? local)}</strong>
        <span className="muted">{remaining == null ? "observed" : "projected left"}</span>
        <span className="spacer" />
        <strong>{formatMicroUSD(limit)}/day</strong>
      </div>
      {limit > 0 && (
        <Meter name={name + " budget used"} used={used} warning={status.warning_triggered} stopped={status.hard_stopped} />
      )}
      <div className="row small">
        <span>{remaining == null ? "Remaining unknown" : `${formatMicroUSD(local)} observed`}</span>
        <span className="spacer" />
        {status.hard_stopped && <Badge tone="danger">Hard stop</Badge>}
        {limit > 0 && (
          <strong>
            {pct(used)} {remaining == null ? "observed" : "used"}
          </strong>
        )}
      </div>
      <div className="row small muted ruled">
        <Icon name="clock" size={14} />
        Resets in
        <strong className="countdown" data-testid={`countdown-${b.bucket_key}`}>
          {formatReset(status.reset_at, now)}
        </strong>
        <span className="spacer" />
        {resetClockLabel(b.reset_hour, b.reset_minute, b.reset_timezone)}
      </div>
    </article>
  );
}

// Older daemons lack account-level usage. Never attribute a shared bucket's spend to each account.
function fallbackSummary(account: Account, credentials: Credential[], buckets: BucketStatus[]) {
  const keys = credentials.filter((c) => c.account_id === account.id);
  const b = buckets.find((bs) => bs.bucket.id === account.budget_bucket_id);
  return {
    account_id: account.id,
    account_name: account.name,
    enabled: account.enabled,
    bucket_id: account.budget_bucket_id,
    bucket_name: b?.bucket.name ?? "Unknown",
    keys_healthy: keys.filter((c) => c.enabled && c.has_secret && c.state === "active").length,
    keys_total: keys.length,
    daily_limit_microusd: b?.bucket.daily_limit_microusd,
    projected_remaining_microusd: b?.projected_remaining_microusd,
    remaining_fraction: b?.remaining_fraction,
    reset_at: b?.reset_at,
    warning_triggered: b?.warning_triggered ?? false,
    hard_stopped: b?.hard_stopped ?? false,
  };
}

function AccountCard({
  account,
  now,
  navigate,
}: {
  account: AccountUsageSummary | ReturnType<typeof fallbackSummary>;
  now: number;
  navigate: Navigate;
}) {
  const a = account;
  const usage = "requests_today" in a ? a : undefined;
  const limit = a.daily_limit_microusd;
  const cost = usage?.known_cost_today_microusd;
  const share = limit && cost != null ? cost / limit : null;
  return (
    <article className="card account stack" data-testid={`account-${a.account_id}`} aria-label={a.account_name}>
      <div className="row">
        <h4>{a.account_name}</h4>
        <span className="spacer" />
        <Badge tone={a.enabled ? "ok" : "default"}>{a.enabled ? "Enabled" : "Paused"}</Badge>
      </div>
      <div className="row small">
        <Badge>{a.bucket_name || "Unknown"}</Badge>
        <span className={a.keys_healthy ? "muted" : "warning"}>
          {a.keys_healthy}/{a.keys_total} healthy keys
        </span>
      </div>
      <dl className="stats">
        <div>
          <dt>Requests</dt>
          <dd>{formatInt(usage?.requests_today)}</dd>
        </div>
        <div>
          <dt>Tokens</dt>
          <dd>{formatInt(usage?.total_tokens_today)}</dd>
        </div>
        <div>
          <dt>Spend</dt>
          <dd>{formatMicroUSD(cost)}</dd>
        </div>
      </dl>
      <div className="row small">
        <span>{share != null ? `${pct(share)} of ${formatMicroUSD(limit)}` : "Account usage unavailable"}</span>
        <span className="spacer" />
        {a.hard_stopped ? (
          <Badge tone="danger">Hard stop</Badge>
        ) : usage?.unknown_cost_today_count ? (
          <Badge tone="warn">Partial</Badge>
        ) : null}
      </div>
      {share != null && (
        <Meter
          name={a.account_name + " share of daily limit"}
          used={share}
          warning={a.warning_triggered}
          stopped={a.hard_stopped}
        />
      )}
      <div className="row small muted">
        <span>
          {a.projected_remaining_microusd == null
            ? "Bucket balance unknown"
            : `${formatMicroUSD(a.projected_remaining_microusd)} projected left`}
        </span>
        <span className="spacer" />
        <span>Reset in {formatReset(a.reset_at, now)}</span>
      </div>
      <div className="row ruled">
        <button type="button" className="link" onClick={() => navigate("accounts", { search: a.account_name })}>
          Manage keys
        </button>
        <span className="spacer" />
        <button
          type="button"
          className="link"
          disabled={!a.bucket_id}
          onClick={() => navigate("usage", { bucketId: a.bucket_id })}
        >
          Record snapshot
        </button>
      </div>
    </article>
  );
}

export function OverviewView({
  bridge,
  status,
  requests,
  accounts,
  credentials,
  buckets,
  models,
  integrations,
  query,
  onToast,
  onRefresh,
  onNavigate,
  onCopyKey,
}: {
  bridge: Bridge;
  status: ServiceStatus | null;
  requests: RequestRecord[];
  accounts: Account[];
  credentials: Credential[];
  buckets: BucketStatus[];
  models: ModelInfo[];
  integrations: IntegrationStatus[];
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
  onNavigate: Navigate;
  onCopyKey: () => void;
}) {
  const [now, setNow] = useState(Date.now);
  const [busy, setBusy] = useState(false);
  const [confirmStop, setConfirmStop] = useState(false);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const allBuckets = status?.buckets?.length ? status.buckets : buckets;
  const budgets = allBuckets.filter(
    ({ bucket }) => bucket.bucket_key === "commercial_cloud" || bucket.bucket_key === "tamus_hosted",
  );
  const summaries = status?.account_summaries?.length
    ? status.account_summaries
    : accounts.map((a) => fallbackSummary(a, credentials, allBuckets));
  const visible = summaries.filter((a) => matchesQuery(query, a.account_name, a.bucket_name, a.enabled ? "enabled" : "paused"));
  const feed = requests.filter((r) =>
    matchesQuery(query, r.local_request_id, r.client_name, r.requested_model, r.selected_model, r.status, r.route_reason),
  );
  const opencode = integrations.find((i) => i.id === "opencode");
  const chatModelIds = models.filter((m) => m.supports_chat).map((m) => m.id);
  const anthropic = anthropicURL(status);

  const run = async (fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  if (!status?.running) return <Empty>Start the local service to see usage, budgets and routing activity.</Empty>;

  return (
    <div className="stack dashboard">
      <section className="metrics" aria-label="Today’s usage">
        <div className="card metric featured">
          <div>
            <Icon name="tokens" />
            Total tokens today
          </div>
          <strong>{formatInt(todayTokens(status))}</strong>
          <span>
            {formatTokens(status.today_input_tokens)} in · {formatTokens(status.today_output_tokens)} out
            {(status.today_cached_tokens ?? 0) > 0 && (status.today_input_tokens ?? 0) > 0
              ? ` · ${pct(Math.min(1, (status.today_cached_tokens ?? 0) / (status.today_input_tokens ?? 1)))} cached`
              : ""}
          </span>
        </div>
        <div className="card metric">
          <div>
            <Icon name="pulse" />
            Requests today
          </div>
          <strong>{formatInt(status.today_requests)}</strong>
          <span>{status.active_in_flight} active now</span>
        </div>
        <div className="card metric">
          <div>
            <Icon name="cost" />
            Estimated spend today
          </div>
          <strong>{formatMicroUSD(status.today_cost_microusd)}</strong>
          <span>
            {(status.today_cache_savings_microusd ?? 0) > 0
              ? `Saved ${formatMicroUSD(status.today_cache_savings_microusd)} from cache`
              : "Priced usage · active owner"}
          </span>
        </div>
        <div className="card metric">
          <div>
            <Icon name="accounts" />
            Connected accounts
          </div>
          <strong>{status.accounts_count}</strong>
          <span>
            {status.accounts_count} accounts · {status.credentials_count} keys
          </span>
        </div>
      </section>

      <section className="card stack gateway">
        <div className="row">
          <h3>Local gateway</h3>
          <Badge tone="ok">Running</Badge>
          <span className="muted small">
            Up {formatDuration(status.uptime_seconds)} · {status.vault_backend || "OS vault"}
          </span>
          <span className="spacer" />
          <button type="button" onClick={onCopyKey}>
            <Icon name="key" size={15} />
            Copy Local Key
          </button>
          <button type="button" disabled={busy} onClick={() => setConfirmStop(true)}>
            Stop service
          </button>
        </div>
        <div className="grid two">
          <div className="endpoint">
            <span>OpenAI</span>
            <code>{status.inference_url || `http://127.0.0.1:${status.inference_port || 4000}/v1`}</code>
            <button
              type="button"
              className="icon-button"
              title="Copy OpenAI URL"
              aria-label="Copy URL"
              onClick={() =>
                void bridge
                  .CopyEndpointURL()
                  .then(() => onToast("success", "OpenAI URL copied"))
                  .catch((e) => onToast("error", toError(e).message))
              }
            >
              <Icon name="copy" size={15} />
            </button>
          </div>
          <div className="endpoint">
            <span>Anthropic · Claude Code</span>
            <code>{anthropic}</code>
            <button
              type="button"
              className="icon-button"
              aria-label="Copy Anthropic URL"
              title="Copy Anthropic URL"
              onClick={async () => {
                try {
                  await copyToClipboard(anthropic, () => bridge.CopyAnthropicURL());
                  onToast("success", "Anthropic URL copied");
                } catch {
                  onToast("warning", "Clipboard unavailable. Select and copy the Anthropic URL.");
                }
              }}
            >
              <Icon name="copy" size={15} />
            </button>
          </div>
        </div>
      </section>

      <section className="stack">
        <div className="row">
          <h3>Budget buckets</h3>
          <span className="spacer" />
          <button type="button" className="link" onClick={() => onNavigate("usage")}>
            View usage <Icon name="arrow" size={15} />
          </button>
        </div>
        {budgets.length ? (
          <div className="grid two">
            {budgets.map((b) => (
              <BudgetCard key={b.bucket.id} status={b} now={now} />
            ))}
          </div>
        ) : (
          <Empty>No daily budgets available.</Empty>
        )}
      </section>

      <section className="stack">
        <div className="row">
          <h3>Accounts today</h3>
          <span className="spacer" />
          <button type="button" className="link" onClick={() => onNavigate("accounts")}>
            Accounts &amp; Keys <Icon name="arrow" size={15} />
          </button>
        </div>
        {visible.length ? (
          <div className="grid account-grid">
            {visible.map((a) => (
              <AccountCard key={a.account_id} account={a} now={now} navigate={onNavigate} />
            ))}
          </div>
        ) : (
          <Empty>{query ? "No matching accounts." : "Add a TAMU API key to connect your first account."}</Empty>
        )}
      </section>

      <section className="card row quick" data-testid="quick-setup">
        <h3>Quick setup</h3>
        <span className="spacer" />
        <button type="button" className="primary" onClick={() => onNavigate("accounts", { quickAdd: true })}>
          <Icon name="plus" size={15} />
          Quick Add Key
        </button>
        <button type="button" onClick={() => onNavigate("accounts")}>
          Manage API Keys
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={() =>
            run(async () => {
              const list = await bridge.ListModels(true);
              onToast("success", `Discovered ${list.length} model(s)`);
            })
          }
        >
          Refresh Models
        </button>
        {opencode?.supported && (
          <button
            type="button"
            disabled={busy}
            onClick={() =>
              run(async () => {
                const res = await bridge.InstallIntegration("opencode", {
                  dry_run: false,
                  config_path: opencode.config_path,
                  model_ids: chatModelIds.length ? chatModelIds : undefined,
                  sync_service_env: true,
                });
                onToast("success", res.message || "OpenCode configured with plugin");
              })
            }
          >
            One-Click OpenCode Setup
          </button>
        )}
        <button type="button" onClick={() => onNavigate("connections")}>
          All Connections
        </button>
      </section>

      <section className="card stack">
        <div className="row">
          <h3>Active route</h3>
          <Badge tone="accent">{strategyLabel(status.active_strategy)}</Badge>
          <span className="spacer" />
          <button type="button" className="link" onClick={() => onNavigate("routing")}>
            Routing &amp; Limits <Icon name="arrow" size={15} />
          </button>
        </div>
        {status.last_route_model ? (
          <div className="row">
            <strong>{status.last_route_model}</strong>
            {status.last_route_alias && `via ${status.last_route_alias}`}
            <span className="muted">{status.last_route_reason}</span>
          </div>
        ) : (
          <Empty>No requests routed yet.</Empty>
        )}
        <h4>Recent requests</h4>
        {!feed.length ? (
          <Empty>No matching requests.</Empty>
        ) : (
          <div className="table-wrap" tabIndex={0}>
            <table>
              <thead>
                <tr>
                  <th>When</th>
                  <th>Client</th>
                  <th>Model</th>
                  <th>Status</th>
                  <th>Reason</th>
                  <th>Latency</th>
                </tr>
              </thead>
              <tbody>
                {feed.map((r) => (
                  <tr key={r.id}>
                    <td>{formatDateTime(r.created_at)}</td>
                    <td>{r.client_name || "—"}</td>
                    <td>{r.selected_model || r.requested_model}</td>
                    <td>
                      <Badge tone={r.status === "completed" ? "ok" : r.status === "failed" ? "danger" : "info"}>{r.status}</Badge>
                    </td>
                    <td>{r.route_reason || "—"}</td>
                    <td>{r.latency_ms} ms</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {confirmStop && (
        <ConfirmDialog
          title="Stop TamuMux service?"
          confirmLabel="Stop service"
          danger
          onCancel={() => setConfirmStop(false)}
          onConfirm={() => {
            setConfirmStop(false);
            void run(async () => {
              await bridge.StopService(true);
              onToast("warning", "Service stopped. IDE clients cannot connect until it starts again.");
            });
          }}
        >
          <p>Active streams will drain, then tamumuxd will exit. The desktop window stays open.</p>
        </ConfirmDialog>
      )}
    </div>
  );
}
