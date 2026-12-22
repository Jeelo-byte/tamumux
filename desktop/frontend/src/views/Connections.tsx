import { useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { formatDateTime, matchesQuery } from "../lib/format";
import type { IntegrationStatus } from "../lib/types";
import { Badge, Empty } from "../ui";

export function ConnectionsView({
  bridge,
  integrations,
  query,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  integrations: IntegrationStatus[];
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [diff, setDiff] = useState<string>("");
  const [busy, setBusy] = useState<string | null>(null);
  const list = integrations.filter((i) => matchesQuery(query, i.id, i.name, i.notes, i.limitation, i.config_path));

  const run = async (id: string, fn: () => Promise<void>) => {
    setBusy(id);
    try {
      await fn();
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(null);
    }
  };

  if (!list.length) return <Empty>No matching clients.</Empty>;

  return (
    <div className="stack">
      <p className="muted">
        TamuMux binds only to 127.0.0.1. Clients that send custom-endpoint traffic from cloud servers cannot reach this gateway. TamuMux never opens
        public tunnels.
      </p>
      {list.map((i) => (
        <article key={i.id} className="card" data-testid={`client-${i.id}`}>
          <div className="row">
            <h3>{i.name}</h3>
            <Badge tone={i.detected ? "ok" : "default"}>{i.detected ? "Detected" : "Not detected"}</Badge>
            {i.version ? <Badge>{i.version}</Badge> : null}
            <Badge tone={i.supported ? "ok" : "danger"}>{i.supported ? "Supported" : "Unsupported"}</Badge>
            <Badge tone={i.configured ? "ok" : "default"}>{i.configured ? "Configured" : "Not configured"}</Badge>
          </div>
          <div className="row">
            <Badge tone={i.self_test_passed ? "ok" : "warn"}>{i.self_test_passed ? "Gateway Self-Test passed" : "Gateway Self-Test not run"}</Badge>
            <Badge tone={i.client_traffic_seen ? "ok" : "default"}>
              {i.client_traffic_seen ? `Confirmed Client Traffic ${formatDateTime(i.last_client_traffic_at)}` : "No confirmed client traffic yet"}
            </Badge>
            <Badge tone={i.supports_streaming ? "info" : "default"}>{i.supports_streaming ? "stream" : "no stream"}</Badge>
            <Badge tone={i.supports_tools ? "info" : "default"}>{i.supports_tools ? "tools" : "no tools"}</Badge>
            <Badge tone="info">models</Badge>
          </div>
          {i.notes ? <p className="muted">{i.notes}</p> : null}
          {i.limitation ? (
            <p role="note">
              <strong>Limitation:</strong> {i.limitation}
            </p>
          ) : null}
          {i.config_path ? <p className="muted">Config: {i.config_path}</p> : null}
          <div className="row">
            <button
              type="button"
              className="primary"
              disabled={!i.supported || busy === i.id}
              onClick={() =>
                run(i.id, async () => {
                  const preview = await bridge.InstallIntegration(i.id, { dry_run: true, config_path: i.config_path });
                  setDiff(preview.diff || preview.message || "");
                  const res = await bridge.InstallIntegration(i.id, { dry_run: false, config_path: i.config_path });
                  onToast("success", res.message || `${i.name} configured`);
                })
              }
            >
              {i.configured ? "Repair" : "Configure / Connect"}
            </button>
            <button
              type="button"
              disabled={!i.supported || busy === i.id}
              onClick={() =>
                run(i.id, async () => {
                  const st = await bridge.VerifyIntegration(i.id);
                  onToast(st.self_test_passed ? "success" : "warning", `${i.name}: gateway self-test ${st.self_test_passed ? "passed" : "failed"}. This is not confirmed client traffic.`);
                })
              }
            >
              Verify with local request
            </button>
            <button
              type="button"
              disabled={!i.configured || busy === i.id}
              onClick={() =>
                run(i.id, async () => {
                  const res = await bridge.RemoveIntegration(i.id, { config_path: i.config_path });
                  onToast("success", res.message || `${i.name} disconnected`);
                })
              }
            >
              Disconnect
            </button>
          </div>
        </article>
      ))}
      {diff ? (
        <section className="card">
          <h3>Config preview</h3>
          <pre>{diff}</pre>
        </section>
      ) : null}
    </div>
  );
}
