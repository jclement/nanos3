import { useNavigate, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Download, Search } from "lucide-react";
import { get } from "../lib/api";
import { clock } from "../lib/format";
import { Button, Empty, Input, Panel, Pill, Section, Select, Skeleton } from "../components/ui";

type Record_ = {
  seq: number; time: string; level: string; msg: string;
  attrs: { Key: string; Value: string }[];
};
type Logs = {
  records: Record_[]; held: number; capacity: number;
  level: string; query: string; levels: string[];
};

const tone = (l: string) =>
  l === "error" ? "crit" : l === "warn" ? "warn" : l === "debug" ? "muted" : "accent";

export function LogsPage() {
  const { level, q: query } = useSearch({ from: "/logs" });
  const nav = useNavigate({ from: "/logs" });
  const [draft, setDraft] = useState(query);

  const logs = useQuery({
    queryKey: ["logs", level, query],
    queryFn: () =>
      get<Logs>(`/logs?level=${encodeURIComponent(level)}&q=${encodeURIComponent(query)}`),
    // A tail should move on its own; three seconds is frequent enough to feel
    // live without hammering a machine that may be doing real work.
    refetchInterval: 3000,
  });

  return (
    <Section
      title="Logs"
      note={logs.data ? `${logs.data.held} of ${logs.data.capacity} lines held in memory` : undefined}
      action={
        <a href={`/admin/api/v1/logs/download?level=${encodeURIComponent(level)}&q=${encodeURIComponent(query)}`}>
          <Button size="sm">
            <Download className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">Download</span>
          </Button>
        </a>
      }
    >
      <Panel pad={false}>
        <form
          className="flex flex-wrap items-center gap-2 border-b border-border p-2"
          onSubmit={(e) => {
            e.preventDefault();
            nav({ search: { level, q: draft } });
          }}
        >
          <Select
            value={level}
            className="w-auto"
            onChange={(e) => nav({ search: { level: e.target.value, q: query } })}
          >
            {(logs.data?.levels ?? ["debug", "info", "warn", "error"]).map((l) => (
              <option key={l} value={l}>{l} and above</option>
            ))}
          </Select>
          <div className="relative min-w-40 flex-1">
            <Search className="pointer-events-none absolute left-2 top-2 h-4 w-4 text-muted" />
            <Input
              value={draft}
              placeholder="filter messages and fields"
              className="pl-8"
              onChange={(e) => setDraft(e.target.value)}
            />
          </div>
          <Button type="submit" size="sm">Apply</Button>
        </form>

        <div className="max-h-[65vh] overflow-auto">
          {logs.isLoading ? (
            <Skeleton rows={8} />
          ) : !logs.data?.records.length ? (
            <Empty title="Nothing matches">Try a lower level or a different filter.</Empty>
          ) : (
            <table className="w-full border-collapse">
              <tbody>
                {logs.data.records.map((r) => (
                  // align-top is needed because a long message wraps under its
                  // own column, but the three cells run at three different font
                  // sizes — so they only line up if they share one line box.
                  // leading-5 gives each a 20px first line to sit centred in.
                  <tr key={r.seq} className="align-top hover:bg-hover">
                    <td className="nums whitespace-nowrap border-b border-border px-2 py-1.5 text-[11px] leading-5 text-muted">
                      {clock(r.time)}
                    </td>
                    <td className="w-px border-b border-border px-2 py-1.5 leading-5">
                      <span className="flex h-5 items-center">
                        <Pill tone={tone(r.level) as "accent"}>{r.level}</Pill>
                      </span>
                    </td>
                    <td className="border-b border-border px-2 py-1.5 text-xs leading-5">
                      <span
                        className={
                          r.level === "error"
                            ? "text-crit"
                            : r.level === "warn"
                              ? "text-warn"
                              : "text-heading"
                        }
                      >
                        {r.msg}
                      </span>
                      {r.attrs?.map((a) => (
                        <span
                          key={a.Key}
                          className="nums ml-1.5 inline-block rounded border border-border bg-sunken px-1 align-middle text-[11px] leading-4 text-body"
                        >
                          <span className="text-muted">{a.Key}=</span>
                          {a.Value}
                        </span>
                      ))}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </Panel>
      <p className="mt-2 text-xs text-muted">
        Newest first, refreshing every 3s. Lines are kept in memory only — nanos3 still writes
        everything to stderr.
      </p>
    </Section>
  );
}
