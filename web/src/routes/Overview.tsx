import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Database, Plus } from "lucide-react";
import { get, post, ApiError } from "../lib/api";
import { bytes, count, plural, retainLabel } from "../lib/format";
import {
  Banner, Button, Checkbox, Empty, Field, Input, Panel, Pill,
  Section, Skeleton, Stat, TableWrap, Td, Th,
} from "../components/ui";
import { useToasts, Toasts } from "../components/bits";

type Bucket = {
  name: string; objects: number; bytes: number; trash: number; keys: number;
  appendOnly: boolean; maxSize: number; retainSecs: number; uploads: number;
};
type Overview = {
  buckets: Bucket[];
  totals: {
    objects: number; bytes: number; trash: number; uploads: number;
    requests: number; authFailures: number; bytesIn: number; bytesOut: number; denied: number;
  };
};

export function Overview() {
  const qc = useQueryClient();
  const { toasts, dismiss, ok, fail } = useToasts();
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState({ name: "", appendOnly: false, maxSize: "0", retain: "0" });
  const [error, setError] = useState("");

  const q = useQuery({ queryKey: ["overview"], queryFn: () => get<Overview>("/overview") });

  const create = useMutation({
    mutationFn: () => post<{ name: string }>("/buckets", form),
    onSuccess: (b) => {
      ok(`Created ${b.name}`);
      setOpen(false);
      setForm({ name: "", appendOnly: false, maxSize: "0", retain: "0" });
      setError("");
      qc.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (e) => {
      const msg = e instanceof ApiError ? e.message : "Could not create the bucket";
      setError(msg);
      fail(msg);
    },
  });

  const t = q.data?.totals;

  return (
    <>
      <div className="mb-5 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Stat label="Objects" value={t ? count(t.objects) : "—"} sub={t ? bytes(t.bytes) + " live" : ""} />
        <Stat label="Trash" value={t ? bytes(t.trash) : "—"} sub="awaiting purge" />
        <Stat label="Requests" value={t ? count(t.requests) : "—"} sub={t ? `${count(t.authFailures)} auth failures` : ""} />
        <Stat label="Transfer" value={t ? bytes(t.bytesIn + t.bytesOut) : "—"} sub={t ? `${bytes(t.bytesIn)} in · ${bytes(t.bytesOut)} out` : ""} />
      </div>

      <Section
        title="Buckets"
        note={q.data ? plural(q.data.buckets.length, "bucket") : undefined}
        action={
          <Button variant="primary" size="sm" onClick={() => setOpen((v) => !v)}>
            <Plus className="h-3.5 w-3.5" />
            New bucket
          </Button>
        }
      >
        {open && (
          <Panel className="mb-3">
            {error && <Banner kind="error">{error}</Banner>}
            <form
              onSubmit={(e) => {
                e.preventDefault();
                create.mutate();
              }}
            >
              <div className="grid gap-x-4 md:grid-cols-3">
                <Field label="Name" hint="Lowercase letters, digits and dashes.">
                  <Input
                    value={form.name}
                    autoFocus
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                  />
                </Field>
                <Field label="Max size" hint="e.g. 50GB. 0 = unlimited.">
                  <Input value={form.maxSize} onChange={(e) => setForm({ ...form, maxSize: e.target.value })} />
                </Field>
                <Field label="Retain deleted" hint="e.g. 30d. 0 = delete immediately.">
                  <Input value={form.retain} onChange={(e) => setForm({ ...form, retain: e.target.value })} />
                </Field>
              </div>
              <Checkbox checked={form.appendOnly} onChange={(v) => setForm({ ...form, appendOnly: v })}>
                Append-only — refuse every overwrite and delete, from <em>any</em> credential
              </Checkbox>
              <div className="flex justify-end gap-2">
                <Button onClick={() => setOpen(false)}>Cancel</Button>
                <Button type="submit" variant="primary" disabled={create.isPending || !form.name}>
                  Create bucket
                </Button>
              </div>
              <p className="mt-2 text-xs text-muted">
                No access keys are created with the bucket — add them afterwards, scoped to what
                each client actually needs.
              </p>
            </form>
          </Panel>
        )}

        {q.isLoading ? (
          <Panel pad={false}>
            <Skeleton />
          </Panel>
        ) : q.data && q.data.buckets.length === 0 ? (
          <Panel pad={false}>
            <Empty icon={<Database className="h-6 w-6" />} title="No buckets yet">
              Create one, then add an access key for whatever will write to it.
            </Empty>
          </Panel>
        ) : (
          <TableWrap>
            <thead>
              <tr>
                <Th>Bucket</Th>
                <Th right>Objects</Th>
                <Th right>Size</Th>
                <Th right>Trash</Th>
                <Th right>Keys</Th>
                <Th>Policy</Th>
              </tr>
            </thead>
            <tbody>
              {q.data?.buckets.map((b) => (
                <tr key={b.name} className="hover:bg-hover">
                  <Td>
                    <Link
                      to="/b/$bucket"
                      params={{ bucket: b.name }}
                      className="font-medium text-heading hover:text-accent"
                    >
                      {b.name}
                    </Link>
                  </Td>
                  <Td right mono>{count(b.objects)}</Td>
                  <Td right mono>{bytes(b.bytes)}</Td>
                  <Td right mono className="text-muted">{b.trash ? bytes(b.trash) : "—"}</Td>
                  <Td right mono>{b.keys || <span className="text-warn">0</span>}</Td>
                  <Td>
                    <span className="flex flex-wrap gap-1">
                      {b.appendOnly && <Pill tone="warn">append-only</Pill>}
                      {b.maxSize > 0 && <Pill>max {bytes(b.maxSize)}</Pill>}
                      {b.retainSecs > 0 && <Pill>retain {retainLabel(b.retainSecs)}</Pill>}
                    </span>
                  </Td>
                </tr>
              ))}
            </tbody>
          </TableWrap>
        )}
      </Section>
      <Toasts toasts={toasts} onDismiss={dismiss} />
    </>
  );
}
