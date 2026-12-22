import { useEffect, useState } from "react";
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
  query,
  liveTick,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  audit: AuditEvent[];
  settings: Settings | null;
  version: VersionInfo | null;
  query: string;
  liveTick: number;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [filter, setFilter] = useState("");
  const [draft, setDraft] = useState<Settings | null>(settings);
  const [doctor, setDoctor] = useState<DoctorReport | null>(null);
  const [update, setUpdate] = useState<UpdateCheckResult | null>(null);
  const [confirmRollback, setConfirmRollback] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setDraft(settings);
  }, [settings, liveTick]);

  const needle = filter || query;
  const rows = audit.filter((a) => matchesQuery(needle, a.message_redacted, a.category, a.level, a.credential_alias, a.model, a.reason_code, a.local_request_id));

  const save = async () => {
    if (!draft) return;
    setBusy(true);
    try {
      await bridge.UpdateSettings({ ...draft, telemetry_enabled: false });
      onToast("success", "Settings saved");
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
          <h3>Live redacted decision log</h3>
          <Badge tone="ok">SSE auto-update</Badge>
          <span className="spacer" />
          <input aria-label="Filter activity log" placeholder="Search decisions…" value={filter} onChange={(e) => setFilter(e.target.value)} style={{ maxWidth: 260 }} />
        </div>
        {rows.length === 0 ? (
          <Empty>No matching audit events.</Empty>
        ) : (
          <div className="table-wrap">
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
          <div className="grid three">
            <label>
              Inference port
              <input type="number" value={draft.inference_port} onChange={(e) => setDraft({ ...draft, inference_port: Number(e.target.value) })} />
            </label>
            <label>
              Reset timezone
              <input value={draft.default_reset_timezone} onChange={(e) => setDraft({ ...draft, default_reset_timezone: e.target.value })} />
            </label>
            <label>
              Log retention days
              <input type="number" value={draft.log_retention_days} onChange={(e) => setDraft({ ...draft, log_retention_days: Number(e.target.value) })} />
            </label>
            <label>
              Log max rows
              <input type="number" value={draft.log_max_rows} onChange={(e) => setDraft({ ...draft, log_max_rows: Number(e.target.value) })} />
            </label>
            <label className="inline">
              <input type="checkbox" checked={draft.start_at_login} onChange={(e) => setDraft({ ...draft, start_at_login: e.target.checked })} />
              Start at login
            </label>
            <label className="inline">
              <input type="checkbox" checked={draft.auto_check_updates} onChange={(e) => setDraft({ ...draft, auto_check_updates: e.target.checked })} />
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
            disabled={busy}
            onClick={() => {
              setBusy(true);
              bridge
                .CheckUpdate()
                .then(setUpdate)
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
        {update?.diagnostic ? <p className="muted">{update.diagnostic}</p> : null}
        {update?.release_notes ? (
          <pre style={{ whiteSpace: "pre-wrap" }}>{update.release_notes}</pre>
        ) : null}
        <div className="row">
          <button
            type="button"
            disabled={!update?.update_available || busy}
            onClick={() => {
              setBusy(true);
              bridge
                .ApplyUpdate({ version: update?.latest_version })
                .then((r) => onToast(r.ok ? "success" : "warning", r.message || r.warning || "Update applied"))
                .catch((e) => onToast("error", toError(e).message))
                .finally(() => setBusy(false));
            }}
          >
            Apply update
          </button>
          <button type="button" disabled={!update?.can_rollback} onClick={() => setConfirmRollback(true)}>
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
