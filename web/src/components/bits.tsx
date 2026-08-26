import { useEffect, useState, type ReactNode } from "react";
import { AlertTriangle, Check, CheckCircle2, Copy, X } from "lucide-react";
import { Button } from "./ui";

// Copy-to-clipboard that confirms in place. Access keys and endpoints are the
// whole reason this dashboard exists, so copying them has to be one click and
// visibly succeed.
export function CopyButton({ value, label = "copy" }: { value: string; label?: string }) {
  const [done, setDone] = useState(false);
  useEffect(() => {
    if (!done) return;
    const t = setTimeout(() => setDone(false), 1400);
    return () => clearTimeout(t);
  }, [done]);
  return (
    <Button
      size="sm"
      variant={done ? "primary" : "default"}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value);
          setDone(true);
        } catch {
          // Clipboard access can be refused; the value is selectable anyway.
        }
      }}
      title={`Copy ${value.length > 40 ? "value" : value}`}
    >
      {done ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
      {done ? "copied" : label}
    </Button>
  );
}

// A destructive action always asks first, and asks in terms of what will be
// lost rather than "are you sure".
export function Confirm({
  open,
  title,
  body,
  confirmLabel = "Delete",
  requireText,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  body: ReactNode;
  confirmLabel?: string;
  /** When set, the exact text the operator must type before confirming. */
  requireText?: string;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const [typed, setTyped] = useState("");
  useEffect(() => {
    if (!open) return;
    setTyped("");
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onCancel();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onCancel]);

  if (!open) return null;
  const ready = !requireText || typed === requireText;
  return (
    <div
      className="fixed inset-0 z-50 flex items-end justify-center bg-black/50 p-0 md:items-center md:p-4"
      onClick={onCancel}
    >
      {/* Full-screen sheet on mobile, centred dialog from md up. */}
      <div
        className="w-full max-w-md rounded-t-xl border border-border bg-surface p-4 md:rounded-xl"
        onClick={(e) => e.stopPropagation()}
      >
        <h2 className="mb-2 text-sm font-semibold text-heading">{title}</h2>
        <div className="mb-4 text-sm text-body">{body}</div>
        {requireText && (
          <label className="mb-4 block">
            <span className="mb-1 block text-xs text-muted">
              Type <code className="nums text-heading">{requireText}</code> to confirm
            </span>
            <input
              autoFocus
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && ready) onConfirm();
              }}
              className="nums w-full rounded-md border border-border bg-sunken px-2 py-1.5 text-sm text-heading"
            />
          </label>
        )}
        <div className="flex justify-end gap-2">
          <Button onClick={onCancel}>Cancel</Button>
          <Button variant="danger" disabled={!ready} onClick={onConfirm}>
            {confirmLabel}
          </Button>
        </div>
      </div>
    </div>
  );
}

// Toasts report the result of a mutation. They are fixed to the viewport
// because the thing being reported on is often a form far down a long page —
// a banner at the top of Settings is invisible to someone submitting the
// password panel at the bottom, which is exactly how this started.
export type Toast = { id: number; kind: "ok" | "error"; text: string };

let nextId = 1;

export function useToasts() {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const dismiss = (id: number) => setToasts((t) => t.filter((x) => x.id !== id));
  const push = (kind: Toast["kind"], text: string) => {
    const id = nextId++;
    setToasts((t) => [...t, { id, kind, text }]);
    // Successes fade; failures wait to be read. Auto-dismissing an error the
    // operator has not looked at yet just loses it more slowly.
    if (kind === "ok") setTimeout(() => dismiss(id), 4000);
  };
  return {
    toasts,
    dismiss,
    ok: (text: string) => push("ok", text),
    fail: (text: string) => push("error", text),
  };
}

export function Toasts({
  toasts,
  onDismiss,
}: {
  toasts: Toast[];
  onDismiss: (id: number) => void;
}) {
  if (!toasts.length) return null;
  return (
    <div
      // aria-live so a screen reader announces the result without focus moving.
      role="status"
      aria-live="polite"
      className="pointer-events-none fixed inset-x-0 bottom-0 z-50 flex flex-col items-center gap-2 p-3 md:inset-x-auto md:right-4 md:items-end"
      style={{ paddingBottom: "max(0.75rem, env(safe-area-inset-bottom))" }}
    >
      {toasts.map((t) => (
        <div
          key={t.id}
          className={`pointer-events-auto flex w-full max-w-sm items-start gap-2 rounded-lg border bg-surface p-3 text-sm shadow-lg ${
            t.kind === "ok" ? "border-good/50" : "border-crit/50"
          }`}
        >
          {t.kind === "ok" ? (
            <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-good" />
          ) : (
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-crit" />
          )}
          <span className="min-w-0 flex-1 text-heading">{t.text}</span>
          <button
            onClick={() => onDismiss(t.id)}
            aria-label="Dismiss"
            className="shrink-0 text-muted hover:text-heading"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      ))}
    </div>
  );
}
