import { useEffect, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import {
  bucketLabel,
  formatCountdown,
  formatDateTime,
  formatDuration,
  formatMicroUSD,
  matchesQuery,
  pct,
  resetClockLabel,
  strategyLabel,
} from "../lib/format";
import type { Account, BucketStatus, Credential, IntegrationStatus, ModelInfo, RequestRecord, ServiceStatus } from "../lib/types";
import { Badge, ConfirmDialog, Empty, provenanceBadge } from "../ui";

function BudgetCard({ status, now }: { status: BucketStatus; now: number }) {
  const b = status.bucket;
  const resetAt = Date.parse(status.reset_at);
  const seconds = Number.isFinite(resetAt) ? Math.max(0, Math.round((resetAt - now) / 1000)) : status.seconds_until_reset;
  const usedFrac =
    status.remaining_fraction != null
      ? 1 - status.remaining_fraction
      : b.daily_limit_microusd > 0
        ? Math.min(1, status.local_spend_window_microusd / b.daily_limit_microusd)
        : 0;
  const barClass = status.hard_stopped ? "stop" : status.warning_triggered ? "warn" : "";
  const badge = provenanceBadge(status.evidence_label, status.has_unknown_costs, status.projected_remaining_microusd);
  return (
    <article className="card" data-testid={`budget-${b.bucket_key}`}>
      <div className="row">
        <h3>{bucketLabel(b.bucket_key)}</h3>
        <span className="spacer" />
        <Badge tone={badge === "Unknown/partial" ? "warn" : "info"}>{badge}</Badge>
        {status.has_unknown_costs && badge !== "Unknown/partial" ? <Badge tone="warn">Unknown/partial</Badge> : null}
      </div>
      <p className="muted">
        Daily limit {formatMicroUSD(b.daily_limit_microusd)} · reset {resetClockLabel(b.reset_hour, b.reset_minute, b.reset_timezone)}
      </p>
      <div className={`budget-bar ${barClass}`} role="meter" aria-label={`${bucketLabel(b.bucket_key)} remaining`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round((status.remaining_fraction ?? 0) * 100)}>
        <span style={{ width: `${Math.max(0, Math.min(100, usedFrac * 100))}%` }} />
      </div>
      <div className="row" style={{ marginTop: 8 }}>
        <strong>{formatMicroUSD(status.projected_remaining_microusd)}</strong>
        <span className="muted">projected remaining · {pct(status.remaining_fraction)}</span>
      </div>
      <p className="muted">
        Local spend {formatMicroUSD(status.local_spend_window_microusd)} · {status.coverage_label}
      </p>
      <p>
        Resets in <span className="countdown" data-testid={`countdown-${b.bucket_key}`}>{formatCountdown(seconds)}</span>
        <span className="muted"> · {resetClockLabel(b.reset_hour, b.reset_minute, b.reset_timezone || "America/Chicago")}</span>
      </p>
    </article>
  );
}

export function OverviewView({
  bridge,
  status,
  requests,
  accounts,
  credentials,
  models,
  integrations,
  query,
  onToast,
  onRefresh,
  onNavigate,
}: {
  bridge: Bridge;
  status: ServiceStatus | null;
  requests: RequestRecord[];
  accounts: Account[];
  credentials: Credential[];
  models: ModelInfo[];
  integrations: IntegrationStatus[];
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
  onNavigate: (view: "overview" | "accounts" | "routing" | "usage" | "connections" | "activity") => void;
}) {
  const [now, setNow] = useState(Date.now());
  const [busy, setBusy] = useState(false);
  const [confirmKey, setConfirmKey] = useState(false);
  const [confirmStop, setConfirmStop] = useState(false);

  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, []);

  const buckets = (status?.buckets ?? []).filter((b) => b.bucket.bucket_key === "commercial_cloud" || b.bucket.bucket_key === "tamus_hosted");
  const feed = requests.filter((r) => matchesQuery(query, r.local_request_id, r.client_name, r.requested_model, r.selected_model, r.status, r.route_reason));
  const opencode = integrations.find((i) => i.id === "opencode");
  const chatModelIds = models.filter((m) => m.supports_chat).map((m) => m.id);
  const activeCreds = credentials.filter((c) => c.enabled && c.has_secret && c.state === "active").length;
  const setupStep1Done = credentials.length > 0;
  const setupStep2Done = models.length > 0;
  const setupStep3Done = !!(opencode?.configured && opencode?.plugin_installed);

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

  return (
    <div className="stack">
      <section className="card">
        <div className="row">
          <h3>Service</h3>
          <Badge tone={status?.running ? "ok" : "warn"}>{status?.running ? "Running" : "Stopped"}</Badge>
          <span className="spacer" />
          {status?.running ? (
            <button type="button" disabled={busy} onClick={() => setConfirmStop(true)}>
              Stop service
            </button>
          ) : (
            <button type="button" className="primary" disabled={busy} onClick={() => run(async () => { await bridge.StartService(); onToast("success", "Service started"); })}>
              Start Service
            </button>
          )}
        </div>
        <p>
          Inference port <strong>{status?.inference_port || 4000}</strong>
          {" · "}
          <span className="muted">{status?.inference_url || "http://127.0.0.1:4000/v1"}</span>
        </p>
        <p className="muted">
          Uptime {formatDuration(status?.uptime_seconds)} · in flight {status?.active_in_flight ?? 0} · vault {status?.vault_backend || "—"}
        </p>
        <div className="row">
          <button
            type="button"
            onClick={() =>
              run(async () => {
                const url = await bridge.CopyEndpointURL();
                onToast("success", `Endpoint URL copied: ${url}`);
              })
            }
          >
            Copy URL
          </button>
          <button type="button" onClick={() => setConfirmKey(true)}>
            Copy Local Key
          </button>
        </div>
      </section>

      {status?.running ? (
        <section className="card" data-testid="quick-setup">
          <div className="row">
            <h3>Quick Setup</h3>
            <span className="spacer" />
            <span className="muted">
              {accounts.length} account(s) · {activeCreds} active key(s)
            </span>
          </div>
          <div className="grid three">
            <div className="card">
              <div className="row">
                <strong>1. API Keys</strong>
                <span className="spacer" />
                <Badge tone={setupStep1Done ? "ok" : "warn"}>{setupStep1Done ? "Configured" : "Action needed"}</Badge>
              </div>
              <p className="muted" style={{ marginBottom: 10 }}>
                {credentials.length > 0 ? `${credentials.length} key(s) stored in OS vault.` : "Add your TAMU or OpenAI-compatible key."}
              </p>
              <button type="button" onClick={() => onNavigate("accounts")}>
                Manage API Keys
              </button>
            </div>
            <div className="card">
              <div className="row">
                <strong>2. Models</strong>
                <span className="spacer" />
                <Badge tone={setupStep2Done ? "ok" : "warn"}>{setupStep2Done ? `${models.length} discovered` : "Not refreshed"}</Badge>
              </div>
              <p className="muted" style={{ marginBottom: 10 }}>
                Discover available chat models from your active keys.
              </p>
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
            </div>
            <div className="card">
              <div className="row">
                <strong>3. OpenCode &amp; Plugins</strong>
                <span className="spacer" />
                <Badge tone={setupStep3Done ? "ok" : opencode?.supported === false ? "danger" : "info"}>
                  {setupStep3Done ? "Connected" : opencode?.supported === false ? "Unsupported" : "Ready"}
                </Badge>
              </div>
              <p className="muted" style={{ marginBottom: 10 }}>
                Install the bundled plugin, sync models, and configure OpenCode in one click.
              </p>
              <div className="row">
                <button
                  type="button"
                  className="primary"
                  disabled={busy || !opencode?.supported}
                  onClick={() =>
                    run(async () => {
                      const res = await bridge.InstallIntegration("opencode", {
                        dry_run: false,
                        config_path: opencode?.config_path,
                        model_ids: chatModelIds.length ? chatModelIds : undefined,
                        sync_service_env: true,
                      });
                      onToast("success", res.message || "OpenCode configured with plugin");
                    })
                  }
                >
                  One-Click OpenCode Setup
                </button>
                <button type="button" onClick={() => onNavigate("connections")}>
                  All Clients
                </button>
              </div>
            </div>
          </div>
        </section>
      ) : null}

      <section className="card">
        <h3>Active route</h3>
        {status?.last_route_model ? (
          <p>
            <strong>{status.last_route_model}</strong>
            {status.last_route_alias ? ` via ${status.last_route_alias}` : ""}{" "}
            <Badge tone="accent">{status.last_route_reason || "no reason recorded"}</Badge>
            <span className="muted"> · strategy {strategyLabel(status.active_strategy || "")}</span>
          </p>
        ) : (
          <Empty>No requests routed yet.</Empty>
        )}
      </section>

      <div className="grid two">
        {buckets.length ? buckets.map((b) => <BudgetCard key={b.bucket.id} status={b} now={now} />) : <Empty>Budget windows appear after the service starts.</Empty>}
      </div>

      <section className="card">
        <h3>Live request feed</h3>
        {feed.length === 0 ? (
          <Empty>No matching requests.</Empty>
        ) : (
          <div className="table-wrap">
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
                      <Badge tone={r.status === "completed" ? "ok" : "danger"}>{r.status}</Badge>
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

      {confirmKey ? (
        <ConfirmDialog
          title="Copy local key?"
          confirmLabel="Copy key to clipboard"
          onCancel={() => setConfirmKey(false)}
          onConfirm={() => {
            setConfirmKey(false);
            void run(async () => {
              const res = await bridge.GetLocalKey(true);
              onToast("success", `Local key copied (${res.masked}). It is not shown in this window.`);
            });
          }}
        >
          <p>
            This copies the stable local bearer key to the OS clipboard so an IDE can authenticate to TamuMux. Anyone with the key can send
            requests through this machine&apos;s gateway. The full key is never displayed in the GUI.
          </p>
        </ConfirmDialog>
      ) : null}

      {confirmStop ? (
        <ConfirmDialog
          title="Stop TamuMux service?"
          confirmLabel="Stop service"
          danger
          onCancel={() => setConfirmStop(false)}
          onConfirm={() => {
            setConfirmStop(false);
            void run(async () => {
              await bridge.StopService(true);
              onToast("warning", "Service stopped. IDE clients on 127.0.0.1 will fail until it starts again.");
            });
          }}
        >
          <p>Active streams will drain, then tamumuxd will exit. The desktop window stays open.</p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
