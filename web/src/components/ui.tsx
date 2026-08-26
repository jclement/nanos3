import type { ReactNode } from "react";
import { AlertTriangle, CheckCircle2, Info, Lock, X } from "lucide-react";

// The shared vocabulary. Everything here names a semantic colour token rather
// than a palette entry, so the light/dark swap happens in one place.

export function Panel({
  children,
  className = "",
  pad = true,
}: {
  children: ReactNode;
  className?: string;
  pad?: boolean;
}) {
  return (
    <div
      className={`rounded-lg border border-border bg-surface ${pad ? "p-4" : ""} ${className}`}
    >
      {children}
    </div>
  );
}

export function SectionHead({
  title,
  note,
  action,
}: {
  title: string;
  note?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="mb-2 flex items-center gap-3">
      <h2 className="text-[11px] font-semibold uppercase tracking-wider text-muted">
        {title}
      </h2>
      {note && <span className="text-xs text-muted">{note}</span>}
      {action && <div className="ml-auto">{action}</div>}
    </div>
  );
}

export function Section({
  title,
  note,
  action,
  children,
}: {
  title: string;
  note?: ReactNode;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="mb-6">
      <SectionHead title={title} note={note} action={action} />
      {children}
    </section>
  );
}

type ButtonProps = {
  children: ReactNode;
  onClick?: () => void;
  type?: "button" | "submit";
  variant?: "primary" | "default" | "danger" | "ghost";
  size?: "sm" | "md";
  disabled?: boolean;
  title?: string;
  className?: string;
};

export function Button({
  children,
  onClick,
  type = "button",
  variant = "default",
  size = "md",
  disabled,
  title,
  className = "",
}: ButtonProps) {
  const base =
    "inline-flex items-center gap-1.5 rounded-md border font-medium transition-colors disabled:opacity-50 disabled:pointer-events-none";
  // 44px tap targets on touch, tighter on pointer devices.
  const sizes = {
    sm: "px-2 py-1 text-xs min-h-8",
    md: "px-3 py-1.5 text-sm min-h-9",
  }[size];
  const variants = {
    primary: "bg-accent text-accent-fg border-accent hover:brightness-110",
    default: "bg-sunken text-body border-border hover:bg-hover hover:text-heading",
    danger: "bg-transparent text-crit border-crit/50 hover:bg-crit/10",
    ghost: "bg-transparent text-muted border-transparent hover:bg-hover hover:text-heading",
  }[variant];
  return (
    <button
      type={type}
      onClick={onClick}
      disabled={disabled}
      title={title}
      className={`${base} ${sizes} ${variants} ${className}`}
    >
      {children}
    </button>
  );
}

export function Field({
  label,
  hint,
  lock,
  children,
}: {
  label: string;
  hint?: ReactNode;
  lock?: string;
  children: ReactNode;
}) {
  return (
    <label className="mb-3 block">
      <span className="mb-1 block text-xs font-medium text-heading">{label}</span>
      {children}
      {hint && <span className="mt-1 block text-xs text-muted">{hint}</span>}
      {lock && (
        <span className="mt-1 flex items-center gap-1 text-xs text-warn">
          <Lock className="h-3 w-3" />
          Pinned by <code className="font-mono">{lock}</code> — change it there.
        </span>
      )}
    </label>
  );
}

const inputBase =
  "w-full rounded-md border border-border bg-sunken px-2 py-1.5 text-sm text-heading placeholder:text-muted disabled:opacity-60";

export function Input(props: React.InputHTMLAttributes<HTMLInputElement>) {
  return <input {...props} className={`${inputBase} ${props.className ?? ""}`} />;
}

export function Select(props: React.SelectHTMLAttributes<HTMLSelectElement>) {
  return <select {...props} className={`${inputBase} ${props.className ?? ""}`} />;
}

export function Checkbox({
  checked,
  onChange,
  disabled,
  children,
}: {
  checked: boolean;
  onChange: (v: boolean) => void;
  disabled?: boolean;
  children: ReactNode;
}) {
  return (
    <label className="mb-3 flex items-start gap-2 text-sm text-body">
      <input
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
        className="mt-0.5 h-4 w-4 shrink-0 accent-accent"
      />
      <span>{children}</span>
    </label>
  );
}

