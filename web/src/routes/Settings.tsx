import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { get, put, post, ApiError } from "../lib/api";
import {
  Banner, Button, Checkbox, Field, Input, Panel, Pill, Section, Select,
} from "../components/ui";
import { CopyButton, Toasts, useToasts } from "../components/bits";

type Settings = {
  metrics: boolean; logLevel: string; region: string;
  ipHeaders?: string; ipPriority?: string; publicHost?: string;
};
type Conn = {
  Peer: string; Client: string; DetectedHeader: string; Scheme: string;
  CookieSecure: boolean; Host: string;
  Headers: { Key: string; Value: string }[];
  Suggest: string; SuggestValue: string;
};
type Payload = {
  settings: Settings;
  locks: Record<string, string>;
  network: { Listen: string; TLS: string };
  detectedBase: string;
  connection: Conn;
  suggestions: string[];
  logLevels: string[];
  passwordFixed: boolean;
};

export function SettingsPage() {
  const qc = useQueryClient();
  const { toasts, dismiss, ok, fail } = useToasts();
  const [pwError, setPwError] = useState("");
  const [runtime, setRuntime] = useState<Settings | null>(null);
  const [proxy, setProxy] = useState<Settings | null>(null);
  const [pw, setPw] = useState({ password: "", confirm: "" });

  const q = useQuery({ queryKey: ["settings"], queryFn: () => get<Payload>("/settings") });

  const save = useMutation({
    mutationFn: (body: Record<string, unknown>) => put<Payload>("/settings", body),
    onSuccess: () => {
      ok("Settings saved");
      setRuntime(null);
      setProxy(null);
      qc.invalidateQueries({ queryKey: ["settings"] });
    },
    onError: (e) => fail(e instanceof ApiError ? e.message : "Could not save"),
  });

  const changePw = useMutation({
    mutationFn: () => post("/password", pw),
    onSuccess: () => {
      setPwError("");
      qc.invalidateQueries();
    },
    onError: (e) => {
      const msg = e instanceof ApiError ? e.message : "Could not change the password";
      setPwError(msg);
      fail(msg);
    },
  });

  if (!q.data) return <div className="text-sm text-muted">Loading…</div>;
  const { locks, network, connection: c, detectedBase } = q.data;
  const rt = runtime ?? q.data.settings;
  const px = proxy ?? q.data.settings;
  const lock = (k: string) => locks[k];

  return (
    <>
      <Section title="Runtime" note="applies immediately">
        <Panel>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              save.mutate({ section: "runtime", ...rt });
            }}
          >
            <Checkbox
              checked={rt.metrics}
              disabled={!!lock("metrics")}
              onChange={(v) => setRuntime({ ...rt, metrics: v })}
            >
              Serve unauthenticated Prometheus metrics at <code className="nums">/metrics</code>
            </Checkbox>
            {lock("metrics") && (
              <p className="mb-3 text-xs text-warn">Pinned by <code>{lock("metrics")}</code>.</p>
            )}
            <div className="grid gap-x-4 md:grid-cols-2">
              <Field label="Log level" lock={lock("logLevel")}>
                <Select
                  value={rt.logLevel}
                  disabled={!!lock("logLevel")}
                  onChange={(e) => setRuntime({ ...rt, logLevel: e.target.value })}
                >
                  {q.data.logLevels.map((l) => <option key={l} value={l}>{l}</option>)}
                </Select>
              </Field>
              <Field
                label="Region"
                lock={lock("region")}
                hint="Cosmetic — a signature from any region is accepted."
              >
                <Input
                  value={rt.region}
                  disabled={!!lock("region")}
                  onChange={(e) => setRuntime({ ...rt, region: e.target.value })}
                />
              </Field>
            </div>
            <div className="flex justify-end">
              <Button type="submit" variant="primary" disabled={save.isPending}>Save runtime</Button>
            </div>
          </form>
        </Panel>
      </Section>

      <Section title="Address and proxy">
        <Panel>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              save.mutate({ section: "proxy", ...px });
            }}
          >
            <Field
              label="Public URL"
              lock={lock("publicHost")}
              hint={<>Shown in the connection snippets. Empty uses what each request reveals — currently <code className="nums">{detectedBase}</code>.</>}
            >
              <Input
                value={px.publicHost ?? ""}
                placeholder={detectedBase}
                disabled={!!lock("publicHost")}
                onChange={(e) => setProxy({ ...px, publicHost: e.target.value })}
              />
            </Field>
            <div className="grid gap-x-4 md:grid-cols-2">
              <Field
                label="Trusted IP proxy headers"
                lock={lock("ipHeaders")}
                hint="Comma separated, in priority order. Empty means nanos3 is not behind a proxy."
              >
                <Input
                  value={px.ipHeaders ?? ""}
                  placeholder="none — direct connection"
                  disabled={!!lock("ipHeaders")}
                  onChange={(e) => setProxy({ ...px, ipHeaders: e.target.value })}
                />
              </Field>
              <Field label="IP priority" lock={lock("ipHeaders")}>
                <Select
                  value={px.ipPriority || "rightmost"}
                  disabled={!!lock("ipHeaders")}
                  onChange={(e) => setProxy({ ...px, ipPriority: e.target.value })}
                >
                  <option value="rightmost">Use rightmost IP</option>
                  <option value="leftmost">Use leftmost IP</option>
                </Select>
              </Field>
            </div>
            <div className="mb-3 flex flex-wrap items-center gap-1.5 text-xs text-muted">
              Suggestions:
              {q.data.suggestions.map((h) => (
                <button
                  key={h}
                  type="button"
                  className="rounded border border-border bg-sunken px-1.5 py-0.5 text-xs text-body hover:border-accent hover:text-heading"
                  onClick={() => setProxy({ ...px, ipHeaders: h })}
                >
                  {h}
                </button>
              ))}
            </div>
            {px.ipHeaders && (
              <p className="mb-3 text-xs text-warn">
                Anyone who can reach nanos3 directly can forge these headers. Only keep this set
                while nanos3 is reachable <strong>solely</strong> through your proxy.
              </p>
            )}
            <div className="flex justify-end">
              <Button type="submit" variant="primary" disabled={save.isPending}>Save proxy settings</Button>
            </div>
          </form>
        </Panel>
      </Section>

      <Section title="This connection" note="what nanos3 sees of your browser">
        <Panel>
          <div className="mb-3 rounded-lg border border-accent/40 bg-accent/10 p-3 text-sm">
            <div>
              <span className="text-muted">Resolved user IP:</span>{" "}
              <strong className="nums text-heading">{c.Client}</strong>
            </div>
            <div>
              <span className="text-muted">Detected proxy header:</span>{" "}
              <strong className="nums text-heading">
                {c.DetectedHeader || "none — using the peer address"}
              </strong>
            </div>
          </div>
          <dl className="grid grid-cols-[max-content_1fr] gap-x-5 gap-y-1.5 text-xs">
            <dt className="text-muted">Peer address</dt>
            <dd className="nums text-heading">{c.Peer}</dd>
            <dt className="text-muted">Host</dt>
            <dd className="nums text-heading">{c.Host}</dd>
            <dt className="text-muted">Scheme</dt>
            <dd className="text-heading">
              <code className="nums">{c.Scheme}</code> · session cookie{" "}
              {c.CookieSecure ? "is" : <strong>is not</strong>} marked Secure
            </dd>
            {c.Headers?.map((h) => (
              <span key={h.Key} className="contents">
                <dt className="text-muted">{h.Key}</dt>
                <dd className="nums break-all text-heading">{h.Value}</dd>
              </span>
            ))}
          </dl>
          <p className="mt-3 text-xs text-muted">{c.Suggest}</p>
          {c.SuggestValue && (
            <div className="mt-2">
              <CopyButton value={c.SuggestValue} label={`copy ${c.SuggestValue}`} />
            </div>
          )}
        </Panel>
      </Section>

      <Section title="Network" note="from the command line">
        <Panel>
          <dl className="grid grid-cols-[max-content_1fr] gap-x-5 gap-y-1.5 text-xs">
            <dt className="text-muted">Listen address</dt>
            <dd className="nums text-heading">{network.Listen}</dd>
            <dt className="text-muted">TLS</dt>
            <dd className="text-heading">{network.TLS}</dd>
          </dl>
          <p className="mt-3 text-xs text-muted">
            The socket belongs to however nanos3 was launched — its compose file, unit file or
            plist — not to this page. A wrong value here would not surface until a restart, by
            which point this dashboard would be unreachable.
          </p>
        </Panel>
      </Section>

      <Section title="Admin password">
        <Panel>
          {q.data.passwordFixed ? (
            <p className="text-xs text-muted">
              Set by <code className="nums">--admin-password</code>. Change it there and restart.
            </p>
          ) : (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                changePw.mutate();
              }}
            >
              {pwError && <Banner kind="error" onDismiss={() => setPwError("")}>{pwError}</Banner>}
              <div className="grid gap-x-4 md:grid-cols-2">
                <Field label="New password">
                  <Input
                    type="password"
                    value={pw.password}
                    autoComplete="new-password"
                    onChange={(e) => setPw({ ...pw, password: e.target.value })}
                  />
                </Field>
                <Field label="Confirm">
                  <Input
                    type="password"
                    value={pw.confirm}
                    autoComplete="new-password"
                    onChange={(e) => setPw({ ...pw, confirm: e.target.value })}
                  />
                </Field>
              </div>
              <div className="flex items-center justify-between gap-3">
                <p className="text-xs text-muted">
                  Changing it signs out every browser, including this one.
                </p>
                <Button type="submit" variant="primary" disabled={!pw.password}>
                  Change password
                </Button>
              </div>
            </form>
          )}
        </Panel>
      </Section>

      <div className="mb-6 flex items-center gap-2 text-xs text-muted">
        <Pill>{q.data.settings.metrics ? "metrics on" : "metrics off"}</Pill>
        <Pill>{q.data.settings.logLevel}</Pill>
        <Pill>{q.data.settings.region}</Pill>
      </div>
      <Toasts toasts={toasts} onDismiss={dismiss} />
    </>
  );
}
