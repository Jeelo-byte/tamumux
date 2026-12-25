import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { getBridge, isDaemonUnreachable, toError, type Bridge } from "./lib/bridge";
import type {
  Account,
  AuditEvent,
  BucketStatus,
  ConnectionState,
  Credential,
  DesktopInfo,
  IntegrationStatus,
  ModelInfo,
  Owner,
  PoolGroupSummary,
  RequestRecord,
  RoutingPolicy,
  ServiceStatus,
  Settings,
  UpdateCheckResult,
  VersionInfo,
} from "./lib/types";
import logo from "./assets/icon.svg";
import { formatTokens, todayTokens } from "./lib/format";
import { ConfirmDialog, Icon, Modal, Toasts, type ToastItem } from "./ui";
import { AccountsView } from "./views/Accounts";
import { ActivityView } from "./views/Activity";
import { ConnectionsView } from "./views/Connections";
import { OverviewView } from "./views/Overview";
import { RoutingView } from "./views/Routing";
import { UsageView } from "./views/Usage";

export type ViewId = "overview" | "accounts" | "routing" | "usage" | "connections" | "activity";

export type Destination = { quickAdd?: boolean; bucketId?: string; search?: string };

const VIEWS: { id: ViewId; label: string; key: string }[] = [
  { id: "overview", label: "Overview", key: "1" },
  { id: "accounts", label: "Accounts & Keys", key: "2" },
  { id: "routing", label: "Routing & Limits", key: "3" },
  { id: "usage", label: "Usage", key: "4" },
  { id: "connections", label: "Connections", key: "5" },
  { id: "activity", label: "Activity & Settings", key: "6" },
];

function isTypingTarget(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false;
  const tag = el.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || el.isContentEditable;
}

function resolveTheme(pref: string): "dark" | "light" {
  if (pref === "light" || pref === "dark") return pref;
  return window.matchMedia?.("(prefers-color-scheme: light)").matches ? "light" : "dark";
}

function isDevVersion(v?: string): boolean {
  const s = (v ?? "").trim().toLowerCase();
  return !s || s === "dev" || s.startsWith("dev") || s.endsWith("-dev") || s.includes("-dev.") || s === "0.0.0";
}

function formatVersionLabel(v?: string): string {
  const s = (v ?? "").trim();
  if (!s) return "unknown";
  return s.startsWith("v") || s.startsWith("V") ? s : `v${s}`;
}

