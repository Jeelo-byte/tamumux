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
              ×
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
  if (e.includes("tamu")) return "Manual snapshot";
  return evidence || "Unknown/partial";
}
