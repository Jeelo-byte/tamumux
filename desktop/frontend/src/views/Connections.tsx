import { useEffect, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { anthropicURL, formatDateTime, matchesQuery } from "../lib/format";
import type { IntegrationStatus, ModelInfo, ServiceStatus } from "../lib/types";
import { Badge, Empty, Modal } from "../ui";

const SHELL_EXPORT_SNIPPET = 'export TAMUMUX_LOCAL_API_KEY="$(tamumux keys local-copy 2>/dev/null)"';

export function ConnectionsView({
  onCopyKey,
  bridge,
  integrations,
  models,
  status,
  query,
  onToast,
  onRefresh,
}: {
  onCopyKey: () => void;
  bridge: Bridge;
  integrations: IntegrationStatus[];
  models: ModelInfo[];
  status: ServiceStatus | null;
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [preview, setPreview] = useState<{ title: string; text: string } | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [openCodeModelChoice, setOpenCodeModelChoice] = useState("__all__");
  const [syncServiceEnv, setSyncServiceEnv] = useState(true);
  const [continueModel, setContinueModel] = useState("");

  const chatModels = models.filter((m) => m.supports_chat);
  useEffect(() => {
    if (!continueModel && chatModels.length > 0) {
      setContinueModel(chatModels[0].id);
    }
  }, [chatModels, continueModel]);

  const list = integrations.filter((i) => matchesQuery(query, i.id, i.name, i.notes, i.limitation, i.config_path));
  const manual = (id: string) => ["generic", "cline", "roo-code"].includes(id);
  const groups = [
    { name: "Automatic configuration", clients: list.filter((i) => i.supported && !manual(i.id)) },
    { name: "Manual setup", clients: list.filter((i) => i.supported && manual(i.id)) },
    { name: "Localhost limitations", clients: list.filter((i) => !i.supported) },
  ];
  const inferenceURL = status?.inference_url || "http://127.0.0.1:4000/v1";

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

  const install = async (client: IntegrationStatus, dryRun: boolean) => {
    const { id, name } = client;
    const ids =
      id === "opencode" && openCodeModelChoice !== "__all__" ? [openCodeModelChoice] : chatModels.map((model) => model.id);
    const res = await bridge.InstallIntegration(id, {
      dry_run: dryRun,
      config_path: client.config_path,
      model_id: id === "continue" ? continueModel || undefined : undefined,
      model_ids: (id === "opencode" || id === "zed") && ids.length ? ids : undefined,
      sync_service_env: id === "opencode" && !dryRun && syncServiceEnv,
    });
    if (dryRun || manual(id)) {
      setPreview({
        title: name + (manual(id) ? " setup" : " config preview"),
        text: res.diff || res.message || "No changes needed.",
      });
    } else {
      onToast("success", name + " setup complete");
      if (res.message) setPreview({ title: name + " setup", text: res.message });
    }
  };

  const copyText = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text);
      onToast("success", `${label} copied`);
    } catch {
      onToast("warning", `Could not copy ${label} automatically; copy from the snippet box.`);
    }
  };

  if (!list.length) return <Empty>No matching clients.</Empty>;

  return (
    <div className="stack">
      <p className="muted">
        TamuMux binds only to 127.0.0.1. Clients that send custom-endpoint traffic from cloud servers cannot reach this gateway.
        TamuMux never opens public tunnels.
      </p>

      {groups.map(
        ({ name, clients }) =>
          clients.length > 0 && (
            <section className="stack" key={name}>
              <h3>{name}</h3>
              <div className="grid clients">
                {clients.map((i) => (
                  <article key={i.id} className="card stack client" data-testid={`client-${i.id}`}>
                    <div className="row">
                      <h4>{i.name}</h4>
                      {i.version && <span className="small muted">{i.version}</span>}
                      <span className="spacer" />
                      <Badge tone={!i.supported ? "warn" : i.configured ? "ok" : "default"}>
                        {!i.supported ? "Unsupported" : i.configured ? "Configured" : i.detected ? "Detected" : "Not detected"}
                      </Badge>
                    </div>
                    {i.id === "claude-code" && (
                      <div className="protocol">
                        <strong>Anthropic Messages · /v1/messages</strong>
                        <div>
                          Base URL <code>{anthropicURL(status)}</code>
                        </div>
                      </div>
                    )}
                    {i.id === "opencode" && (
                      <div className="row small">
                        <Badge tone={i.plugin_installed ? "ok" : "warn"}>
                          {i.plugin_installed ? "Plugin installed" : "Plugin not installed"}
                        </Badge>
                        Read-only <code>/tamumux-status</code> plugin
                      </div>
                    )}
                    {i.supported && (
                      <div className="stack client-status small">
                        <div className="row">
                          <span className={i.self_test_passed ? "success" : "muted"}>
                            {i.self_test_passed ? "Gateway Self-Test passed" : "Gateway Self-Test not run"}
                          </span>
                          <span className="spacer" />
                          <span className="muted">
                            {i.supports_streaming ? "stream" : "no stream"} · {i.supports_tools ? "tools" : "no tools"}
                          </span>
                        </div>
                        <span className={i.client_traffic_seen ? "success" : "muted"}>
                          {i.client_traffic_seen
                            ? `Confirmed Client Traffic ${formatDateTime(i.last_client_traffic_at)}`
                            : "No confirmed client traffic yet"}
                        </span>
                      </div>
                    )}
                    {i.notes ? <p className="muted">{i.notes}</p> : null}
                    {i.limitation ? (
                      <p role="note">
                        <strong>Limitation:</strong> {i.limitation}
                      </p>
                    ) : null}
                    {i.config_path && (
                      <details className="muted small">
                        <summary>Configuration paths</summary>
                        <code>{i.config_path}</code>
                        {i.plugin_path && (
                          <p>
                            Plugin <code>{i.plugin_path}</code>
                          </p>
                        )}
                      </details>
                    )}

                    {i.id === "opencode" ? (
                      <div className="stack" style={{ marginTop: 8, marginBottom: 8 }}>
                        <div className="grid two">
                          <label>
                            Models to sync
                            <select value={openCodeModelChoice} onChange={(e) => setOpenCodeModelChoice(e.target.value)}>
                              <option value="__all__">All discovered models ({chatModels.length})</option>
                              {chatModels.map((m) => (
                                <option key={m.id} value={m.id}>
                                  {m.id}
                                </option>
                              ))}
                            </select>
                          </label>
                          <label className="inline" style={{ alignSelf: "end" }}>
                            <input
                              type="checkbox"
                              checked={syncServiceEnv}
                              onChange={(e) => setSyncServiceEnv(e.target.checked)}
                            />
                            Sync local key to OpenCode service &amp; reload
                          </label>
                        </div>
                        <div className="row">
                          <code style={{ flex: 1, overflow: "auto" }}>{SHELL_EXPORT_SNIPPET}</code>
                          <button type="button" onClick={() => void copyText(SHELL_EXPORT_SNIPPET, "Shell export snippet")}>
                            Copy shell snippet
                          </button>
                        </div>
                      </div>
                    ) : null}

                    {i.id === "continue" ? (
                      <div className="stack" style={{ marginTop: 8, marginBottom: 8 }}>
                        {chatModels.length > 0 ? (
                          <label>
                            Continue model
                            <select value={continueModel} onChange={(e) => setContinueModel(e.target.value)}>
                              {chatModels.map((m) => (
                                <option key={m.id} value={m.id}>
                                  {m.id}
                                </option>
                              ))}
                            </select>
                          </label>
                        ) : (
                          <label>
                            Continue model ID
                            <input
                              value={continueModel}
                              onChange={(e) => setContinueModel(e.target.value)}
                              placeholder="Enter exact model ID from Models list"
                            />
                          </label>
                        )}
                      </div>
                    ) : null}

                    {manual(i.id) ? (
                      <div className="stack" style={{ marginTop: 8, marginBottom: 8 }}>
                        <p className="muted">
                          Base URL: <strong>{inferenceURL}</strong>
                        </p>
                        <div className="row">
                          <button
                            type="button"
                            onClick={() =>
                              run(i.id, async () => {
                                const url = await bridge.CopyEndpointURL();
                                onToast("success", `Base URL copied: ${url}`);
                              })
                            }
                          >
                            Copy Base URL
                          </button>
                          <button type="button" onClick={onCopyKey}>
                            Copy Local Key
                          </button>
                        </div>
                        {i.id === "generic" ? (
                          <pre>{`export OPENAI_BASE_URL="${inferenceURL}"\nexport OPENAI_API_KEY="$TAMUMUX_LOCAL_API_KEY"\ncurl -sS "$OPENAI_BASE_URL/models" -H "Authorization: Bearer $OPENAI_API_KEY"`}</pre>
                        ) : (
                          <pre>{`API Provider: OpenAI Compatible\nBase URL: ${inferenceURL}\nAPI Key: <local key from Copy Local Key>`}</pre>
                        )}
                      </div>
                    ) : null}

                    {i.supported && (
                      <div className="row ruled" data-testid={i.id === "opencode" ? "bundled-plugins" : undefined}>
                        <button
                          type="button"
                          className="primary"
                          disabled={!!busy}
                          onClick={() => void run(i.id, () => install(i, false))}
                        >
                          {manual(i.id)
                            ? "Setup instructions"
                            : i.id === "opencode"
                              ? i.configured && i.plugin_installed
                                ? "Sync Models & Repair"
                                : "Install Plugin & Connect OpenCode"
                              : i.configured
                                ? "Repair"
                                : i.id === "continue"
                                  ? "Configure / Connect"
                                  : "Set up"}
                        </button>
                        {!manual(i.id) && (
                          <button type="button" disabled={!!busy} onClick={() => void run(i.id, () => install(i, true))}>
                            Preview diff
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={!!busy}
                          onClick={() =>
                            run(i.id, async () => {
                              const st = await bridge.VerifyIntegration(i.id);
                              onToast(
                                st.self_test_passed ? "success" : "warning",
                                `${i.name}: gateway self-test ${st.self_test_passed ? "passed" : "failed"}. This is not confirmed client traffic.`,
                              );
                            })
                          }
                        >
                          Verify with local request
                        </button>
                        <button
                          type="button"
                          disabled={(!manual(i.id) && !i.configured) || !!busy}
                          onClick={() =>
                            run(i.id, async () => {
                              const res = await bridge.RemoveIntegration(i.id, { config_path: i.config_path });
                              onToast(manual(i.id) ? "info" : "success", res.message || `${i.name} disconnected`);
                            })
                          }
                        >
                          Disconnect
                        </button>
                      </div>
                    )}
                  </article>
                ))}
              </div>
            </section>
          ),
      )}
      {preview && (
        <Modal title={preview.title} onClose={() => setPreview(null)}>
          <pre>{preview.text}</pre>
          <button type="button" onClick={() => setPreview(null)}>
            Close
          </button>
        </Modal>
      )}
    </div>
  );
}
