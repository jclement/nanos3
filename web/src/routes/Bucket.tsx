import { useState } from "react";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { FolderOpen, KeyRound, Plus, Trash2 } from "lucide-react";
import { get, post, patch, del, ApiError } from "../lib/api";
import { bytes, count, exactDuration, when } from "../lib/format";
import {
  Banner, Button, Checkbox, Empty, Field, Input, Panel, Pill, Section,
  Select, Skeleton, Stat, TableWrap, Td, Th,
} from "../components/ui";
import { Confirm, CopyButton, Toasts, useToasts } from "../components/bits";

type Key = {
  id: string; role: string; roleLabel: string; label: string;
  created: string; lastUsed: string;
};
type Detail = {
  name: string; appendOnly: boolean; maxSize: number; retainSecs: number;
  endpoint: string; region: string; connect: string;
  keys: Key[];
  stats: { objects: number; bytes: number; trash: number; trashVersions: number; multipart: number; uploads: number };
};
type Minted = { id: string; secret: string; role: string; roleLabel: string; label: string };

// The three things a credential can be. Append sits between the other two and
// is the one worth explaining, because "write" usually implies "and replace".
const ROLES = [
  { value: "rw", label: "Read-write — full access" },
  { value: "append", label: "Append-only — add new objects, never replace or delete" },
  { value: "ro", label: "Read-only — GET and HEAD" },
];

function roleTone(role: string) {
  return role === "rw" ? "accent" : role === "append" ? "warn" : "muted";
}

