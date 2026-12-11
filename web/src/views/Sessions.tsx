import { useEffect, useMemo, useState } from "react";
import { MonitorPlay, Search, X } from "lucide-react";
import { api, rangeQuery, type Result } from "../lib/api";
import { formatCount, toNumber } from "../lib/format";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatFull, formatRelative } from "../lib/time";
import { Select } from "../components/Select";
import { StatTile } from "../components/StatTile";
import { ErrorNotice } from "../components/ErrorNotice";
import { RefreshControl, TimeRangePicker, TopBar } from "../components/Toolbar";
import { SessionDrawer } from "./Frontend.sessions";
import "./Sessions.css";

interface Filters {
  q: string;
  url: string;
  user: string;
  app: string;
  device: string;
  os: string;
  country: string;
  version: string;
  errors: string;
  failed: string;
  replay: string;
  min_s: string;
  sort: string;
}

const NONE: Filters = { q: "", url: "", user: "", app: "", device: "", os: "", country: "", version: "", errors: "", failed: "", replay: "", min_s: "", sort: "" };
const KEYS = Object.keys(NONE) as (keyof Filters)[];

interface Summary {
  sessions: number;
  users: number;
  with_errors: number;
  with_failed: number;
  avg_s: number;
  facets: Partial<Record<"app" | "device" | "os" | "country" | "app_version", string[]>>;
}

function readHash(): { filters: Filters; open: string | null } {
  const p = new URLSearchParams(window.location.hash.split("?")[1] ?? "");
  const filters = { ...NONE };
  for (const k of KEYS) filters[k] = p.get(k) ?? "";
  return { filters, open: p.get("session") };
}

function writeHash(f: Filters, open: string | null) {
  const p = new URLSearchParams();
  for (const k of KEYS) if (f[k]) p.set(k, f[k]);
  if (open) p.set("session", open);
  const qs = p.toString();
  window.history.replaceState(null, "", `#/sessions${qs ? `?${qs}` : ""}`);
}

function params(f: Filters): Record<string, string> {
  return Object.fromEntries(KEYS.filter((k) => f[k]).map((k) => [k, f[k]]));
}

function formatSeconds(s: number): string {
  if (s < 1) return "under 1s";
  if (s < 60) return `${Math.round(s)}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${Math.round(s % 60)}s`;
  return `${Math.floor(s / 3600)}h ${Math.round((s % 3600) / 60)}m`;
}

