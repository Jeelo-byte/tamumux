// Formatting helpers. Money is integer microdollars ($1.00 = 1_000_000) to match api.FormatMicroUSD.

export function formatMicroUSD(micro: number | null | undefined): string {
  if (micro === null || micro === undefined || Number.isNaN(micro)) return "—";
  let m = Math.round(micro);
  const sign = m < 0 ? "-" : "";
  m = Math.abs(m);
  const dollars = Math.floor(m / 1_000_000);
  const rem = m % 1_000_000;
  const cents = Math.floor(rem / 10_000);
  const sub = rem % 10_000;
  const d = dollars.toLocaleString("en-US");
  if (sub === 0) return `${sign}$${d}.${String(cents).padStart(2, "0")}`;
  return `${sign}$${d}.${String(Math.floor(rem / 100)).padStart(4, "0")}`;
}

export function dollarsToMicro(v: string | number): number {
  const n = typeof v === "number" ? v : Number(String(v).replace(/[$,\s]/g, ""));
  if (!Number.isFinite(n)) return NaN;
  return Math.round(n * 1_000_000);
}

export function microToDollarsInput(micro: number | null | undefined): string {
  if (micro === null || micro === undefined) return "";
  return (micro / 1_000_000).toFixed(2);
}

export function formatTokens(n: number | null | undefined): string {
  if (n === null || n === undefined) return "—";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 10_000) return `${(n / 1000).toFixed(1)}k`;
  return n.toLocaleString("en-US");
}

export function formatInt(n: number | null | undefined): string {
  if (n === null || n === undefined) return "—";
  return n.toLocaleString("en-US");
}

export function pad2(n: number): string {
  return String(Math.max(0, Math.floor(n))).padStart(2, "0");
}

/** HH:MM:SS countdown (hours may exceed 24 across DST/override windows). */
export function formatCountdown(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  return `${pad2(h)}:${pad2(m)}:${pad2(sec)}`;
}

export function isZeroTime(t?: string | null): boolean {
  return !t || t.startsWith("0001-01-01");
}

export function formatDateTime(t?: string | null): string {
  if (isZeroTime(t)) return "—";
  const d = new Date(t as string);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export function formatTime(t?: string | null): string {
  if (isZeroTime(t)) return "—";
  const d = new Date(t as string);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

export function relativeTime(t?: string | null, now: number = Date.now()): string {
  if (isZeroTime(t)) return "never";
  const d = new Date(t as string).getTime();
  if (Number.isNaN(d)) return "never";
  const diff = Math.round((now - d) / 1000);
  const abs = Math.abs(diff);
  const suffix = diff >= 0 ? "ago" : "from now";
  if (abs < 5) return "just now";
  if (abs < 60) return `${abs}s ${suffix}`;
  if (abs < 3600) return `${Math.floor(abs / 60)}m ${suffix}`;
  if (abs < 86400) return `${Math.floor(abs / 3600)}h ${suffix}`;
  return `${Math.floor(abs / 86400)}d ${suffix}`;
}

export function formatDuration(seconds?: number | null): string {
  if (seconds === null || seconds === undefined) return "—";
  const s = Math.max(0, Math.floor(seconds));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
  return `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h`;
}

export function resetClockLabel(hour: number, minute: number, tz: string): string {
  return `${pad2(hour)}:${pad2(minute)} ${tz || "America/Chicago"}`;
}

export function toLocalInputValue(d: Date): string {
  const off = d.getTimezoneOffset();
  const local = new Date(d.getTime() - off * 60_000);
  return local.toISOString().slice(0, 16);
}

export function fromLocalInputValue(v: string): string {
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? new Date().toISOString() : d.toISOString();
}

export function pct(fraction: number | null | undefined): string {
  if (fraction === null || fraction === undefined) return "—";
  return `${Math.round(fraction * 100)}%`;
}

export function bucketLabel(key: string): string {
  switch (key) {
    case "commercial_cloud":
      return "Commercial Cloud";
    case "tamus_hosted":
      return "TAMUS Hosted";
    case "unknown":
      return "Unknown";
    case "custom":
      return "Custom";
    default:
      return key;
  }
}

export function strategyLabel(s: string): string {
  switch (s) {
    case "usage_aware":
      return "Usage-aware";
    case "priority":
      return "Priority";
    case "weighted_round_robin":
      return "Weighted round robin";
    default:
      return s || "—";
  }
}

export function matchesQuery(q: string, ...fields: (string | number | null | undefined | boolean)[]): boolean {
  const needle = q.trim().toLowerCase();
  if (!needle) return true;
  return fields.some((f) => f !== null && f !== undefined && String(f).toLowerCase().includes(needle));
}

export function todayTokens(status: { today_total_tokens?: number; today_input_tokens?: number; today_output_tokens?: number } | null) {
  if (status?.today_total_tokens != null) return status.today_total_tokens;
  if (status?.today_input_tokens == null && status?.today_output_tokens == null) return undefined;
  return (status.today_input_tokens ?? 0) + (status.today_output_tokens ?? 0);
}

export function anthropicURL(status: { anthropic_url?: string; inference_url?: string; inference_port?: number } | null) {
  return status?.anthropic_url || status?.inference_url?.replace(/\/v1\/?$/, "") || `http://127.0.0.1:${status?.inference_port || 4000}`;
}

export function formatReset(resetAt: string | undefined, now: number) {
  if (!resetAt || isZeroTime(resetAt)) return "—";
  const reset = Date.parse(resetAt);
  return Number.isFinite(reset) ? formatCountdown(Math.ceil((reset - now) / 1000)) : "—";
}
