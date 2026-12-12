import { useMemo, useState } from "react";
import { ChevronRight, Lightbulb, Search } from "lucide-react";
import { api, rangeQuery } from "../lib/api";
import { formatCount } from "../lib/format";
import { useApp } from "../lib/state";
import { formatLogTime, formatRelative } from "../lib/time";
import { useQuery } from "../lib/useQuery";
import { CopyButton, Drawer } from "../components/Modal";
import { Frame } from "./Databases.connections";
import { Section } from "../components/Section";
import { Select } from "../components/Select";

interface ErrExample {
  at: string;
  source: string;
  service?: string;
  server?: string;
  database?: string;
  message: string;
  statement?: string;
}

interface ErrGroup {
  id: string;
  kind: string;
  label: string;
  hint: string;
  title: string;
  object?: string;
  code?: string;
  count: number;
  first: string;
  last: string;
  sources: string[];
  services: string[];
  servers: string[];
  databases: string[];
  statement?: string;
  examples: ErrExample[];
}

interface ErrData {
  groups: ErrGroup[];
  kinds: { kind: string; label: string; count: number }[];
  sources: Record<string, number>;
  total: number;
  scanned: number;
}

const SOURCE_LABEL: Record<string, string> = { app_query: "App query", app_log: "App log", server_log: "Server log" };

const SOURCES = [
  { value: "", label: "All sources" },
  { value: "app_query", label: "App queries" },
  { value: "app_log", label: "App logs" },
  { value: "server_log", label: "Server log" },
];

/** Errors from the apps' queries and logs and the database server's own log, grouped by what went wrong. */
export function DatabaseErrors({ host, server }: { host: string; server: string }) {
  const { resolved, tick } = useApp();
  const [kind, setKind] = useState("");
  const [source, setSource] = useState("");
  const [text, setText] = useState("");
  const [open, setOpen] = useState<string | null>(null);

  const params: Record<string, string> = {};
  if (kind) params.kind = kind;
  if (source) params.source = source;
  if (text.trim()) params.q = text.trim();
  if (host && server) Object.assign(params, { host, server });
  const qs = rangeQuery(resolved.from, resolved.to, params);
  const q = useQuery<ErrData>(`db-errors?${qs}#${tick}`, (signal) => api<ErrData>(`/api/databases/errors?${qs}`, { signal }));
  const d = q.data;
  const shown = d?.groups.find((g) => g.id === open);
  const kinds = useMemo(() => (d?.kinds ?? []).filter((k) => k.count > 0), [d]);

  return (
    <>
      <Section
        title="Errors"
        text="What went wrong in your databases, found in three places: queries your apps ran that failed, error lines in your app logs, and the database server's own error log. The same mistake repeated is one row, with how often, where, and what usually fixes it. Values are left out."
      />
      <Frame
        title="Database errors"
        note={d ? `${formatCount(d.total, false)} error${d.total === 1 ? "" : "s"} in this range` : undefined}
        loading={q.loading}
        error={q.error}
        actions={
          <div className="db-err-filters">
            <div className="db-err-search">
              <Search size={14} aria-hidden />
              <input className="input" value={text} placeholder="Find a table, message or service" aria-label="Search errors" onChange={(e) => setText(e.target.value)} />
            </div>
            <Select label="Source" value={source} options={SOURCES} onChange={setSource} align="right" />
          </div>
        }
      >
        {d && (
            <div className="db-err">
              <div className="db-err-kinds" role="toolbar" aria-label="Kind of error">
                <button type="button" className={`db-chip ${kind === "" ? "on" : ""}`} onClick={() => setKind("")}>
                  All
                  <span className="dim">{formatCount(kinds.reduce((n, k) => n + k.count, 0), false)}</span>
                </button>
                {kinds.map((k) => (
                  <button key={k.kind} type="button" className={`db-chip db-kind-${k.kind} ${kind === k.kind ? "on" : ""}`} onClick={() => setKind(kind === k.kind ? "" : k.kind)}>
                    {k.label}
                    <span className="dim">{formatCount(k.count, false)}</span>
                  </button>
                ))}
              </div>
              {d.groups.length === 0 ? (
                <div className="panel-state">
                  {d.scanned === 0 && !text && !kind
                    ? "No database errors in this range."
                    : "Nothing matches these filters."}
                  <div className="dim db-err-sources">
                    Looked at {formatCount(d.sources.app_query ?? 0, false)} failed app queries, {formatCount(d.sources.app_log ?? 0, false)} app log lines and {formatCount(d.sources.server_log ?? 0, false)} server log entries.
                    The server log needs the agent to read the database's error log: set its path on the database under Add database.
                  </div>
                </div>
              ) : (
                <ul className="db-err-list">
                  {d.groups.map((g) => (
                    <ErrorRow key={g.id} g={g} open={open === g.id} onOpen={() => setOpen(g.id)} />
                  ))}
                </ul>
              )}
            </div>
          )}
      </Frame>
      {shown && (
        <Drawer title={shown.label} onClose={() => setOpen(null)}>
          <ErrorDetail g={shown} />
        </Drawer>
      )}
    </>
  );
}

