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
  toLocalInputValue,
} from "../lib/format";
import type { BucketStatus, UsageBreakdownRow, UsageQuery, UsageRange, UsageReport } from "../lib/types";
import { UsageCharts } from "./UsageCharts";
import { Badge, Empty } from "../ui";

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
                <th>In</th>
                <th>Out</th>
                <th>Cached</th>
                <th>Reasoning</th>
                <th>Known cost</th>
                <th>Unknown</th>
                <th>Latency</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.key}>
                  <td>{r.label}</td>
                  <td>{formatInt(r.requests)}</td>
                  <td>{formatInt(r.failures)}</td>
                  <td>{formatTokens(r.input_tokens)}</td>
                  <td>{formatTokens(r.output_tokens)}</td>
                  <td>{formatTokens(r.cached_tokens)}</td>
                  <td>{formatTokens(r.reasoning_tokens)}</td>
                  <td>{formatMicroUSD(r.known_cost_microusd)}</td>
                  <td>{r.unknown_cost_count ? `${r.unknown_cost_count} unknown` : r.estimated_count ? `${r.estimated_count} estimated` : "—"}</td>
                  <td>{Math.round(r.avg_latency_ms)} ms</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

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
  const [selectedBucket, setBucketId] = useState(initialBucketId);
  const bucketId = selectedBucket ?? buckets.find((b) => b.bucket.bucket_key === "commercial_cloud")?.bucket.id ?? buckets[0]?.bucket.id ?? "";
  const [balance, setBalance] = useState("");
  const amountRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (initialBucketId) amountRef.current?.focus();
  }, [initialBucketId]);
  const [captured, setCaptured] = useState(toLocalInputValue(new Date()));
  const [busy, setBusy] = useState(false);

  const query = (): UsageQuery => ({
    range,
    from: range === "custom" ? fromLocalInputValue(from) : undefined,
    to: range === "custom" ? fromLocalInputValue(to) : undefined,
  });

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
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [range]);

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

  const exportUsage = async (format: "csv" | "json") => {
    try {
      const res = await bridge.ExportUsage(query(), format);
      onToast(res.saved ? "success" : "info", res.saved ? `Exported sanitized ${format.toUpperCase()} (${res.bytes} bytes)` : "Export cancelled");
    } catch (e) {
      onToast("error", toError(e).message);
    }
  };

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

    </div>
  );
}