export default function App({ demo = false, bridge: injected }: { demo?: boolean; bridge?: Bridge }) {
  const bridge = useMemo(() => injected ?? getBridge(), [injected]);
  const searchRef = useRef<HTMLInputElement>(null);
  const toastSeq = useRef(1);
  const themeHydrated = useRef(false);
  const autoCheckedRef = useRef(false);

  const viewRef = useRef<ViewId>("overview");
  const [view, setView] = useState<ViewId>("overview");
  const [query, setQuery] = useState("");
  const [themePref, setThemePref] = useState("dark");
  const [theme, setTheme] = useState<"dark" | "light">("dark");
  const [helpOpen, setHelpOpen] = useState(false);
  const [keyConfirm, setKeyConfirm] = useState(false);
  const [stopServiceConfirm, setStopServiceConfirm] = useState(false);
  const [stopQuitConfirm, setStopQuitConfirm] = useState(false);
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [destination, setDestination] = useState<Destination>({});
  const navigate = useCallback((id: ViewId, target: Destination = {}) => {
    setQuery(target.search ?? "");
    setDestination(target);
    viewRef.current = id;
    setView(id);
    const main = document.getElementById("main");
    if (main) main.scrollTop = 0;
  }, []);

  const [status, setStatus] = useState<ServiceStatus | null>(null);
  const [connection, setConnection] = useState<ConnectionState | null>(null);
  const [desktop, setDesktop] = useState<DesktopInfo | null>(null);
  const [owners, setOwners] = useState<Owner[]>([]);
  const [groups, setGroups] = useState<PoolGroupSummary[]>([]);
  const [buckets, setBuckets] = useState<BucketStatus[]>([]);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [policy, setPolicy] = useState<RoutingPolicy | null>(null);
  const [models, setModels] = useState<ModelInfo[]>([]);
  const [requests, setRequests] = useState<RequestRecord[]>([]);
  const [audit, setAudit] = useState<AuditEvent[]>([]);
  const [integrations, setIntegrations] = useState<IntegrationStatus[]>([]);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [version, setVersion] = useState<VersionInfo | null>(null);
  const [updateInfo, setUpdateInfo] = useState<UpdateCheckResult | null>(null);
  const [updateDismissed, setUpdateDismissed] = useState(false);
  const [updateConfirmOpen, setUpdateConfirmOpen] = useState(false);
  const [applyingUpdate, setApplyingUpdate] = useState(false);
  const [updateFailure, setUpdateFailure] = useState("");
  const seenFailure = useRef("");

  const showUpdate = useCallback((result: UpdateCheckResult | null) => {
    setUpdateInfo(result);
    if (result?.last_failure && result.last_failure !== seenFailure.current) {
      seenFailure.current = result.last_failure;
      setUpdateFailure(result.last_failure);
    }
  }, []);

  const toast = useCallback((level: string, message: string) => {
    const id = toastSeq.current++;
    setToasts((prev) => [...prev.slice(-4), { id, level, message }]);
    window.setTimeout(() => setToasts((prev) => prev.filter((t) => t.id !== id)), 5000);
  }, []);

  const applyTheme = useCallback(
    (pref: string) => {
      const resolved = resolveTheme(pref);
      setThemePref(pref);
      setTheme(resolved);
      document.documentElement.setAttribute("data-theme", resolved);
      void bridge.SetWindowTheme(pref).catch(() => undefined);
    },
    [bridge],
  );

  const refresh = useCallback(async (opts?: { includeIntegrations?: boolean }) => {
    const includeIntegrations = opts?.includeIntegrations ?? true;
    setError(null);
    try {
      const [st, conn, info, ver] = await Promise.all([
        bridge.GetStatus(),
        bridge.GetConnectionState(),
        bridge.GetDesktopInfo(),
        bridge.GetVersion(),
      ]);
      setStatus(st);
      setConnection(conn);
      setDesktop(info);
      if (info.update_failure && info.update_failure !== seenFailure.current) {
        seenFailure.current = info.update_failure;
        setUpdateFailure(info.update_failure);
      }
      setVersion(ver);
      if (!st.running) {
        setLoading(false);
        return;
      }
      const [own, grp, bkt, acc, cred, pol, mods, reqs, logs, ints, sett] = await Promise.all([
        bridge.ListOwners(),
        bridge.ListGroups().catch(() => []),
        bridge.ListBuckets(),
        bridge.ListAccounts(),
        bridge.ListCredentials(),
        bridge.GetRoutingPolicy(),
        bridge.ListModels(false),
        bridge.ListRequests(50),
        bridge.ListAuditEvents(200, ""),
        includeIntegrations ? bridge.ListIntegrations() : Promise.resolve(null),
        bridge.GetSettings(),
      ]);
      setOwners(own ?? []);
      setGroups(grp ?? []);
      setBuckets(bkt ?? []);
      setAccounts(acc ?? []);
      setCredentials(cred ?? []);
      setPolicy(pol);
      setModels(mods ?? []);
      setRequests(reqs ?? []);
      setAudit(logs ?? []);
      if (ints !== null) {
        setIntegrations(ints ?? []);
      }
      setSettings(sett);
      if (sett?.theme && !themeHydrated.current) {
        themeHydrated.current = true;
        applyTheme(sett.theme === "system" ? "system" : sett.theme);
      }
    } catch (e) {
      const msg = toError(e).message;
      setError(msg);
      if (isDaemonUnreachable(e)) {
        setStatus((prev) => (prev ? { ...prev, running: false } : prev));
      }
    } finally {
      setLoading(false);
    }
  }, [applyTheme, bridge]);

  useEffect(() => {
    document.documentElement.setAttribute("data-theme", theme);
  }, [theme]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  useEffect(() => {
    if (autoCheckedRef.current) return;
    if (loading || !status?.running || !settings || !version) return;
    autoCheckedRef.current = true;
    if (demo || !settings.auto_check_updates || isDevVersion(version.version)) return;
    void bridge
      .CheckUpdate()
      .then((res) => {
        showUpdate(res);
      })
      .catch(() => undefined);
  }, [bridge, demo, loading, settings, showUpdate, status?.running, version]);

  useEffect(() => {
    if (view === "connections" && status?.running) {
      void bridge
        .ListIntegrations()
        .then((ints) => setIntegrations(ints ?? []))
        .catch(() => undefined);
    }
  }, [bridge, status?.running, view]);

  useEffect(() => {
    const offEvent = bridge.onEvent((ev) => {
      const includeIntegrations =
        ev.type === "integration" || ev.type === "resync" || viewRef.current === "connections";
      void refresh({ includeIntegrations });
    });
    const offConn = bridge.onConnection((st) => {
      setConnection(st);
      if (!st.connected) void refresh();
    });
    const offNotice = bridge.onNotice((n) => toast(n.level, n.message));
    const offMenu = bridge.onMenu((action) => {
      if (action.startsWith("nav:")) {
        const id = action.slice(4) as ViewId;
        if (VIEWS.some((v) => v.id === id)) navigate(id);
        return;
      }
      if (action === "refresh") void refresh();
      if (action === "toggle-theme") applyTheme(theme === "dark" ? "light" : "dark");
      if (action === "shortcuts") setHelpOpen(true);
      if (action === "copy-local-key") setKeyConfirm(true);
      if (action === "start-service") {
        void bridge
          .StartService()
          .then(() => refresh())
          .then(() => toast("success", "Service started"))
          .catch((e) => toast("error", toError(e).message));
      }
      if (action === "stop-service") setStopServiceConfirm(true);
      if (action === "stop-service-quit") setStopQuitConfirm(true);
      if (action === "export:csv" || action === "export:json") {
        const format = action.endsWith("json") ? "json" : "csv";
        void bridge
          .ExportUsage({ range: "today" }, format)
          .then((r) => toast(r.saved ? "success" : "info", r.saved ? `Exported ${format}` : "Export cancelled"))
          .catch((e) => toast("error", toError(e).message));
      }
      if (action === "run-doctor") {
        navigate("activity");
        void bridge.RunDoctor().then((r) => toast(r.ok ? "success" : "warning", r.ok ? "Doctor checks passed" : "Doctor found issues"));
      }
      if (action === "check-updates") {
        navigate("activity");
        void bridge
          .CheckUpdate()
          .then((r) => {
            showUpdate(r);
            setUpdateDismissed(false);
            if (r.update_available) {
              toast("info", `Update ${r.latest_version} available`);
              return;
            }
            if (r.diagnostic) {
              toast("warning", r.diagnostic);
              return;
            }
            toast("success", "You are up to date");
          })
          .catch((e) => toast("error", toError(e).message));
      }
    });
    return () => {
      offEvent();
      offConn();
      offNotice();
      offMenu();
    };
  }, [applyTheme, bridge, refresh, showUpdate, theme, toast, navigate]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        if (e.target === searchRef.current) {
          setQuery("");
          searchRef.current?.blur();
        }
        setHelpOpen(false);
        setKeyConfirm(false);
        setStopServiceConfirm(false);
        setStopQuitConfirm(false);
        setUpdateConfirmOpen(false);
        return;
      }
      if (isTypingTarget(e.target) || document.querySelector('[role="dialog"]')) return;
      if (e.key === "?" || (e.key === "/" && e.shiftKey)) {
        e.preventDefault();
        setHelpOpen(true);
        return;
      }
      if (e.key === "/") {
        e.preventDefault();
        searchRef.current?.focus();
        return;
      }
      if (e.key === "r" && !e.metaKey && !e.ctrlKey) {
        e.preventDefault();
        void refresh();
        toast("info", "Refreshed");
        return;
      }
      const hit = VIEWS.find((v) => v.key === e.key);
      if (hit && !e.metaKey && !e.ctrlKey && !e.altKey) {
        e.preventDefault();
        navigate(hit.id);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [refresh, toast, navigate]);

  const offline = !status?.running || connection?.connected === false;
  const current = VIEWS.find((v) => v.id === view)!;

  const startService = async () => {
    try {
      await bridge.StartService();
      toast("success", "Service started");
      await refresh();
    } catch (e) {
      toast("error", toError(e).message);
    }
  };

  return (
    <div className="app-shell">
      <a className="skip-link" href="#main">
        Skip to content
      </a>
      <aside className="sidebar">
        <div className="brand">
          <img className="brand-mark" src={logo} alt="" aria-hidden="true" width={32} height={32} />
          <div>
            <h1>TamuMux</h1>
            <p>{desktop?.profile ? `${desktop.profile} profile` : "local gateway"}</p>
          </div>
        </div>
        <nav className="nav" aria-label="Primary">
          {VIEWS.map((v) => (
            <button key={v.id} type="button" title={v.label} aria-keyshortcuts={v.key} aria-current={view === v.id ? "page" : undefined} onClick={() => navigate(v.id)}>
              <Icon name={v.id} /><span>{v.label}</span>
              <kbd aria-hidden="true" data-key={v.key} />
            </button>
          ))}
        </nav>
        <div className="sidebar-foot">
          <div className="gateway-status">
            <div className="row">
              <span className={offline ? "offline" : "online"}><i />{loading ? "Loading" : offline ? "Offline" : "Online"}</span>
              {!offline && <span>{status?.active_in_flight ?? 0} active</span>}
            </div>
            <div className="token-count"><Icon name="tokens" size={15} />{offline ? "—" : formatTokens(todayTokens(status))} tokens today</div>
          </div>
          <p className="muted">Closing this window keeps the service running.</p>
        </div>
      </aside>
      <div className="main">
        <header className="topbar">
          <h2>{current.label}</h2>
          <div className="search">
            <Icon name="search" size={16} />
            <input ref={searchRef} type="search" placeholder="Search this view" aria-label="Search this view"
              value={query} onChange={(e) => setQuery(e.target.value)} />
            {!query && <kbd>/</kbd>}
          </div>
          <button type="button" className="icon-button" onClick={() => applyTheme(theme === "dark" ? "light" : "dark")} aria-label="Toggle dark and light theme" title="Toggle theme">
            <Icon name={theme === "dark" ? "sun" : "moon"} />
          </button>
          <button type="button" className="icon-button" onClick={() => setHelpOpen(true)} aria-label="Keyboard shortcuts" title="Keyboard shortcuts"><Icon name="help" /></button>
        </header>

        {demo || bridge.kind === "mock" ? (
          <div className="banner demo" role="status">
            Demo data — not connected to tamumuxd. Actions stay in this preview.
          </div>
        ) : null}

        {offline && !loading ? (
          <div className="banner warn" role="alert">
            <div>
              <strong>Service offline.</strong> {connection?.error || error || "tamumuxd is not running. IDE clients on 127.0.0.1 cannot connect."}
            </div>
            <button type="button" className="primary" onClick={() => void startService()}>
              Start Service
            </button>
          </div>
        ) : null}

        {loading ? <div className="content muted">Loading TamuMux…</div> : null}

        {updateFailure ? (
          <div className="banner warn" role="alert">
            <div style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{updateFailure}</div>
            <button type="button" onClick={() => setUpdateFailure("")}>Dismiss</button>
          </div>
        ) : null}

        {updateInfo?.update_available && !updateDismissed ? (
          <div className="banner info" role="status" data-testid="update-banner">
            <div>
              <strong>Update available:</strong> {formatVersionLabel(updateInfo.latest_version)} (current{" "}
              {formatVersionLabel(updateInfo.current_version || version?.version)})
            </div>
            <div className="row">
              <button
                type="button"
                className="primary"
                disabled={applyingUpdate}
                onClick={() => setUpdateConfirmOpen(true)}
              >
                {applyingUpdate ? "Updating…" : "Update now"}
              </button>
              <button type="button" onClick={() => navigate("activity")}>
                Release notes
              </button>
              <button type="button" onClick={() => setUpdateDismissed(true)}>
                Dismiss
              </button>
            </div>
          </div>
        ) : null}

        <main id="main" className="content" tabIndex={-1}>
          {view === "overview" && !loading ? (
            <OverviewView
              bridge={bridge}
              status={status}
              requests={requests}
              accounts={accounts}
              credentials={credentials}
              models={models}
              integrations={integrations}
              query={query}
              onToast={toast}
              onRefresh={refresh}
              buckets={buckets}
              groups={groups}
              onCopyKey={() => setKeyConfirm(true)}
              onNavigate={navigate}
            />
          ) : null}
          {view === "accounts" ? (
            <AccountsView
              quickAdd={destination.quickAdd}
              onCopyKey={() => setKeyConfirm(true)}
              onNavigate={navigate}
              bridge={bridge}
              status={status}
              policy={policy}
              groups={groups}
              owners={owners}
              buckets={buckets}
              accounts={accounts}
              credentials={credentials}
              query={query}
              onToast={toast}
              onRefresh={refresh}
            />
          ) : null}
          {view === "routing" ? (
            <RoutingView query={query} bridge={bridge} policy={policy} groups={groups} accounts={accounts} buckets={buckets} models={models} onToast={toast} onRefresh={refresh} />
          ) : null}
          {view === "usage" ? <UsageView search={query} initialBucketId={destination.bucketId} bridge={bridge} buckets={buckets} onToast={toast} onRefresh={refresh} /> : null}
          {view === "connections" ? (
            <ConnectionsView
              onCopyKey={() => setKeyConfirm(true)}
              bridge={bridge}
              integrations={integrations}
              models={models}
              status={status}
              groups={groups}
              query={query}
              onToast={toast}
              onRefresh={refresh}
            />
          ) : null}
          {view === "activity" ? (
            <ActivityView
              bridge={bridge}
              audit={audit}
              settings={settings}
              version={version}
              update={updateInfo}
              onUpdateChange={showUpdate}
              onApply={() => setUpdateConfirmOpen(true)}
              applying={applyingUpdate}
              query={query}
              onToast={toast}
              onRefresh={refresh}
            />
          ) : null}
        </main>
      </div>

      {helpOpen ? (
        <Modal title="Keyboard shortcuts" onClose={() => setHelpOpen(false)}>
          <ul className="help-list">
            <li>
              <kbd>1</kbd>–<kbd>6</kbd> switch views
            </li>
            <li>
              <kbd>/</kbd> focus search
            </li>
            <li>
              <kbd>?</kbd> this help
            </li>
            <li>
              <kbd>r</kbd> refresh
            </li>
            <li>
              <kbd>Esc</kbd> close dialogs
            </li>
          </ul>
          <p className="muted">Theme preference: {themePref}</p>
          <button type="button" onClick={() => setHelpOpen(false)}>
            Close
          </button>
        </Modal>
      ) : null}

      {keyConfirm ? (
        <ConfirmDialog
          title="Copy local key?"
          confirmLabel="Copy key to clipboard"
          onCancel={() => setKeyConfirm(false)}
          onConfirm={() => {
            setKeyConfirm(false);
            void bridge
              .GetLocalKey(true)
              .then((res) => toast("success", `Local key copied (${res.masked}). It is not shown in this window.`))
              .catch((e) => toast("error", toError(e).message));
          }}
        >
          <p>Copying the local key is a deliberate action. Anyone with this key can send requests through your gateway. The full key goes to the OS clipboard and never appears here.</p>
        </ConfirmDialog>
      ) : null}

      {stopServiceConfirm ? (
        <ConfirmDialog
          title="Stop service?"
          confirmLabel="Stop service"
          danger
          onCancel={() => setStopServiceConfirm(false)}
          onConfirm={() => {
            setStopServiceConfirm(false);
            void bridge
              .StopService(true)
              .then(() => refresh())
              .then(() => toast("warning", "Service stopped"))
              .catch((e) => toast("error", toError(e).message));
          }}
        >
          <p>Active IDE requests will drain and stop. The desktop window stays open.</p>
        </ConfirmDialog>
      ) : null}

      {stopQuitConfirm ? (
        <ConfirmDialog
          title="Stop service and quit?"
          confirmLabel="Stop and quit"
          danger
          onCancel={() => setStopQuitConfirm(false)}
          onConfirm={() => {
            setStopQuitConfirm(false);
            void bridge.StopServiceAndQuit().catch((e) => toast("error", toError(e).message));
          }}
        >
          <p>This drains tamumuxd and closes the desktop window. IDE clients will lose the local endpoint.</p>
        </ConfirmDialog>
      ) : null}

      {updateConfirmOpen && updateInfo ? (
        <ConfirmDialog
          title={`Update TamuMux to ${formatVersionLabel(updateInfo.latest_version)}?`}
          confirmLabel="Update now"
          onCancel={() => setUpdateConfirmOpen(false)}
          onConfirm={() => {
            setUpdateConfirmOpen(false);
            setApplyingUpdate(true);
            setUpdateFailure("");
            void bridge
              .ApplyUpdate({ version: updateInfo.latest_version })
              .then((res) => {
                if (!res.ok) {
                  setUpdateFailure(res.warning || res.message || "Update could not start. Try again.");
                  return;
                }
                toast("success", res.message || "Update verified. Restarting TamuMux...");
                setUpdateDismissed(true);
                setUpdateInfo(null);
              })
              .catch((e) => setUpdateFailure(toError(e).message.replace(/^control API \(\d+\): /, "")))
              .finally(() => setApplyingUpdate(false));
          }}
        >
          <p>
            TamuMux will verify the Ed25519 signature and download, back up your data and update the service (<code>tamumuxd</code>), CLI/TUI, updater and bundled desktop app together.
          </p>
          <p>
            Active requests will finish first. The service will briefly pause and this window will reopen after installation.
          </p>
          {updateInfo.diagnostic ? <p className="muted">{updateInfo.diagnostic}</p> : null}
        </ConfirmDialog>
      ) : null}

      <Toasts items={toasts} onDismiss={(id) => setToasts((prev) => prev.filter((t) => t.id !== id))} />
    </div>
  );
}
