import { useMemo, useState } from "react";
import {
  Ban,
  ChevronRight,
  CircleAlert,
  Code,
  GitBranch,
  HardDrive,
  Hourglass,
  Lightbulb,
  Lock,
  Search,
  SearchX,
  Timer,
  Type,
  Unplug,
  type LucideIcon,
} from "lucide-react";
import { api, rangeQuery } from "../lib/api";
import { formatCount, formatPercent } from "../lib/format";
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

interface ErrCount {
  name: string;
  count: number;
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
  /** Errors in each of equal slices of the range, oldest first. */
  timeline: number[];
  by_source: ErrCount[];
  by_service: ErrCount[];
  by_server: ErrCount[];
}

interface ErrData {
  groups: ErrGroup[];
  kinds: { kind: string; label: string; count: number }[];
  sources: Record<string, number>;
  total: number;
  scanned: number;
  from: string;
  to: string;
}

const SOURCE_LABEL: Record<string, string> = { app_query: "App query", app_log: "App log", server_log: "Server log" };

const SOURCES = [
  { value: "", label: "All sources" },
  { value: "app_query", label: "App queries" },
  { value: "app_log", label: "App logs" },
  { value: "server_log", label: "Server log" },
];

type Tone = "critical" | "warning" | "neutral";

const KIND: Record<string, { icon: LucideIcon; tone: Tone }> = {
  migration: { icon: GitBranch, tone: "warning" },
  missing_object: { icon: SearchX, tone: "warning" },
  type: { icon: Type, tone: "critical" },
  constraint: { icon: Ban, tone: "critical" },
  syntax: { icon: Code, tone: "critical" },
  permission: { icon: Lock, tone: "warning" },
  lock: { icon: Hourglass, tone: "critical" },
  timeout: { icon: Timer, tone: "warning" },
  connection: { icon: Unplug, tone: "critical" },
  resource: { icon: HardDrive, tone: "critical" },
  other: { icon: CircleAlert, tone: "neutral" },
};

const kindOf = (kind: string) => KIND[kind] ?? KIND.other;

/** The message without what the row shows elsewhere: the level prefix and the code. */
function headline(g: Pick<ErrGroup, "title">): string {
  return (
    g.title
      .replace(/^(ERROR|FATAL|PANIC):\s*/i, "")
      .replace(/\s*\(SQLSTATE [^)]*\)/gi, "")
      .replace(/^Error \?\s*\(\?\):\s*/i, "")
      .trim() || g.title
  );
}

function span(ms: number): string {
  const m = ms / 60000;
  if (m < 1) return "under a minute";
  if (m < 90) return `${Math.round(m)} min`;
  if (m < 36 * 60) return `${Math.round(m / 60)} h`;
  return `${Math.round(m / 1440)} days`;
}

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
  const most = useMemo(() => Math.max(1, ...(d?.groups ?? []).map((g) => g.count)), [d]);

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
                <span className="db-chip-n">{formatCount(kinds.reduce((n, k) => n + k.count, 0), false)}</span>
              </button>
              {kinds.map((k) => {
                const Icon = kindOf(k.kind).icon;
                return (
                  <button key={k.kind} type="button" className={`db-chip db-tone-${kindOf(k.kind).tone} ${kind === k.kind ? "on" : ""}`} onClick={() => setKind(kind === k.kind ? "" : k.kind)}>
                    <Icon size={13} aria-hidden />
                    {k.label}
                    <span className="db-chip-n">{formatCount(k.count, false)}</span>
                  </button>
                );
              })}
            </div>
            {d.groups.length === 0 ? (
              <div className="panel-state">
                {d.scanned === 0 && !text && !kind ? "No database errors in this range." : "Nothing matches these filters."}
                <div className="dim db-err-sources">
                  Looked at {formatCount(d.sources.app_query ?? 0, false)} failed app queries, {formatCount(d.sources.app_log ?? 0, false)} app log lines and {formatCount(d.sources.server_log ?? 0, false)} server log entries.
                  The server log needs the agent to read the database's error log: set its path on the database under Add database.
                </div>
              </div>
            ) : (
              <ul className="db-err-list">
                {d.groups.map((g) => (
                  <ErrorRow key={g.id} g={g} most={most} open={open === g.id} onOpen={() => setOpen(g.id)} />
                ))}
              </ul>
            )}
          </div>
        )}
      </Frame>
      {shown && d && (
        <Drawer title={shown.label} onClose={() => setOpen(null)}>
          <ErrorDetail g={shown} total={d.total} from={d.from} to={d.to} />
        </Drawer>
      )}
    </>
  );
}

