import { useEffect, useRef, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import {
  bucketLabel,
  dollarsToMicro,
  formatDateTime,
  formatInt,
  formatMicroUSD,
  formatTokens,
  fromLocalInputValue,
  matchesQuery,
  pct,
  toLocalInputValue,
} from "../lib/format";
import type {
  BucketKey,
  BucketStatus,
  ModelPrice,
  PricingCatalogStatus,
  UsageBreakdownRow,
  UsageQuery,
  UsageRange,
  UsageReport,
} from "../lib/types";
import { UsageCharts } from "./UsageCharts";
import { Badge, ConfirmDialog, Empty } from "../ui";

function microToRateInput(micro: number | null | undefined): string {
  if (micro == null || !Number.isFinite(micro)) return "";
  return String(Number((micro / 1_000_000).toFixed(6)));
}

function priceSourceBadge(p: ModelPrice): { label: string; tone: "ok" | "info" | "default" } {
  if (p.id.startsWith("online:")) return { label: "Online catalog", tone: "info" };
  if (p.id.startsWith("catalog:")) return { label: "Built-in", tone: "default" };
  return { label: "Custom override", tone: "ok" };
}

function TokenBreakdownCard({ report }: { report: UsageReport }) {
  const input = Math.max(0, report.input_tokens || 0);
  const cached = Math.max(0, Math.min(input, report.cached_tokens || 0));
  const uncached = Math.max(0, Math.min(input - cached, report.uncached_input_tokens ?? input - cached));
  const output = Math.max(0, report.output_tokens || 0);
  const reasoning = Math.max(0, report.reasoning_tokens || 0);
  const processed = Math.max(cached + uncached + output, report.processed_tokens ?? input + output);
  const savings = Math.max(0, report.cache_savings_microusd ?? 0);
  const hitRate = input > 0 ? Math.min(1, cached / input) : 0;

  const barTotal = cached + uncached + output;
  const cachedShare = barTotal > 0 ? (cached / barTotal) * 100 : 0;
  const uncachedShare = barTotal > 0 ? (uncached / barTotal) * 100 : 0;
  const outputShare = barTotal > 0 ? (output / barTotal) * 100 : 0;

  return (
    <section className="card" data-testid="token-breakdown">
      <div className="row">
        <h3>Token &amp; cache breakdown</h3>
        <span className="spacer" />
        {cached > 0 ? <Badge tone="ok">{pct(hitRate)} cache hit</Badge> : <Badge>No cached hits in range</Badge>}
      </div>
      <div className="grid five report-summary">
        <div>
          <div className="muted">Processed</div>
          <strong>{formatTokens(processed)}</strong>
          <div className="muted small">{formatInt(processed)} total</div>
        </div>
        <div>
          <div className="muted">Uncached input</div>
          <strong>{formatTokens(uncached)}</strong>
          <div className="muted small">{input > 0 ? pct(uncached / input) : "—"} of input</div>
        </div>
        <div>
          <div className="muted">Cached input</div>
          <strong>{formatTokens(cached)}</strong>
          <div className="muted small">{input > 0 ? `${pct(hitRate)} hit rate` : "—"}</div>
        </div>
        <div>
          <div className="muted">Output</div>
          <strong>{formatTokens(output)}</strong>
          <div className="muted small">{reasoning > 0 ? `${formatTokens(reasoning)} reasoning` : "completion tokens"}</div>
        </div>
        <div>
          <div className="muted">Est. cache savings</div>
          <strong className={savings > 0 ? "savings-value" : undefined}>{formatMicroUSD(savings)}</strong>
          <div className="muted small">{savings > 0 ? "vs. uncached input" : "measured hits only"}</div>
        </div>
      </div>
      {processed > 0 ? (
        <>
          <div className="token-bar" role="img" aria-label={`Token mix: ${pct(cached / processed)} cached input, ${pct(uncached / processed)} uncached input, ${pct(output / processed)} output`}>
            {cachedShare > 0 ? <div className="token-seg cached" style={{ width: `${cachedShare}%` }} title={`Cached input: ${formatInt(cached)}`} /> : null}
            {uncachedShare > 0 ? <div className="token-seg uncached" style={{ width: `${uncachedShare}%` }} title={`Uncached input: ${formatInt(uncached)}`} /> : null}
            {outputShare > 0 ? <div className="token-seg output" style={{ width: `${outputShare}%` }} title={`Output: ${formatInt(output)}`} /> : null}
          </div>
          <div className="row small muted token-legend">
            <span>
              <i className="token-dot cached" />
              Cached input ({formatTokens(cached)})
            </span>
            <span>
              <i className="token-dot uncached" />
              Uncached input ({formatTokens(uncached)})
            </span>
            <span>
              <i className="token-dot output" />
              Output ({formatTokens(output)})
            </span>
          </div>
        </>
      ) : null}
    </section>
  );
}

function Breakdown({ title, rows }: { title: string; rows: UsageBreakdownRow[] | null | undefined }) {
  return (
    <section className="card">
      <h3>{title}</h3>
      {!rows?.length ? (
        <Empty>No rows in this range.</Empty>
      ) : (
        <div className="table-wrap" tabIndex={0}>
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Req</th>
                <th>Fail</th>
                <th>Uncached In</th>
                <th>Cached</th>
                <th>Out</th>
                <th>Reasoning</th>
                <th>Known cost</th>
                <th>Saved</th>
                <th>Unknown</th>
                <th>Latency</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => {
                const uncached = r.uncached_input_tokens ?? Math.max(0, r.input_tokens - r.cached_tokens);
                const hit = r.input_tokens > 0 && r.cached_tokens > 0 ? ` (${pct(Math.min(1, r.cached_tokens / r.input_tokens))})` : "";
                const saved = r.cache_savings_microusd ?? 0;
                return (
                  <tr key={r.key}>
                    <td>{r.label}</td>
                    <td>{formatInt(r.requests)}</td>
                    <td>{formatInt(r.failures)}</td>
                    <td>{formatTokens(uncached)}</td>
                    <td>
                      {formatTokens(r.cached_tokens)}
                      {hit ? <span className="muted small">{hit}</span> : null}
                    </td>
                    <td>{formatTokens(r.output_tokens)}</td>
                    <td>{formatTokens(r.reasoning_tokens)}</td>
                    <td>{formatMicroUSD(r.known_cost_microusd)}</td>
                    <td className={saved > 0 ? "savings-value" : "muted"}>{saved > 0 ? formatMicroUSD(saved) : "—"}</td>
                    <td>{r.unknown_cost_count ? `${r.unknown_cost_count} unknown` : r.estimated_count ? `${r.estimated_count} estimated` : "—"}</td>
                    <td>{Math.round(r.avg_latency_ms)} ms</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

type PriceDraft = {
  id: string;
  model_id: string;
  bucket_key: BucketKey;
  input: string;
  cached: string;
  output: string;
  reasoning: string;
  long_threshold: string;
  long_input: string;
  long_cached: string;
  long_output: string;
  source_label: string;
};

export function UsageView({
  search,
  initialBucketId,
  bridge,
  buckets,
  onToast,
  onRefresh,
}: {
  search: string;
  initialBucketId?: string;
  bridge: Bridge;
  buckets: BucketStatus[];
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [range, setRange] = useState<UsageRange>("today");
  const [from, setFrom] = useState(toLocalInputValue(new Date(Date.now() - 7 * 86400_000)));
  const [to, setTo] = useState(toLocalInputValue(new Date()));
  const [report, setReport] = useState<UsageReport | null>(null);
  const [prices, setPrices] = useState<ModelPrice[]>([]);
  const [catalogStatus, setCatalogStatus] = useState<PricingCatalogStatus | null>(null);
  const [priceFilter, setPriceFilter] = useState("");
  const [syncingPrices, setSyncingPrices] = useState(false);
  const [priceDraft, setPriceDraft] = useState<PriceDraft | null>(null);
  const [selectedBucket, setBucketId] = useState(initialBucketId);
  const bucketId = selectedBucket ?? buckets.find((b) => b.bucket.bucket_key === "commercial_cloud")?.bucket.id ?? buckets[0]?.bucket.id ?? "";
  const [balance, setBalance] = useState("");
  const amountRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (initialBucketId) amountRef.current?.focus();
  }, [initialBucketId]);
  const [captured, setCaptured] = useState(toLocalInputValue(new Date()));
  const [busy, setBusy] = useState(false);
  const savingPriceRef = useRef(false);

  const query = (): UsageQuery => ({
    range,
    from: range === "custom" ? fromLocalInputValue(from) : undefined,
    to: range === "custom" ? fromLocalInputValue(to) : undefined,
  });

  const loadPricing = async () => {
    try {
      const [list, st] = await Promise.all([
        bridge.ListModelPrices(),
        bridge.GetPricingCatalogStatus().catch(() => null),
      ]);
      setPrices(list ?? []);
      setCatalogStatus(st);
    } catch {
      // Non-fatal on older daemons.
    }
  };

  const requestId = useRef(0);
  const load = async () => {
    const id = ++requestId.current;
    setBusy(true);
    try {
      const result = await bridge.UsageReport(query());
      if (id === requestId.current) setReport(result);
    } catch (e) {
      if (id === requestId.current) onToast("error", toError(e).message);
    } finally {
      if (id === requestId.current) setBusy(false);
    }
  };

  useEffect(() => {
    setReport(null);
    void load();
    void loadPricing();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [range]);

  useEffect(() => {
    let timer: number | null = null;
    const unsub = bridge.onEvent((ev) => {
      if (
        ev.type === "price" ||
        ev.type === "models" ||
        ev.type === "snapshot" ||
        ev.type === "inference.attempt" ||
        ev.type === "resync"
      ) {
        if (timer) window.clearTimeout(timer);
        timer = window.setTimeout(() => {
          void load();
          void loadPricing();
        }, 150);
      }
    });
    return () => {
      if (timer) window.clearTimeout(timer);
      unsub();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bridge, range, from, to]);

  const reconcile = async () => {
    setBusy(true);
    try {
      const micro = dollarsToMicro(balance);
      if (!/\d/.test(balance) || !Number.isSafeInteger(micro) || micro < 0) throw new Error("Enter a valid official remaining balance.");
      await bridge.RecordSnapshot({
        id: "",
        bucket_id: bucketId,
        reported_remaining_microusd: micro,
        captured_at: fromLocalInputValue(captured),
        provenance: "manual_snapshot",
        note: "Manual reconciliation from official usage page",
      });
      onToast("success", "Snapshot recorded. Projected remaining updated immediately.");
      await onRefresh();
      await load();
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const syncOnlinePrices = async () => {
    setSyncingPrices(true);
    try {
      const st = await bridge.SyncPricingCatalog();
      setCatalogStatus(st);
      await loadPricing();
      await onRefresh();
      if (st.source_url === "disabled") {
        onToast("info", "Online pricing catalog sync is disabled in settings.");
      } else {
        onToast("success", `Synced ${st.synced_count} online model prices from catalog.`);
      }
    } catch (e) {
      onToast("error", toError(e).message);
      await loadPricing();
    } finally {
      setSyncingPrices(false);
    }
  };

  const openEditPrice = (p?: ModelPrice) => {
    if (!p) {
      setPriceDraft({
        id: "",
        model_id: "",
        bucket_key: "commercial_cloud",
        input: "",
        cached: "",
        output: "",
        reasoning: "",
        long_threshold: "",
        long_input: "",
        long_cached: "",
        long_output: "",
        source_label: "User-entered",
      });
      return;
    }
    const isCustom = !p.id.startsWith("catalog:") && !p.id.startsWith("online:");
    setPriceDraft({
      id: isCustom ? p.id : "",
      model_id: p.model_id,
      bucket_key: p.bucket_key || "commercial_cloud",
      input: microToRateInput(p.input_microusd_per_mtok),
      cached: microToRateInput(p.cached_input_microusd_per_mtok),
      output: microToRateInput(p.output_microusd_per_mtok),
      reasoning: microToRateInput(p.reasoning_microusd_per_mtok),
      long_threshold: p.long_context_threshold_tokens != null ? String(p.long_context_threshold_tokens) : "",
      long_input: microToRateInput(p.long_input_microusd_per_mtok),
      long_cached: microToRateInput(p.long_cached_input_microusd_per_mtok),
      long_output: microToRateInput(p.long_output_microusd_per_mtok),
      source_label: isCustom ? p.source_label : "User-entered",
    });
  };

  const savePrice = async () => {
    if (!priceDraft || savingPriceRef.current) return;
    savingPriceRef.current = true;
    setBusy(true);
    try {
      const modelId = priceDraft.model_id.trim();
      if (!modelId) throw new Error("Enter a model ID.");
      if (!/\d/.test(priceDraft.input)) throw new Error("Enter a valid input price ($ per 1M tokens).");
      if (!/\d/.test(priceDraft.output)) throw new Error("Enter a valid output price ($ per 1M tokens; use 0 for embeddings).");
      const inputMicro = dollarsToMicro(priceDraft.input);
      const outputMicro = dollarsToMicro(priceDraft.output);
      if (!Number.isSafeInteger(inputMicro) || inputMicro < 0) throw new Error("Enter a valid input price ($ per 1M tokens).");
      if (!Number.isSafeInteger(outputMicro) || outputMicro < 0) throw new Error("Enter a valid output price ($ per 1M tokens).");
      let cachedMicro: number | null = null;
      if (priceDraft.cached.trim() !== "") {
        if (!/\d/.test(priceDraft.cached)) throw new Error("Enter a valid cached input price.");
        cachedMicro = dollarsToMicro(priceDraft.cached);
        if (!Number.isSafeInteger(cachedMicro) || cachedMicro < 0) throw new Error("Enter a valid cached input price.");
      }
      let reasoningMicro: number | null = null;
      if (priceDraft.reasoning.trim() !== "") {
        if (!/\d/.test(priceDraft.reasoning)) throw new Error("Enter a valid reasoning price.");
        reasoningMicro = dollarsToMicro(priceDraft.reasoning);
        if (!Number.isSafeInteger(reasoningMicro) || reasoningMicro < 0) throw new Error("Enter a valid reasoning price.");
      }
      let longThreshold: number | null = null;
      if (priceDraft.long_threshold.trim() !== "") {
        const parsed = Number(priceDraft.long_threshold.trim());
        if (!Number.isSafeInteger(parsed) || parsed < 1) throw new Error("Long-context threshold must be a positive whole token count.");
        longThreshold = parsed;
      }
      const parseOptionalRate = (raw: string, label: string): number | null => {
        if (raw.trim() === "") return null;
        if (!/\d/.test(raw)) throw new Error(`Enter a valid ${label}.`);
        const v = dollarsToMicro(raw);
        if (!Number.isSafeInteger(v) || v < 0) throw new Error(`Enter a valid ${label}.`);
        return v;
      };
      const longInputMicro = parseOptionalRate(priceDraft.long_input, "long-context input price");
      const longCachedMicro = parseOptionalRate(priceDraft.long_cached, "long-context cached input price");
      const longOutputMicro = parseOptionalRate(priceDraft.long_output, "long-context output price");
      const hasLongRate = longInputMicro != null || longCachedMicro != null || longOutputMicro != null;
      if (hasLongRate && longThreshold == null) {
        throw new Error("Enter a positive long-context token threshold when specifying long-context rates.");
      }
      if (longThreshold != null && !hasLongRate) {
        throw new Error("Enter at least one long-context rate when setting a long-context threshold.");
      }
      // Reuse existing custom override ID for the same model+bucket to avoid duplicates.
      let targetId = priceDraft.id;
      if (!targetId) {
        const existing = prices.find(
          (x) => !x.id.startsWith("catalog:") && !x.id.startsWith("online:") && x.model_id === modelId && x.bucket_key === priceDraft.bucket_key,
        );
        if (existing) targetId = existing.id;
      }
      await bridge.UpsertModelPrice({
        id: targetId,
        model_id: modelId,
        bucket_key: priceDraft.bucket_key,
        effective_from: new Date().toISOString(),
        input_microusd_per_mtok: inputMicro,
        output_microusd_per_mtok: outputMicro,
        cached_input_microusd_per_mtok: cachedMicro,
        reasoning_microusd_per_mtok: reasoningMicro,
        long_context_threshold_tokens: longThreshold,
        long_input_microusd_per_mtok: longInputMicro,
        long_output_microusd_per_mtok: longOutputMicro,
        long_cached_input_microusd_per_mtok: longCachedMicro,
        source_label: priceDraft.source_label.trim() || "User-entered",
      });
      setPriceDraft(null);
      await loadPricing();
      await onRefresh();
      onToast("success", `Saved custom price for ${modelId}`);
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      savingPriceRef.current = false;
      setBusy(false);
    }
  };

  const resetPriceOverride = async (p: ModelPrice) => {
    setBusy(true);
    try {
      await bridge.DeleteModelPrice(p.id);
      await loadPricing();
      await onRefresh();
      onToast("success", `Removed custom price override for ${p.model_id}`);
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const exportUsage = async (format: "csv" | "json") => {
    try {
      const res = await bridge.ExportUsage(query(), format);
      onToast(res.saved ? "success" : "info", res.saved ? `Exported sanitized ${format.toUpperCase()} (${res.bytes} bytes)` : "Export cancelled");
    } catch (e) {
      onToast("error", toError(e).message);
    }
  };

  const filteredPrices = prices.filter(
    (p) =>
      matchesQuery(search, p.model_id, p.bucket_key, p.source_label) &&
      matchesQuery(priceFilter, p.model_id, p.bucket_key, p.source_label),
  );

  return (
    <div className="stack">
      <section className="card">
        <div className="row">
          <h3>Usage range</h3>
          <span className="spacer" />
          {(["today", "month", "30d", "custom"] as UsageRange[]).map((r) => (
            <button key={r} type="button" aria-pressed={range === r} className={range === r ? "primary" : ""} onClick={() => setRange(r)}>
              {r === "30d" ? "30d" : r[0].toUpperCase() + r.slice(1)}
            </button>
          ))}
        </div>
        {range === "custom" ? (
          <div className="grid two" style={{ marginTop: 8 }}>
            <label>
              From
              <input type="datetime-local" value={from} onChange={(e) => setFrom(e.target.value)} />
            </label>
            <label>
              To
              <input type="datetime-local" value={to} onChange={(e) => setTo(e.target.value)} />
            </label>
            <button type="button" onClick={() => void load()}>
              Apply custom range
            </button>
          </div>
        ) : null}
        {report ? (
          <div className="grid four report-summary">
            <div>
              <div className="muted">Requests</div>
              <strong>{formatInt(report.total_requests)}</strong>
            </div>
            <div>
              <div className="muted">Failures</div>
              <strong>{formatInt(report.total_failures)}</strong>
            </div>
            <div>
              <div className="muted">Known cost</div>
              <strong>{formatMicroUSD(report.known_cost_microusd)}</strong>
            </div>
            <div>
              <div className="muted">Coverage</div>
              <Badge tone={report.unknown_cost_count ? "warn" : "ok"}>{report.coverage_label}</Badge>
            </div>
          </div>
        ) : (
          <p className="muted">{busy ? "Loading usage…" : "No report yet."}</p>
        )}
        <div className="row" style={{ marginTop: 10 }}>
          <button type="button" onClick={() => void exportUsage("csv")}>
            Export sanitized CSV
          </button>
          <button type="button" onClick={() => void exportUsage("json")}>
            Export sanitized JSON
          </button>
        </div>
      </section>

      {report ? <TokenBreakdownCard report={report} /> : null}

      {report && <UsageCharts key={report.from + report.to} report={report} />}

      <section className="card" data-testid="reconcile-form">
        <h3>Manual balance reconciliation</h3>
        <p className="muted">
          Enter the official remaining balance and the timestamp from Your AI Usage. TamuMux subtracts only local spend after that snapshot. A later
          snapshot supersedes the previous one without a duplicate debit.
        </p>
        <div className="grid three">
          <label>
            Budget bucket
            <select value={bucketId} onChange={(e) => { setBucketId(e.target.value); setBalance(""); }}>
              {buckets.map((b) => (
                <option key={b.bucket.id} value={b.bucket.id}>
                  {b.bucket.name || bucketLabel(b.bucket.bucket_key)}
                </option>
              ))}
            </select>
          </label>
          <label>
            Official remaining $
            <input ref={amountRef} inputMode="decimal" placeholder="0.00" value={balance} onChange={(e) => setBalance(e.target.value)} />
          </label>
          <label>
            Snapshot timestamp
            <input type="datetime-local" value={captured} onChange={(e) => setCaptured(e.target.value)} />
          </label>
        </div>
        <div className="row" style={{ marginTop: 8 }}>
          <button type="button" className="primary" disabled={busy || !bucketId || !balance.trim() || !captured} onClick={() => void reconcile()}>
            Record snapshot
          </button>
        </div>
        {buckets
          .filter((b) => b.bucket.id === bucketId)
          .map((b) => (
            <p key={b.bucket.id}>
              Projected remaining now: <strong>{formatMicroUSD(b.projected_remaining_microusd)}</strong>
              {b.latest_snapshot ? ` · last snapshot ${formatDateTime(b.latest_snapshot.captured_at)}` : " · no snapshot in this window"}
            </p>
          ))}
      </section>

      <Breakdown title="By model" rows={report?.by_model?.filter((r) => matchesQuery(search, r.label, r.key))} />
      <Breakdown title="By credential alias" rows={report?.by_alias?.filter((r) => matchesQuery(search, r.label, r.key))} />
      <Breakdown title="By account" rows={report?.by_account?.filter((r) => matchesQuery(search, r.label, r.key))} />
      <Breakdown title="By bucket" rows={report?.by_bucket?.filter((r) => matchesQuery(search, r.label, r.key))} />
      <Breakdown title="By client" rows={report?.by_client?.filter((r) => matchesQuery(search, r.label, r.key))} />

      <section className="card" data-testid="pricing-catalog">
        <div className="row">
          <h3>Model pricing &amp; online catalog</h3>
          <span className="spacer" />
          <button type="button" disabled={syncingPrices} onClick={() => void syncOnlinePrices()}>
            {syncingPrices ? "Syncing…" : "Sync online prices"}
          </button>
          <button type="button" className="primary" disabled={busy} onClick={() => openEditPrice()}>
            Add / Edit price
          </button>
        </div>
        <p className="muted small" style={{ marginTop: 6 }}>
          Precedence: <strong>Custom overrides</strong> → <strong>Online catalog</strong> ({catalogStatus?.synced_count ?? 0} synced) →{" "}
          <strong>Built-in reference</strong> ({catalogStatus?.embedded_count ?? 0} embedded).
          {catalogStatus?.last_synced_at ? ` Last synced ${formatDateTime(catalogStatus.last_synced_at)}.` : " Using built-in catalog until first online sync."}
          {catalogStatus?.last_error ? ` Last sync error: ${catalogStatus.last_error}` : ""}
        </p>
        <div className="row" style={{ margin: "10px 0" }}>
          <input
            type="search"
            placeholder="Filter model prices (e.g. claude, gpt-5.4, gemini)…"
            value={priceFilter}
            onChange={(e) => setPriceFilter(e.target.value)}
            aria-label="Filter model prices"
          />
        </div>
        {!filteredPrices.length ? (
          <Empty>No matching model prices. Click Add / Edit price or Sync online prices.</Empty>
        ) : (
          <div className="table-wrap" tabIndex={0}>
            <table>
              <thead>
                <tr>
                  <th>Model</th>
                  <th>Bucket</th>
                  <th>Input / 1M</th>
                  <th>Cached In / 1M</th>
                  <th>Output / 1M</th>
                  <th>Source</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {filteredPrices.map((p) => {
                  const badge = priceSourceBadge(p);
                  const isCustom = !p.id.startsWith("catalog:") && !p.id.startsWith("online:");
                  return (
                    <tr key={`${p.id}-${p.model_id}-${p.bucket_key}`}>
                      <td>
                        {p.model_id}
                        {p.long_context_threshold_tokens ? (
                          <span className="muted small"> · &gt;{formatTokens(p.long_context_threshold_tokens)} tier</span>
                        ) : null}
                      </td>
                      <td>{bucketLabel(p.bucket_key)}</td>
                      <td>{formatMicroUSD(p.input_microusd_per_mtok)}</td>
                      <td>{p.cached_input_microusd_per_mtok != null ? formatMicroUSD(p.cached_input_microusd_per_mtok) : "—"}</td>
                      <td>{formatMicroUSD(p.output_microusd_per_mtok)}</td>
                      <td>
                        <Badge tone={badge.tone}>{badge.label}</Badge>
                      </td>
                      <td>
                        <div className="row">
                          <button type="button" disabled={busy} onClick={() => openEditPrice(p)}>
                            Edit
                          </button>
                          {isCustom ? (
                            <button type="button" disabled={busy} onClick={() => void resetPriceOverride(p)}>
                              Reset
                            </button>
                          ) : null}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {priceDraft ? (
        <ConfirmDialog
          title={priceDraft.model_id ? `Edit price: ${priceDraft.model_id}` : "Add custom model price"}
          confirmLabel="Save price"
          onCancel={() => setPriceDraft(null)}
          onConfirm={() => void savePrice()}
        >
          <p className="muted small">
            Enter rates in USD per 1 million tokens. Custom overrides always take precedence over online and built-in catalog prices.
          </p>
          <div className="grid two">
            <label>
              Model ID
              <input
                value={priceDraft.model_id}
                onChange={(e) => setPriceDraft({ ...priceDraft, model_id: e.target.value })}
                placeholder="e.g. claude-sonnet-5-5"
              />
            </label>
            <label>
              Bucket
              <select
                value={priceDraft.bucket_key}
                onChange={(e) => setPriceDraft({ ...priceDraft, bucket_key: e.target.value as BucketKey })}
              >
                <option value="commercial_cloud">Commercial cloud</option>
                <option value="tamus_hosted">TAMUS hosted</option>
                <option value="unknown">Any / All buckets</option>
              </select>
            </label>
          </div>
          <div className="grid two">
            <label>
              Input ($ / 1M tokens)
              <input
                inputMode="decimal"
                placeholder="2.00"
                value={priceDraft.input}
                onChange={(e) => setPriceDraft({ ...priceDraft, input: e.target.value })}
              />
            </label>
            <label>
              Cached input ($ / 1M tokens, optional)
              <input
                inputMode="decimal"
                placeholder="0.10"
                value={priceDraft.cached}
                onChange={(e) => setPriceDraft({ ...priceDraft, cached: e.target.value })}
              />
            </label>
          </div>
          <div className="grid two">
            <label>
              Output ($ / 1M tokens)
              <input
                inputMode="decimal"
                placeholder="10.00"
                value={priceDraft.output}
                onChange={(e) => setPriceDraft({ ...priceDraft, output: e.target.value })}
              />
            </label>
            <label>
              Reasoning ($ / 1M tokens, optional)
              <input
                inputMode="decimal"
                placeholder="Leave blank if same as output"
                value={priceDraft.reasoning}
                onChange={(e) => setPriceDraft({ ...priceDraft, reasoning: e.target.value })}
              />
            </label>
          </div>
          <details open={Boolean(priceDraft.long_threshold)}>
            <summary className="muted small">Long-context tiered rates (optional)</summary>
            <div className="grid two" style={{ marginTop: 8 }}>
              <label>
                Threshold (input tokens)
                <input
                  inputMode="numeric"
                  placeholder="e.g. 272000"
                  value={priceDraft.long_threshold}
                  onChange={(e) => setPriceDraft({ ...priceDraft, long_threshold: e.target.value })}
                />
              </label>
              <label>
                Long input ($ / 1M)
                <input
                  inputMode="decimal"
                  placeholder="e.g. 5.00"
                  value={priceDraft.long_input}
                  onChange={(e) => setPriceDraft({ ...priceDraft, long_input: e.target.value })}
                />
              </label>
              <label>
                Long cached input ($ / 1M)
                <input
                  inputMode="decimal"
                  placeholder="e.g. 0.50"
                  value={priceDraft.long_cached}
                  onChange={(e) => setPriceDraft({ ...priceDraft, long_cached: e.target.value })}
                />
              </label>
              <label>
                Long output ($ / 1M)
                <input
                  inputMode="decimal"
                  placeholder="e.g. 22.50"
                  value={priceDraft.long_output}
                  onChange={(e) => setPriceDraft({ ...priceDraft, long_output: e.target.value })}
                />
              </label>
            </div>
          </details>
          <label>
            Source label
            <input
              value={priceDraft.source_label}
              onChange={(e) => setPriceDraft({ ...priceDraft, source_label: e.target.value })}
              placeholder="User-entered"
            />
          </label>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