function ErrorRow({ g, open, onOpen }: { g: ErrGroup; open: boolean; onOpen: () => void }) {
  const where = [...g.services, ...g.servers.filter((s) => !g.services.length || !s.includes("/"))].slice(0, 4);
  return (
    <li className={`db-err-row ${open ? "open" : ""}`}>
      <button type="button" className="db-err-head" aria-haspopup="dialog" onClick={onOpen}>
        <span className={`db-kind db-kind-${g.kind}`}>{g.label}</span>
        <span className="db-err-title mono">{g.title}</span>
        <span className="db-err-meta">
          {g.object && <span className="mono db-err-object">{g.object}</span>}
          {where.length > 0 && <span className="dim">{where.join(", ")}</span>}
          <span className="db-err-count" title={`First seen ${formatLogTime(g.first)}`}>
            {formatCount(g.count, false)}×
          </span>
          <span className="dim db-err-last" title={formatLogTime(g.last)}>
            {formatRelative(g.last)}
          </span>
          <ChevronRight size={14} className="db-err-chev" aria-hidden />
        </span>
      </button>
    </li>
  );
}

function ErrorDetail({ g }: { g: ErrGroup }) {
  return (
    <div className="db-err-body">
      <div className="db-err-title mono db-err-full">{g.title}</div>
      <div className="db-err-hint">
        <Lightbulb size={14} aria-hidden />
        <div>
          <strong>What to do</strong>
          <div>{g.hint}</div>
        </div>
      </div>
      <dl className="kv db-err-facts">
        <dt>First seen</dt>
        <dd>{formatLogTime(g.first)}</dd>
        <dt>Last seen</dt>
        <dd>{formatLogTime(g.last)}</dd>
        <dt>Found in</dt>
        <dd>{g.sources.map((s) => SOURCE_LABEL[s] ?? s).join(", ")}</dd>
        {g.services.length > 0 && (
          <>
            <dt>Services</dt>
            <dd>{g.services.join(", ")}</dd>
          </>
        )}
        {g.servers.length > 0 && (
          <>
            <dt>Database</dt>
            <dd className="mono">{g.servers.join(", ")}</dd>
          </>
        )}
        {g.code && (
          <>
            <dt>Code</dt>
            <dd className="mono">{g.code}</dd>
          </>
        )}
      </dl>
      {g.statement && (
        <div className="db-err-stmt">
          <div className="db-err-stmt-head">
            <span className="dim">Failing statement</span>
            <CopyButton text={g.statement} />
          </div>
          <pre className="mono">{g.statement}</pre>
        </div>
      )}
      <div className="db-err-examples">
        <div className="dim">Latest {g.examples.length === 1 ? "occurrence" : `${g.examples.length} occurrences`}</div>
        {g.examples.map((e, i) => (
          <div key={i} className="db-err-ex">
            <div className="dim">
              {formatLogTime(e.at)} · {SOURCE_LABEL[e.source] ?? e.source}
              {e.service ? ` · ${e.service}` : ""}
              {e.server ? ` · ${e.server}` : ""}
            </div>
            <div className="mono">{e.message}</div>
          </div>
        ))}
      </div>
    </div>
  );
}
