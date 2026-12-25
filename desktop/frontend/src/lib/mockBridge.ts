// In-memory mock/test driver implementing the full Bridge contract. Used by Vitest UI
// tests and by `npm run dev` in a plain browser (clearly labelled "Demo data").
// It behaves like tamumuxd: mutations emit ControlEvents, secrets go into a private
// vault map and are never returned, snapshots drive projected balances.
import type { Bridge, AppMethods } from "./bridge";
import type {
  Account,
  AddGroupKeyRequest,
  AddGroupKeyResult,
  AuditEvent,
  BalanceSnapshot,
  BucketKey,
  BucketStatus,
  BudgetBucket,
  ConnectionState,
  ControlEvent,
  Credential,
  GlobalBucketPoolSummary,
  GroupLimitsUpdate,
  IntegrationStatus,
  KeyPoolStatus,
  ModelInfo,
  ModelPrice,
  Notice,
  Owner,
  PoolGroupSummary,
  PricingCatalogStatus,
  RequestRecord,
  RouteCandidateScore,
  CandidateExclusion,
  RoutingPolicy,
  ServiceStatus,
  Settings,
  UsageBreakdownRow,
  UsageDailyRow,
  UsageQuery,
  UsageReport,
  VersionInfo,
} from "./types";

const clone = <T>(v: T): T => (v === undefined ? v : JSON.parse(JSON.stringify(v)));

