import { useState } from "react";
import { formatInt, formatMicroUSD, pct } from "../lib/format";
import type { UsageBreakdownRow, UsageDailyRow, UsageReport } from "../lib/types";
import { Empty } from "../ui";

function DailyChart({ rows, metric }: { rows: UsageDailyRow[]; metric: "spend" | "tokens" }) {
  const [selected, setSelected] = useState<number | null>(null);
  const spend = metric === "spend";
  const title = spend ? "Daily spend" : "Daily token volume";
  const values = rows.map((r) => (spend ? r.known_cost_microusd : r.input_tokens + r.output_tokens));
  const format = spend ? formatMicroUSD : formatInt;
  const max = values.reduce((peak, v) => Math.max(peak, v), 0);
  const index = Math.min(rows.length - 1, selected ?? rows.length - 1);
  const width = 480 / rows.length;
  const bar = Math.min(55, width * 0.73);
  const label = (i: number) => `${rows[i].date} · ${format(values[i])}${spend ? "" : " tokens"}`;
  return (
    <section className={`card stack trend ${metric}`}>
      <div className="row">
        <h3>{title}</h3>
        <span className="spacer" />
        <strong>{label(index)}</strong>
      </div>
      <div className="muted small">Peak {format(max)}</div>
      <svg
        role="img"
        aria-label={title}
        viewBox="0 0 480 120"
        preserveAspectRatio="none"
        onPointerMove={(event) => {
          const rect = event.currentTarget.getBoundingClientRect();
          setSelected(Math.max(0, Math.floor(((event.clientX - rect.left) / rect.width) * rows.length)));
        }}
      >
        <title>
          {title} from {rows[0].date} to {rows[rows.length - 1].date}
        </title>
        {[1, 40, 80, 119].map((y) => (
          <path key={y} d={`M0 ${y}H480`} stroke="var(--border)" strokeDasharray={y === 119 ? "" : "4 4"} />
        ))}
        {values.map((v, i) => {
          const height = max ? (v / max) * 117 : 0;
          return (
            <rect
              key={rows[i].date}
              x={width * i + (width - bar) / 2}
              y={119 - height}
              width={bar}
              height={height}
              rx={Math.min(3, bar / 3)}
              fill="currentColor"
              opacity={index === i ? 1 : 0.67}
            >
              <title>{label(i)}</title>
            </rect>
          );
        })}
      </svg>
      {rows.length > 1 && (
        <>
          <input
            type="range"
            min={0}
            max={rows.length - 1}
            value={index}
            aria-label={`Explore ${title.toLowerCase()}`}
            aria-valuetext={label(index)}
            onChange={(event) => setSelected(Number(event.target.value))}
          />
          <div className="row small muted">
            {rows[0].date}
            <span className="spacer" />
            {rows[rows.length - 1].date}
          </div>
        </>
      )}
    </section>
  );
}

function ShareChart({ title, rows }: { title: string; rows?: UsageBreakdownRow[] | null }) {
  const sorted = [...(rows ?? [])].sort((a, b) => b.known_cost_microusd - a.known_cost_microusd);
  const total = sorted.reduce((sum, r) => sum + r.known_cost_microusd, 0);
  return (
    <section className="card stack shares" tabIndex={0}>
      <h3>{title}</h3>
      {!total ? (
        <Empty>No priced usage in this range.</Empty>
      ) : (
        sorted.map((r) => {
          const share = r.known_cost_microusd / total;
          const label = `${r.label} · ${pct(share)}`;
          return (
            <div key={r.key}>
              <div className="row small">
                <strong>{r.label}</strong>
                <span className="spacer" />
                {formatMicroUSD(r.known_cost_microusd)} · {pct(share)}
              </div>
              <svg role="img" aria-label={label} width="100%" height="7">
                <title>{label}</title>
                <rect width="100%" height="7" rx="3.5" fill="var(--bar-track)" />
                <rect width={`${100 * share}%`} height="7" rx="3.5" fill="var(--bar-fill)" />
              </svg>
            </div>
          );
        })
      )}
    </section>
  );
}

export function UsageCharts({ report }: { report: UsageReport }) {
  const days = report.by_day;
  return (
    <>
      {days?.length ? (
        <div className="grid two">
          <DailyChart rows={days} metric="spend" />
          <DailyChart rows={days} metric="tokens" />
        </div>
      ) : (
        <Empty>No daily usage recorded in this range.</Empty>
      )}
      <div className="grid two">
        <ShareChart title="Spend by model" rows={report.by_model} />
        <ShareChart title="Spend by account" rows={report.by_account} />
      </div>
    </>
  );
}
