// Graceful Wails bridge. Inside the Wails webview it calls window.go.main.App.* and
// subscribes to window.runtime events. Tests (Vitest/Node) and plain-browser previews
// install a driver via setBridge() — see mockBridge.ts.
import type {
  Account,
  AddGroupKeyRequest,
  AddGroupKeyResult,
  AuditEvent,
  BalanceSnapshot,
  BucketStatus,
  BudgetBucket,
  ConnectionState,
  ControlEvent,
  Credential,
  DesktopInfo,
  DoctorReport,
  ExportResult,
  GroupLimitsUpdate,
  IntegrationActionRequest,
  IntegrationActionResult,
  IntegrationStatus,
  LocalKeyResult,
  ModelInfo,
  ModelPrice,
  Notice,
  Owner,
  PoolGroupSummary,
  PricingCatalogStatus,
  RequestRecord,
  RoutingPolicy,
  ServiceStatus,
  Settings,
  SimulateRouteRequest,
  SimulateRouteResponse,
  TestCredentialResult,
  UpdateActionResult,
  UpdateApplyRequest,
  UpdateCheckResult,
  UpdateRollbackRequest,
  UpsertCredentialRequest,
  UsageQuery,
  UsageReport,
  VersionInfo,
} from "./types";

/** Every typed Go method bound on desktop/app.go's App struct. */
export interface AppMethods {
  // host / window
  GetConnectionState(): Promise<ConnectionState>;
  GetDesktopInfo(): Promise<DesktopInfo>;
  GetVersion(): Promise<VersionInfo>;
  ShowWindow(): Promise<void>;
  HideWindow(): Promise<void>;
  QuitWindow(): Promise<void>;
  StopServiceAndQuit(): Promise<void>;
  SetWindowTheme(theme: string): Promise<void>;
  OpenExternalURL(url: string): Promise<void>;
  CopyText(text: string): Promise<void>;
  // service lifecycle
  GetStatus(): Promise<ServiceStatus>;
  StartService(): Promise<ServiceStatus>;
  StopService(drain: boolean): Promise<void>;
  GetSettings(): Promise<Settings>;
  UpdateSettings(s: Settings): Promise<Settings>;
  GetLocalKey(confirm: boolean): Promise<LocalKeyResult>;
  RotateLocalKey(confirm: boolean): Promise<LocalKeyResult>;
  CopyEndpointURL(): Promise<string>;
  CopyAnthropicURL(): Promise<string>;
  RunDoctor(): Promise<DoctorReport>;
  // groups / pools & keys
  ListGroups(): Promise<PoolGroupSummary[]>;
  SaveGroup(o: Owner): Promise<PoolGroupSummary>;
  DeleteGroup(id: string): Promise<void>;
  GetGroupLocalKey(groupID: string, confirm: boolean): Promise<LocalKeyResult>;
  RotateGroupLocalKey(groupID: string, confirm: boolean): Promise<LocalKeyResult>;
  SetGroupActiveKey(groupID: string, credID: string): Promise<void>;
  AddGroupKey(groupID: string, req: AddGroupKeyRequest): Promise<AddGroupKeyResult>;
  UpdateGroupLimits(groupID: string, req: GroupLimitsUpdate): Promise<void>;
  // accounts & keys
  ListOwners(): Promise<Owner[]>;
  CreateOwner(o: Owner): Promise<Owner>;
  ListBuckets(): Promise<BucketStatus[]>;
  UpsertBucket(b: BudgetBucket): Promise<BudgetBucket>;
  ListAccounts(): Promise<Account[]>;
  UpsertAccount(a: Account): Promise<Account>;
  DeleteAccount(id: string): Promise<void>;
  ListCredentials(): Promise<Credential[]>;
  UpsertCredential(req: UpsertCredentialRequest): Promise<Credential>;
  DeleteCredential(id: string): Promise<void>;
  TestCredential(id: string): Promise<TestCredentialResult>;
  // routing & limits
  GetRoutingPolicy(): Promise<RoutingPolicy>;
  UpdateRoutingPolicy(p: RoutingPolicy): Promise<RoutingPolicy>;
  SimulateRoute(req: SimulateRouteRequest): Promise<SimulateRouteResponse>;
  ListModels(refresh: boolean): Promise<ModelInfo[]>;
  ListModelPrices(): Promise<ModelPrice[]>;
  UpsertModelPrice(p: ModelPrice): Promise<ModelPrice>;
  DeleteModelPrice(id: string): Promise<void>;
  GetPricingCatalogStatus(): Promise<PricingCatalogStatus>;
  SyncPricingCatalog(): Promise<PricingCatalogStatus>;
  // usage
  UsageReport(q: UsageQuery): Promise<UsageReport>;
  RecordSnapshot(s: BalanceSnapshot): Promise<BalanceSnapshot>;
  ListSnapshots(bucketID: string): Promise<BalanceSnapshot[]>;
  ExportUsage(q: UsageQuery, format: string): Promise<ExportResult>;
  // connections
  ListIntegrations(): Promise<IntegrationStatus[]>;
  VerifyIntegration(id: string): Promise<IntegrationStatus>;
  InstallIntegration(id: string, req: IntegrationActionRequest): Promise<IntegrationActionResult>;
  RemoveIntegration(id: string, req: IntegrationActionRequest): Promise<IntegrationActionResult>;
  // activity & updates
  ListAuditEvents(limit: number, search: string): Promise<AuditEvent[]>;
  ListRequests(limit: number): Promise<RequestRecord[]>;
  CheckUpdate(): Promise<UpdateCheckResult>;
  ApplyUpdate(req: UpdateApplyRequest): Promise<UpdateActionResult>;
  RollbackUpdate(req: UpdateRollbackRequest): Promise<UpdateActionResult>;
}

