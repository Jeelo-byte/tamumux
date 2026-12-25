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
  BucketStatus,
  Credential,
  GlobalBucketPoolSummary,
  IntegrationStatus,
  ModelInfo,
  PoolGroupSummary,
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

function GlobalPoolCard({
  pool,
  fallbackBucket,
  now,
}: {
  pool: GlobalBucketPoolSummary;
  fallbackBucket?: BucketStatus;
  now: number;
}) {
  const name = bucketLabel(pool.bucket_key);
  const remaining = pool.projected_remaining_microusd;
  const observed = pool.observed_spend_microusd;
  const limit = pool.daily_limit_microusd;
  const used =
    pool.remaining_fraction != null
      ? 1 - pool.remaining_fraction
      : limit > 0
        ? (remaining == null ? observed : limit - remaining) / limit
        : 0;
  const evidence = fallbackBucket
    ? provenanceBadge(fallbackBucket.evidence_label, pool.has_unknown_costs, remaining)
    : remaining != null
      ? "Manual snapshot"
      : pool.has_unknown_costs
        ? "Unknown/partial"
        : "Local spend";
  const resetAt = pool.reset_at || fallbackBucket?.reset_at;
  const b = fallbackBucket?.bucket;
  return (
    <article className="card budget stack" data-testid={`budget-${pool.bucket_key}`}>
      <div className="row">
        <Icon name={pool.bucket_key === "commercial_cloud" ? "cloud" : "server"} size={19} />
        <h4>{name}</h4>
        <span className="spacer" />
        <Badge tone={evidence === "Unknown/partial" ? "warn" : "info"}>{evidence}</Badge>
        {pool.has_unknown_costs && evidence !== "Unknown/partial" ? <Badge tone="warn">Unknown/partial</Badge> : null}
      </div>
      <div className="row baseline">
        <strong className="amount">{formatMicroUSD(remaining ?? observed)}</strong>
        <span className="muted">{remaining == null ? "observed" : "projected left"}</span>
        <span className="spacer" />
        <strong>{formatMicroUSD(limit)}/day</strong>
      </div>
      {limit > 0 && (
        <Meter name={name + " global pool used"} used={used} warning={pool.warning_triggered} stopped={pool.hard_stopped} />
      )}
      <div className="row small">
        <span>{remaining == null ? "Remaining unknown" : `${formatMicroUSD(observed)} observed`}</span>
        <span className="spacer" />
        {pool.hard_stopped ? <Badge tone="danger">Hard stop</Badge> : null}
        {limit > 0 ? (
          <strong>
            {pct(used)} {remaining == null ? "observed" : "used"}
          </strong>
        ) : null}
      </div>
      <div className="row small" style={{ gap: 6 }}>
        <Badge tone="ok">{pool.keys_healthy} healthy</Badge>
        {pool.keys_rate_limited > 0 ? <Badge tone="warn">{pool.keys_rate_limited} rate limited</Badge> : null}
        {pool.keys_limit_reached > 0 ? <Badge tone="danger">{pool.keys_limit_reached} limit reached</Badge> : null}
        <span className="muted">{pool.keys_total} total keys</span>
      </div>
      <div className="row small muted ruled">
        <Icon name="clock" size={14} />
        Resets in
        <strong className="countdown" data-testid={`countdown-${pool.bucket_key}`}>
          {formatReset(resetAt, now)}
        </strong>
        <span className="spacer" />
        {resetClockLabel(b?.reset_hour ?? 0, b?.reset_minute ?? 0, b?.reset_timezone ?? "America/Chicago")}
      </div>
    </article>
  );
}