export function Banner({
  kind = "info",
  children,
  onDismiss,
}: {
  kind?: "info" | "ok" | "warn" | "error";
  children: ReactNode;
  onDismiss?: () => void;
}) {
  const styles = {
    info: "border-accent/40 bg-accent/10 text-heading",
    ok: "border-good/40 bg-good/10 text-heading",
    warn: "border-warn/40 bg-warn/10 text-heading",
    error: "border-crit/40 bg-crit/10 text-heading",
  }[kind];
  const Icon = { info: Info, ok: CheckCircle2, warn: AlertTriangle, error: AlertTriangle }[kind];
  return (
    <div className={`mb-4 flex items-start gap-2 rounded-lg border p-3 text-sm ${styles}`}>
      <Icon className="mt-0.5 h-4 w-4 shrink-0" />
      <div className="min-w-0 flex-1">{children}</div>
      {onDismiss && (
        <button onClick={onDismiss} className="text-muted hover:text-heading" aria-label="Dismiss">
          <X className="h-4 w-4" />
        </button>
      )}
    </div>
  );
}

export function Pill({
  children,
  tone = "muted",
}: {
  children: ReactNode;
  tone?: "muted" | "accent" | "good" | "warn" | "crit";
}) {
  const tones = {
    muted: "border-border text-muted",
    accent: "border-accent/40 text-accent",
    good: "border-good/40 text-good",
    warn: "border-warn/40 text-warn",
    crit: "border-crit/40 text-crit",
  }[tone];
  return (
    <span
      className={`inline-block rounded-full border px-1.5 py-px text-[10px] uppercase tracking-wide ${tones}`}
    >
      {children}
    </span>
  );
}

// Tables beat cards for data. Wide content scrolls inside its own container so
// the page never scrolls sideways.
export function TableWrap({ children }: { children: ReactNode }) {
  return (
    <div className="overflow-x-auto rounded-lg border border-border bg-surface">
      <table className="w-full border-collapse text-sm">{children}</table>
    </div>
  );
}

export function Th({
  children,
  right,
}: {
  children: ReactNode;
  right?: boolean;
}) {
  return (
    <th
      className={`sticky top-0 z-10 border-b border-border bg-surface px-2 py-1.5 text-[11px] font-semibold uppercase tracking-wider text-muted ${
        right ? "text-right" : "text-left"
      }`}
    >
      {children}
    </th>
  );
}

export function Td({
  children,
  right,
  mono,
  className = "",
}: {
  children?: ReactNode;
  right?: boolean;
  mono?: boolean;
  className?: string;
}) {
  return (
    <td
      className={`border-b border-border px-2 py-1 ${right ? "text-right" : ""} ${
        mono ? "nums" : ""
      } ${className}`}
    >
      {children}
    </td>
  );
}

export function Empty({
  icon,
  title,
  children,
}: {
  icon?: ReactNode;
  title: string;
  children?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center gap-2 px-4 py-12 text-center">
      {icon && <div className="text-muted">{icon}</div>}
      <div className="text-sm font-medium text-heading">{title}</div>
      {children && <div className="text-xs text-muted">{children}</div>}
    </div>
  );
}

export function Skeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className="space-y-2 p-4">
      {Array.from({ length: rows }).map((_, i) => (
        <div key={i} className="h-4 animate-pulse rounded bg-hover" />
      ))}
    </div>
  );
}

export function Stat({
  label,
  value,
  sub,
}: {
  label: string;
  value: ReactNode;
  sub?: ReactNode;
}) {
  return (
    <Panel className="min-w-0">
      <div className="text-[11px] font-semibold uppercase tracking-wider text-muted">
        {label}
      </div>
      <div className="nums mt-1 truncate text-2xl font-semibold text-heading">{value}</div>
      {sub && <div className="mt-0.5 truncate text-xs text-muted">{sub}</div>}
    </Panel>
  );
}