/** When the errors happened across the range, one bar per slice. */
function Bars({ values, className = "" }: { values: number[]; className?: string }) {
  const max = Math.max(1, ...values);
  return (
    <span className={`db-bars ${className}`} aria-hidden>
      {values.map((v, i) => (
        <span key={i} className={v > 0 ? "has" : ""} style={{ height: v > 0 ? `${Math.max(12, (100 * v) / max)}%` : undefined }} />
      ))}
    </span>
  );
}

function ErrorRow({ g, most, open, onOpen }: { g: ErrGroup; most: number; open: boolean; onOpen: () => void }) {
  const { icon: Icon, tone } = kindOf(g.kind);
  const places = [...g.services, ...g.servers.filter((s) => !g.services.length || !s.includes("/"))];
  return (
    <li className={`db-err-row ${open ? "open" : ""}`}>
      <button type="button" className="db-err-head" aria-haspopup="dialog" onClick={onOpen}>
        <span className={`db-err-icon db-tone-${tone}`}>
          <Icon size={15} aria-hidden />
        </span>
        <span className="db-err-main">
          <span className="db-err-title mono">{headline(g)}</span>
          <span className="db-err-tags">
            <span className={`db-err-kind db-tone-${tone}`}>{g.label}</span>
            {g.object && <span className="pill mono">{g.object}</span>}
            {places.slice(0, 3).map((p) => (
              <span key={p} className="pill">
                {p}
              </span>
            ))}
            {places.length > 3 && <span className="dim">+{places.length - 3}</span>}
            <span className="dim db-err-from">{g.sources.map((s) => SOURCE_LABEL[s] ?? s).join(", ")}</span>
          </span>
        </span>
        <Bars values={g.timeline ?? []} className={`db-err-spark db-tone-${tone}`} />
        <span className="db-err-count" title={`First seen ${formatLogTime(g.first)}`}>
          <strong>{formatCount(g.count, false)}</strong>
          <span className="db-err-share" aria-hidden>
            <span style={{ width: `${Math.max(3, (100 * g.count) / most)}%` }} />
          </span>
        </span>
        <span className="dim db-err-last" title={formatLogTime(g.last)}>
          {formatRelative(g.last)}
        </span>
        <ChevronRight size={14} className="db-err-chev" aria-hidden />
      </button>
    </li>
  );
}

function Breakdown({ title, items, total, label }: { title: string; items: ErrCount[]; total: number; label?: (name: string) => string }) {
  if (!items?.length) return null;
  return (
    <div className="db-err-split">
      <div className="db-err-split-title">{title}</div>
      {items.slice(0, 6).map((it) => (
        <div key={it.name} className="db-err-split-row">
          <span className={label ? "" : "mono"} title={it.name}>
            {label ? label(it.name) : it.name}
          </span>
          <span className="db-err-share" aria-hidden>
            <span style={{ width: `${Math.max(3, (100 * it.count) / Math.max(1, total))}%` }} />
          </span>
          <span className="db-err-split-n">{formatCount(it.count, false)}</span>
        </div>
      ))}
      {items.length > 6 && <div className="dim">and {items.length - 6} more</div>}
    </div>
  );
}

