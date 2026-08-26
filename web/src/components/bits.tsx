import { useEffect, useState, type ReactNode } from "react";
import { Check, Copy } from "lucide-react";
import { Button, Panel } from "./ui";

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

// Toasts report the result of a mutation without stealing focus.
export type Toast = { id: number; kind: "ok" | "error"; text: string };

let nextId = 1;
export function useToasts() {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const push = (kind: Toast["kind"], text: string) => {
    const id = nextId++;
    setToasts((t) => [...t, { id, kind, text }]);
    setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), 4000);
  };
  return {
    toasts,
    ok: (text: string) => push("ok", text),
    fail: (text: string) => push("error", text),
  };
}

export function Toasts({ toasts }: { toasts: Toast[] }) {
  if (!toasts.length) return null;
  return (
    <div className="pointer-events-none fixed bottom-4 left-1/2 z-50 flex -translate-x-1/2 flex-col gap-2 px-4 md:left-auto md:right-4 md:translate-x-0">
      {toasts.map((t) => (
        <Panel
          key={t.id}
          className={`pointer-events-auto min-w-64 text-sm shadow-lg ${
            t.kind === "ok" ? "border-good/50" : "border-crit/50"
          }`}
        >
          <span className={t.kind === "ok" ? "text-good" : "text-crit"}>{t.text}</span>
        </Panel>
      ))}
    </div>
  );
}
