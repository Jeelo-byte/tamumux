import { useEffect, useId, useRef, type ReactNode } from "react";

export function Badge({
  children,
  tone = "default",
}: {
  children: ReactNode;
  tone?: "default" | "ok" | "warn" | "danger" | "info" | "accent";
}) {
  return <span className={`badge ${tone === "default" ? "" : tone}`}>{children}</span>;
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="empty">{children}</div>;
}

export function Modal({
  title,
  children,
  onClose,
  labelledBy,
}: {
  title: string;
  children: ReactNode;
  onClose: () => void;
  labelledBy?: string;
}) {
  const autoId = useId();
  const titleId = labelledBy ?? autoId;
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const prev = document.activeElement as HTMLElement | null;
    const node = ref.current;
    const focusable = node?.querySelector<HTMLElement>("button, [href], input, select, textarea, [tabindex]:not([tabindex='-1'])");
    (focusable ?? node)?.focus();
    return () => prev?.focus();
  }, []);

  return (
    <div className="modal-backdrop" onMouseDown={onClose} role="presentation">
      <div
        className="modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        ref={ref}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.stopPropagation();
            onClose();
          }
          if (e.key !== "Tab") return;
          const items = e.currentTarget.querySelectorAll<HTMLElement>("button:enabled, input:enabled, select:enabled, textarea:enabled, [href]");
          const first = items[0], last = items[items.length - 1];
          if (e.target === (e.shiftKey ? first : last)) {
            e.preventDefault();
            (e.shiftKey ? last : first)?.focus();
          }
        }}
        onMouseDown={(e) => e.stopPropagation()}
      >
        <h3 id={titleId}>{title}</h3>
        {children}
      </div>
    </div>
  );
}

export function ConfirmDialog({
  title,
  children,
  confirmLabel,
  danger,
  onConfirm,
  onCancel,
}: {
  title: string;
  children: ReactNode;
  confirmLabel: string;
  danger?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  return (
    <Modal title={title} onClose={onCancel}>
      <div className="stack">
        {children}
        <div className="row">
          <button type="button" className={danger ? "danger" : "primary"} onClick={onConfirm}>
            {confirmLabel}
          </button>
          <button type="button" onClick={onCancel}>
            Cancel
          </button>
        </div>
      </div>
    </Modal>
  );
}

export interface ToastItem {
  id: number;
  level: string;
  message: string;
}

export function Toasts({ items, onDismiss }: { items: ToastItem[]; onDismiss: (id: number) => void }) {
  if (!items.length) return null;
  return (
    <div className="toasts" aria-live="polite" aria-relevant="additions">
      {items.map((t) => (
        <div key={t.id} className={`toast ${t.level}`} role="status">
          <div className="row">
            <span>{t.message}</span>
            <span className="spacer" />
            <button type="button" className="ghost" aria-label="Dismiss notification" onClick={() => onDismiss(t.id)}>
              <Icon name="close" size={14} />
            </button>
          </div>
        </div>
      ))}
    </div>
  );
}

export function healthTone(state: string): "ok" | "warn" | "danger" | "default" {
  if (state === "active") return "ok";
  if (state === "cooldown") return "warn";
  if (state === "invalid") return "danger";
  return "default";
}

export function provenanceBadge(evidence: string, hasUnknown: boolean, remaining: number | null | undefined): string {
  const e = (evidence || "").toLowerCase();
  if (e.includes("manual")) return "Manual snapshot";
  if (hasUnknown || remaining == null || e.includes("unknown") || e.includes("no evidence")) return "Unknown/partial";
  if (e.includes("local")) return "Local spend";
  if (e.includes("tamu")) return "TAMU reported";
  return evidence || "Unknown/partial";
}

const paths = {
  overview: "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
  accounts: "M15 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0ZM3 21v-2a6 6 0 0 1 6-6h4a6 6 0 0 1 6 6v2M18 4a4 4 0 0 1 0 7M20 14q3 2 3 6",
  routing: "M4 5h5c6 0 2 14 9 14h3m-4-4 4 4-4 4M4 19h4q2 0 3-3m3-8q1-3 4-3h3m-4-4 4 4-4 4",
  usage: "M4 3v18h17M9 16v-5m5 5V5m5 11V8",
  connections: "m8 9 7 7-3 3a5 5 0 0 1-7-7zM3 21l2-2m11-4-7-7 3-3a5 5 0 0 1 7 7zM19 5l2-2",
  activity: "M3 6h3m4 0h11M3 12h10m4 0h4M3 18h5m4 0h9M6 4v4h4V4zM13 10v4h4v-4zM8 16v4h4v-4z",
  tokens: "m12 3 10 5-10 5L2 8zM2 12l10 5 10-5M2 16l10 5 10-5",
  pulse: "M2 12h5l3-9 4 18 3-9h5",
  cost: "M17 7c0-5-10-5-10 0s10 4 10 10-10 5-10 0M12 1v22",
  copy: "M8 8h13v13H8zM4 16H3V3h13v1",
  key: "M13 13a6 6 0 1 0-2-2l-9 9v2h4v-3h3v-2zM17 7h.1",
  sun: "M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0ZM12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1",
  moon: "M21 14A9 9 0 0 1 10 3a9 9 0 1 0 11 11Z",
  search: "M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6",
  clock: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM12 7v5l3 2",
  cloud: "M6 19a5 5 0 0 1 0-10 7 7 0 0 1 13 2 4 4 0 0 1-1 8z",
  server: "M3 4h18v6H3zM3 14h18v6H3zM7 7h1m-1 10h1",
  help: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM9 9a3 3 0 1 1 5 2.2c-1 .8-2 1-2 2.3M12 17h.01",
  close: "M5 5l14 14M5 19 19 5",
  plus: "M4 12h16M12 4v16",
  arrow: "M4 12h16m-6-6 6 6-6 6",
};

export function Icon({ name, size = 17 }: { name: keyof typeof paths; size?: number }) {
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
      <path d={paths[name]} />
    </svg>
  );
}