function ErrorDetail({ g, total, from, to }: { g: ErrGroup; total: number; from: string; to: string }) {
  const { icon: Icon, tone } = kindOf(g.kind);
  const timeline = g.timeline ?? [];
  const peak = Math.max(0, ...timeline);
  const slice = timeline.length ? (new Date(to).getTime() - new Date(from).getTime()) / timeline.length : 0;
  return (
    <div className="db-err-body">
      <div className="db-err-top">
        <span className={`db-err-icon large db-tone-${tone}`}>
          <Icon size={18} aria-hidden />
        </span>
        <div className="db-err-top-text">
          <div className="mono db-err-full">{headline(g)}</div>
          <div className="db-err-tags">
            <span className={`db-err-kind db-tone-${tone}`}>{g.label}</span>
            {g.code && <span className="pill mono">{/^\d/.test(g.code) || /^[0-9A-Z]{5}$/.test(g.code) ? `Code ${g.code}` : g.code}</span>}
            {g.object && <span className="pill mono">{g.object}</span>}
          </div>
        </div>
        <CopyButton text={headline(g)} />
      </div>

      <div className="db-err-tiles">
        <div className="db-err-tile">
          <span>Occurrences</span>
          <strong>{formatCount(g.count, false)}</strong>
          <span className="dim">{formatPercent((100 * g.count) / Math.max(1, total))} of errors in this range</span>
        </div>
        <div className="db-err-tile">
          <span>Last seen</span>
          <strong>{formatRelative(g.last)}</strong>
          <span className="dim">{formatLogTime(g.last)}</span>
        </div>
        <div className="db-err-tile">
          <span>First seen</span>
          <strong>{formatRelative(g.first)}</strong>
          <span className="dim">{formatLogTime(g.first)}</span>
        </div>
      </div>

      {peak > 0 && (
        <div className="db-err-block">
          <div className="section-label">When it happened</div>
          <Bars values={timeline} className={`db-err-timeline db-tone-${tone}`} />
          <div className="db-err-axis dim">
            <span>{formatLogTime(from)}</span>
            <span>
              Most in one {span(slice)}: {formatCount(peak, false)}
            </span>
            <span>{formatLogTime(to)}</span>
          </div>
        </div>
      )}

      <div className="db-err-hint">
        <Lightbulb size={15} aria-hidden />
        <div>
          <strong>What to do</strong>
          <div>{g.hint}</div>
        </div>
      </div>

      <div className="db-err-block">
        <div className="section-label">Where it happened</div>
        <div className="db-err-splits">
          <Breakdown title="Services" items={g.by_service} total={g.count} />
          <Breakdown title="Databases" items={g.by_server} total={g.count} />
          <Breakdown title="Found in" items={g.by_source} total={g.count} label={(s) => SOURCE_LABEL[s] ?? s} />
        </div>
      </div>

      {g.statement && (
        <div className="db-err-stmt">
          <div className="db-err-stmt-head">
            <div className="section-label">Failing statement</div>
            <CopyButton text={g.statement} />
          </div>
          <pre className="mono">{g.statement}</pre>
        </div>
      )}

      <div className="db-err-block">
        <div className="section-label">Latest {g.examples.length === 1 ? "occurrence" : `${g.examples.length} occurrences`}</div>
        <ul className="db-err-examples">
          {g.examples.map((e, i) => (
            <li key={i} className="db-err-ex">
              <div className="db-err-ex-head">
                <span title={formatLogTime(e.at)}>{formatLogTime(e.at)}</span>
                <span className="dim">{formatRelative(e.at)}</span>
                <span className="pill">{SOURCE_LABEL[e.source] ?? e.source}</span>
                {e.service && <span className="pill">{e.service}</span>}
                {e.server && <span className="pill mono">{e.server}</span>}
              </div>
              <div className="mono db-err-ex-msg">{e.message}</div>
              {e.statement && e.statement !== g.statement && <pre className="mono db-err-ex-stmt">{e.statement}</pre>}
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
