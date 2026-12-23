import { useEffect, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { formatDateTime, matchesQuery } from "../lib/format";
import type { IntegrationStatus, ModelInfo, ServiceStatus } from "../lib/types";
import { Badge, ConfirmDialog, Empty } from "../ui";

const SHELL_EXPORT_SNIPPET = 'export TAMUMUX_LOCAL_API_KEY="$(tamumux keys local-copy 2>/dev/null)"';

export function ConnectionsView({
  bridge,
  integrations,
  models,
  status,
  query,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  integrations: IntegrationStatus[];
  models: ModelInfo[];
  status: ServiceStatus | null;
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [diff, setDiff] = useState<string>("");
  const [busy, setBusy] = useState<string | null>(null);
  const [openCodeModelChoice, setOpenCodeModelChoice] = useState("__all__");
  const [syncServiceEnv, setSyncServiceEnv] = useState(true);
  const [continueModel, setContinueModel] = useState("");
  const [confirmKey, setConfirmKey] = useState(false);

  const chatModels = models.filter((m) => m.supports_chat);
  useEffect(() => {
    if (!continueModel && chatModels.length > 0) {
      setContinueModel(chatModels[0].id);
    }
  }, [chatModels, continueModel]);

  const list = integrations.filter((i) => matchesQuery(query, i.id, i.name, i.notes, i.limitation, i.config_path));
  const opencode = integrations.find((i) => i.id === "opencode");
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

  const installOpenCode = async (target: IntegrationStatus, dryRun: boolean) => {
    const modelIds =
      openCodeModelChoice === "__all__"
        ? chatModels.length
          ? chatModels.map((m) => m.id)
          : undefined
        : [openCodeModelChoice];
    const req = {
      dry_run: dryRun,
      config_path: target.config_path,
      model_ids: modelIds,
      sync_service_env: !dryRun && syncServiceEnv,
    };
    const res = await bridge.InstallIntegration("opencode", req);
    setDiff(res.diff || res.message || "");
    if (!dryRun) {
      onToast("success", res.message || "OpenCode configured with plugin");
    } else {
      onToast("info", res.message || "Preview generated");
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
        TamuMux binds only to 127.0.0.1. Clients that send custom-endpoint traffic from cloud servers cannot reach this gateway. TamuMux never opens
        public tunnels.
      </p>

      <section className="card" data-testid="bundled-plugins">
        <div className="row">
          <h3>Bundled Plugins &amp; One-Click Setup</h3>
          <span className="spacer" />
          <Badge tone={opencode?.plugin_installed ? "ok" : "info"}>
            {opencode?.plugin_installed ? "Plugin installed" : "Available"}
          </Badge>
        </div>
        <p className="muted">
          <strong>opencode-tamumux</strong> — read-only gateway health check &amp; <code>/tamumux-status</code> slash command. Model-callable shell
          tools remain restricted to read-only TamuMux commands.
        </p>
        {opencode?.plugin_path ? <p className="muted">Path: {opencode.plugin_path}</p> : null}
        {opencode && !opencode.supported && opencode.limitation ? <p className="muted">{opencode.limitation}</p> : null}
        <div className="row">
          <button
            type="button"
            className="primary"
            disabled={!opencode?.supported || busy === "opencode"}
            onClick={() => opencode && void run("opencode", () => installOpenCode(opencode, false))}
          >
            Install Plugin &amp; Connect OpenCode
          </button>
        </div>
      </section>

      {list.map((i) => (
        <article key={i.id} className="card" data-testid={`client-${i.id}`}>
          <div className="row">
            <h3>{i.name}</h3>
            <Badge tone={i.detected ? "ok" : "default"}>{i.detected ? "Detected" : "Not detected"}</Badge>
            {i.version ? <Badge>{i.version}</Badge> : null}
            <Badge tone={i.supported ? "ok" : "danger"}>{i.supported ? "Supported" : "Unsupported"}</Badge>
            <Badge tone={i.configured ? "ok" : "default"}>{i.configured ? "Configured" : "Not configured"}</Badge>
            {i.id === "opencode" ? (
              <Badge tone={i.plugin_installed ? "ok" : "warn"}>{i.plugin_installed ? "Plugin installed" : "Plugin not installed"}</Badge>
            ) : null}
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
          {i.id === "opencode" && i.plugin_path ? <p className="muted">Plugin: {i.plugin_path}</p> : null}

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
                  <input type="checkbox" checked={syncServiceEnv} onChange={(e) => setSyncServiceEnv(e.target.checked)} />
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

          {i.id === "cline" || i.id === "generic" ? (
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
                <button type="button" onClick={() => setConfirmKey(true)}>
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

          <div className="row">
            {i.id === "opencode" ? (
              <>
                <button
                  type="button"
                  className="primary"
                  disabled={!i.supported || busy === i.id}
                  onClick={() => run(i.id, () => installOpenCode(i, false))}
                >
                  {i.configured && i.plugin_installed ? "Sync Models & Repair" : "Install Plugin & Connect"}
                </button>
                <button type="button" disabled={!i.supported || busy === i.id} onClick={() => run(i.id, () => installOpenCode(i, true))}>
                  Preview diff
                </button>
              </>
            ) : (
              <button
                type="button"
                className="primary"
                disabled={!i.supported || busy === i.id}
                onClick={() =>
                  run(i.id, async () => {
                    const req = {
                      dry_run: true,
                      config_path: i.config_path,
                      model_id: i.id === "continue" ? continueModel || undefined : undefined,
                    };
                    const preview = await bridge.InstallIntegration(i.id, req);
                    setDiff(preview.diff || preview.message || "");
                    const res = await bridge.InstallIntegration(i.id, { ...req, dry_run: false });
                    onToast("success", res.message || `${i.name} configured`);
                  })
                }
              >
                {i.configured ? "Repair" : "Configure / Connect"}
              </button>
            )}
            <button
              type="button"
              disabled={!i.supported || busy === i.id}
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

      {confirmKey ? (
        <ConfirmDialog
          title="Copy local key?"
          confirmLabel="Copy key to clipboard"
          onCancel={() => setConfirmKey(false)}
          onConfirm={() => {
            setConfirmKey(false);
            void bridge
              .GetLocalKey(true)
              .then((res) => onToast("success", `Local key copied (${res.masked}). It is not shown in this window.`))
              .catch((e) => onToast("error", toError(e).message));
          }}
        >
          <p>The full local bearer key is placed on your clipboard and never rendered in this window.</p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
