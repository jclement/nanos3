import { Link, useParams, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, File, Folder, Inbox } from "lucide-react";
import { get } from "../lib/api";
import { bytes, plural } from "../lib/format";
import { Empty, Panel, Section, Skeleton, TableWrap, Td, Th } from "../components/ui";

type Entry = {
  name: string; isPrefix: boolean; key: string; prefix: string;
  size: string; modified: string; type: string; count: string;
};
type Listing = {
  prefix: string; entries: Entry[]; objects: number; bytes: number;
  truncated: boolean; crumbs: { Name: string; Href: string }[];
};

export function ObjectsPage() {
  const { bucket } = useParams({ from: "/b/$bucket/objects" });
  const { prefix } = useSearch({ from: "/b/$bucket/objects" });

  const q = useQuery({
    queryKey: ["objects", bucket, prefix],
    queryFn: () =>
      get<Listing>(`/buckets/${encodeURIComponent(bucket)}/objects?prefix=${encodeURIComponent(prefix)}`),
  });

  // Build the breadcrumb from the prefix itself so it works on a deep link.
  const parts = prefix ? prefix.replace(/\/$/, "").split("/") : [];
  const crumbs = parts.map((name, i) => ({
    name,
    prefix: parts.slice(0, i + 1).join("/") + "/",
  }));

  return (
    <>
      <nav className="mb-3 flex flex-wrap items-center gap-1 text-sm">
        <Link
          to="/b/$bucket"
          params={{ bucket }}
          className="font-medium text-accent hover:underline"
        >
          {bucket}
        </Link>
        {crumbs.map((c) => (
          <span key={c.prefix} className="flex items-center gap-1">
            <ChevronRight className="h-3.5 w-3.5 text-muted" />
            <Link
              to="/b/$bucket/objects"
              params={{ bucket }}
              search={{ prefix: c.prefix }}
              className="text-accent hover:underline"
            >
              {c.name}
            </Link>
          </span>
        ))}
      </nav>

      <Section
        title="Files"
        note={q.data ? `${plural(q.data.objects, "object")} · ${bytes(q.data.bytes)}` : undefined}
      >
        {q.isLoading ? (
          <Panel pad={false}><Skeleton /></Panel>
        ) : !q.data || q.data.entries.length === 0 ? (
          <Panel pad={false}>
            <Empty icon={<Inbox className="h-6 w-6" />} title="Nothing here">
              This prefix holds no objects.
            </Empty>
          </Panel>
        ) : (
          <TableWrap>
            <thead>
              <tr>
                <Th>Name</Th>
                <Th right>Size</Th>
                <Th>Type</Th>
                <Th right>Modified</Th>
              </tr>
            </thead>
            <tbody>
              {prefix && (
                <tr className="hover:bg-hover">
                  <Td>
                    <Link
                      to="/b/$bucket/objects"
                      params={{ bucket }}
                      search={{ prefix: parts.slice(0, -1).join("/") + (parts.length > 1 ? "/" : "") }}
                      className="flex items-center gap-2 text-muted hover:text-accent"
                    >
                      <Folder className="h-4 w-4" />
                      ..
                    </Link>
                  </Td>
                  <Td right /><Td /><Td right />
                </tr>
              )}
              {q.data.entries.map((e) => (
                <tr key={e.name} className="hover:bg-hover">
                  <Td>
                    {e.isPrefix ? (
                      <Link
                        to="/b/$bucket/objects"
                        params={{ bucket }}
                        search={{ prefix: e.prefix }}
                        className="flex items-center gap-2 font-medium text-heading hover:text-accent"
                      >
                        <Folder className="h-4 w-4 text-accent" />
                        {e.name}
                      </Link>
                    ) : (
                      <Link
                        to="/b/$bucket/object"
                        params={{ bucket }}
                        search={{ key: e.key }}
                        className="flex items-center gap-2 text-heading hover:text-accent"
                      >
                        <File className="h-4 w-4 text-muted" />
                        <span className="truncate">{e.name}</span>
                      </Link>
                    )}
                  </Td>
                  <Td right mono>{e.size}</Td>
                  <Td className="text-muted">{e.isPrefix ? e.count : e.type}</Td>
                  <Td right mono className="text-muted">{e.modified || "—"}</Td>
                </tr>
              ))}
            </tbody>
          </TableWrap>
        )}
        {q.data?.truncated && (
          <p className="mt-2 text-xs text-muted">
            Only the first entries are shown — open a subfolder to narrow it down.
          </p>
        )}
        <p className="mt-2 text-xs text-muted">
          Read-only. Nothing on this page can change or delete an object.
        </p>
      </Section>
    </>
  );
}