export function BucketPage() {
  const { bucket } = useParams({ from: "/b/$bucket" });
  const qc = useQueryClient();
  const nav = useNavigate();
  const { toasts, dismiss, ok, fail } = useToasts();

  const [minted, setMinted] = useState<Minted[]>([]);
  const [revealed, setRevealed] = useState<Record<string, string>>({});
  const [newKey, setNewKey] = useState({ role: "rw", label: "" });
  const [showKeyForm, setShowKeyForm] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const q = useQuery({
    queryKey: ["bucket", bucket],
    queryFn: () => get<Detail>(`/buckets/${encodeURIComponent(bucket)}`),
  });
  const [settings, setSettings] = useState<{ maxSize: string; retain: string; appendOnly: boolean } | null>(null);
  const form = settings ?? {
    maxSize: String(q.data?.maxSize ?? 0),
    retain: q.data ? exactDuration(q.data.retainSecs) : "0",
    appendOnly: q.data?.appendOnly ?? false,
  };

  const createKey = useMutation({
    mutationFn: () => post<Minted>(`/buckets/${encodeURIComponent(bucket)}/keys`, newKey),
    onSuccess: (k) => {
      setMinted((m) => [...m, k]);
      setShowKeyForm(false);
      setNewKey({ role: "rw", label: "" });
      qc.invalidateQueries({ queryKey: ["bucket", bucket] });
    },
    onError: (e) => fail(e instanceof ApiError ? e.message : "Could not create the key"),
  });

  const reveal = useMutation({
    mutationFn: (id: string) =>
      post<{ id: string; secret: string }>(`/buckets/${encodeURIComponent(bucket)}/keys/${id}/reveal`),
    onSuccess: (r) => setRevealed((m) => ({ ...m, [r.id]: r.secret })),
  });

  const revoke = useMutation({
    mutationFn: (id: string) => del(`/buckets/${encodeURIComponent(bucket)}/keys/${id}`),
    onSuccess: () => {
      ok("Key revoked");
      qc.invalidateQueries({ queryKey: ["bucket", bucket] });
    },
    onError: (e) => fail(e instanceof ApiError ? e.message : "Could not revoke the key"),
  });

  const save = useMutation({
    mutationFn: () => patch<Detail>(`/buckets/${encodeURIComponent(bucket)}`, form),
    onSuccess: () => {
      ok("Settings saved");
      setSettings(null);
      qc.invalidateQueries({ queryKey: ["bucket", bucket] });
    },
    onError: (e) => fail(e instanceof ApiError ? e.message : "Could not save"),
  });

  const destroy = useMutation({
    mutationFn: () => del(`/buckets/${encodeURIComponent(bucket)}?force=true&confirm=${encodeURIComponent(bucket)}`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["overview"] });
      nav({ to: "/" });
    },
    onError: (e) => fail(e instanceof ApiError ? e.message : "Could not delete the bucket"),
  });

  if (q.isLoading) return <Skeleton rows={6} />;
  if (!q.data) return <Banner kind="error">No such bucket.</Banner>;
  const s = q.data.stats;

  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <h1 className="text-base font-semibold text-heading">{bucket}</h1>
        {q.data.appendOnly && <Pill tone="warn">append-only bucket</Pill>}
        <Link
          to="/b/$bucket/objects"
          params={{ bucket }}
          search={{ prefix: "" }}
          className="ml-auto"
        >
          <Button size="sm">
            <FolderOpen className="h-3.5 w-3.5" />
            Browse files
          </Button>
        </Link>
      </div>

      {minted.length > 0 && (
        <Section title="Save these credentials" note="shown once">
          <Panel className="border-accent/50">
            {minted.map((k) => (
              <div key={k.id} className="mb-3 border-b border-border pb-3 last:mb-0 last:border-0 last:pb-0">
                <div className="mb-2 flex items-center gap-2">
                  <Pill tone={roleTone(k.role) as "accent"}>{k.roleLabel}</Pill>
                  {k.label && <span className="text-xs text-muted">{k.label}</span>}
                </div>
                <div className="grid gap-2">
                  <div className="flex items-center gap-2">
                    <span className="w-28 shrink-0 text-xs text-muted">Access key ID</span>
                    <code className="nums min-w-0 flex-1 truncate rounded bg-sunken px-2 py-1 text-xs">{k.id}</code>
                    <CopyButton value={k.id} />
                  </div>
                  <div className="flex items-center gap-2">
                    <span className="w-28 shrink-0 text-xs text-muted">Secret</span>
                    <code className="nums min-w-0 flex-1 truncate rounded bg-sunken px-2 py-1 text-xs">{k.secret}</code>
                    <CopyButton value={k.secret} />
                  </div>
                </div>
              </div>
            ))}
            <p className="mt-2 text-xs text-muted">
              Secrets are derived from the master key rather than stored, so these can be revealed
              again later.
            </p>
          </Panel>
        </Section>
      )}

      <div className="mb-5 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Stat label="Objects" value={count(s.objects)} sub={bytes(s.bytes) + " live"} />
        <Stat label="Trash" value={bytes(s.trash)} sub={`${count(s.trashVersions)} versions`} />
        <Stat label="Multipart" value={bytes(s.multipart)} sub={`${count(s.uploads)} in progress`} />
        <Stat label="Keys" value={count(q.data.keys.length)} />
      </div>

      <Section
        title="Access keys"
        action={
          <Button size="sm" variant="primary" onClick={() => setShowKeyForm((v) => !v)}>
            <Plus className="h-3.5 w-3.5" />
            New key
          </Button>
        }
      >
        {showKeyForm && (
          <Panel className="mb-3">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                createKey.mutate();
              }}
            >
              <div className="grid gap-x-4 md:grid-cols-2">
                <Field label="Role">
                  <Select value={newKey.role} onChange={(e) => setNewKey({ ...newKey, role: e.target.value })}>
                    {ROLES.map((r) => (
                      <option key={r.value} value={r.value}>{r.label}</option>
                    ))}
                  </Select>
                </Field>
                <Field label="Label" hint="What will use this key — the NAS, a laptop, CI.">
                  <Input value={newKey.label} onChange={(e) => setNewKey({ ...newKey, label: e.target.value })} />
                </Field>
              </div>
              {newKey.role === "append" && (
                <p className="mb-3 text-xs text-warn">
                  An append-only key can create objects but never replace or delete one — a backup
                  agent holding it cannot destroy what it already wrote, even if the machine is
                  compromised.
                </p>
              )}
              <div className="flex justify-end gap-2">
                <Button onClick={() => setShowKeyForm(false)}>Cancel</Button>
                <Button type="submit" variant="primary" disabled={createKey.isPending}>Create key</Button>
              </div>
            </form>
          </Panel>
        )}

        {q.data.keys.length === 0 ? (
          <Panel pad={false}>
            <Empty icon={<KeyRound className="h-6 w-6" />} title="No access keys">
              This bucket cannot be reached over S3 until you add one.
            </Empty>
          </Panel>
        ) : (
          <TableWrap>
            <thead>
              <tr>
                <Th>Access key ID</Th>
                <Th>Role</Th>
                <Th>Label</Th>
                <Th>Last used</Th>
                <Th right>Actions</Th>
              </tr>
            </thead>
            <tbody>
              {q.data.keys.map((k) => (
                <tr key={k.id} className="hover:bg-hover">
                  <Td mono>
                    <div className="flex flex-col gap-1">
                      <span>{k.id}</span>
                      {revealed[k.id] && (
                        <span className="flex items-center gap-2">
                          <code className="rounded bg-sunken px-1.5 py-0.5 text-xs">{revealed[k.id]}</code>
                          <CopyButton value={revealed[k.id]} />
                        </span>
                      )}
                    </div>
                  </Td>
                  <Td><Pill tone={roleTone(k.role) as "accent"}>{k.roleLabel}</Pill></Td>
                  <Td className="text-muted">{k.label || "—"}</Td>
                  <Td className="text-muted">{k.lastUsed ? when(k.lastUsed) : "never"}</Td>
                  <Td right>
                    <span className="flex justify-end gap-1">
                      <Button size="sm" onClick={() => reveal.mutate(k.id)}>Reveal</Button>
                      <Button size="sm" variant="danger" onClick={() => revoke.mutate(k.id)}>Revoke</Button>
                    </span>
                  </Td>
                </tr>
              ))}
            </tbody>
          </TableWrap>
        )}
      </Section>

      <Section title="Connecting" note="path-style addressing">
        <Panel>
          <div className="mb-3 flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted">Endpoint</span>
            <code className="nums rounded bg-sunken px-2 py-1 text-xs">{q.data.endpoint}</code>
            <CopyButton value={q.data.endpoint} />
            <span className="text-xs text-muted">Region</span>
            <code className="nums rounded bg-sunken px-2 py-1 text-xs">{q.data.region}</code>
            <CopyButton value={q.data.region} />
          </div>
          <div className="relative">
            <pre className="nums overflow-x-auto rounded-lg bg-sunken p-3 text-xs leading-relaxed text-body">
              {q.data.connect}
            </pre>
            <div className="absolute right-2 top-2">
              <CopyButton value={q.data.connect} label="copy" />
            </div>
          </div>
        </Panel>
      </Section>

      <Section title="Settings">
        <Panel>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              save.mutate();
            }}
          >
            <div className="grid gap-x-4 md:grid-cols-2">
              <Field label="Max size" hint="Counts live objects, trash and multipart parts. 0 = unlimited.">
                <Input value={form.maxSize} onChange={(e) => setSettings({ ...form, maxSize: e.target.value })} />
              </Field>
              <Field label="Retain deleted" hint="e.g. 30d. 0 = hard delete.">
                <Input value={form.retain} onChange={(e) => setSettings({ ...form, retain: e.target.value })} />
              </Field>
            </div>
            <Checkbox checked={form.appendOnly} onChange={(v) => setSettings({ ...form, appendOnly: v })}>
              Append-only — refuse every overwrite and delete, from any credential. This survives a
              stolen read-write key, which a per-key role cannot.
            </Checkbox>
            <div className="flex justify-end">
              <Button type="submit" variant="primary" disabled={save.isPending}>Save settings</Button>
            </div>
          </form>
        </Panel>
      </Section>

      <Section title="Danger zone">
        <Panel className="border-crit/40">
          <p className="mb-3 text-sm text-body">
            Deleting <strong className="text-heading">{bucket}</strong> removes its objects, its
            trash, and every access key scoped to it.
          </p>
          <Button variant="danger" onClick={() => setConfirmDelete(true)}>
            <Trash2 className="h-3.5 w-3.5" />
            Delete bucket
          </Button>
        </Panel>
      </Section>

      <Confirm
        open={confirmDelete}
        title={`Delete ${bucket}?`}
        requireText={bucket}
        body={
          <>
            This permanently removes <strong>{count(s.objects)}</strong> objects
            ({bytes(s.bytes)}) and {q.data.keys.length} access key
            {q.data.keys.length === 1 ? "" : "s"}. It cannot be undone.
          </>
        }
        onCancel={() => setConfirmDelete(false)}
        onConfirm={() => {
          setConfirmDelete(false);
          destroy.mutate();
        }}
      />
      <Toasts toasts={toasts} onDismiss={dismiss} />
    </>
  );
}
