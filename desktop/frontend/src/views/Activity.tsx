import { useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { formatDateTime, matchesQuery } from "../lib/format";
import type { AuditEvent, DoctorReport, Settings, UpdateCheckResult, VersionInfo } from "../lib/types";
import { Badge, ConfirmDialog, Empty } from "../ui";

export function ActivityView({
  bridge,
  audit,
  settings,
  version,
  update,
  onUpdateChange,
  onApply,
  applying,
  query,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  audit: AuditEvent[];
  settings: Settings | null;
  version: VersionInfo | null;
  update: UpdateCheckResult | null;
  onApply: () => void;
  applying: boolean;
  onUpdateChange: (next: UpdateCheckResult | null) => void;
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [filter, setFilter] = useState("");
  const [edits, setEdits] = useState<Partial<Settings>>({});
  const draft = settings && { ...settings, ...edits };
  const [doctor, setDoctor] = useState<DoctorReport | null>(null);
  const [confirmRollback, setConfirmRollback] = useState(false);
  const [busy, setBusy] = useState(false);

  const needle = filter || query;
  const rows = audit.filter((a) => matchesQuery(needle, a.message_redacted, a.category, a.level, a.credential_alias, a.model, a.reason_code, a.local_request_id));

  const save = async () => {
    if (!draft) return;
    setBusy(true);
    try {
      await bridge.UpdateSettings({ ...draft, telemetry_enabled: false });
      onToast("success", "Settings saved");
      await onRefresh();
      setEdits({});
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
          <h3>Live redacted decision log</h3>
          <Badge tone="ok">SSE auto-update</Badge>
          <span className="spacer" />
          <input aria-label="Filter activity log" placeholder="Search decisions…" value={filter} onChange={(e) => setFilter(e.target.value)} style={{ maxWidth: 260 }} />
        </div>
        {rows.length === 0 ? (
          <Empty>No matching audit events.</Empty>
        ) : (
          <div className="table-wrap log" tabIndex={0}>
            <table>
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Level</th>
                  <th>Category</th>
                  <th>Alias</th>
                  <th>Model</th>
                  <th>Reason</th>
                  <th>Message</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((a) => (
                  <tr key={a.id}>
                    <td>{formatDateTime(a.timestamp)}</td>
                    <td>
                      <Badge tone={a.level === "error" ? "danger" : a.level === "warn" ? "warn" : "info"}>{a.level}</Badge>
                    </td>
                    <td>{a.category}</td>
                    <td>{a.credential_alias || "—"}</td>
                    <td>{a.model || "—"}</td>
                    <td>{a.reason_code || "—"}</td>
                    <td>{a.message_redacted}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {draft ? (
        <section className="card">
          <h3>Settings</h3>
          <div className="grid two switches">
            <label className="switch">
              <span>Menu Bar Live Usage<small>Show today’s usage in the menu bar.</small></span>
              <input type="checkbox" role="switch" aria-label="Menu Bar Live Usage" checked={!!draft.menu_bar_enabled}
                onChange={(e) => setEdits({ ...edits, menu_bar_enabled: e.target.checked })} />
            </label>
            <label className="switch">
              <span>Atoll Dynamic Island Live Activity<small>Show live usage in Atoll on macOS.</small></span>
              <input type="checkbox" role="switch" aria-label="Atoll Dynamic Island Live Activity" checked={!!draft.atoll_widget_enabled}
                disabled={version?.os !== "darwin"}
                onChange={(e) => setEdits({ ...edits, atoll_widget_enabled: e.target.checked })} />
            </label>
          </div>
          <div className="grid three">
            <label>
              Inference port
              <input type="number" value={draft.inference_port} onChange={(e) => setEdits({ ...edits, inference_port: Number(e.target.value) })} />
            </label>
            <label>
              Reset timezone
              <input value={draft.default_reset_timezone} onChange={(e) => setEdits({ ...edits, default_reset_timezone: e.target.value })} />
            </label>
            <label>
              Log retention days
              <input type="number" value={draft.log_retention_days} onChange={(e) => setEdits({ ...edits, log_retention_days: Number(e.target.value) })} />
            </label>
            <label>
              Log max rows
              <input type="number" value={draft.log_max_rows} onChange={(e) => setEdits({ ...edits, log_max_rows: Number(e.target.value) })} />
            </label>
            <label style={{ gridColumn: "1 / -1" }}>
              Online pricing catalog URL
              <input
                value={draft.pricing_catalog_url ?? ""}
                placeholder="https://jeelo-byte.github.io/tamumux/pricing.json (blank = default, or 'disabled')"
                onChange={(e) => setEdits({ ...edits, pricing_catalog_url: e.target.value })}
              />
            </label>
            <label className="inline">
              <input type="checkbox" checked={draft.start_at_login} onChange={(e) => setEdits({ ...edits, start_at_login: e.target.checked })} />
              Start at login
            </label>
            <label className="inline">
              <input type="checkbox" checked={draft.auto_check_updates} onChange={(e) => setEdits({ ...edits, auto_check_updates: e.target.checked })} />
              Auto-check updates
            </label>
          </div>
          <p>
            Telemetry: <Badge tone="ok">{draft.telemetry_enabled ? "on" : "off"}</Badge> TamuMux ships with telemetry disabled and does not send usage
            or prompts off this machine.
          </p>
          <button type="button" className="primary" disabled={busy} onClick={() => void save()}>
            Save settings
          </button>
        </section>
      ) : (
        <Empty>Settings load after the service starts.</Empty>
      )}

      <section className="card">
        <div className="row">
          <h3>Doctor diagnostics</h3>
          <span className="spacer" />
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              setBusy(true);
              bridge
                .RunDoctor()
                .then(setDoctor)
                .catch((e) => onToast("error", toError(e).message))
                .finally(() => setBusy(false));
            }}
          >
            Run Doctor
          </button>
        </div>
        {doctor ? (
          <ul>
            {doctor.checks.map((c) => (
              <li key={c.name}>
                <Badge tone={c.status === "pass" ? "ok" : c.status === "warn" ? "warn" : "danger"}>{c.status}</Badge> {c.name}: {c.detail}
                {c.resolution ? <span className="muted"> — {c.resolution}</span> : null}
              </li>
            ))}
          </ul>
        ) : (
          <p className="muted">Run Doctor to check IPC, listener, vault, clock, and update trust.</p>
        )}
      </section>

      <section className="card">
        <div className="row">
          <h3>Software updates</h3>
          <span className="spacer" />
          <button
            type="button"
            disabled={busy || applying}
            onClick={() => {
              setBusy(true);
              bridge
                .CheckUpdate()
                .then(onUpdateChange)
                .catch((e) => onToast("error", toError(e).message))
                .finally(() => setBusy(false));
            }}
          >
            Check for updates
          </button>
        </div>
        <p>
          Current version <strong>{update?.current_version || version?.version || "—"}</strong>
          {update?.latest_version ? ` · latest ${update.latest_version}` : ""}
        </p>
        <p>
          Signature trust:{" "}
          <Badge tone={update?.trust_configured ? "ok" : "warn"}>{update ? (update.trust_configured ? "pinned key configured" : "trust not configured") : "unknown"}</Badge>
        </p>
        {update && !update.update_available && !update.diagnostic ? <p>TamuMux is up to date.</p> : null}
        {update?.diagnostic ? <p className="muted">{update.diagnostic}</p> : null}
        {update?.release_notes ? (
          <pre style={{ whiteSpace: "pre-wrap" }}>{update.release_notes}</pre>
        ) : null}
        <div className="row">
          <button
            type="button"
            disabled={!update?.update_available || busy || applying}
            onClick={onApply}
          >
            {applying ? "Updating..." : "Apply update"}
          </button>
          <button type="button" disabled={!update?.can_rollback || busy || applying} onClick={() => setConfirmRollback(true)}>
            Rollback
          </button>
        </div>
      </section>

      {confirmRollback ? (
        <ConfirmDialog
          title="Rollback and accept data-loss risk?"
          confirmLabel="Rollback"
          danger
          onCancel={() => setConfirmRollback(false)}
          onConfirm={() => {
            setConfirmRollback(false);
            setBusy(true);
            bridge
              .RollbackUpdate({ confirm_data_loss: true })
              .then((r) => onToast(r.ok ? "success" : "error", r.message || "Rollback finished"))
              .catch((e) => onToast("error", toError(e).message))
              .finally(() => setBusy(false));
          }}
        >
          <p>Rollback restores the previous verified build. Newer local data written after the backup may be lost. Secrets stay in the OS vault.</p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
