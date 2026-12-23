import { execFile } from "node:child_process";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

export interface TamuMuxPluginOptions {
  /** Local inference origin, e.g. http://127.0.0.1:4000 */
  gatewayOrigin?: string;
  /** Path or command name for the tamumux CLI binary */
  cliBinary?: string;
  /** Optional TamuMux profile name */
  profile?: string;
  /** Health check timeout in milliseconds */
  timeoutMs?: number;
}

export interface HealthResult {
  reachable: boolean;
  origin: string;
  statusCode?: number;
  service?: string;
  version?: string;
  error?: string;
}

export interface ReadOnlyStatusResult {
  ok: boolean;
  summary: string;
  data?: Record<string, unknown>;
  error?: string;
}

/**
 * Check local TamuMux gateway liveness without transmitting any credentials.
 * Only loopback origins (127.0.0.1 / localhost) are permitted.
 */
export async function checkGatewayHealth(
  origin = process.env.TAMUMUX_GATEWAY_ORIGIN || "http://127.0.0.1:4000",
  timeoutMs = 2500
): Promise<HealthResult> {
  let parsed: URL;
  try {
    parsed = new URL(origin);
  } catch {
    return { reachable: false, origin, error: "Invalid TamuMux gateway origin" };
  }
  if (parsed.hostname !== "127.0.0.1" && parsed.hostname !== "localhost" && parsed.hostname !== "[::1]") {
    return {
      reachable: false,
      origin,
      error: "Refusing non-loopback gateway origin: TamuMux must run on 127.0.0.1",
    };
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const res = await fetch(`${parsed.origin}/healthz`, {
      method: "GET",
      signal: controller.signal,
      redirect: "error",
    });
    if (!res.ok) {
      return { reachable: false, origin: parsed.origin, statusCode: res.status, error: `HTTP ${res.status}` };
    }
    const body = (await res.json().catch(() => ({}))) as Record<string, unknown>;
    return {
      reachable: true,
      origin: parsed.origin,
      statusCode: res.status,
      service: typeof body.service === "string" ? body.service : "tamumux",
      version: typeof body.version === "string" ? body.version : undefined,
    };
  } catch (err) {
    return {
      reachable: false,
      origin: parsed.origin,
      error: err instanceof Error ? err.message : String(err),
    };
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Fetch sanitized read-only status & usage from the local tamumux CLI over user IPC.
 * Strictly read-only: never modifies configuration and never reveals secrets.
 */
export async function fetchReadOnlyStatus(opts: TamuMuxPluginOptions = {}): Promise<ReadOnlyStatusResult> {
  const bin = opts.cliBinary || process.env.TAMUMUX_CLI_BIN || "tamumux";
  const args: string[] = [];
  if (opts.profile || process.env.TAMUMUX_PROFILE) {
    args.push("--profile", opts.profile || process.env.TAMUMUX_PROFILE || "default");
  }
  args.push("status", "--json");
  try {
    const { stdout } = await execFileAsync(bin, args, {
      timeout: opts.timeoutMs ?? 5000,
      windowsHide: true,
    });
    const parsed = JSON.parse(stdout) as Record<string, unknown>;
    const summary = formatStatusSummary(parsed);
    return { ok: true, summary, data: parsed };
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    return {
      ok: false,
      summary: `TamuMux status unavailable (${msg}). Start the local service with: tamumux start`,
      error: msg,
    };
  }
}

export function formatStatusSummary(status: Record<string, unknown>): string {
  const running = Boolean(status.running);
  const url = typeof status.inference_url === "string" ? status.inference_url : "http://127.0.0.1:4000/v1";
  const lastModel = typeof status.last_route_model === "string" ? status.last_route_model : "none";
  const lastReason = typeof status.last_route_reason === "string" ? status.last_route_reason : "idle";
  const buckets = Array.isArray(status.buckets) ? (status.buckets as Array<Record<string, unknown>>) : [];
  const bucketLines = buckets.map((b) => {
    const meta = (b.bucket ?? {}) as Record<string, unknown>;
    const name = typeof meta.name === "string" ? meta.name : String(meta.bucket_key ?? "bucket");
    const limit = typeof meta.daily_limit_microusd === "number" ? formatMicroUSD(meta.daily_limit_microusd) : "unknown";
    const spend = typeof b.local_spend_window_microusd === "number" ? formatMicroUSD(b.local_spend_window_microusd) : "$0.00";
    const proj = typeof b.projected_remaining_microusd === "number" ? formatMicroUSD(b.projected_remaining_microusd) : "unprojected";
    const evidence = typeof b.evidence_label === "string" ? b.evidence_label : "local";
    return `  - ${name}: local spend ${spend} / ${limit}, projected remaining ${proj} (${evidence})`;
  });
  return [
    `TamuMux Gateway: ${running ? "RUNNING" : "STOPPED"} (${url})`,
    `Last Route: model=${lastModel} (${lastReason})`,
    ...(bucketLines.length > 0 ? ["Daily Budgets:", ...bucketLines] : ["Daily Budgets: none configured"]),
  ].join("\n");
}

function formatMicroUSD(micro: number): string {
  const sign = micro < 0 ? "-" : "";
  const abs = Math.abs(Math.trunc(micro));
  const dollars = Math.floor(abs / 1_000_000);
  const cents = Math.floor((abs % 1_000_000) / 10_000);
  return `${sign}$${dollars}.${String(cents).padStart(2, "0")}`;
}

const USAGE_OPTIONS = ["--range", "--from", "--to", "--group-by", "--owner", "--bucket", "--model", "--client"];
const READ_ONLY_COMMANDS = new Map<string, readonly string[]>([
  ["status", []], ["doctor", []], ["version", []],
  ["models list", []], ["limits show", []], ["routes show", []],
  ["accounts list", []], ["keys list", []],
  ["usage", USAGE_OPTIONS], ["usage show", USAGE_OPTIONS],
  ["events list", ["--limit", "--search"]],
  ["opencode status", ["--config"]],
]);

const TAMUMUX_REFERENCE = /(?:^|[\s/\\'"`;&|()<>=!])tamumux(?:\.(?:exe|com|bat|cmd|ps1|sh))?(?=$|[\s'"`;&|()<>=!])/i;
const TAMUMUX_EXECUTABLE = /(?:^|[/\\])tamumux(?:\.(?:exe|com|bat|cmd|ps1|sh))?$/i;

function isReadOnlyInvocation(command: string): boolean {
  // A direct invocation may use literal words and paths, with quotes for spaces.
  // The sticky match stops at the first piece of shell syntax or unsupported word.
  const word = /(?:^|[ \t]+)("[a-z0-9_./\\:@=+ (),\-]+"|'[a-z0-9_./\\:@=+ (),\-]+'|[a-z0-9_./\\:@=+,\-]+)(?=[ \t]|$)/giy;
  const words = [...command.matchAll(word)];
  const last = words.at(-1);
  if (!last || last.index + last[0].length !== command.length) return false;

  const [binary, ...args] = words.map((match) => match[1].replace(/^["']|["']$/g, ""));
  if (!TAMUMUX_EXECUTABLE.test(binary)) return false;

  const subcommand: string[] = [];
  const options: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i];
    if (/^[a-z]+$/.test(arg)) {
      if (options.length > 0) return false;
      subcommand.push(arg);
      continue;
    }
    if (/^--json(?:=(?:true|false|1|0))?$/.test(arg)) continue;

    const [option, value] = arg.split("=", 2);
    if (!/^--[a-z-]+$/.test(option)) return false;
    const optionValue = value ?? args[++i];
    if (!optionValue || optionValue.startsWith("-")) return false;
    if (option !== "--profile") options.push(option);
  }

  const allowedOptions = READ_ONLY_COMMANDS.get(subcommand.join(" "));
  return allowedOptions !== undefined && options.every((option) => allowedOptions.includes(option));
}

/** Allow only direct, read-only TamuMux invocations in model-callable shell tools. */
export function isAdminCommandBlocked(commandText: string): boolean {
  const unquoted = commandText.replace(/['"`]/g, "");
  const unescaped = unquoted.replace(/\\(?:\r?\n|(?=[a-z]))/gi, "");
  if (![commandText, unquoted, unescaped].some((text) => TAMUMUX_REFERENCE.test(text))) return false;
  return !isReadOnlyInvocation(commandText.trim());
}

type ShellToolEvent = {
  tool?: string;
  input?: { command?: unknown };
  args?: { command?: unknown };
};

function enforceReadOnlyShell(tool: string | undefined, command: unknown): void {
  if ((tool === "bash" || tool === "shell" || tool === "terminal") &&
      typeof command === "string" && isAdminCommandBlocked(command)) {
    throw new Error(
      "TamuMux policy: model-callable shell tools may only run standalone read-only TamuMux commands. Run other TamuMux commands directly in the CLI/TUI/GUI."
    );
  }
}

export interface OpenCodePluginContext {
  options?: { gatewayOrigin?: unknown };
  tool?: {
    hook?: (name: "execute.before", callback: (event: ShellToolEvent) => void) => void | Promise<void>;
  };
  client?: {
    app?: { log?: (entry: { level: string; message: string }) => Promise<void> | void };
  };
  storage?: { set?: (k: string, v: unknown) => Promise<void> };
}

/**
 * OpenCode v2 compatible plugin entrypoint.
 * - Checks gateway health on startup.
 * - Exposes a read-only status/usage command hook (no admin controls in model-callable tools).
 * - Allows only read-only TamuMux commands in model-callable shell tools.
 */
export async function TamuMuxPlugin(ctx: OpenCodePluginContext = {}, opts: TamuMuxPluginOptions = {}) {
  if (ctx.tool?.hook) {
    await ctx.tool.hook("execute.before", (event) => {
      const command = event.input?.command;
      enforceReadOnlyShell(event.tool, typeof command === "string" ? command : event.args?.command);
    });
  }
  const health = await checkGatewayHealth(opts.gatewayOrigin, opts.timeoutMs);
  if (ctx.storage?.set) {
    await ctx.storage.set("tamumux.health", health);
  }
  if (ctx.client?.app?.log) {
    await ctx.client.app.log({
      level: health.reachable ? "info" : "warn",
      message: health.reachable
        ? `TamuMux gateway healthy at ${health.origin}`
        : `TamuMux gateway offline at ${health.origin}: ${health.error ?? "unreachable"} (run 'tamumux start')`,
    });
  }

  return {
    id: "opencode-tamumux",
    "command.execute.before": async (input: { command?: string }, output: { parts?: Array<{ type: string; text: string }> }) => {
      if (input.command === "tamumux-status" || input.command === "tamumux-usage") {
        const res = await fetchReadOnlyStatus(opts);
        if (output && Array.isArray(output.parts)) {
          output.parts.push({ type: "text", text: res.summary });
        }
      }
    },
    "tool.execute.before": async (
      input: ShellToolEvent,
      output?: { args?: { command?: unknown } }
    ) => {
      enforceReadOnlyShell(input.tool, output?.args?.command ?? input.args?.command);
    },
  };
}

export default {
  id: "opencode-tamumux",
  async setup(ctx: OpenCodePluginContext) {
    const configuredOrigin = ctx.options?.gatewayOrigin;
    const hooks = await TamuMuxPlugin(ctx, { gatewayOrigin: typeof configuredOrigin === "string" ? configuredOrigin : undefined });
    if (!ctx.tool?.hook) return hooks;
  },
};
