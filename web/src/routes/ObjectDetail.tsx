import { Link, useParams, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Download } from "lucide-react";
import { get } from "../lib/api";
import { Banner, Button, Panel, Section, Skeleton } from "../components/ui";
import { CopyButton } from "../components/bits";

type Detail = {
  Bucket: string; Key: string; Size: string; SizeBytes: number;
  Modified: string; ETag: string; ContentType: string;
  Checksums: { Key: string; Value: string }[];
  Headers: { Key: string; Value: string }[];
  Text: string; Image: boolean; Hex: string;
  Truncated: boolean; RawURL: string; DownURL: string;
};

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-xs text-muted">{label}</dt>
      <dd className="min-w-0 break-all text-xs text-heading">{children}</dd>
    </>
  );
}

export function ObjectPage() {
  const { bucket } = useParams({ from: "/b/$bucket/object" });
  const { key } = useSearch({ from: "/b/$bucket/object" });

  const q = useQuery({
    queryKey: ["object", bucket, key],
    queryFn: () =>
      get<Detail>(`/buckets/${encodeURIComponent(bucket)}/object?key=${encodeURIComponent(key)}`),
  });

  const parent = key.includes("/") ? key.slice(0, key.lastIndexOf("/") + 1) : "";

  if (q.isLoading) return <Skeleton rows={6} />;
  if (!q.data) return <Banner kind="error">No such object.</Banner>;
  const o = q.data;

  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <Link to="/b/$bucket/objects" params={{ bucket }} search={{ prefix: parent }}>
          <Button size="sm" variant="ghost">
            <ArrowLeft className="h-3.5 w-3.5" />
            Back
          </Button>
        </Link>
        <h1 className="nums min-w-0 flex-1 truncate text-sm font-semibold text-heading">{o.Key}</h1>
        <CopyButton value={o.Key} label="copy key" />
        <a href={o.DownURL}>
          <Button size="sm" variant="primary">
            <Download className="h-3.5 w-3.5" />
            Download
          </Button>
        </a>
      </div>

      <Section title="Metadata">
        <Panel>
          <dl className="grid grid-cols-[max-content_1fr] gap-x-5 gap-y-1.5">
            <Row label="Size">{o.Size}</Row>
            <Row label="Content type"><code className="nums">{o.ContentType}</code></Row>
            <Row label="Modified">{o.Modified}</Row>
            <Row label="ETag"><code className="nums">{o.ETag}</code></Row>
            {o.Checksums?.map((c) => (
              <Row key={c.Key} label={c.Key}><code className="nums">{c.Value}</code></Row>
            ))}
            {o.Headers?.map((h) => (
              <Row key={h.Key} label={h.Key}>{h.Value}</Row>
            ))}
          </dl>
        </Panel>
      </Section>

      <Section title="Preview" note={o.Truncated ? "first 256 KB" : undefined}>
        <Panel pad={false}>
          {o.Image ? (
            <div className="flex justify-center bg-sunken p-4">
              <img src={o.RawURL} alt={o.Key} className="max-h-[60vh] max-w-full rounded" />
            </div>
          ) : o.Hex ? (
            <pre className="nums max-h-[60vh] overflow-auto p-3 text-[11px] leading-relaxed text-body">
              {o.Hex}
            </pre>
          ) : o.Text ? (
            <pre className="nums max-h-[60vh] overflow-auto p-3 text-xs leading-relaxed text-body">
              {o.Text}
            </pre>
          ) : (
            <div className="p-6 text-center text-sm text-muted">Empty object.</div>
          )}
        </Panel>
      </Section>
    </>
  );
}