export function Sessions() {
  const { resolved, tick } = useApp();
  const initial = useMemo(readHash, []);
  const [filters, setFilters] = useState<Filters>(initial.filters);
  const [typed, setTyped] = useState({ q: initial.filters.q, url: initial.filters.url });
  const [open, setOpen] = useState<string | null>(initial.open);
  const [more, setMore] = useState<Result[]>([]);
  const [loadingMore, setLoadingMore] = useState(false);

  useEffect(() => writeHash(filters, open), [filters, open]);
  useEffect(() => {
    const id = window.setTimeout(() => {
      if (typed.q !== filters.q || typed.url !== filters.url) setFilters((f) => ({ ...f, ...typed }));
    }, 350);
    return () => window.clearTimeout(id);
  }, [typed, filters]);
  useEffect(() => {
    const on = () => {
      const h = readHash();
      setFilters(h.filters);
      setTyped({ q: h.filters.q, url: h.filters.url });
      setOpen(h.open);
    };
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);

  const qs = rangeQuery(resolved.from, resolved.to, params(filters));
  const list = useQuery(`sessions:${qs}:${tick}`, (signal) => api<Result>(`/api/rum/session-list?${qs}`, { signal }));
  const summary = useQuery(`sessions-sum:${qs}:${tick}`, (signal) => api<Summary>(`/api/rum/session-summary?${qs}`, { signal }));
  useEffect(() => setMore([]), [list.data]);

  const pages = list.data ? [list.data, ...more] : [];
  const rows = useMemo(
    () => pages.flatMap((res) => res.rows.map((r) => Object.fromEntries(res.columns.map((c, i) => [c, r[i]])) as Record<string, unknown>)),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [list.data, more],
  );
  const truncated = pages.length > 0 && pages[pages.length - 1].truncated;
  const loadMore = async () => {
    setLoadingMore(true);
    try {
      const next = await api<Result>(`/api/rum/session-list?${rangeQuery(resolved.from, resolved.to, { ...params(filters), offset: String(rows.length) })}`);
      setMore((m) => [...m, next]);
    } finally {
      setLoadingMore(false);
    }
  };

  const set = (k: keyof Filters) => (v: string) => setFilters((f) => ({ ...f, [k]: v }));
  const toggle = (k: "errors" | "failed" | "replay") => setFilters((f) => ({ ...f, [k]: f[k] ? "" : "1" }));
  const active = KEYS.some((k) => k !== "sort" && filters[k]);
  const facet = (k: keyof Summary["facets"]) => summary.data?.facets?.[k] ?? [];
  const facetSelect = (k: "app" | "device" | "os" | "country" | "version", label: string, any: string) => {
    const values = facet(k === "version" ? "app_version" : k);
    if (values.length === 0 && !filters[k]) return null;
    return (
      <Select
        label={label}
        align="left"
        value={filters[k]}
        onChange={set(k)}
        maxWidth={200}
        options={[{ value: "", label: any }, ...(values.includes(filters[k]) || !filters[k] ? values : [filters[k], ...values]).map((v) => ({ value: v, label: v }))]}
      />
    );
  };
  const s = summary.data;
  const share = (n: number) => (s && s.sessions > 0 ? `${Math.round((100 * n) / s.sessions)}% of sessions` : undefined);

  return (
    <>
      <TopBar
        title="Sessions"
        section="Apps"
        actions={
          <>
            <TimeRangePicker />
            <RefreshControl busy={list.loading} />
          </>
        }
      />
      <div className="content">
        <div className="filter-row ss-filters" role="search">
          <div className="search ss-search">
            <Search size={14} />
            <input className="input" placeholder="Session id or user" value={typed.q} onChange={(e) => setTyped({ ...typed, q: e.target.value })} aria-label="Session id or user" />
          </div>
          <input className="input ss-url" placeholder="Visited a page, e.g. /checkout" value={typed.url} onChange={(e) => setTyped({ ...typed, url: e.target.value })} aria-label="Visited a page" />
          {filters.user && (
            <span className="ss-chip">
              User <span className="mono">{filters.user}</span>
              <button type="button" className="icon-btn" aria-label="Any user" onClick={() => set("user")("")}>
                <X size={12} />
              </button>
            </span>
          )}
          {facetSelect("app", "App", "Any app")}
          {facetSelect("device", "Device", "Any device")}
          {facetSelect("os", "OS", "Any OS")}
          {facetSelect("country", "Country", "Any country")}
          {facetSelect("version", "Version", "Any version")}
          <Select
            label="Length"
            align="left"
            value={filters.min_s}
            onChange={set("min_s")}
            options={[
              { value: "", label: "Any length" },
              { value: "10", label: "10 seconds or more" },
              { value: "60", label: "A minute or more" },
              { value: "300", label: "5 minutes or more" },
              { value: "900", label: "15 minutes or more" },
            ]}
          />
          <button type="button" className={`btn ${filters.errors ? "on" : ""}`} aria-pressed={!!filters.errors} onClick={() => toggle("errors")}>
            With errors
          </button>
          <button type="button" className={`btn ${filters.failed ? "on" : ""}`} aria-pressed={!!filters.failed} onClick={() => toggle("failed")}>
            With failed calls
          </button>
          <button type="button" className={`btn ${filters.replay ? "on" : ""}`} aria-pressed={!!filters.replay} onClick={() => toggle("replay")}>
            <MonitorPlay size={14} />
            With a replay
          </button>
          {active && (
            <button
              type="button"
              className="btn ghost"
              onClick={() => {
                setFilters({ ...NONE, sort: filters.sort });
                setTyped({ q: "", url: "" });
              }}
            >
              Clear filters
            </button>
          )}
        </div>

        {summary.error && !summary.data && <ErrorNotice title="Could not count sessions" error={summary.error} />}
        <div className="grid ss-tiles">
          <StatTile label="Sessions" description="Sessions with activity in the range that match the filters." value={s ? formatCount(s.sessions) : "—"} footer="Matching the filters" delta={null} deltaLabel="" upIs="neutral" loading={summary.loading} />
          <StatTile label="Users" description="Signed-in users among them; anonymous sessions are not counted." value={s ? formatCount(s.users) : "—"} footer="Signed in" delta={null} deltaLabel="" upIs="neutral" loading={summary.loading} />
          <StatTile label="With errors" description="Sessions that reported at least one client error." value={s ? formatCount(s.with_errors) : "—"} footer={s ? share(s.with_errors) : undefined} delta={null} deltaLabel="" upIs="bad" loading={summary.loading} />
          <StatTile label="With failed calls" description="Sessions with an API call that failed or got a 5xx." value={s ? formatCount(s.with_failed) : "—"} footer={s ? share(s.with_failed) : undefined} delta={null} deltaLabel="" upIs="bad" loading={summary.loading} />
          <StatTile label="Average length" description="From a session's first event to its last, within the range." value={s ? formatSeconds(s.avg_s) : "—"} footer="First event to last" delta={null} deltaLabel="" upIs="neutral" loading={summary.loading} />
        </div>

        <section className="panel ss-panel" aria-busy={list.loading || undefined}>
          <header className="panel-head">
            <h3 className="panel-title">Sessions</h3>
            <span className="ss-sort">
              <Select
                label="Sort"
                value={filters.sort}
                onChange={set("sort")}
                options={[
                  { value: "", label: "Last active first" },
                  { value: "oldest", label: "Started first" },
                  { value: "longest", label: "Longest first" },
                  { value: "errors", label: "Most errors first" },
                  { value: "events", label: "Most events first" },
                ]}
              />
            </span>
          </header>
          {list.loading && <div className="progress" aria-hidden />}
          <div className="panel-body">
            {list.error ? (
              <ErrorNotice title="Could not load sessions" error={list.error} />
            ) : !list.data ? (
              <div className="panel-state">Loading…</div>
            ) : rows.length === 0 ? (
              <div className="panel-state">{active ? "No sessions match these filters in this range." : "No sessions in this range. Sessions come from the browser, Android and iOS SDKs."}</div>
            ) : (
              <div className="table-wrap">
                <table className="data ss-table">
                  <thead>
                    <tr>
                      <th>Session</th>
                      <th>User</th>
                      <th>App</th>
                      <th>Device</th>
                      <th>Country</th>
                      <th>Started</th>
                      <th className="num">Length</th>
                      <th className="num">Pages</th>
                      <th className="num">API calls</th>
                      <th className="num">Errors</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((r) => {
                      const id = String(r.session_id);
                      const failed = toNumber(r.failed_calls) ?? 0;
                      const errors = toNumber(r.errors) ?? 0;
                      return (
                        <tr key={id} className={`clickable ${open === id ? "selected" : ""}`} onClick={() => setOpen(id)}>
                          <td className="mono">
                            <span className="ss-id" title={id}>
                              {id.slice(0, 12)}
                              {r.replay === true && <MonitorPlay size={13} className="ss-replay" aria-label="Has a replay" />}
                            </span>
                          </td>
                          <td className="mono">
                            {r.user_id ? (
                              <button
                                type="button"
                                className="link-btn mono"
                                title="All of this user's sessions"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  set("user")(String(r.user_id));
                                }}
                              >
                                {String(r.user_id)}
                              </button>
                            ) : (
                              <span className="dim">Anonymous</span>
                            )}
                          </td>
                          <td>
                            {String(r.app ?? "")}
                            {r.app_version ? <span className="dim"> {String(r.app_version)}</span> : null}
                          </td>
                          <td>
                            {String(r.device ?? "") || <span className="dim">—</span>}
                            {r.os ? <span className="dim"> · {String(r.os)}</span> : null}
                          </td>
                          <td>{String(r.country ?? "") || <span className="dim">—</span>}</td>
                          <td title={formatFull(new Date(String(r.started)))}>{formatRelative(String(r.started))}</td>
                          <td className="num">{formatSeconds(toNumber(r.duration_s) ?? 0)}</td>
                          <td className="num">{formatCount(toNumber(r.pages) ?? 0)}</td>
                          <td className="num">
                            {formatCount(toNumber(r.api_calls) ?? 0)}
                            {failed > 0 && <span className="ss-bad"> · {formatCount(failed)} failed</span>}
                          </td>
                          <td className="num">{errors > 0 ? <span className="ss-bad">{formatCount(errors)}</span> : 0}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
            {truncated && (
              <div className="load-more">
                <button type="button" className="btn" onClick={loadMore} disabled={loadingMore}>
                  {loadingMore ? "Loading…" : "Load more sessions"}
                </button>
              </div>
            )}
          </div>
        </section>
      </div>
      {open && <SessionDrawer id={open} onClose={() => setOpen(null)} />}
    </>
  );
}