export type Unsubscribe = () => void;

export interface Bridge extends AppMethods {
  /** "wails" when running inside the native desktop host. */
  readonly kind: "wails" | "mock";
  onEvent(cb: (ev: ControlEvent) => void): Unsubscribe;
  onConnection(cb: (st: ConnectionState) => void): Unsubscribe;
  onMenu(cb: (action: string) => void): Unsubscribe;
  onNotice(cb: (n: Notice) => void): Unsubscribe;
}

export const METHOD_NAMES: (keyof AppMethods)[] = [
  "GetConnectionState", "GetDesktopInfo", "GetVersion", "ShowWindow", "HideWindow", "QuitWindow",
  "StopServiceAndQuit", "SetWindowTheme", "OpenExternalURL", "CopyText",
  "GetStatus", "StartService", "StopService", "GetSettings", "UpdateSettings", "GetLocalKey",
  "RotateLocalKey", "CopyEndpointURL", "CopyAnthropicURL", "RunDoctor",
  "ListGroups", "SaveGroup", "DeleteGroup", "GetGroupLocalKey", "RotateGroupLocalKey",
  "SetGroupActiveKey", "AddGroupKey", "UpdateGroupLimits",
  "ListOwners", "CreateOwner", "ListBuckets", "UpsertBucket", "ListAccounts", "UpsertAccount",
  "DeleteAccount", "ListCredentials", "UpsertCredential", "DeleteCredential", "TestCredential",
  "GetRoutingPolicy", "UpdateRoutingPolicy", "SimulateRoute", "ListModels", "ListModelPrices",
  "UpsertModelPrice", "DeleteModelPrice", "GetPricingCatalogStatus", "SyncPricingCatalog",
  "UsageReport", "RecordSnapshot", "ListSnapshots", "ExportUsage",
  "ListIntegrations", "VerifyIntegration", "InstallIntegration", "RemoveIntegration",
  "ListAuditEvents", "ListRequests", "CheckUpdate", "ApplyUpdate", "RollbackUpdate",
];

export const EVENT_CONTROL = "tamumux:event";
export const EVENT_CONNECTION = "tamumux:connection";
export const EVENT_MENU = "tamumux:menu";
export const EVENT_NOTICE = "tamumux:notice";

type WailsGo = { main?: { App?: Record<string, (...args: unknown[]) => Promise<unknown>> } };
type WailsRuntime = {
  EventsOn(name: string, cb: (...data: unknown[]) => void): () => void;
};

declare global {
  interface Window {
    go?: WailsGo;
    runtime?: WailsRuntime;
  }
}

export function isWails(): boolean {
  return typeof window !== "undefined" && !!window.go?.main?.App && !!window.runtime;
}

/** Normalizes rejected Wails promises (plain strings) into Error objects. */
export function toError(e: unknown): Error {
  if (e instanceof Error) return e;
  if (typeof e === "string") return new Error(e);
  try {
    return new Error(JSON.stringify(e));
  } catch {
    return new Error(String(e));
  }
}

export function isDaemonUnreachable(e: unknown): boolean {
  const msg = toError(e).message;
  return msg.includes("daemon_unreachable") || /not running|not reachable/i.test(msg);
}

export async function copyToClipboard(text: string, copyInHost: () => Promise<unknown>): Promise<void> {
  try {
    await copyInHost();
  } catch {
    await navigator.clipboard.writeText(text);
  }
}

export function createWailsBridge(): Bridge {
  const app = () => {
    const a = window.go?.main?.App;
    if (!a) throw new Error("Wails bindings unavailable (window.go.main.App)");
    return a;
  };
  const on = <T>(name: string, cb: (v: T) => void): Unsubscribe => {
    const off = window.runtime?.EventsOn(name, (...data: unknown[]) => cb(data[0] as T));
    return () => off?.();
  };
  const methods = {} as Record<string, (...args: unknown[]) => Promise<unknown>>;
  for (const name of METHOD_NAMES) {
    methods[name] = async (...args: unknown[]) => {
      const fn = app()[name];
      if (typeof fn !== "function") throw new Error(`Desktop host is missing method ${name}`);
      try {
        return await fn(...args);
      } catch (e) {
        throw toError(e);
      }
    };
  }
  return {
    ...(methods as unknown as AppMethods),
    kind: "wails",
    onEvent: (cb) => on<ControlEvent>(EVENT_CONTROL, cb),
    onConnection: (cb) => on<ConnectionState>(EVENT_CONNECTION, cb),
    onMenu: (cb) => on<string>(EVENT_MENU, cb),
    onNotice: (cb) => on<Notice>(EVENT_NOTICE, cb),
  };
}

let current: Bridge | null = null;

/** Installs a custom driver (mock/test). Pass null to reset to auto-detection. */
export function setBridge(b: Bridge | null): void {
  current = b;
}

export function getBridge(): Bridge {
  if (current) return current;
  if (isWails()) {
    current = createWailsBridge();
    return current;
  }
  throw new Error("No bridge installed: not running inside Wails and no mock driver set");
}