// ---------- time helpers (DST-aware next reset in an IANA zone) ----------
function tzOffsetMs(t: number, tz: string): number {
  const f = new Intl.DateTimeFormat("en-US", {
    timeZone: tz,
    hourCycle: "h23",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
  const p = Object.fromEntries(f.formatToParts(new Date(t)).map((x) => [x.type, x.value]));
  const asUTC = Date.UTC(+p.year, +p.month - 1, +p.day, +p.hour % 24, +p.minute, +p.second);
  return asUTC - Math.floor(t / 1000) * 1000;
}

export function nextResetAt(now: number, tz: string, hour: number, minute: number): { windowStart: number; resetAt: number } {
  const f = new Intl.DateTimeFormat("en-US", { timeZone: tz, year: "numeric", month: "2-digit", day: "2-digit" });
  const p = Object.fromEntries(f.formatToParts(new Date(now)).map((x) => [x.type, x.value]));
  const wallToUTC = (y: number, mo: number, d: number) => {
    const guess = Date.UTC(y, mo, d, hour, minute, 0);
    let t = guess - tzOffsetMs(guess, tz);
    t = guess - tzOffsetMs(t, tz);
    return t;
  };
  const y = +p.year, mo = +p.month - 1, d = +p.day;
  let today = wallToUTC(y, mo, d);
  if (today > now) {
    const prev = new Date(Date.UTC(y, mo, d - 1));
    return { windowStart: wallToUTC(prev.getUTCFullYear(), prev.getUTCMonth(), prev.getUTCDate()), resetAt: today };
  }
  const next = new Date(Date.UTC(y, mo, d + 1));
  const resetAt = wallToUTC(next.getUTCFullYear(), next.getUTCMonth(), next.getUTCDate());
  return { windowStart: today, resetAt };
}

// ---------- fixture ----------
interface BucketState {
  bucket: BudgetBucket;
  windowSpend: number;
  spendSinceSnapshot: number;
  reserved: number;
  hasUnknown: boolean;
  inFlight: number;
  snapshots: BalanceSnapshot[];
}

export interface MockState {
  running: boolean;
  connected: boolean;
  owners: Owner[];
  buckets: BucketState[];
  accounts: Account[];
  credentials: Credential[];
  models: ModelInfo[];
  prices: ModelPrice[];
  policy: RoutingPolicy;
  requests: RequestRecord[];
  audit: AuditEvent[];
  integrations: IntegrationStatus[];
  settings: Settings;
  version: VersionInfo;
  lastRoute: { reason: string; model: string; alias: string };
  updateAvailable: boolean;
  localKey: string;
}

const iso = (msAgo: number, now = Date.now()) => new Date(now - msAgo).toISOString();
const MIN = 60_000;

export function defaultFixture(now = Date.now()): MockState {
  const ownerId = "owner-individual";
  const bucket = (id: string, key: BudgetBucket["bucket_key"], name: string, limit: number, owner = ownerId): BudgetBucket => ({
    id,
    owner_id: owner,
    provider_type: "tamu",
    bucket_key: key,
    name,
    daily_limit_microusd: limit,
    reset_timezone: "America/Chicago",
    reset_hour: 0,
    reset_minute: 0,
    hard_cap_enabled: false,
    warn_threshold_pct: 80,
    soft_cap_microusd: null,
    created_at: iso(30 * 86400_000, now),
    updated_at: iso(86400_000, now),
  });
  const acct = (p: Partial<Account> & Pick<Account, "id" | "name" | "budget_bucket_id">): Account => ({
    owner_id: ownerId,
    provider_type: "tamu",
    base_url: "https://chat-api.tamu.ai",
    upstream_prefix: "/openai",
    enabled: true,
    priority: 1,
    weight: 1,
    max_concurrency: 4,
    allowed_models: [],
    supports_responses: true,
    supports_tools: true,
    supports_streaming: true,
    fallback_eligible: false,
    created_at: iso(10 * 86400_000, now),
    updated_at: iso(86400_000, now),
    ...p,
  });
  const cred = (p: Partial<Credential> & Pick<Credential, "id" | "account_id" | "alias">): Credential => ({
    vault_ref: `tamumux/default/${p.id}`,
    has_secret: true,
    priority: 1,
    enabled: true,
    state: "active",
    created_at: iso(10 * 86400_000, now),
    updated_at: iso(86400_000, now),
    ...p,
  });
  const model = (id: string, key: ModelInfo["bucket_key"], accountIds: string[], known = true, tools = true): ModelInfo => ({
    id,
    object: "model",
    owned_by: "tamu",
    bucket_key: key,
    account_ids: accountIds,
    supports_chat: true,
    supports_responses: key === "commercial_cloud",
    supports_streaming: true,
    supports_tools: tools,
    has_known_price: known,
    stale: false,
    discovered_at: iso(2 * MIN, now),
  });
  const snapAt = new Date(Math.max(now - 120 * MIN, nextResetAt(now, "America/Chicago", 0, 0).windowStart)).toISOString();
  return {
    running: true,
    connected: true,
    owners: [
      { id: ownerId, name: "Default", kind: "individual", active_credential_id: "cred-primary", local_key_vault_ref: "tamumux/local/default", created_at: iso(30 * 86400_000, now) },
      { id: "owner-lab", name: "Work Pool", kind: "org_pool", institutional_approval_ref: "TAMU-IT-2026-0142", active_credential_id: "cred-lab", local_key_vault_ref: "tamumux/local/owner-lab", created_at: iso(5 * 86400_000, now) },
    ],
    buckets: [
      {
        bucket: bucket("bkt-commercial", "commercial_cloud", "Commercial Cloud", 20_000_000),
        windowSpend: 2_350_000,
        spendSinceSnapshot: 600_000,
        reserved: 0,
        hasUnknown: false,
        inFlight: 0,
        snapshots: [
          { id: "snap-1", bucket_id: "bkt-commercial", reported_remaining_microusd: 14_000_000, captured_at: snapAt, provenance: "manual_snapshot", note: "From Your AI Usage", created_at: snapAt },
        ],
      },
      {
        bucket: bucket("bkt-hosted", "tamus_hosted", "TAMUS Hosted", 100_000_000),
        windowSpend: 3_250_000,
        spendSinceSnapshot: 0,
        reserved: 0,
        hasUnknown: true,
        inFlight: 1,
        snapshots: [],
      },
      {
        bucket: { ...bucket("bkt-unknown", "unknown", "Unknown", 0), provider_type: "tamu" },
        windowSpend: 0,
        spendSinceSnapshot: 0,
        reserved: 0,
        hasUnknown: true,
        inFlight: 0,
        snapshots: [],
      },
      {
        bucket: bucket("bkt-lab-commercial", "commercial_cloud", "Work Commercial Cloud", 20_000_000, "owner-lab"),
        windowSpend: 20_000_000,
        spendSinceSnapshot: 0,
        reserved: 0,
        hasUnknown: false,
        inFlight: 0,
        snapshots: [],
      },
      {
        bucket: bucket("bkt-lab-hosted", "tamus_hosted", "Work TAMUS Hosted", 100_000_000, "owner-lab"),
        windowSpend: 4_500_000,
        spendSinceSnapshot: 0,
        reserved: 0,
        hasUnknown: false,
        inFlight: 0,
        snapshots: [],
      },
      {
        bucket: bucket("bkt-lab", "custom", "Lab pool budget", 50_000_000, "owner-lab"),
        windowSpend: 1_000_000,
        spendSinceSnapshot: 0,
        reserved: 0,
        hasUnknown: false,
        inFlight: 0,
        snapshots: [],
      },
    ],
    accounts: [
      acct({ id: "acct-commercial", name: "TAMU Commercial", budget_bucket_id: "bkt-commercial", priority: 1, weight: 2 }),
      acct({ id: "acct-hosted", name: "TAMU Hosted", budget_bucket_id: "bkt-hosted", priority: 2, weight: 1, fallback_eligible: true, supports_responses: false }),
      acct({
        id: "acct-lab",
        name: "Lab Pool A",
        owner_id: "owner-lab",
        budget_bucket_id: "bkt-lab",
        enabled: false,
        priority: 3,
      }),
    ],
    credentials: [
      cred({ id: "cred-primary", account_id: "acct-commercial", commercial_bucket_id: "bkt-commercial", hosted_bucket_id: "bkt-hosted", alias: "primary", priority: 1, last_used_at: iso(3 * MIN, now), last_tested_at: iso(60 * MIN, now) }),
      cred({ id: "cred-backup", account_id: "acct-commercial", commercial_bucket_id: "bkt-commercial", hosted_bucket_id: "bkt-hosted", alias: "backup", priority: 2, state: "cooldown", cooldown_until: iso(-5 * MIN, now), last_error_code: "rate_limited", last_used_at: iso(20 * MIN, now) }),
      cred({ id: "cred-hosted", account_id: "acct-hosted", commercial_bucket_id: "bkt-commercial", hosted_bucket_id: "bkt-hosted", alias: "hosted-main", priority: 1, last_used_at: iso(45 * MIN, now) }),
      cred({ id: "cred-lab", account_id: "acct-lab", commercial_bucket_id: "bkt-lab-commercial", hosted_bucket_id: "bkt-lab-hosted", alias: "lab-key", priority: 1, state: "invalid", last_error_code: "upstream_401" }),
    ],
    models: [
      model("gpt-5.5", "commercial_cloud", ["acct-commercial"]),
      model("claude-sonnet-5.5", "commercial_cloud", ["acct-commercial"]),
      model("llama-4-maverick", "tamus_hosted", ["acct-hosted"], false),
      model("qwen3-coder", "tamus_hosted", ["acct-hosted"], true, true),
    ],
    prices: [
      { id: "price-1", model_id: "gpt-5.5", bucket_key: "commercial_cloud", effective_from: iso(10 * 86400_000, now), input_microusd_per_mtok: 1_250_000, output_microusd_per_mtok: 10_000_000, cached_input_microusd_per_mtok: 125_000, reasoning_microusd_per_mtok: null, source_label: "User-entered (unverified)" },
      { id: "price-2", model_id: "claude-sonnet-5.5", bucket_key: "commercial_cloud", effective_from: iso(10 * 86400_000, now), input_microusd_per_mtok: 3_000_000, output_microusd_per_mtok: 15_000_000, source_label: "User-entered (unverified)" },
      { id: "price-3", model_id: "qwen3-coder", bucket_key: "tamus_hosted", effective_from: iso(10 * 86400_000, now), input_microusd_per_mtok: 200_000, output_microusd_per_mtok: 800_000, source_label: "User-entered (unverified)" },
    ],
    policy: {
      id: "default",
      active_owner_id: ownerId,
      default_strategy: "usage_aware",
      unknown_balance_policy: "conservative",
      fallback_consent: false,
      fallback_account_id: "",
      fallback_model: "",
      max_attempts: 3,
      queue_size: 32,
      queue_timeout_ms: 15000,
      experimental_multi_account_pool: false,
      per_model_caps: {
        "gpt-5.5": { model_id: "gpt-5.5", daily_cap_microusd: 5_000_000, max_concurrency: 2, hard_cap_enabled: false },
      },
      updated_at: iso(86400_000, now),
    },
    requests: [
      { id: "req-3", local_request_id: "lr-0003", client_name: "opencode", endpoint: "/v1/chat/completions", requested_model: "gpt-5.5", selected_model: "gpt-5.5", owner_id: ownerId, status: "completed", route_reason: "usage_aware: highest remaining fraction (67%)", fallback_used: false, latency_ms: 1840, created_at: iso(3 * MIN, now), completed_at: iso(3 * MIN - 1840, now) },
      { id: "req-2", local_request_id: "lr-0002", client_name: "continue", endpoint: "/v1/chat/completions", requested_model: "qwen3-coder", selected_model: "qwen3-coder", owner_id: ownerId, status: "completed", route_reason: "only eligible bucket for model", fallback_used: false, latency_ms: 920, created_at: iso(45 * MIN, now), completed_at: iso(45 * MIN - 920, now) },
      { id: "req-1", local_request_id: "lr-0001", client_name: "opencode", endpoint: "/v1/responses", requested_model: "gpt-5.5", owner_id: ownerId, status: "failed", route_reason: "key primary cooldown → backup", fallback_used: false, latency_ms: 310, created_at: iso(80 * MIN, now) },
    ],
    audit: [
      { id: 3, timestamp: iso(3 * MIN, now), level: "info", category: "route", local_request_id: "lr-0003", credential_alias: "primary", model: "gpt-5.5", http_status: 200, latency_ms: 1840, reason_code: "selected_usage_aware", message_redacted: "Selected TAMU Commercial/primary (score 0.67) for gpt-5.5" },
      { id: 2, timestamp: iso(20 * MIN, now), level: "warn", category: "credential", credential_alias: "backup", model: "gpt-5.5", http_status: 429, reason_code: "upstream_429_retry_after", message_redacted: "Key backup cooling down for 300s (Retry-After); Authorization: Bearer [REDACTED]" },
      { id: 1, timestamp: iso(80 * MIN, now), level: "error", category: "route", local_request_id: "lr-0001", model: "gpt-5.5", http_status: 502, reason_code: "upstream_error_before_output", message_redacted: "Upstream returned 502 before first byte; no replay after output" },
    ],
    integrations: [
      { id: "opencode", name: "OpenCode", detected: true, version: "2.6.7", supported: true, configured: true, config_path: "~/.config/opencode/opencode.jsonc", plugin_installed: true, plugin_path: "~/.config/opencode/plugins/tamumux", self_test_passed: true, client_traffic_seen: true, last_client_traffic_at: iso(3 * MIN, now), supports_streaming: true, supports_tools: true, notes: "Custom @ai-sdk/openai-compatible provider + read-only status plugin" },
      ...[
        ["claude-code", "Claude Code", "~/.claude/settings.json", "Set ANTHROPIC_AUTH_TOKEN to the local key before launching Claude Code."],
        ["codex", "Codex CLI", "~/.codex/config.toml", "Choose a model with Responses API support."],
        ["zed", "Zed", "~/.config/zed/settings.json", "Sync discovered models with Zed’s AI settings."],
        ["aider", "Aider", "~/.aider.conf.yml", "Use the local key as OPENAI_API_KEY."],
        ["roo-code", "Roo Code / Kilo Code", "", "Choose the OpenAI Compatible provider in the extension."],
      ].map(([id, name, config_path, notes]) => ({
        id, name, config_path, notes, detected: id !== "aider", supported: true, configured: false,
        self_test_passed: false, client_traffic_seen: false, supports_streaming: true, supports_tools: true,
      })),
      { id: "continue", name: "Continue", detected: true, version: "1.2.0", supported: true, configured: false, config_path: "~/.continue/config.yaml", self_test_passed: false, client_traffic_seen: false, supports_streaming: true, supports_tools: true },
      { id: "cline", name: "Cline", detected: false, supported: true, configured: false, self_test_passed: false, client_traffic_seen: false, supports_streaming: true, supports_tools: true, notes: "VS Code extension not found" },
      { id: "generic", name: "Generic OpenAI-compatible", detected: true, supported: true, configured: false, self_test_passed: true, client_traffic_seen: false, supports_streaming: true, supports_tools: true, notes: "Copy the base URL and local key into any OpenAI-compatible client" },
      { id: "cursor", name: "Cursor", detected: true, version: "1.8", supported: false, configured: false, self_test_passed: false, client_traffic_seen: false, supports_streaming: false, supports_tools: false, limitation: "Cursor sends custom-endpoint requests from its cloud servers, which cannot reach 127.0.0.1. TamuMux never opens public tunnels, so Cursor is not supported." },
    ],
    settings: {
      inference_port: 4000,
      allowed_origins: [],
      theme: "system",
      log_retention_days: 30,
      log_max_rows: 50000,
      start_at_login: false,
      menu_bar_enabled: true,
      atoll_widget_enabled: false,
      telemetry_enabled: false,
      auto_check_updates: true,
      update_repo: "",
      update_channel: "stable",
      default_reset_timezone: "America/Chicago",
      models_cache_ttl_seconds: 300,
      connect_timeout_seconds: 15,
      ttfb_timeout_seconds: 60,
      idle_timeout_seconds: 120,
    },
    version: { version: "2.0.0-dev", commit: "local", build_date: "unknown", channel: "dev", os: "darwin", arch: "arm64", go_version: "go1.25", package_manager: "standalone", update_trust_enabled: false },
    lastRoute: { reason: "usage_aware: highest remaining fraction (67%)", model: "gpt-5.5", alias: "primary" },
    updateAvailable: true,
    localKey: "tmx_local_MOCKLOCALKEY0000000000000000abcd",
  };
}

export interface MockCall {
  method: string;
  args: unknown[];
}

export interface MockBridge extends Bridge {
  readonly state: MockState;
  readonly calls: MockCall[];
  /** Emits a ControlEvent exactly like tamumuxd would over SSE. */
  emit(ev: Partial<ControlEvent> & { type: string }): void;
  emitConnection(st: Partial<ConnectionState>): void;
  emitMenu(action: string): void;
  emitNotice(n: Notice): void;
  setRunning(running: boolean): void;
  /** Adds observed local spend to a bucket (simulates settled attempts). */
  addSpend(bucketId: string, micro: number): void;
  hasVaultSecret(credId: string): boolean;
  clipboard: string[];
}

export function createMockBridge(opts: { fixture?: MockState; latencyMs?: number; now?: () => number } = {}): MockBridge {
  const state = opts.fixture ?? defaultFixture();
  const now = opts.now ?? (() => Date.now());
  const latency = opts.latencyMs ?? 0;
  const calls: MockCall[] = [];
  const vault = new Map<string, string>();
  const groupLocalKeys = new Map<string, string>();
  for (const c of state.credentials) if (c.has_secret) vault.set(c.id, "fixture-secret-" + c.id);
  const ensureGroupLocalKey = (ownerId: string): string => {
    if (ownerId === state.policy.active_owner_id || ownerId === "owner-individual" || ownerId === "default") {
      return state.localKey;
    }
    let key = groupLocalKeys.get(ownerId);
    if (!key) {
      const suffix = ownerId.replace(/[^a-z0-9]/gi, "").slice(-4).padEnd(4, "x");
      key = `tmx_local_GROUP${ownerId.replace(/[^a-z0-9]/gi, "").toUpperCase().slice(0, 8)}${suffix}`;
      groupLocalKeys.set(ownerId, key);
    }
    return key;
  };
  const maskKey = (k: string) => "tmx_local_••••••••" + k.slice(-4);
  for (const o of state.owners) {
    ensureGroupLocalKey(o.id);
  }
  const listeners = { event: new Set<(e: ControlEvent) => void>(), conn: new Set<(s: ConnectionState) => void>(), menu: new Set<(a: string) => void>(), notice: new Set<(n: Notice) => void>() };
  let seq = 100;
  let idSeq = 1000;
  const clipboard: string[] = [];
  const newId = (p: string) => `${p}-${++idSeq}`;

  const publish = (type: string, summary: string, payload?: unknown) => {
    const ev: ControlEvent = { sequence: ++seq, type, timestamp: new Date(now()).toISOString(), summary, payload };
    queueMicrotask(() => listeners.event.forEach((l) => l(clone(ev))));
  };
  const audit = (level: string, category: string, msg: string, extra: Partial<AuditEvent> = {}) => {
    const ev: AuditEvent = { id: state.audit.length ? Math.max(...state.audit.map((a) => a.id)) + 1 : 1, timestamp: new Date(now()).toISOString(), level, category, message_redacted: msg, ...extra };
    state.audit.unshift(ev);
    publish("audit", msg, ev);
  };

  const down = () => Promise.reject(new Error("daemon_unreachable: TamuMux service is not running or not reachable (mock)"));
  const ok = async <T>(v: T): Promise<T> => {
    if (latency) await new Promise((r) => setTimeout(r, latency));
    return clone(v);
  };
  const needRunning = <T>(fn: () => T | Promise<T>): Promise<T> => {
    if (!state.running) return down() as Promise<T>;
    try {
      return Promise.resolve(fn()).then((v) => ok(v));
    } catch (e) {
      return Promise.reject(e instanceof Error ? e : new Error(String(e)));
    }
  };

  const bucketStatus = (bs: BucketState): BucketStatus => {
    const b = bs.bucket;
    const t = now();
    const { windowStart, resetAt } = nextResetAt(t, b.reset_timezone || "America/Chicago", b.reset_hour, b.reset_minute);
    const latest = bs.snapshots.length ? [...bs.snapshots].sort((x, y) => Date.parse(y.captured_at) - Date.parse(x.captured_at))[0] : null;
    const snapValid = latest && Date.parse(latest.captured_at) >= windowStart ? latest : null;
    let projected: number | null = null;
    if (snapValid) projected = snapValid.reported_remaining_microusd - bs.spendSinceSnapshot - bs.reserved;
    const frac = projected !== null && b.daily_limit_microusd > 0 ? Math.max(0, Math.min(1, projected / b.daily_limit_microusd)) : null;
    const used = projected !== null ? b.daily_limit_microusd - projected : bs.windowSpend;
    const warn = b.daily_limit_microusd > 0 && used / b.daily_limit_microusd >= b.warn_threshold_pct / 100;
    return {
      bucket: clone(b),
      window_start: new Date(windowStart).toISOString(),
      reset_at: new Date(resetAt).toISOString(),
      seconds_until_reset: Math.round((resetAt - t) / 1000),
      latest_snapshot: snapValid ? clone(snapValid) : null,
      snapshot_age_seconds: snapValid ? Math.round((t - Date.parse(snapValid.captured_at)) / 1000) : null,
      local_spend_window_microusd: bs.windowSpend,
      local_spend_since_snapshot_microusd: bs.spendSinceSnapshot,
      active_reserved_microusd: bs.reserved,
      projected_remaining_microusd: projected,
      remaining_fraction: frac,
      has_unknown_costs: bs.hasUnknown,
      coverage_label: bs.hasUnknown ? "partial: some costs unknown" : "complete for priced models",
      evidence_label: snapValid ? (snapValid.provenance === "tamu_reported" ? "TAMU reported" : "Manual snapshot") : bs.windowSpend > 0 ? "Local spend only" : "No evidence",
      warning_triggered: warn,
      hard_stopped: b.hard_cap_enabled && projected !== null && projected <= 0,
      active_in_flight: bs.inFlight,
    };
  };

  // The request feed is a short sample. Generate complete daily totals separately so
  // dashboard, time series and grouped breakdowns agree across all named ranges.
  const usage = (query: UsageQuery) => {
    const t = now();
    const zone = "America/Chicago";
    const { windowStart, resetAt } = nextResetAt(t, zone, 0, 0);
    const day = 86_400_000;
    const today = new Date(windowStart).toISOString().slice(0, 10);
    const back = query.range === "month" ? Number(today.slice(-2)) - 1 : query.range === "30d" ? 29 : 0;
    const from = query.from ? Date.parse(query.from) : nextResetAt(windowStart - back * day + day / 2, zone, 0, 0).windowStart;
    const to = query.to ? Date.parse(query.to) : resetAt;
    if (from >= to) throw new Error("Choose an end time after the start time.");
    const rows: (UsageDailyRow & { account: Account; alias: string; model: string; client: string; unknown: number })[] = [];
    const daily: UsageDailyRow[] = [];
    const days = Math.min(365, Math.ceil((windowStart - from) / day));
    for (let offset = days; offset >= 0; offset--) {
      const ts = windowStart - offset * day + day / 2;
      const date = new Date(ts).toISOString().slice(0, 10);
      const sampleAt = Math.min(ts, t);
      if (sampleAt < from || sampleAt >= to) continue;
      const total = { date, requests: 0, failures: 0, input_tokens: 0, output_tokens: 0, known_cost_microusd: 0 };
      for (const account of state.accounts) {
        if (account.owner_id !== (query.owner_id || state.policy.active_owner_id)) continue;
        const hosted = account.id === "acct-hosted";
        if (!hosted && account.id !== "acct-commercial") continue;
        const bucket = state.buckets.find((b) => b.bucket.id === account.budget_bucket_id);
        const factor = offset ? 0.35 + ((offset * (hosted ? 7 : 13)) % 19) / 12 : 1;
        const row = {
          date, account, alias: hosted ? "hosted-main" : "primary", model: hosted ? "qwen3-coder" : "gpt-5.5",
          client: hosted ? "continue" : "opencode", unknown: bucket?.hasUnknown ? 2 : 0,
          requests: Math.round((hosted ? 46 : 82) * factor),
          failures: hosted ? 0 : 1,
          input_tokens: Math.round((hosted ? 48_260 : 92_840) * factor),
          output_tokens: Math.round((hosted ? 15_100 : 28_120) * factor),
          known_cost_microusd: Math.round((bucket?.windowSpend ?? 0) * factor),
        };
        rows.push(row);
        total.requests += row.requests;
        total.failures += row.failures;
        total.input_tokens += row.input_tokens;
        total.output_tokens += row.output_tokens;
        total.known_cost_microusd += row.known_cost_microusd;
      }
      if (total.requests) daily.push(total);
    }
    const group = (key: (row: typeof rows[number]) => string, label = key) => {
      const result = new Map<string, UsageBreakdownRow>();
      for (const row of rows) {
        const id = key(row);
        const entry = result.get(id) ?? {
          key: id, label: label(row), requests: 0, attempts: 0, failures: 0, input_tokens: 0, output_tokens: 0,
          cached_tokens: 0, reasoning_tokens: 0, known_cost_microusd: 0, unknown_cost_count: 0,
          estimated_count: 0, measured_count: 0, avg_latency_ms: 980,
        };
        entry.requests += row.requests;
        entry.attempts += row.requests;
        entry.failures += row.failures;
        entry.input_tokens += row.input_tokens;
        const cached = Math.floor(row.input_tokens / 4);
        entry.output_tokens += row.output_tokens;
        entry.cached_tokens += cached;
        entry.uncached_input_tokens = (entry.uncached_input_tokens ?? 0) + Math.max(0, row.input_tokens - cached);
        entry.processed_tokens = (entry.processed_tokens ?? 0) + row.input_tokens + row.output_tokens;
        entry.reasoning_tokens += Math.floor(row.output_tokens / 5);
        entry.known_cost_microusd += row.known_cost_microusd;
        entry.cache_savings_microusd = (entry.cache_savings_microusd ?? 0) + Math.round(cached * 1.125);
        entry.unknown_cost_count += row.unknown;
        entry.measured_count += row.requests;
        result.set(id, entry);
      }
      return [...result.values()];
    };
    return { from: new Date(from).toISOString(), to: new Date(to).toISOString(), daily, group };
  };

  const effectiveKeyStatus = (
    c: Credential,
    commercial: BucketStatus | null,
    hosted: BucketStatus | null,
  ): { status: KeyPoolStatus["effective_status"]; detail?: string } => {
    if (!c.enabled || c.state === "disabled") return { status: "paused", detail: "Key is paused" };
    if (c.state === "invalid") return { status: "invalid", detail: c.last_error_code || "Rejected upstream (401)" };
    const commLimit = Boolean(
      commercial &&
        (commercial.hard_stopped ||
          (commercial.bucket.daily_limit_microusd > 0 &&
            commercial.local_spend_window_microusd >= commercial.bucket.daily_limit_microusd)),
    );
    const hostLimit = Boolean(
      hosted &&
        (hosted.hard_stopped ||
          (hosted.bucket.daily_limit_microusd > 0 &&
            hosted.local_spend_window_microusd >= hosted.bucket.daily_limit_microusd)),
    );
    if (commLimit && hostLimit) return { status: "limit_reached", detail: "Commercial & Hosted limits reached" };
    if (commLimit) return { status: "limit_reached", detail: "Commercial limit reached" };
    if (hostLimit) return { status: "limit_reached", detail: "Hosted limit reached" };
    if (c.state === "cooldown") {
      if ((c.last_error_code || "").toLowerCase().includes("rate") || (c.last_error_code || "").includes("429")) {
        return { status: "rate_limited", detail: c.last_error_code || "Rate limited (429)" };
      }
      return { status: "cooldown", detail: c.last_error_code || "Temporary cooldown" };
    }
    return { status: "active" };
  };

  const summarizePool = (
    bucketKey: BucketKey,
    name: string,
    keys: KeyPoolStatus[],
    bucketStatuses: BucketStatus[],
  ): GlobalBucketPoolSummary => {
    let dailyLimit = 0;
    let observed = 0;
    let reserved = 0;
    let projectedTotal = 0;
    let hasProjected = false;
    let hasUnknown = false;
    let warning = false;
    let hardStopped = false;
    let resetAt = "";
    let secondsUntilReset = 0;
    for (const bs of bucketStatuses) {
      dailyLimit += bs.bucket.daily_limit_microusd;
      observed += bs.local_spend_window_microusd;
      reserved += bs.active_reserved_microusd;
      if (bs.projected_remaining_microusd != null) {
        projectedTotal += bs.projected_remaining_microusd;
        hasProjected = true;
      }
      if (bs.has_unknown_costs) hasUnknown = true;
      if (bs.warning_triggered) warning = true;
      if (bs.hard_stopped) hardStopped = true;
      if (!resetAt && bs.reset_at) {
        resetAt = bs.reset_at;
        secondsUntilReset = bs.seconds_until_reset;
      }
    }
    const keysTotal = keys.length;
    const keysHealthy = keys.filter((k) => k.effective_status === "active").length;
    const keysRateLimited = keys.filter((k) => k.effective_status === "rate_limited" || k.effective_status === "cooldown").length;
    const keysLimitReached = keys.filter((k) => k.effective_status === "limit_reached").length;
    const projectedRemaining = hasProjected ? projectedTotal : null;
    const remainingFraction =
      projectedRemaining != null && dailyLimit > 0
        ? Math.max(0, Math.min(1, projectedRemaining / dailyLimit))
        : null;
    return {
      bucket_key: bucketKey,
      name,
      daily_limit_microusd: dailyLimit,
      observed_spend_microusd: observed,
      active_reserved_microusd: reserved,
      projected_remaining_microusd: projectedRemaining,
      remaining_fraction: remainingFraction,
      reset_at: resetAt || undefined,
      seconds_until_reset: secondsUntilReset,
      has_unknown_costs: hasUnknown,
      keys_total: keysTotal,
      keys_healthy: keysHealthy,
      keys_rate_limited: keysRateLimited,
      keys_limit_reached: keysLimitReached,
      warning_triggered: warning,
      hard_stopped: hardStopped,
    };
  };

  const buildGroups = (): PoolGroupSummary[] => {
    const allBuckets = state.buckets.map(bucketStatus);
    const poolingEnabled = Boolean(state.policy.experimental_multi_account_pool);
    return state.owners.map((owner) => {
      const ownerAccounts = state.accounts.filter((a) => a.owner_id === owner.id);
      const ownerAccountIds = new Set(ownerAccounts.map((a) => a.id));
      const ownerBuckets = allBuckets.filter((b) => b.bucket.owner_id === owner.id);
      const commBuckets = ownerBuckets.filter((b) => b.bucket.bucket_key === "commercial_cloud");
      const hostBuckets = ownerBuckets.filter((b) => b.bucket.bucket_key === "tamus_hosted");
      const ownerCreds = state.credentials
        .filter((c) => ownerAccountIds.has(c.account_id))
        .sort((a, b) => a.priority - b.priority);
      const activeCredId = owner.active_credential_id || ownerCreds.find((c) => c.enabled && c.state === "active")?.id || ownerCreds[0]?.id;
      const keys: KeyPoolStatus[] = ownerCreds.map((c) => {
        const commBkt = c.commercial_bucket_id
          ? allBuckets.find((b) => b.bucket.id === c.commercial_bucket_id) ?? null
          : commBuckets[0] ?? null;
        const hostBkt = c.hosted_bucket_id
          ? allBuckets.find((b) => b.bucket.id === c.hosted_bucket_id) ?? null
          : hostBuckets[0] ?? null;
        const eff = effectiveKeyStatus(c, commBkt, hostBkt);
        return {
          credential: clone(c),
          account_id: c.account_id,
          owner_id: owner.id,
          is_active: c.id === activeCredId,
          effective_status: eff.status,
          status_detail: eff.detail,
          commercial: commBkt ? clone(commBkt) : null,
          hosted: hostBkt ? clone(hostBkt) : null,
        };
      });
      const localKey = ensureGroupLocalKey(owner.id);
      const { daily } = usage({ range: "today", owner_id: owner.id });
      const today = daily[0];
      return {
        owner: clone(owner),
        local_key_masked: maskKey(localKey),
        has_local_key: true,
        pooling_enabled: poolingEnabled,
        active_credential_id: activeCredId,
        keys,
        commercial: summarizePool("commercial_cloud", "Commercial Cloud", keys, commBuckets),
        hosted: summarizePool("tamus_hosted", "TAMUS Hosted", keys, hostBuckets),
        requests_today: today?.requests ?? 0,
        total_tokens_today: (today?.input_tokens ?? 0) + (today?.output_tokens ?? 0),
        known_cost_today_microusd: today?.known_cost_microusd ?? 0,
      };
    });
  };

  const status = (): ServiceStatus => {
    const buckets = state.buckets.map(bucketStatus);
    const groups = buildGroups();
    const allKeys = groups.flatMap((g) => g.keys);
    const globalCommercial = summarizePool(
      "commercial_cloud",
      "Commercial Cloud",
      allKeys,
      buckets.filter((b) => b.bucket.bucket_key === "commercial_cloud"),
    );
    const globalHosted = summarizePool(
      "tamus_hosted",
      "TAMUS Hosted",
      allKeys,
      buckets.filter((b) => b.bucket.bucket_key === "tamus_hosted"),
    );
    const { group, daily } = usage({ range: "today" });
    const today = daily[0];
    const accounts = group((r) => r.account.id);
    return {
      global_commercial: globalCommercial,
      global_hosted: globalHosted,
      groups,
      anthropic_url: `http://127.0.0.1:${state.settings.inference_port}`,
      today_requests: today?.requests ?? 0,
      today_input_tokens: today?.input_tokens ?? 0,
      today_output_tokens: today?.output_tokens ?? 0,
      today_cached_tokens: Math.floor((today?.input_tokens ?? 0) / 4),
      today_total_tokens: (today?.input_tokens ?? 0) + (today?.output_tokens ?? 0),
      today_cost_microusd: today?.known_cost_microusd ?? 0,
      today_cache_savings_microusd: Math.round(Math.floor((today?.input_tokens ?? 0) / 4) * 1.125),
      account_summaries: state.accounts.map((account) => {
        const keys = state.credentials.filter((c) => c.account_id === account.id);
        const bucket = buckets.find((bs) => bs.bucket.id === account.budget_bucket_id);
        const row = accounts.find((r) => r.key === account.id);
        return {
          account_id: account.id, account_name: account.name, enabled: account.enabled,
          bucket_id: account.budget_bucket_id, bucket_name: bucket?.bucket.name ?? "Unknown",
          bucket_key: bucket?.bucket.bucket_key ?? "unknown",
          keys_total: keys.length, keys_healthy: keys.filter((c) => c.enabled && c.has_secret && c.state === "active").length,
          requests_today: row?.requests ?? 0, input_tokens_today: row?.input_tokens ?? 0, output_tokens_today: row?.output_tokens ?? 0,
          total_tokens_today: (row?.input_tokens ?? 0) + (row?.output_tokens ?? 0),
          known_cost_today_microusd: row?.known_cost_microusd ?? 0, unknown_cost_today_count: row?.unknown_cost_count ?? 0,
          daily_limit_microusd: bucket?.bucket.daily_limit_microusd ?? 0, projected_remaining_microusd: bucket?.projected_remaining_microusd,
          remaining_fraction: bucket?.remaining_fraction, reset_at: bucket?.reset_at ?? "", seconds_until_reset: bucket?.seconds_until_reset ?? 0,
          warning_triggered: !!bucket?.warning_triggered, hard_stopped: !!bucket?.hard_stopped,
        };
      }),
      running: state.running,
      pid: state.running ? 4242 : 0,
      started_at: new Date(now() - 3 * 3600_000).toISOString(),
      uptime_seconds: state.running ? 3 * 3600 : 0,
      version: state.version.version,
      profile: "default",
      inference_url: `http://127.0.0.1:${state.settings.inference_port}/v1`,
      inference_port: state.settings.inference_port,
      control_endpoint: "/Users/demo/Library/Application Support/TamuMux/control.sock",
      vault_backend: "macOS Keychain",
      active_in_flight: state.buckets.reduce((n, b) => n + b.inFlight, 0),
      last_route_reason: state.lastRoute.reason,
      last_route_model: state.lastRoute.model,
      last_route_alias: state.lastRoute.alias,
      models_cached_count: state.models.length,
      models_stale: false,
      buckets,
      accounts_count: state.accounts.length,
      credentials_count: state.credentials.length,
      active_owner_id: state.policy.active_owner_id,
      active_strategy: state.policy.default_strategy,
      fallback_consent: state.policy.fallback_consent,
      confirmed_client_seen: Object.fromEntries(state.integrations.filter((i) => i.client_traffic_seen && i.last_client_traffic_at).map((i) => [i.id, i.last_client_traffic_at as string])),
    };
  };

  const findBucket = (id: string) => {
    const b = state.buckets.find((x) => x.bucket.id === id);
    if (!b) throw new Error(`bucket ${id} not found`);
    return b;
  };

  const methods: AppMethods = {
    GetConnectionState: () => ok({ connected: state.connected && state.running, profile: "default", last_event_at: new Date(now()).toISOString() }),
    GetDesktopInfo: () => ok({ profile: "default", root_dir: "/Users/demo/Library/Application Support/TamuMux", control_endpoint: "/Users/demo/Library/Application Support/TamuMux/control.sock", gui: state.version, daemon_binary: "tamumuxd" }),
    GetVersion: () => ok(state.version),
    ShowWindow: () => ok(undefined),
    HideWindow: () => ok(undefined),
    QuitWindow: () => ok(undefined),
    StopServiceAndQuit: async () => {
      state.running = false;
    },
    SetWindowTheme: () => ok(undefined),
    OpenExternalURL: () => ok(undefined),

    GetStatus: () => ok(status()),
    StartService: async () => {
      state.running = true;
      state.connected = true;
      listeners.conn.forEach((l) => l({ connected: true, profile: "default" }));
      publish("status", "service started");
      return ok(status());
    },
    StopService: (drain) =>
      needRunning(() => {
        state.running = false;
        state.connected = false;
        queueMicrotask(() => listeners.conn.forEach((l) => l({ connected: false, profile: "default", error: `daemon_unreachable: stopped (drain=${drain})` })));
      }),
    GetSettings: () => needRunning(() => state.settings),
    UpdateSettings: (s) =>
      needRunning(() => {
        if (s.inference_port < 1024 || s.inference_port > 65535) throw new Error("control API (400): inference_port must be between 1024 and 65535");
        state.settings = { ...clone(s), telemetry_enabled: false };
        publish("status", "settings updated", state.settings);
        return state.settings;
      }),
    GetLocalKey: (confirm) =>
      needRunning(() => {
        if (!confirm) throw new Error("copying the local key requires explicit confirmation");
        clipboard.push(state.localKey);
        return { copied: true, masked: "tmx_local_••••••••" + state.localKey.slice(-4) };
      }),
    RotateLocalKey: (confirm) =>
      needRunning(() => {
        if (!confirm) throw new Error("rotating the local key requires explicit confirmation");
        state.localKey = "tmx_local_ROTATED" + Math.random().toString(36).slice(2, 10) + "wxyz";
        clipboard.push(state.localKey);
        audit("warn", "security", "Local bearer key rotated; update IDE configs");
        return { copied: true, masked: "tmx_local_••••••••" + state.localKey.slice(-4) };
      }),
    CopyEndpointURL: async () => {
      const url = `http://127.0.0.1:${state.settings.inference_port}/v1`;
      clipboard.push(url);
      return url;
    },
    CopyAnthropicURL: async () => {
      const url = `http://127.0.0.1:${state.settings.inference_port}`;
      clipboard.push(url);
      return url;
    },
    CopyText: async (text) => {
      clipboard.push(text);
    },
    RunDoctor: () =>
      needRunning(() => ({
        ok: true,
        checked_at: new Date(now()).toISOString(),
        checks: [
          { name: "Control IPC", status: "pass", detail: "User-only control socket reachable" },
          { name: "Inference listener", status: "pass", detail: `127.0.0.1:${state.settings.inference_port} bound` },
          { name: "OS vault", status: "pass", detail: "macOS Keychain available" },
          { name: "Update trust", status: "warn", detail: "No pinned update public key in this dev build", resolution: "Install an official signed release to enable updates" },
          { name: "Clock / timezone", status: "pass", detail: "America/Chicago tzdata embedded" },
        ],
      })),

    ListGroups: () => needRunning(() => buildGroups()),
    SaveGroup: (o) =>
      needRunning(() => {
        const ts = new Date(now()).toISOString();
        const idx = state.owners.findIndex((x) => x.id === o.id && o.id);
        let owner: Owner;
        if (idx >= 0) {
          owner = { ...state.owners[idx], ...clone(o) };
          state.owners[idx] = owner;
        } else {
          const id = o.id || newId("owner");
          owner = {
            ...clone(o),
            id,
            kind: o.kind || "individual",
            local_key_vault_ref: `tamumux/local/${id}`,
            created_at: ts,
          };
          state.owners.push(owner);
          ensureGroupLocalKey(owner.id);
          const tz = state.settings.default_reset_timezone || "America/Chicago";
          const mkBucket = (key: BudgetBucket["bucket_key"], name: string, limit: number): BucketState => ({
            bucket: {
              id: newId("bkt"),
              owner_id: owner.id,
              provider_type: "tamu",
              bucket_key: key,
              name,
              daily_limit_microusd: limit,
              reset_timezone: tz,
              reset_hour: 0,
              reset_minute: 0,
              hard_cap_enabled: false,
              warn_threshold_pct: 80,
              soft_cap_microusd: null,
              created_at: ts,
              updated_at: ts,
            },
            windowSpend: 0,
            spendSinceSnapshot: 0,
            reserved: 0,
            hasUnknown: false,
            inFlight: 0,
            snapshots: [],
          });
          const comm = mkBucket("commercial_cloud", `${owner.name} Commercial Cloud`, 20_000_000);
          const host = mkBucket("tamus_hosted", `${owner.name} TAMUS Hosted`, 100_000_000);
          state.buckets.push(comm, host);
          state.accounts.push({
            id: newId("acct"),
            owner_id: owner.id,
            budget_bucket_id: comm.bucket.id,
            provider_type: "tamu",
            name: owner.name,
            base_url: "https://chat-api.tamu.ai",
            upstream_prefix: "/openai",
            enabled: true,
            priority: 1,
            weight: 1,
            max_concurrency: 4,
            allowed_models: [],
            supports_responses: true,
            supports_tools: true,
            supports_streaming: true,
            fallback_eligible: false,
            created_at: ts,
            updated_at: ts,
          });
        }
        publish("account", `group ${owner.name} saved`, owner);
        return buildGroups().find((g) => g.owner.id === owner.id)!;
      }),
    DeleteGroup: (id) =>
      needRunning(() => {
        if (id === "default" || id === state.policy.active_owner_id) {
          throw new Error("control API (400): cannot delete the default group");
        }
        const owner = state.owners.find((o) => o.id === id);
        if (!owner) throw new Error("control API (404): group not found");
        const removedAccts = new Set(state.accounts.filter((a) => a.owner_id === id).map((a) => a.id));
        for (const c of state.credentials.filter((c) => removedAccts.has(c.account_id))) vault.delete(c.id);
        state.credentials = state.credentials.filter((c) => !removedAccts.has(c.account_id));
        state.accounts = state.accounts.filter((a) => a.owner_id !== id);
        state.buckets = state.buckets.filter((b) => b.bucket.owner_id !== id);
        state.owners = state.owners.filter((o) => o.id !== id);
        groupLocalKeys.delete(id);
        publish("account", `group ${owner.name} deleted`, { id });
      }),
    GetGroupLocalKey: (groupID, confirm) =>
      needRunning(() => {
        if (!confirm) throw new Error("copying the local key requires explicit confirmation");
        const key = ensureGroupLocalKey(groupID);
        clipboard.push(key);
        return { copied: true, masked: maskKey(key) };
      }),
    RotateGroupLocalKey: (groupID, confirm) =>
      needRunning(() => {
        if (!confirm) throw new Error("rotating the local key requires explicit confirmation");
        const rotated = "tmx_local_ROTATED" + Math.random().toString(36).slice(2, 10) + "wxyz";
        if (groupID === state.policy.active_owner_id || groupID === "owner-individual" || groupID === "default") {
          state.localKey = rotated;
        } else {
          groupLocalKeys.set(groupID, rotated);
        }
        clipboard.push(rotated);
        audit("warn", "security", `Local bearer key rotated for group ${groupID}; update client configs`);
        return { copied: true, masked: maskKey(rotated) };
      }),
    SetGroupActiveKey: (groupID, credID) =>
      needRunning(() => {
        const owner = state.owners.find((o) => o.id === groupID);
        if (!owner) throw new Error("control API (404): group not found");
        const cred = state.credentials.find((c) => c.id === credID);
        if (!cred) throw new Error("control API (404): credential not found");
        owner.active_credential_id = credID;
        publish("credential", `active key set to ${cred.alias} for ${owner.name}`, { groupID, credID });
      }),
    AddGroupKey: (groupID, req: AddGroupKeyRequest): Promise<AddGroupKeyResult> =>
      needRunning(async () => {
        const owner = state.owners.find((o) => o.id === groupID || (groupID === "default" && o.id === state.policy.active_owner_id));
        if (!owner) throw new Error("control API (404): group not found");
        if (!req.secret?.trim()) throw new Error("control API (400): API key secret is required");
        const ts = new Date(now()).toISOString();
        const tz = state.settings.default_reset_timezone || "America/Chicago";
        let comm = state.buckets.find((b) => b.bucket.owner_id === owner.id && b.bucket.bucket_key === "commercial_cloud");
        if (!comm) {
          comm = {
            bucket: {
              id: newId("bkt"), owner_id: owner.id, provider_type: "tamu", bucket_key: "commercial_cloud",
              name: `${owner.name} Commercial Cloud`, daily_limit_microusd: 20_000_000,
              reset_timezone: tz, reset_hour: 0, reset_minute: 0, hard_cap_enabled: false, warn_threshold_pct: 80,
              soft_cap_microusd: null, created_at: ts, updated_at: ts,
            },
            windowSpend: 0, spendSinceSnapshot: 0, reserved: 0, hasUnknown: false, inFlight: 0, snapshots: [],
          };
          state.buckets.push(comm);
        }
        let host = state.buckets.find((b) => b.bucket.owner_id === owner.id && b.bucket.bucket_key === "tamus_hosted");
        if (!host) {
          host = {
            bucket: {
              id: newId("bkt"), owner_id: owner.id, provider_type: "tamu", bucket_key: "tamus_hosted",
              name: `${owner.name} TAMUS Hosted`, daily_limit_microusd: 100_000_000,
              reset_timezone: tz, reset_hour: 0, reset_minute: 0, hard_cap_enabled: false, warn_threshold_pct: 80,
              soft_cap_microusd: null, created_at: ts, updated_at: ts,
            },
            windowSpend: 0, spendSinceSnapshot: 0, reserved: 0, hasUnknown: false, inFlight: 0, snapshots: [],
          };
          state.buckets.push(host);
        }
        let acct = state.accounts.find((a) => a.owner_id === owner.id);
        if (!acct) {
          acct = {
            id: newId("acct"), owner_id: owner.id, budget_bucket_id: comm.bucket.id, provider_type: "tamu",
            name: owner.name, base_url: "https://chat-api.tamu.ai", upstream_prefix: "/openai", enabled: true,
            priority: 1, weight: 1, max_concurrency: 4, allowed_models: [], supports_responses: true,
            supports_tools: true, supports_streaming: true, fallback_eligible: false, created_at: ts, updated_at: ts,
          };
          state.accounts.push(acct);
        }
        const cred: Credential = {
          id: newId("cred"),
          account_id: acct.id,
          commercial_bucket_id: comm.bucket.id,
          hosted_bucket_id: host.bucket.id,
          alias: req.alias.trim() || `key-${state.credentials.length + 1}`,
          vault_ref: `tamumux/${owner.id}/key`,
          has_secret: true,
          priority: state.credentials.filter((c) => c.account_id === acct!.id).length + 1,
          enabled: true,
          state: "active",
          created_at: ts,
          updated_at: ts,
        };
        vault.set(cred.id, req.secret.trim());
        state.credentials.push(cred);
        if (!owner.active_credential_id) owner.active_credential_id = cred.id;
        let test: AddGroupKeyResult["test"] = null;
        if (req.test_after) {
          cred.last_tested_at = ts;
          test = { ok: true, http_status: 200, latency_ms: 190, models_count: state.models.length, sample_ids: state.models.slice(0, 3).map((m) => m.id) };
        }
        publish("credential", `key ${cred.alias} added to ${owner.name}`, cred);
        return { credential: clone(cred), commercial: clone(comm.bucket), hosted: clone(host.bucket), test };
      }),
    UpdateGroupLimits: (groupID, req: GroupLimitsUpdate) =>
      needRunning(() => {
        const ownerBuckets = state.buckets.filter((b) => b.bucket.owner_id === groupID);
        for (const bs of ownerBuckets) {
          if (bs.bucket.bucket_key === "commercial_cloud" && req.commercial_daily_limit_microusd != null) {
            bs.bucket.daily_limit_microusd = req.commercial_daily_limit_microusd;
          }
          if (bs.bucket.bucket_key === "tamus_hosted" && req.hosted_daily_limit_microusd != null) {
            bs.bucket.daily_limit_microusd = req.hosted_daily_limit_microusd;
          }
          if (req.warn_threshold_pct != null) bs.bucket.warn_threshold_pct = req.warn_threshold_pct;
          if (req.hard_cap_enabled != null) bs.bucket.hard_cap_enabled = req.hard_cap_enabled;
          bs.bucket.updated_at = new Date(now()).toISOString();
        }
        publish("bucket", `group ${groupID} limits updated`);
      }),

    ListOwners: () => needRunning(() => state.owners),
    CreateOwner: (o) =>
      needRunning(() => {
        if (o.kind === "org_pool" && !o.institutional_approval_ref) throw new Error("control API (400): org_pool owners require an institutional approval reference");
        const ts = new Date(now()).toISOString();
        const owner = { ...clone(o), id: o.id || newId("owner"), created_at: ts };
        state.owners.push(owner);
        if (owner.kind === "individual") {
          const tz = state.settings.default_reset_timezone || "America/Chicago";
          const mkBucket = (key: BudgetBucket["bucket_key"], name: string, limit: number): BucketState => ({
            bucket: {
              id: newId("bkt"),
              owner_id: owner.id,
              provider_type: "tamu",
              bucket_key: key,
              name,
              daily_limit_microusd: limit,
              reset_timezone: tz,
              reset_hour: 0,
              reset_minute: 0,
              hard_cap_enabled: false,
              warn_threshold_pct: 80,
              soft_cap_microusd: null,
              created_at: ts,
              updated_at: ts,
            },
            windowSpend: 0,
            spendSinceSnapshot: 0,
            reserved: 0,
            hasUnknown: false,
            inFlight: 0,
            snapshots: [],
          });
          state.buckets.push(
            mkBucket("commercial_cloud", "Commercial Cloud", 20_000_000),
            mkBucket("tamus_hosted", "TAMUS Hosted", 100_000_000),
          );
        }
        publish("account", `owner ${owner.name} created`, owner);
        return owner;
      }),
    ListBuckets: () => needRunning(() => state.buckets.map(bucketStatus)),
    UpsertBucket: (b) =>
      needRunning(() => {
        const bs = findBucket(b.id);
        bs.bucket = { ...bs.bucket, ...clone(b), updated_at: new Date(now()).toISOString() };
        publish("bucket", `bucket ${bs.bucket.name} updated`, bs.bucket);
        return bs.bucket;
      }),
    ListAccounts: () => needRunning(() => state.accounts),
    UpsertAccount: (a) =>
      needRunning(() => {
        const owner = state.owners.find((o) => o.id === a.owner_id);
        const bkt = state.buckets.find((b) => b.bucket.id === a.budget_bucket_id);
        if (!owner) throw new Error("control API (400): unknown owner");
        if (bkt && bkt.bucket.owner_id !== a.owner_id) throw new Error("control API (400): TAMU isolation: bucket belongs to a different owner");
        const idx = state.accounts.findIndex((x) => x.id === a.id);
        const ts = new Date(now()).toISOString();
        let out: Account;
        if (idx >= 0) {
          out = { ...state.accounts[idx], ...clone(a), updated_at: ts };
          state.accounts[idx] = out;
        } else {
          out = { ...clone(a), id: a.id || newId("acct"), created_at: ts, updated_at: ts };
          state.accounts.push(out);
        }
        publish("account", `account ${out.name} saved`, out);
        return out;
      }),
    DeleteAccount: (id) =>
      needRunning(() => {
        const a = state.accounts.find((x) => x.id === id);
        if (!a) throw new Error("control API (404): account not found");
        state.accounts = state.accounts.filter((x) => x.id !== id);
        for (const c of state.credentials.filter((c) => c.account_id === id)) vault.delete(c.id);
        state.credentials = state.credentials.filter((c) => c.account_id !== id);
        publish("account", `account ${a.name} removed locally`, { id });
      }),
    ListCredentials: () => needRunning(() => state.credentials.map((c) => ({ ...c }))),
    UpsertCredential: (req) =>
      needRunning(() => {
        if (!state.accounts.some((a) => a.id === req.account_id)) throw new Error("control API (400): unknown account");
        const ts = new Date(now()).toISOString();
        const idx = state.credentials.findIndex((c) => c.id === req.id);
        let out: Credential;
        if (idx >= 0) {
          out = { ...state.credentials[idx], alias: req.alias, priority: req.priority, enabled: req.enabled, updated_at: ts };
          if (req.secret) {
            vault.set(out.id, req.secret);
            out.has_secret = true;
            out.state = req.enabled ? "active" : "disabled";
            out.last_error_code = "";
            out.cooldown_until = null;
          } else if (!req.enabled) out.state = "disabled";
          else if (out.state === "disabled") out.state = "active";
          state.credentials[idx] = out;
        } else {
          if (!req.secret) throw new Error("control API (400): a secret is required for a new key");
          out = { id: newId("cred"), account_id: req.account_id, alias: req.alias, vault_ref: "tamumux/default/new", has_secret: true, priority: req.priority, enabled: req.enabled, state: req.enabled ? "active" : "disabled", created_at: ts, updated_at: ts };
          vault.set(out.id, req.secret);
          state.credentials.push(out);
        }
        publish("credential", `key ${out.alias} saved`, out);
        return out;
      }),
    DeleteCredential: (id) =>
      needRunning(() => {
        const c = state.credentials.find((x) => x.id === id);
        if (!c) throw new Error("control API (404): credential not found");
        vault.delete(id);
        state.credentials = state.credentials.filter((x) => x.id !== id);
        publish("credential", `key ${c.alias} removed locally`, { id });
      }),
    TestCredential: (id) =>
      needRunning(() => {
        const c = state.credentials.find((x) => x.id === id);
        if (!c) throw new Error("control API (404): credential not found");
        c.last_tested_at = new Date(now()).toISOString();
        const okRes = c.state !== "invalid";
        publish("credential", `key ${c.alias} tested`, c);
        return okRes
          ? { ok: true, http_status: 200, latency_ms: 212, models_count: state.models.length, sample_ids: state.models.slice(0, 3).map((m) => m.id) }
          : { ok: false, http_status: 401, latency_ms: 140, models_count: 0, error: "upstream rejected key (401); replace the key or revoke it upstream" };
      }),

    GetRoutingPolicy: () => needRunning(() => state.policy),
    UpdateRoutingPolicy: (p) =>
      needRunning(() => {
        if (p.fallback_consent && !p.fallback_model) throw new Error("control API (400): fallback consent requires an explicit fallback model");
        state.policy = { ...clone(p), updated_at: new Date(now()).toISOString() };
        publish("policy", "routing policy updated", state.policy);
        return state.policy;
      }),
    SimulateRoute: (req) =>
      needRunning(() => {
        const model = state.models.find((m) => m.id === req.model);
        const exclusions: CandidateExclusion[] = [];
        const candidates: RouteCandidateScore[] = [];
        for (const a of state.accounts) {
          const ex = (reason_code: string, detail: string, extra: Partial<CandidateExclusion> = {}) => exclusions.push({ account_id: a.id, account_name: a.name, bucket_id: a.budget_bucket_id, reason_code, detail, ...extra });
          if (!state.policy.experimental_multi_account_pool && a.owner_id !== (req.owner_id || state.policy.active_owner_id)) { ex("owner_scope", "Account belongs to a different owner; TAMU allowances are never pooled across owners"); continue; }
          if (!a.enabled) { ex("account_disabled", "Account is paused"); continue; }
          if (!model || !(model.account_ids ?? []).includes(a.id)) { ex("model_not_available", `Model ${req.model} is not offered by this account`); continue; }
          if (a.allowed_models && a.allowed_models.length && !a.allowed_models.includes(req.model)) { ex("model_not_allowed", "Model is not in this account's allowlist"); continue; }
          if (req.endpoint === "/v1/responses" && !a.supports_responses) { ex("capability_responses", "Account does not support /v1/responses"); continue; }
          if (req.needs_tools && !a.supports_tools) { ex("capability_tools", "Account does not support tool calls"); continue; }
          if (req.stream && !a.supports_streaming) { ex("capability_stream", "Account does not support streaming"); continue; }
          const bs = state.buckets.find((b) => b.bucket.id === a.budget_bucket_id);
          const st = bs ? bucketStatus(bs) : null;
          if (st?.hard_stopped) { ex("budget_hard_stop", "Bucket hard cap reached"); continue; }
          if (st && st.remaining_fraction == null && state.policy.unknown_balance_policy === "block") { ex("unknown_balance_blocked", "Balance unknown and policy is block"); continue; }
          const creds = state.credentials.filter((c) => c.account_id === a.id).sort((x, y) => x.priority - y.priority);
          let chosen: Credential | undefined;
          for (const c of creds) {
            if (!c.enabled || c.state === "disabled") ex("credential_disabled", `Key ${c.alias} is disabled`, { credential_id: c.id, credential_alias: c.alias });
            else if (c.state === "invalid") ex("credential_invalid", `Key ${c.alias} was rejected upstream (${c.last_error_code || "invalid"})`, { credential_id: c.id, credential_alias: c.alias });
            else if (c.state === "cooldown") ex("credential_cooldown", `Key ${c.alias} cooling down until ${c.cooldown_until ?? "later"}`, { credential_id: c.id, credential_alias: c.alias });
            else if (!chosen) chosen = c;
          }
          if (!chosen) { ex("no_healthy_credential", "No healthy key for this account"); continue; }
          const frac = st?.remaining_fraction ?? (state.policy.unknown_balance_policy === "conservative" ? 0.25 : 0.5);
          const inflight = bs?.inFlight ?? 0;
          const score = state.policy.default_strategy === "priority" ? 1 / a.priority : state.policy.default_strategy === "weighted_round_robin" ? a.weight : (frac * a.weight) / (1 + inflight);
          candidates.push({ bucket_id: a.budget_bucket_id, account_id: a.id, account_name: a.name, credential_id: chosen.id, credential_alias: chosen.alias, resolved_model: req.model, score: Math.round(score * 1000) / 1000, remaining_fraction: st?.remaining_fraction ?? null, active_in_flight: inflight, weight: a.weight, priority: a.priority });
        }
        candidates.sort((x, y) => y.score - x.score);
        const selected = candidates[0] ?? null;
        const unknownWarn = selected && selected.remaining_fraction == null ? "Selected bucket has unknown balance; conservative policy applied" : undefined;
        return {
          selected,
          candidates,
          exclusions,
          fallback_used: false,
          reason: selected ? `${state.policy.default_strategy}: ${selected.account_name}/${selected.credential_alias} scored ${selected.score}` : "no eligible route",
          warning_message: unknownWarn,
          error_message: selected ? undefined : `No eligible upstream for ${req.model}: ${exclusions.length} candidate(s) excluded`,
        };
      }),
    ListModels: (refresh) =>
      needRunning(() => {
        if (refresh) {
          state.models.forEach((m) => (m.discovered_at = new Date(now()).toISOString()));
          publish("models", "model catalog refreshed");
        }
        return state.models;
      }),
    ListModelPrices: () => needRunning(() => state.prices),
    UpsertModelPrice: (p) =>
      needRunning(() => {
        const idx = state.prices.findIndex((x) => x.id === p.id && p.id);
        const out = { ...clone(p), id: p.id || newId("price"), updated_at: new Date(now()).toISOString() };
        if (idx >= 0) state.prices[idx] = out;
        else state.prices.push(out);
        const m = state.models.find((x) => x.id === p.model_id);
        if (m) m.has_known_price = true;
        publish("price", `price for ${p.model_id} saved`, out);
        return out;
      }),
    DeleteModelPrice: (id) =>
      needRunning(() => {
        state.prices = state.prices.filter((x) => x.id !== id);
        publish("price", "price override removed", { id });
      }),
    GetPricingCatalogStatus: () =>
      needRunning((): PricingCatalogStatus => ({
        source_url: "https://jeelo-byte.github.io/tamumux/pricing.json",
        last_synced_at: new Date(now() - 3600_000).toISOString(),
        catalog_updated_at: "2026-12-24T00:00:00Z",
        synced_count: state.prices.length,
        embedded_count: 97,
      })),
    SyncPricingCatalog: () =>
      needRunning((): PricingCatalogStatus => {
        const st: PricingCatalogStatus = {
          source_url: "https://jeelo-byte.github.io/tamumux/pricing.json",
          last_synced_at: new Date(now()).toISOString(),
          catalog_updated_at: "2026-12-24T00:00:00Z",
          synced_count: Math.max(state.prices.length, 97),
          embedded_count: 97,
        };
        publish("price", `synced ${st.synced_count} online model prices`);
        return st;
      }),

    UsageReport: (q) =>
      needRunning((): UsageReport => {
        const { from, to, daily, group } = usage(q);
        const byModel = group((r) => r.model);
        const tot = byModel.reduce(
          (a, r) => ({
            req: a.req + r.requests,
            att: a.att + r.attempts,
            fail: a.fail + r.failures,
            inp: a.inp + r.input_tokens,
            unc: a.unc + (r.uncached_input_tokens ?? Math.max(0, r.input_tokens - r.cached_tokens)),
            out: a.out + r.output_tokens,
            cache: a.cache + r.cached_tokens,
            reas: a.reas + r.reasoning_tokens,
            proc: a.proc + (r.processed_tokens ?? r.input_tokens + r.output_tokens),
            cost: a.cost + r.known_cost_microusd,
            saved: a.saved + (r.cache_savings_microusd ?? 0),
            unk: a.unk + r.unknown_cost_count,
          }),
          { req: 0, att: 0, fail: 0, inp: 0, unc: 0, out: 0, cache: 0, reas: 0, proc: 0, cost: 0, saved: 0, unk: 0 },
        );
        return {
          range: q.range,
          from,
          to,
          by_day: daily,
          total_requests: tot.req,
          total_attempts: tot.att,
          total_failures: tot.fail,
          input_tokens: tot.inp,
          uncached_input_tokens: tot.unc,
          output_tokens: tot.out,
          cached_tokens: tot.cache,
          reasoning_tokens: tot.reas,
          processed_tokens: tot.proc,
          known_cost_microusd: tot.cost,
          cache_savings_microusd: tot.saved,
          unknown_cost_count: tot.unk,
          measured_coverage_pct: tot.req ? 100 : 0,
          coverage_label: tot.unk ? "Partial — some models have no known price" : "Complete",
          buckets: state.buckets.map(bucketStatus),
          by_model: byModel,
          by_alias: group((r) => r.alias),
          by_account: group((r) => r.account.id, (r) => r.account.name),
          by_bucket: group((r) => r.account.budget_bucket_id, (r) => findBucket(r.account.budget_bucket_id).bucket.name),
          by_client: group((r) => r.client),
        };
      }),
    RecordSnapshot: (s) =>
      needRunning(() => {
        const bs = findBucket(s.bucket_id);
        if (!(s.reported_remaining_microusd >= 0)) throw new Error("control API (400): reported balance must be ≥ 0");
        const snap: BalanceSnapshot = { ...clone(s), id: newId("snap"), provenance: s.provenance || "manual_snapshot", captured_at: s.captured_at || new Date(now()).toISOString(), created_at: new Date(now()).toISOString() };
        bs.snapshots.push(snap);
        // Costs before the new snapshot are already reflected in it: reset baseline (no double debit).
        bs.spendSinceSnapshot = 0;
        publish("snapshot", `balance snapshot recorded for ${bs.bucket.name}`, snap);
        return snap;
      }),
    ListSnapshots: (bucketID) => needRunning(() => state.buckets.filter((b) => !bucketID || b.bucket.id === bucketID).flatMap((b) => b.snapshots).sort((x, y) => Date.parse(y.captured_at) - Date.parse(x.captured_at))),
    ExportUsage: (_q, format) =>
      needRunning(() => {
        if (format !== "csv" && format !== "json") throw new Error(`unsupported export format "${format}"`);
        return { saved: true, path: `/Users/demo/Downloads/tamumux-usage.${format}`, bytes: 2048, format };
      }),

    ListIntegrations: () => needRunning(() => state.integrations),
    VerifyIntegration: (id) =>
      needRunning(() => {
        const i = state.integrations.find((x) => x.id === id);
        if (!i) throw new Error("control API (404): unknown integration");
        if (!i.supported) throw new Error(`control API (409): ${i.name} cannot reach 127.0.0.1 — ${i.limitation ?? "unsupported"}`);
        i.self_test_passed = true;
        publish("integration", `${i.name} verified with a local gateway request`, i);
        return i;
      }),
    InstallIntegration: (id, req) =>
      needRunning(() => {
        const i = state.integrations.find((x) => x.id === id);
        if (!i) throw new Error("control API (404): unknown integration");
        if (!i.supported) throw new Error(`control API (409): ${i.limitation ?? "unsupported client"}`);
        if (!i.config_path) return { status: i, changed: false, message: i.notes || "Use the local base URL and local key." };
        const base = `http://127.0.0.1:${state.settings.inference_port}`;
        const diff = `--- ${i.config_path ?? "config"}\n+++ ${i.config_path ?? "config"}\n+  "tamumux": { "baseURL": "${id === "claude-code" ? base : base + "/v1"}", "apiKey": "{env:TAMUMUX_LOCAL_API_KEY}" }`;
        if (req.dry_run) return { status: i, changed: !i.configured, diff, message: "Preview only — nothing written" };
        const changed = !i.configured || (id === "opencode" && !i.plugin_installed);
        i.configured = true;
        if (id === "opencode") {
          i.plugin_installed = true;
          i.plugin_path = i.plugin_path || "~/.config/opencode/plugins/opencode-tamumux";
        }
        publish("integration", `${i.name} configured`, i);
        return { status: i, changed, diff, backup_path: i.config_path ? i.config_path + ".tamumux.bak" : undefined, message: changed ? "Configured; unrelated settings preserved" : "Already configured (repaired idempotently)" };
      }),
    RemoveIntegration: (id) =>
      needRunning(() => {
        const i = state.integrations.find((x) => x.id === id);
        if (!i) throw new Error("control API (404): unknown integration");
        if (!i.config_path) return { status: i, changed: false, message: `Remove the local connection in ${i.name} settings.` };
        i.configured = false;
        i.plugin_installed = false;
        i.self_test_passed = false;
        publish("integration", `${i.name} disconnected`, i);
        return { status: i, changed: true, message: "Removed only TamuMux-owned entries" };
      }),

    ListAuditEvents: (limit, search) =>
      needRunning(() => {
        const s = search.trim().toLowerCase();
        return state.audit.filter((a) => !s || JSON.stringify(a).toLowerCase().includes(s)).slice(0, limit > 0 ? limit : 200);
      }),
    ListRequests: (limit) => needRunning(() => state.requests.slice(0, limit > 0 ? limit : 50)),
    CheckUpdate: () =>
      needRunning(() => ({
        current_version: state.version.version,
        latest_version: state.updateAvailable ? "2.0.1" : state.version.version,
        update_available: state.updateAvailable,
        trust_configured: false,
        repo_configured: false,
        package_manager: "standalone",
        managed_externally: false,
        release_notes: "## 2.0.1\n- Fix DST countdown edge case\n- Faster model discovery",
        checked_at: new Date(now()).toISOString(),
        diagnostic: "Update trust not configured in this development build: installing updates is disabled.",
        can_rollback: true,
        rollback_version: "1.9.4",
      })),
    ApplyUpdate: () => needRunning(() => { throw new Error("control API (412): update trust is not configured — install an official signed release to enable updates"); }),
    RollbackUpdate: (req) =>
      needRunning(() => {
        if (!req.confirm_data_loss) throw new Error("rollback requires explicit data-loss confirmation");
        publish("update", "rolled back to 1.9.4");
        return { ok: true, version: "1.9.4", backup_dir: "/Users/demo/Library/Application Support/TamuMux/backups/2026-12-22", restart_pending: true, message: "Rolled back; restart pending" };
      }),
  };

  const bridge: MockBridge = {
    ...methods,
    kind: "mock",
    state,
    calls,
    clipboard,
    onEvent: (cb) => (listeners.event.add(cb), () => listeners.event.delete(cb)),
    onConnection: (cb) => (listeners.conn.add(cb), () => listeners.conn.delete(cb)),
    onMenu: (cb) => (listeners.menu.add(cb), () => listeners.menu.delete(cb)),
    onNotice: (cb) => (listeners.notice.add(cb), () => listeners.notice.delete(cb)),
    emit: (ev) => {
      const full: ControlEvent = { sequence: ++seq, timestamp: new Date(now()).toISOString(), ...ev };
      listeners.event.forEach((l) => l(clone(full)));
    },
    emitConnection: (st) => listeners.conn.forEach((l) => l({ connected: false, profile: "default", ...st })),
    emitMenu: (a) => listeners.menu.forEach((l) => l(a)),
    emitNotice: (n) => listeners.notice.forEach((l) => l(n)),
    setRunning: (r) => {
      state.running = r;
      state.connected = r;
    },
    addSpend: (bucketId, micro) => {
      const bs = findBucket(bucketId);
      bs.windowSpend += micro;
      bs.spendSinceSnapshot += micro;
    },
    hasVaultSecret: (id) => vault.has(id),
  };

  // Record every method call for parity assertions.
  for (const name of Object.keys(methods) as (keyof AppMethods)[]) {
    const orig = bridge[name] as (...a: unknown[]) => Promise<unknown>;
    (bridge as unknown as Record<string, unknown>)[name] = (...args: unknown[]) => {
      const recorded = clone(args);
      if (name === "UpsertCredential") delete (recorded[0] as { secret?: string }).secret;
      if (name === "AddGroupKey" && recorded[1]) delete (recorded[1] as { secret?: string }).secret;
      calls.push({ method: name, args: recorded });
      return orig(...args);
    };
  }
  return bridge;
}