function GroupCard({
  group,
  buckets,
  now,
  navigate,
  onCopyGroupKey,
}: {
  group: PoolGroupSummary;
  buckets: BucketStatus[];
  now: number;
  navigate: Navigate;
  onCopyGroupKey: (group: PoolGroupSummary) => void;
}) {
  const activeKey = group.keys.find((k) => k.is_active)?.credential.alias;
  const commUsed = group.commercial.daily_limit_microusd > 0
    ? group.commercial.observed_spend_microusd / group.commercial.daily_limit_microusd
    : 0;
  const hostUsed = group.hosted.daily_limit_microusd > 0
    ? group.hosted.observed_spend_microusd / group.hosted.daily_limit_microusd
    : 0;
  const commBucket = buckets.find((b) => b.bucket.owner_id === group.owner.id && b.bucket.bucket_key === "commercial_cloud");
  return (
    <article className="card account stack" data-testid={`group-card-${group.owner.id}`} aria-label={group.owner.name}>
      <div className="row">
        <h4>{group.owner.name}</h4>
        <span className="spacer" />
        <Badge tone={group.pooling_enabled ? "warn" : "info"}>
          {group.pooling_enabled ? "Auto-pooling" : activeKey ? `Active: ${activeKey}` : "No active key"}
        </Badge>
      </div>
      <div className="row small">
        <span className={group.commercial.keys_healthy ? "muted" : "warning"}>
          {group.commercial.keys_healthy}/{group.keys.length} healthy keys
        </span>
        {group.commercial.keys_rate_limited > 0 ? <Badge tone="warn">{group.commercial.keys_rate_limited} rate limited</Badge> : null}
        {group.commercial.keys_limit_reached > 0 ? <Badge tone="danger">{group.commercial.keys_limit_reached} limit reached</Badge> : null}
      </div>
      <dl className="stats">
        <div>
          <dt>Requests</dt>
          <dd>{formatInt(group.requests_today)}</dd>
        </div>
        <div>
          <dt>Tokens</dt>
          <dd>{formatInt(group.total_tokens_today)}</dd>
        </div>
        <div>
          <dt>Spend</dt>
          <dd>{formatMicroUSD(group.known_cost_today_microusd)}</dd>
        </div>
      </dl>
      <div className="stack" style={{ gap: 6 }}>
        <div>
          <div className="row small">
            <span>Commercial</span>
            <span className="spacer" />
            <strong>
              {formatMicroUSD(group.commercial.observed_spend_microusd)} / {formatMicroUSD(group.commercial.daily_limit_microusd)}
            </strong>
          </div>
          <Meter
            name={`${group.owner.name} Commercial pool`}
            used={commUsed}
            warning={group.commercial.warning_triggered}
            stopped={group.commercial.hard_stopped || (group.commercial.daily_limit_microusd > 0 && commUsed >= 1)}
          />
        </div>
        <div>
          <div className="row small">
            <span>TAMUS Hosted</span>
            <span className="spacer" />
            <strong>
              {formatMicroUSD(group.hosted.observed_spend_microusd)} / {formatMicroUSD(group.hosted.daily_limit_microusd)}
            </strong>
          </div>
          <Meter
            name={`${group.owner.name} TAMUS Hosted pool`}
            used={hostUsed}
            warning={group.hosted.warning_triggered}
            stopped={group.hosted.hard_stopped || (group.hosted.daily_limit_microusd > 0 && hostUsed >= 1)}
          />
        </div>
      </div>
      <div className="row small muted">
        <span>Reset in {formatReset(group.commercial.reset_at || commBucket?.reset_at, now)}</span>
      </div>
      <div className="row ruled">
        <button type="button" className="link" onClick={() => navigate("accounts", { search: group.owner.name })}>
          Manage keys
        </button>
        <span className="spacer" />
        <button type="button" className="link" onClick={() => onCopyGroupKey(group)}>
          Copy group key
        </button>
        <button
          type="button"
          className="link"
          disabled={!commBucket}
          onClick={() => commBucket && navigate("usage", { bucketId: commBucket.bucket.id })}
        >
          Record snapshot
        </button>
      </div>
    </article>
  );
}

function poolFromBucket(bs: BucketStatus, allKeysCount: number, healthyCount: number): GlobalBucketPoolSummary {
  return {
    bucket_key: bs.bucket.bucket_key,
    name: bucketLabel(bs.bucket.bucket_key),
    daily_limit_microusd: bs.bucket.daily_limit_microusd,
    observed_spend_microusd: bs.local_spend_window_microusd,
    active_reserved_microusd: bs.active_reserved_microusd,
    projected_remaining_microusd: bs.projected_remaining_microusd,
    remaining_fraction: bs.remaining_fraction,
    reset_at: bs.reset_at,
    seconds_until_reset: bs.seconds_until_reset,
    has_unknown_costs: bs.has_unknown_costs,
    keys_total: allKeysCount,
    keys_healthy: healthyCount,
    keys_rate_limited: 0,
    keys_limit_reached: 0,
    warning_triggered: bs.warning_triggered,
    hard_stopped: bs.hard_stopped,
  };
}

