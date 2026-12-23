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
  RequestRecord,
  RoutingPolicy,
  ServiceStatus,
  Settings,
  VersionInfo,
} from "./lib/types";
import { ConfirmDialog, Modal, Toasts, type ToastItem } from "./ui";
import { AccountsView } from "./views/Accounts";
import { ActivityView } from "./views/Activity";
import { ConnectionsView } from "./views/Connections";
import { OverviewView } from "./views/Overview";
import { RoutingView } from "./views/Routing";
import { UsageView } from "./views/Usage";

export type ViewId = "overview" | "accounts" | "routing" | "usage" | "connections" | "activity";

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

export default function App({ demo = false, bridge: injected }: { demo?: boolean; bridge?: Bridge }) {
  const bridge = useMemo(() => injected ?? getBridge(), [injected]);
  const searchRef = useRef<HTMLInputElement>(null);
  const toastSeq = useRef(1);
  const themeHydrated = useRef(false);

  const [view, setView] = useState<ViewId>("overview");
  const [query, setQuery] = useState("");
  const [themePref, setThemePref] = useState("dark");
  const [theme, setTheme] = useState<"dark" | "light">("dark");
  const [helpOpen, setHelpOpen] = useState(false);
  const [keyConfirm, setKeyConfirm] = useState(false);
  const [stopQuitConfirm, setStopQuitConfirm] = useState(false);
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [liveTick, setLiveTick] = useState(0);

  const [status, setStatus] = useState<ServiceStatus | null>(null);
  const [connection, setConnection] = useState<ConnectionState | null>(null);
  const [desktop, setDesktop] = useState<DesktopInfo | null>(null);
  const [owners, setOwners] = useState<Owner[]>([]);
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

  const refresh = useCallback(async () => {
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
      setVersion(ver);
      if (!st.running) {
        setLoading(false);
        return;
      }
      const [own, bkt, acc, cred, pol, mods, reqs, logs, ints, sett] = await Promise.all([
        bridge.ListOwners(),
        bridge.ListBuckets(),
        bridge.ListAccounts(),
        bridge.ListCredentials(),
        bridge.GetRoutingPolicy(),
        bridge.ListModels(false),
        bridge.ListRequests(50),
        bridge.ListAuditEvents(200, ""),
        bridge.ListIntegrations(),
        bridge.GetSettings(),
      ]);
      setOwners(own ?? []);
      setBuckets(bkt ?? []);
      setAccounts(acc ?? []);
      setCredentials(cred ?? []);
      setPolicy(pol);
      setModels(mods ?? []);
      setRequests(reqs ?? []);
      setAudit(logs ?? []);
      setIntegrations(ints ?? []);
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
    const offEvent = bridge.onEvent(() => {
      setLiveTick((n) => n + 1);
      void refresh();
    });
    const offConn = bridge.onConnection((st) => {
      setConnection(st);
      if (!st.connected) void refresh();
    });
    const offNotice = bridge.onNotice((n) => toast(n.level, n.message));
    const offMenu = bridge.onMenu((action) => {
      if (action.startsWith("nav:")) {
        const id = action.slice(4) as ViewId;
        if (VIEWS.some((v) => v.id === id)) setView(id);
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
      if (action === "stop-service") {
        void bridge
          .StopService(true)
          .then(() => refresh())
          .then(() => toast("warning", "Service stopped"))
          .catch((e) => toast("error", toError(e).message));
      }
      if (action === "stop-service-quit") setStopQuitConfirm(true);
      if (action === "export:csv" || action === "export:json") {
        const format = action.endsWith("json") ? "json" : "csv";
        void bridge
          .ExportUsage({ range: "today" }, format)
          .then((r) => toast(r.saved ? "success" : "info", r.saved ? `Exported ${format}` : "Export cancelled"))
          .catch((e) => toast("error", toError(e).message));
      }
      if (action === "run-doctor") {
        setView("activity");
        void bridge.RunDoctor().then((r) => toast(r.ok ? "success" : "warning", r.ok ? "Doctor checks passed" : "Doctor found issues"));
      }
      if (action === "check-updates") {
        setView("activity");
        void bridge.CheckUpdate().then((r) => toast(r.update_available ? "info" : "success", r.update_available ? `Update ${r.latest_version} available` : "You are up to date"));
      }
    });
    return () => {
      offEvent();
      offConn();
      offNotice();
      offMenu();
    };
  }, [applyTheme, bridge, refresh, theme, toast]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setHelpOpen(false);
        setKeyConfirm(false);
        setStopQuitConfirm(false);
        return;
      }
      if (isTypingTarget(e.target) && e.key !== "Escape") return;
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
        setView(hit.id);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [refresh, toast]);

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
          <img className="brand-mark" src="./icon.png" alt="" aria-hidden="true" width={32} height={32} />
          <div>
            <h1>TamuMux</h1>
            <p>{desktop?.profile ? `profile ${desktop.profile}` : "local gateway"}</p>
          </div>
        </div>
        <nav className="nav" aria-label="Primary">
          {VIEWS.map((v) => (
            <button key={v.id} type="button" aria-current={view === v.id ? "page" : undefined} onClick={() => setView(v.id)}>
              <span>{v.label}</span>
              <kbd>{v.key}</kbd>
            </button>
          ))}
        </nav>
        <p className="muted" style={{ marginTop: "auto", fontSize: 12 }}>
          Press ? for shortcuts. Closing this window keeps the service running.
        </p>
      </aside>
      <div className="main">
        <header className="topbar">
          <h2>{current.label}</h2>
          <input
            ref={searchRef}
            className="search"
            type="search"
            placeholder="Search this view (/)"
            aria-label="Search this view"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <button type="button" onClick={() => applyTheme(theme === "dark" ? "light" : "dark")} aria-label="Toggle dark and light theme">
            {theme === "dark" ? "Light theme" : "Dark theme"}
          </button>
          <button type="button" onClick={() => setHelpOpen(true)} aria-label="Keyboard shortcuts">
            ?
          </button>
        </header>

        {demo || bridge.kind === "mock" ? (
          <div className="banner demo" role="status">
            Demo data — not connected to tamumuxd. Actions stay in this preview.
          </div>
        ) : null}

        {offline ? (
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

        <main id="main" className="content">
          {view === "overview" ? (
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
              onNavigate={setView}
            />
          ) : null}
          {view === "accounts" ? (
            <AccountsView
              bridge={bridge}
              status={status}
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
            <RoutingView bridge={bridge} policy={policy} accounts={accounts} buckets={buckets} models={models} onToast={toast} onRefresh={refresh} />
          ) : null}
          {view === "usage" ? <UsageView bridge={bridge} buckets={buckets} onToast={toast} onRefresh={refresh} /> : null}
          {view === "connections" ? (
            <ConnectionsView
              bridge={bridge}
              integrations={integrations}
              models={models}
              status={status}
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
              query={query}
              liveTick={liveTick}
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
          <p>Copying the local key is a deliberate action. The full secret is placed on the clipboard and never rendered in this window.</p>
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

      <Toasts items={toasts} onDismiss={(id) => setToasts((prev) => prev.filter((t) => t.id !== id))} />
    </div>
  );
}