export function OverviewView({
  bridge,
  status,
  requests,
  accounts: _accounts,
  credentials,
  buckets,
  groups: propGroups,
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
  groups?: PoolGroupSummary[];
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
  const [copyGroupTarget, setCopyGroupTarget] = useState<PoolGroupSummary | null>(null);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const allBuckets = status?.buckets?.length ? status.buckets : buckets;
  const commBucket = allBuckets.find((b) => b.bucket.bucket_key === "commercial_cloud");
  const hostBucket = allBuckets.find((b) => b.bucket.bucket_key === "tamus_hosted");
  const healthyKeys = credentials.filter((c) => c.enabled && c.has_secret && c.state === "active").length;

  const globalCommercial =
    status?.global_commercial ?? (commBucket ? poolFromBucket(commBucket, credentials.length, healthyKeys) : null);
  const globalHosted =
    status?.global_hosted ?? (hostBucket ? poolFromBucket(hostBucket, credentials.length, healthyKeys) : null);

  const allGroups = propGroups?.length ? propGroups : status?.groups?.length ? status.groups : [];
  const visibleGroups = allGroups.filter((g) =>
    matchesQuery(query, g.owner.name, g.owner.id, ...g.keys.map((k) => k.credential.alias)),
  );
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
            <Icon name="layers" />
            Pools &amp; keys
          </div>
          <strong>{allGroups.length || status.accounts_count}</strong>
          <span>
            {allGroups.length || status.accounts_count} {allGroups.length === 1 ? "group" : "groups"} · {status.credentials_count} keys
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
        {globalCommercial || globalHosted ? (
          <div className="grid two">
            {globalCommercial ? (
              <GlobalPoolCard pool={globalCommercial} fallbackBucket={commBucket} now={now} />
            ) : null}
            {globalHosted ? (
              <GlobalPoolCard pool={globalHosted} fallbackBucket={hostBucket} now={now} />
            ) : null}
          </div>
        ) : (
          <Empty>No daily budgets available.</Empty>
        )}
      </section>

      <section className="stack">
        <div className="row">
          <h3>Pools &amp; groups</h3>
          <span className="spacer" />
          <button type="button" className="link" onClick={() => onNavigate("accounts")}>
            Accounts &amp; Keys <Icon name="arrow" size={15} />
          </button>
        </div>
        {visibleGroups.length ? (
          <div className="grid account-grid">
            {visibleGroups.map((g) => (
              <GroupCard
                key={g.owner.id}
                group={g}
                buckets={allBuckets}
                now={now}
                navigate={onNavigate}
                onCopyGroupKey={(target) => setCopyGroupTarget(target)}
              />
            ))}
          </div>
        ) : (
          <Empty>{query ? "No matching groups." : "Add a TAMU API key to connect your first group."}</Empty>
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

      {copyGroupTarget ? (
        <ConfirmDialog
          title={`Copy local key for ${copyGroupTarget.owner.name}?`}
          confirmLabel="Copy key to clipboard"
          onCancel={() => setCopyGroupTarget(null)}
          onConfirm={() => {
            const target = copyGroupTarget;
            setCopyGroupTarget(null);
            void bridge
              .GetGroupLocalKey(target.owner.id, true)
              .then((res) => onToast("success", `Local key copied for ${target.owner.name} (${res.masked}).`))
              .catch((e) => onToast("error", toError(e).message));
          }}
        >
          <p>
            Copying this group&apos;s local key is a deliberate action. Requests using it route only to keys in{" "}
            <strong>{copyGroupTarget.owner.name}</strong>. The full key goes to the OS clipboard and is never shown here.
          </p>
        </ConfirmDialog>
      ) : null}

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
