import { useEffect, useMemo, useState } from "react";
import { logsHref } from "../lib/applogs";
import { FileText, Globe, ScrollText, Search, ShieldAlert, Sparkles } from "lucide-react";
import type { Result, Viz } from "../lib/api";
import { formatCount, formatPercent, humanize, relabelColumn, titleCase, toNumber, yesNo } from "../lib/format";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatDateTime, formatFull, formatLogTime } from "../lib/time";
import {
  auditLabel,
  findingLabel,
  investigateQuestion,
  kindLabel,
  rulesApi,
  sourceLabel,
  KINDS,
  OWASP_LABELS,
  rowObjects,
  securityApi,
  useSecurityPanel,
  type AttacksView,
  type Block,
  type Finding,
  type FindingFilters,
  type Incident,
  type SecurityMeta,
} from "../lib/security";
import { DataTable, type Column } from "../components/DataTable";
import { Drawer } from "../components/Modal";
import { Panel } from "../components/Panel";
import { Section } from "../components/Section";
import { Select } from "../components/Select";
import { StatTile } from "../components/StatTile";
import { RefreshControl, TimeRangePicker, TopBar } from "../components/Toolbar";
import { VizView, useChartTokens, vizNote } from "../components/VizView";
import { WorldView } from "../components/WorldView";
import { rampColor, scaleOf } from "../lib/locations";
import { linkify } from "../components/ErrorNotice";
import { DatabaseSetup } from "./Locations";
import { SecurityReport } from "./Security.report";
import { AccountDrawer, AuditExport, FindingActions, IntelPanel, StatusPill, SuppressionsPanel, TriageBox } from "./Security.triage";
import { ActivityTimeline, BlockModal, BlockState, BlockedPanel, HostEventsPanel, IPDrawer, ProbedPathDrawer } from "./Security.blocks";
import { IncidentDrawer, IncidentsPanel, NeedsYou, PosturePanel, useIncidents, useNeeds, usePosture } from "./Security.incidents";
import { OwaspTag, RULE_DETAIL, RulesTab, SignalDetail } from "./Security.rules";
import { RateLimitsTab } from "./Security.ratelimits";
import { SecEmpty, count } from "./Security.parts";
import "./Security.css";
import { AgentSteps, SetupCard, SetupOption } from "../components/SetupCard";

/** Re-renders on hash changes, so #/security/report opens without a route change. */
function useHash(): string {
  const [hash, setHash] = useState(window.location.hash);
  useEffect(() => {
    const on = () => setHash(window.location.hash);
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  return hash;
}

export function Security() {
  const hash = useHash();
  if (/^#\/security\/report/.test(hash)) return <SecurityReport />;
  return <SecurityPage hash={hash} />;
}

const EMPTY: FindingFilters = { source: "", kind: "", severity: "", host: "", ip: "", status: "" };

type SecTab = "overview" | "posture" | "findings" | "hosts" | "traffic" | "signals" | "rules" | "limits" | "attacks";

const TABS: { key: SecTab; label: string }[] = [
  { key: "overview", label: "Overview" },
  { key: "posture", label: "Posture" },
  { key: "findings", label: "Findings" },
  { key: "hosts", label: "Hosts" },
  { key: "traffic", label: "Traffic" },
  { key: "signals", label: "Signals" },
  { key: "rules", label: "Rules" },
  { key: "limits", label: "Rate limits" },
  { key: "attacks", label: "Attacks" },
];

function SecurityPage({ hash }: { hash: string }) {
  const params = new URLSearchParams(hash.split("?")[1] ?? "");
  const tab: SecTab = TABS.some((t) => t.key === params.get("tab")) ? (params.get("tab") as SecTab) : "overview";
  const { resolved, tick } = useApp();
  const meta = useQuery(`sec-meta#${tick}`, (signal) => securityApi.meta(signal));
  const [selected, setSelected] = useState<Finding | null>(null);
  const [account, setAccount] = useState<string | null>(null);
  const [ip, setIp] = useState<{ ip: string; findingId?: number; reason?: string } | null>(null);
  const [probed, setProbed] = useState<string | null>(null);
  const [incident, setIncident] = useState<Incident | null>(null);
  const openIP = (addr: string) => setIp({ ip: addr });
  const reportHref = `#/security/report?from=${encodeURIComponent(resolved.from.toISOString())}&to=${encodeURIComponent(resolved.to.toISOString())}`;

  return (
    <>
      <TopBar
        title="Security"
        actions={
          <>
            <a className="btn" href={reportHref}>
              <FileText size={14} />
              Report
            </a>
            <TimeRangePicker />
            <RefreshControl busy={meta.loading} />
          </>
        }
      />
      <div className="content">
        <nav className="tabs" role="tablist" aria-label="Security">
          {TABS.map((t) => (
            <button
              type="button"
              key={t.key}
              role="tab"
              aria-selected={tab === t.key}
              className={tab === t.key ? "on" : ""}
              onClick={() => (window.location.hash = t.key === "overview" ? "#/security" : `#/security?tab=${t.key}`)}
            >
              {t.label}
            </button>
          ))}
        </nav>
        {tab === "overview" && <SecurityOverview meta={meta.data} onIncident={setIncident} onIP={openIP} />}
        {tab === "posture" && <PostureTab />}
        {tab === "findings" && <FindingsTab onSelect={setSelected} />}
        {tab === "hosts" && <HostSecurity hosts={meta.data?.hosts ?? 0} onIP={openIP} />}
        {tab === "traffic" && <TrafficTab meta={meta.data} onIP={openIP} onProbed={setProbed} />}
        {tab === "signals" && <SignalsTab onSelect={setSelected} />}
        {tab === "rules" && <RulesTab openRule={Number(params.get("rule")) || undefined} />}
        {tab === "limits" && <RateLimitsTab />}
        {tab === "attacks" && <AttacksTab />}
      </div>
      {account && (
        <AccountDrawer
          account={account}
          onClose={() => setAccount(null)}
          onFinding={(f) => {
            setAccount(null);
            setSelected(f);
          }}
        />
      )}
      {incident && <IncidentDrawer incident={incident} onClose={() => setIncident(null)} onFinding={setSelected} onIP={openIP} />}
      {selected && (
        <FindingDrawer
          finding={selected}
          onClose={() => setSelected(null)}
          onIP={(addr) => setIp({ ip: addr, findingId: selected.id, reason: selected.summary })}
          onTimeline={(a) => {
            setSelected(null);
            setAccount(a);
          }}
        />
      )}
      {probed && <ProbedPathDrawer path={probed} onClose={() => setProbed(null)} onIP={openIP} />}
      {ip && <IPDrawer ip={ip.ip} findingId={ip.findingId} reason={ip.reason} onClose={() => setIp(null)} />}
    </>
  );
}

function DetectorNotices({ meta }: { meta: SecurityMeta | undefined }) {
  return (
    <>
      {meta && !meta.enabled && (
        <div className="span-12 notice">
          <ShieldAlert size={16} />
          <span>The API detectors are off (Settings → Server → Security detectors). Host events and the audit log still show here.</span>
        </div>
      )}
      {meta?.error && (
        <div className="span-12 notice">
          <ShieldAlert size={16} />
          <span>The last detector run failed: {meta.error}</span>
        </div>
      )}
    </>
  );
}

function SecurityOverview({ meta, onIncident, onIP }: { meta: SecurityMeta | undefined; onIncident: (i: Incident) => void; onIP: (ip: string) => void }) {
  const incidents = useIncidents();
  const needs = useNeeds();
  return (
    <div className="grid">
      <DetectorNotices meta={meta} />
      <NeedsYou q={needs} onIncident={onIncident} />
      <IncidentsPanel q={incidents} onIncident={onIncident} className="span-8" />
      <BlockedPanel onIP={onIP} className="span-4 sec-side" />
    </div>
  );
}

function PostureTab() {
  const posture = usePosture();
  return (
    <div className="grid">
      <PosturePanel q={posture} />
    </div>
  );
}

function FindingsTab({ onSelect }: { onSelect: (f: Finding) => void }) {
  const [filters, setFilters] = useState<FindingFilters>(EMPTY);
  return (
    <div className="grid">
      <Section title="Findings" text="Everything the API detectors, the host agent, the log scanner and Visionary's audit log raised, one row each. Open one to triage it." />
      <FindingsTable filters={filters} setFilters={setFilters} onSelect={onSelect} />
      <Section title="Tuning" text="What the detectors skip, and where they look up the place, network and reputation of an address." />
      <SuppressionsPanel />
      <IntelPanel />
    </div>
  );
}

const regionNames = new Intl.DisplayNames(["en"], { type: "region" });

function countryLabel(code: string): string {
  if (code === "Other") return code;
  try {
    return regionNames.of(code) ?? code;
  } catch {
    return code;
  }
}

const owaspLabel = (code: string) => `${code} ${OWASP_LABELS[code] ?? ""}`.trim();

const owaspOrder = (a: string, b: string) => Number(a.slice(3)) - Number(b.slice(3));

/** Attacking country to OWASP category to the route it hit, and where the attacks come from on a map. */
function AttacksTab() {
  const { resolved, tick } = useApp();
  const tokens = useChartTokens();
  const [owasp, setOwasp] = useState<string | null>(null);
  const [again, setAgain] = useState(0);
  const [seen, setSeen] = useState<{ code: string; count: number }[]>([]);
  const q = useQuery<AttacksView>(`sec-attacks?${resolved.from.toISOString()}-${resolved.to.toISOString()}&${owasp ?? ""}#${tick}.${again}`, (signal) =>
    securityApi.attacks(resolved.from, resolved.to, owasp ?? undefined, signal),
  );
  const data = q.data;

  // The filter chips are the categories of the unfiltered answer.
  useEffect(() => {
    if (!data?.enabled || owasp !== null) return;
    const counts = new Map<string, number>();
    for (const r of data.sankey) counts.set(r.owasp, (counts.get(r.owasp) ?? 0) + r.count);
    setSeen([...counts].map(([code, count]) => ({ code, count })).sort((a, b) => owaspOrder(a.code, b.code)));
  }, [data, owasp]);

  const sankey = data?.enabled ? data.sankey : [];
  const cities = data?.enabled ? data.cities : [];
  const byCountry = useMemo(() => {
    const m = new Map<string, number>();
    for (const c of cities) m.set(c.country, (m.get(c.country) ?? 0) + c.requests);
    return m;
  }, [cities]);
  const scale = scaleOf([...byCountry.values()], "requests");
  const colorOf = (code: string) => (byCountry.has(code) ? rampColor(tokens.seq, scale.at(byCountry.get(code)!)) : null);

  const sankeyResult: Result = {
    columns: ["source", "owasp", "target", "count"],
    rows: sankey.map((r) => [countryLabel(r.source_country), owaspLabel(r.owasp), r.target_route, r.count]),
    truncated: false,
    rows_read: sankey.length,
    duration_ms: 0,
    sql: "",
    bucket: 0,
    from: "",
    to: "",
  };
  const sankeyViz: Viz = { type: "sankey", stages: ["source", "owasp", "target"], value: "count", unit: "count" };

  return (
    <div className="grid">
      <Section
        title="Attacks by OWASP category"
        text="Findings with an address, by the country they came from, their OWASP API Security Top 10 category, and the route they hit. Host and Visionary findings have no category and are left out."
      />
      {q.error && !data && <div className="panel-state error span-12">{linkify(q.error.message)}</div>}
      {!data && !q.error && <div className="panel-state span-12">Loading…</div>}
      {data && !data.enabled && (
        <div className="span-12">
          <DatabaseSetup
            canAdmin={data.can_admin}
            title="Get a location database to see where attacks come from"
            text="Visionary looks each address up in a GeoLite2 or DB-IP file on your own server, so addresses are never sent anywhere. Findings already stored get a place too."
            onReady={() => setAgain((n) => n + 1)}
          />
        </div>
      )}
      {data?.enabled && (
        <>
          <section className="panel span-12" aria-busy={q.loading || undefined}>
            <header className="panel-head">
              <h3 className="panel-title">Where attacks come from, what they are, and what they hit</h3>
            </header>
            {seen.length > 0 && (
              <div className="sec-owasp" role="radiogroup" aria-label="OWASP category">
                <button type="button" role="radio" aria-checked={owasp === null} className={owasp === null ? "on" : ""} onClick={() => setOwasp(null)}>
                  <span className="sec-owasp-name">All categories</span>
                  <span className="sec-owasp-n">{formatCount(seen.reduce((n, o) => n + o.count, 0))} attacks</span>
                </button>
                {seen.map((o) => (
                  <button key={o.code} type="button" role="radio" aria-checked={owasp === o.code} className={owasp === o.code ? "on" : ""} onClick={() => setOwasp(o.code)}>
                    <span className="sec-owasp-name">
                      <span className="sec-owasp-code">{o.code}</span>
                      {OWASP_LABELS[o.code] ?? "Other"}
                    </span>
                    <span className="sec-owasp-n">
                      {formatCount(o.count)} {o.count === 1 ? "attack" : "attacks"}
                    </span>
                  </button>
                ))}
              </div>
            )}
            {sankey.length === 0 ? (
              <div className="panel-state">No attacks with an OWASP category in this range.</div>
            ) : (
              <VizView result={sankeyResult} viz={sankeyViz} height={360} title="Attacks by OWASP category" />
            )}
          </section>
          <section className="panel span-12" aria-busy={q.loading || undefined}>
            <header className="panel-head">
              <h3 className="panel-title">Attack origins on the map</h3>
            </header>
            <WorldView
              mode="map"
              tokens={tokens}
              colorOf={colorOf}
              cities={cities}
              selected={null}
              onPick={() => {}}
              height={420}
              tip={(hit) => {
                const name = hit.kind === "city" ? [hit.city.city, hit.city.country_name].filter(Boolean).join(", ") : hit.name;
                const n = hit.kind === "city" ? hit.city.requests : byCountry.get(hit.code);
                return (
                  <>
                    <strong>{name}</strong>
                    {n ? <div>{formatCount(n)} attack events</div> : <div className="dim">No attacks</div>}
                  </>
                );
              }}
            />
          </section>
        </>
      )}
    </div>
  );
}

function TrafficTab({ meta, onIP, onProbed }: { meta: SecurityMeta | undefined; onIP: (ip: string) => void; onProbed: (path: string) => void }) {
  const summary = useSecurityPanel("summary");
  const failed = useSecurityPanel("failed_logins");
  const s = rowObjects(summary.data)[0] ?? {};
  const n = (k: string) => toNumber(s[k]);
  const hosts = meta?.hosts ?? 0;
  return (
    <div className="grid">
      <StatTile
        label="Findings"
        description="Security findings first seen in this range, from the API detectors and the host agent."
        value={n("findings") === null ? "—" : formatCount(n("findings")!)}
        delta={null}
        deltaLabel=""
        upIs="bad"
        loading={summary.loading}
        footer={n("findings") !== null ? `${formatCount(n("critical") ?? 0)} critical · ${formatCount(n("warning") ?? 0)} warning · ${formatCount(n("info") ?? 0)} info` : undefined}
      />
      <StatTile
        label="Failed logins"
        description="Rejected sign-ins on login routes: 401, 403, or an error key that says the credentials were wrong."
        value={n("failed_logins") === null ? "—" : formatCount(n("failed_logins")!)}
        delta={null}
        deltaLabel=""
        upIs="bad"
        loading={summary.loading}
        footer="On login-like routes"
      />
      <StatTile
        label="Scanner IPs"
        description="IPs that asked for probe paths such as /.env or /wp-admin, or sent a scanner's user agent."
        value={n("scanner_ips") === null ? "—" : formatCount(n("scanner_ips")!)}
        delta={null}
        deltaLabel=""
        upIs="bad"
        loading={summary.loading}
      />
      <StatTile
        label="Blocked or forbidden"
        description="Share of requests answered 401, 403 or 429."
        value={n("blocked_rate") === null ? "—" : formatPercent(n("blocked_rate")!)}
        delta={null}
        deltaLabel=""
        upIs="bad"
        loading={summary.loading}
        footer={n("blocked") !== null ? `${formatCount(n("blocked")!)} of ${formatCount(n("requests") ?? 0)} requests` : undefined}
      />
      <StatTile
        label="Pending updates"
        description="Hosts whose latest report has security updates waiting."
        value={hosts === 0 ? "—" : formatCount(n("pending_update_hosts") ?? 0)}
        delta={null}
        deltaLabel=""
        upIs="bad"
        loading={summary.loading}
        footer={hosts === 0 ? "No host agent yet" : `of ${formatCount(hosts)} host(s)`}
      />
      <StatTile
        label="SSH failures"
        description="Failed SSH logins reported by the host agent."
        value={hosts === 0 && !n("ssh_failures") ? "—" : formatCount(n("ssh_failures") ?? 0)}
        delta={null}
        deltaLabel=""
        upIs="bad"
        loading={summary.loading}
        footer={hosts === 0 ? "No host agent yet" : "Across all hosts"}
      />

      <Section title="Sign-ins and access" text="Failed logins and auth errors over time, and the IPs, paths and clients behind them." />
      <ChartPanel
        name="failed_logins"
        q={failed}
        title="Failed logins"
        description="Sign-in attempts on login routes, failed and succeeded."
        viz={{ type: "timeseries", x: "t", y: ["failed", "succeeded"], unit: "count" }}
        span="span-6"
      />
      <SecurityChart
        name="auth_errors"
        title="Auth errors"
        description="4xx responses by kind: 401 (not signed in), 403 (not allowed), 429 (rate limited) and the rest."
        viz={{ type: "timeseries", x: "t", y: ["unauthorized_401", "forbidden_403", "rate_limited_429", "other_4xx"], unit: "count", stack: true }}
        span="span-6"
      />
      <SecurityChart
        name="findings_over_time"
        title="Findings over time"
        description="Findings first seen per interval, by severity."
        label={titleCase}
        viz={{ type: "timeseries", x: "t", y: ["value"], series: "series", unit: "count", stack: true }}
        span="span-6"
      />
      <SecurityTable
        name="findings_by_kind"
        title="Findings by kind"
        description="How many findings of each kind, and how many occurrences they stand for."
        span="span-6"
        columns={[
          { key: "kind", render: (v) => kindLabel(String(v)) },
          { key: "source", render: (v) => <span className="pill">{sourceLabel(String(v))}</span> },
          { key: "findings", align: "right", unit: "count" },
          { key: "occurrences", align: "right", unit: "count" },
          { key: "critical", align: "right", unit: "count" },
          { key: "last_seen", label: "Last seen", render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span> },
        ]}
      />
      <SecurityTable
        name="top_ips"
        title="Top offending IPs"
        description="IPs with the most failed logins and probe requests, then client errors. Click one for everything it did, and to block it."
        span="span-12"
        onRowClick={(row, r) => onIP(String(row[r.columns.indexOf("ip")]))}
        columns={[
          { key: "ip", label: "IP", render: (v) => <span className="mono">{String(v)}</span> },
          { key: "requests", align: "right", unit: "count" },
          { key: "failed_logins", label: "Failed logins", align: "right", unit: "count" },
          { key: "unauthorized", label: "401", align: "right", unit: "count" },
          { key: "forbidden", label: "403", align: "right", unit: "count" },
          { key: "probes", align: "right", unit: "count" },
          { key: "client_errors", label: "4xx", align: "right", unit: "count" },
          { key: "paths", align: "right", unit: "count" },
          { key: "last_seen", label: "Last seen", render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span> },
        ]}
      />
      <SecurityTable
        name="probed_paths"
        title="Top probed paths"
        description="Requests for paths that only scanners ask for. Any 2xx answer deserves a look. Click one for the addresses that asked."
        span="span-6"
        onRowClick={(row, r) => onProbed(String(row[r.columns.indexOf("path")]))}
        columns={[
          { key: "path", render: (v) => <span className="mono">{String(v)}</span> },
          { key: "hits", align: "right", unit: "count" },
          { key: "ips", label: "IPs", align: "right", unit: "count" },
          {
            key: "answered_2xx",
            label: "2xx",
            align: "right",
            render: (v) => ((toNumber(v) ?? 0) > 0 ? <span className="flag bad">{formatCount(toNumber(v)!)}</span> : <span className="dim">0</span>),
          },
        ]}
      />
      <SecurityTable
        name="top_agents"
        title="Top user agents by failures"
        description="User agents with the most 4xx responses. Known scanners are marked."
        span="span-6"
        columns={[
          {
            key: "user_agent",
            label: "User agent",
            render: (v, row) => (
              <span className="sec-agent">
                {toNumber(row[4]) === 1 && <span className="sec-sev critical">scanner</span>}
                <span className="mono">{v ? String(v) : "—"}</span>
              </span>
            ),
          },
          { key: "failures", label: "4xx", align: "right", unit: "count" },
          { key: "ips", label: "IPs", align: "right", unit: "count" },
          { key: "failed_logins", label: "Failed logins", align: "right", unit: "count" },
        ]}
      />

      <AuditSection admin={meta?.is_admin ?? false} />
    </div>
  );
}

function SignalsTab({ onSelect }: { onSelect: (f: Finding) => void }) {
  const { tick } = useApp();
  const [filters, setFilters] = useState<FindingFilters>({ ...EMPTY, source: "rule" });
  const rules = useQuery(`sec-rules#${tick}`, (signal) => rulesApi.list(signal));
  const kinds = (rules.data?.rules ?? []).map((r) => ({ value: r.kind, label: r.name }));
  const on = (rules.data?.rules ?? []).filter((r) => r.enabled).length;
  return (
    <div className="grid">
      <Section
        title="Signals"
        text={
          rules.data && rules.data.rules.length === 0 ? (
            <>
              No detection rules yet. <a href="#/security?tab=rules">Turn some on in Rules</a>.
            </>
          ) : (
            `What your ${on} active detection rule${on === 1 ? "" : "s"} found. A signal is one finding per rule and group; its count grows while the activity goes on.`
          )
        }
      />
      <FindingsTable filters={filters} setFilters={setFilters} onSelect={onSelect} fixedSource="rule" kinds={kinds} />
    </div>
  );
}

/** Opens Requests filtered to one IP. */
function openLogs(ip: string, from?: string, to?: string, setRange?: (r: { kind: "absolute"; from: string; to: string }) => void) {
  if (from && to && setRange) setRange({ kind: "absolute", from, to });
  window.location.hash = `#/logs?ip=${encodeURIComponent(ip)}`;
}

export function SeverityBadge({ severity }: { severity: string }) {
  return <span className={`sec-sev ${severity}`}>{titleCase(severity)}</span>;
}

const STATUS_FILTERS: { value: string; label: string }[] = [
  { value: "", label: "Any status" },
  { value: "open", label: "Open" },
  { value: "acknowledged", label: "Acknowledged" },
  { value: "resolved", label: "Resolved" },
  { value: "false_positive", label: "False positive" },
];

function whoOf(f: Finding): string {
  if (f.host) return f.ip ? `${f.host} · ${f.ip}` : f.host;
  return f.ip || f.actor || "—";
}

function FindingsTable({
  filters,
  setFilters,
  onSelect,
  fixedSource,
  kinds,
}: {
  filters: FindingFilters;
  setFilters: (f: FindingFilters) => void;
  onSelect: (f: Finding) => void;
  fixedSource?: string;
  kinds?: { value: string; label: string }[];
}) {
  const { resolved, tick } = useApp();
  const [typed, setTyped] = useState({ host: filters.host, ip: filters.ip });
  const [older, setOlder] = useState<Finding[]>([]);
  const [more, setMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  useEffect(() => {
    const id = window.setTimeout(() => {
      if (typed.host !== filters.host || typed.ip !== filters.ip) setFilters({ ...filters, ...typed });
    }, 350);
    return () => window.clearTimeout(id);
  }, [typed, filters, setFilters]);

  const key = JSON.stringify(filters);
  const q = useQuery(`sec-findings?${resolved.from.toISOString()}-${resolved.to.toISOString()}-${key}#${tick}`, (signal) =>
    securityApi.findings(resolved.from, resolved.to, filters, signal),
  );
  useEffect(() => {
    setOlder([]);
    setMore(q.data?.more ?? false);
  }, [q.data]);
  const rows = useMemo(() => [...(q.data?.findings ?? []), ...older], [q.data, older]);
  const loadMore = async () => {
    const last = rows[rows.length - 1];
    if (!last) return;
    setLoadingMore(true);
    try {
      const next = await securityApi.findings(resolved.from, resolved.to, { ...filters, before: String(last.id) });
      setOlder((o) => [...o, ...next.findings]);
      setMore(next.more);
    } finally {
      setLoadingMore(false);
    }
  };
  const pick = (k: keyof FindingFilters) => (v: string) => setFilters({ ...filters, [k]: v });
  const result: Result = useMemo(
    () => ({
      columns: ["id", "severity", "kind", "summary", "who", "source", "count", "status", "created_at"],
      rows: rows.map((f) => [f.id, f.severity, findingLabel(f), f.summary || f.target, whoOf(f), f.source, f.count, f.status, f.created_at]),
      truncated: false,
      rows_read: 0,
      duration_ms: 0,
      sql: "",
      bucket: 0,
      from: "",
      to: "",
    }),
    [rows],
  );
  const byId = useMemo(() => new Map(rows.map((f) => [f.id, f])), [rows]);
  // The table has a fixed layout: every column but What happened has a width, and that one takes the rest.
  const columns: Column[] = [
    { key: "severity", render: (v) => <SeverityBadge severity={String(v)} />, width: 92 },
    { key: "kind", label: fixedSource === "rule" ? "Rule" : "Kind", render: (v) => <span className="sec-find-kind">{String(v)}</span>, width: 164 },
    { key: "summary", label: "What happened", render: (v) => (v ? <span className="sec-find-what">{String(v)}</span> : <span className="dim">—</span>) },
    { key: "who", label: "Host, IP or account", render: (v) => <span className="mono">{String(v)}</span>, width: 196 },
    { key: "status", render: (v) => <StatusPill status={(v as Finding["status"]) || "open"} />, width: 124 },
    { key: "count", align: "right", unit: "count", width: 64 },
    ...(fixedSource ? [] : [{ key: "source", render: (v: unknown) => <span className="dim">{sourceLabel(String(v))}</span>, width: 78 }]),
    { key: "created_at", label: "First seen", align: "right", render: (v) => <span className="dim">{formatDateTime(new Date(String(v)))}</span>, width: 142 },
  ];
  const active = Object.entries(filters).some(([k, v]) => v && !(fixedSource && k === "source"));
  const cleared = fixedSource ? { ...EMPTY, source: fixedSource } : EMPTY;
  const clear = () => {
    setTyped({ host: "", ip: "" });
    setFilters(cleared);
  };
  const noun = fixedSource === "rule" ? "signal" : "finding";

  return (
    <section className="panel span-12 sec-findings" aria-busy={q.loading || undefined}>
      {q.loading && <div className="progress" aria-hidden />}
      <div className="filter-row sec-filters" role="search">
        <div className="segmented" role="radiogroup" aria-label="Status">
          {STATUS_FILTERS.map((st) => (
            <button type="button" key={st.value} role="radio" aria-checked={filters.status === st.value} className={filters.status === st.value ? "on" : ""} onClick={() => pick("status")(st.value)}>
              {st.label}
            </button>
          ))}
        </div>
        {!fixedSource && (
          <Select
            label="Source"
            align="left"
            value={filters.source}
            onChange={pick("source")}
            options={[
              { value: "", label: "All sources" },
              { value: "api", label: "API detectors" },
              { value: "host", label: "Host agent" },
              { value: "audit", label: "Visionary itself" },
              { value: "rule", label: "Detection rules" },
            ]}
          />
        )}
        <Select
          label="Kind"
          align="left"
          value={filters.kind}
          onChange={pick("kind")}
          maxWidth={220}
          options={[{ value: "", label: kinds ? "All rules" : "All kinds" }, ...(kinds ?? Object.entries(KINDS).map(([k, v]) => ({ value: k, label: v.label })))]}
        />
        <Select
          label="Severity"
          align="left"
          value={filters.severity}
          onChange={pick("severity")}
          options={[
            { value: "", label: "Any severity" },
            { value: "warning", label: "Warning and up" },
            { value: "critical", label: "Critical only" },
          ]}
        />
        <input className="input sec-filter-host" placeholder="Host" value={typed.host} onChange={(e) => setTyped({ ...typed, host: e.target.value })} aria-label="Host" />
        <div className="search sec-filter-ip">
          <Search size={14} />
          <input className="input mono" placeholder="IP address" value={typed.ip} onChange={(e) => setTyped({ ...typed, ip: e.target.value })} aria-label="IP address" />
        </div>
        {active && (
          <button type="button" className="btn ghost" onClick={clear}>
            Clear filters
          </button>
        )}
      </div>
      {q.error && !q.data && <div className="sec-quiet error">{linkify(q.error.message)}</div>}
      {!q.data && !q.error && <div className="sec-quiet">Loading…</div>}
      {q.data &&
        (rows.length === 0 ? (
          <SecEmpty icon={<Search size={16} />} title={active ? `No ${noun}s match these filters` : `No ${noun}s in this range`}>
            {active ? (
              <>
                Nothing in the selected time range fits.{" "}
                <button type="button" className="sec-link" onClick={clear}>
                  Clear the filters
                </button>{" "}
                or pick a longer range.
              </>
            ) : fixedSource === "rule" ? (
              "No detection rule raised anything. Pick a longer time range to look further back."
            ) : (
              "The detectors raised nothing. Pick a longer time range to look further back."
            )}
          </SecEmpty>
        ) : (
          <DataTable result={result} columns={columns} sortable={false} maxHeight={560} rowKey={(r) => r[0]} onRowClick={(r) => onSelect(byId.get(Number(r[0]))!)} />
        ))}
      {q.data && rows.length > 0 && (
        <footer className="sec-foot">
          <span>
            {count(rows.length, noun, `${noun}s`)}, newest first{more ? "" : ". That is all of them in this range"}.
          </span>
          {more && (
            <button type="button" className="btn sm" onClick={loadMore} disabled={loadingMore}>
              {loadingMore ? "Loading…" : `Load older ${noun}s`}
            </button>
          )}
        </footer>
      )}
    </section>
  );
}

function FindingDrawer({ finding, onClose, onTimeline, onIP }: { finding: Finding; onClose: () => void; onTimeline: (account: string) => void; onIP: (ip: string) => void }) {
  const { setRange } = useApp();
  const q = useQuery(`sec-finding-${finding.id}`, (signal) => securityApi.finding(finding.id, signal));
  const [triaged, setTriaged] = useState<Finding | null>(null);
  const [blocking, setBlocking] = useState(false);
  const [blocked, setBlocked] = useState<Block | null | undefined>(undefined);
  const block = blocked === undefined ? q.data?.block : blocked;
  const f = triaged ?? q.data?.finding ?? finding;
  const isRule = f.source === "rule";
  const extra = Object.entries(f.detail ?? {}).filter(([k]) => k !== "summary" && k !== "owasp" && k !== "cwe" && !(isRule && RULE_DETAIL.has(k)));
  const investigate = () => {
    window.location.hash = `#/explore?q=${encodeURIComponent(investigateQuestion(f))}`;
  };
  const reqColumns: Column[] = [
    { key: "created_at", label: "Time", render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span>, width: 160 },
    { key: "method", render: (v) => <span className="method">{String(v)}</span>, width: 64 },
    { key: "status", align: "right", width: 60 },
    { key: "path", render: (v) => <span className="mono">{String(v)}</span> },
    { key: "error_key", label: "Error", render: (v) => (v ? <span className="mono">{String(v)}</span> : <span className="dim">—</span>) },
  ];
  return (
    <Drawer
      onClose={onClose}
      className="wide sec-drawer"
      title={
        <span style={{ display: "inline-flex", gap: 10, alignItems: "center" }}>
          <SeverityBadge severity={f.severity} />
          {findingLabel(f)}
        </span>
      }
    >
      {f.summary && <p className="sec-summary">{f.summary}</p>}
      <TriageBox finding={f} onChange={setTriaged} />
      {block && <BlockState block={block} onChange={() => setBlocked(null)} />}
      <FindingActions finding={f} onTimeline={onTimeline} onBlock={block ? undefined : () => setBlocking(true)} />
      {blocking && !block && f.ip && (
        <BlockModal
          address={f.ip}
          findingId={f.id}
          reason={f.summary}
          onClose={() => setBlocking(false)}
          onDone={(b) => {
            setBlocking(false);
            setBlocked(b);
          }}
        />
      )}
      <div className="sec-actions">
        <button type="button" className="btn primary" onClick={investigate}>
          <Sparkles size={14} />
          Investigate
        </button>
        {f.ip && (
          <button type="button" className="btn" onClick={() => onIP(f.ip)}>
            <Globe size={14} />
            Everything from this IP
          </button>
        )}
        {f.ip && (
          <button type="button" className="btn" onClick={() => openLogs(f.ip, q.data?.from, q.data?.to, setRange)}>
            <ScrollText size={14} />
            Requests from this IP
          </button>
        )}
        {f.kind === "secret_in_logs" && (
          <a
            className="btn"
            href={logsHref(
              [f.service ? `service:${f.service}` : "", "REDACTED"].filter(Boolean).join(" "),
              { from: new Date(new Date(f.created_at).getTime() - 3_600_000), to: new Date(new Date(f.created_at).getTime() + 86_400_000) },
            )}
          >
            <ScrollText size={14} />
            The redacted lines
          </a>
        )}
      </div>
      <div className="section-label">Details</div>
      <dl className="kv">
        <dt>{isRule ? "Rule" : "Kind"}</dt>
        <dd>
          {findingLabel(f)}
          {KINDS[f.kind] && <div className="dim">{KINDS[f.kind].text}</div>}
          {isRule && q.data?.rule?.description && <div className="dim">{q.data.rule.description}</div>}
        </dd>
        <dt>Source</dt>
        <dd>
          {f.source === "api"
            ? "API detectors"
            : f.source === "host"
              ? "Host agent"
              : f.source === "audit"
                ? "Visionary's audit log"
                : f.source === "logs"
                  ? "Log scanner"
                  : isRule
                    ? "Detection rule"
                    : f.source}
        </dd>
        <dt>First seen</dt>
        <dd>{formatFull(new Date(f.created_at))}</dd>
        <dt>Occurrences</dt>
        <dd>{formatCount(f.count, false)}</dd>
        {f.host && (
          <>
            <dt>Host</dt>
            <dd className="mono">{f.host}</dd>
          </>
        )}
        {f.ip && (
          <>
            <dt>IP</dt>
            <dd className="mono">{f.ip}</dd>
          </>
        )}
        {f.actor && (
          <>
            <dt>Account</dt>
            <dd className="mono">{f.actor}</dd>
          </>
        )}
        {f.target && (
          <>
            <dt>Target</dt>
            <dd className="mono">{f.target}</dd>
          </>
        )}
        {f.service && (
          <>
            <dt>Service</dt>
            <dd>{f.service}</dd>
          </>
        )}
        {!isRule && Boolean(f.detail?.owasp || f.detail?.cwe) && (
          <>
            <dt>OWASP</dt>
            <dd>
              <OwaspTag owasp={f.detail.owasp as string | undefined} cwe={f.detail.cwe as string | undefined} />
            </dd>
          </>
        )}
        {extra.map(([k, v]) => (
          <FragmentKV key={k} k={k} v={v} />
        ))}
      </dl>
      {!isRule && q.data?.activity && q.data.activity.length > 0 && (
        <>
          <div className="section-label">Everything around it</div>
          <p className="dim">
            {f.ip ? "Requests, security and host events, sudo after an SSH login from this address, logs and audit entries" : `Security and host events and warnings in the logs on ${f.host}`} between{" "}
            {formatLogTime(q.data.from)} and {formatLogTime(q.data.to)}.
          </p>
          <ActivityTimeline items={q.data.activity} onIP={onIP} maxHeight={420} />
        </>
      )}
      {isRule && <SignalDetail finding={f} detail={q.data} onTimeline={onTimeline} />}
      {!isRule && <div className="section-label">{q.data?.match === "audit" ? "Audit entries" : "Related requests"}</div>}
      {q.error && <div className="panel-state error">{linkify(q.error.message)}</div>}
      {!q.data && !q.error && <div className="panel-state">Loading…</div>}
      {q.data?.audit && <DataTable result={q.data.audit} sortable={false} maxHeight={360} columns={auditColumns} />}
      {q.data && !isRule && !q.data.requests && !q.data.audit && <p className="dim">This finding has no IP or account to match requests against.</p>}
      {q.data?.requests && (
        <>
          <p className="dim" style={{ marginTop: 4 }}>
            Requests from the same {q.data.match === "ip" ? "IP" : q.data.match === "role" ? "role" : "account"} between {formatLogTime(q.data.from)} and {formatLogTime(q.data.to)}
            {q.data.requests.truncated ? " (newest 100)" : ""}.
            {q.data.statuses && q.data.statuses.rows.length > 0 && (
              <> By status: {q.data.statuses.rows.map((r) => `${String(r[0])} × ${formatCount(toNumber(r[1]) ?? 0, false)}`).join(", ")}.</>
            )}
          </p>
          <DataTable result={q.data.requests} columns={reqColumns} sortable={false} maxHeight={360} />
        </>
      )}
    </Drawer>
  );
}

const auditColumns: Column[] = [
  { key: "created_at", label: "Time", render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span>, width: 160 },
  { key: "action", render: (v) => auditLabel(String(v)) },
  { key: "user_name", label: "User", render: (v) => (v ? String(v) : <span className="dim">—</span>) },
  { key: "target", render: (v) => (v ? <span className="mono">{String(v)}</span> : <span className="dim">—</span>) },
  { key: "ip", label: "IP", render: (v) => <span className="mono dim">{String(v || "—")}</span> },
];

function FragmentKV({ k, v }: { k: string; v: unknown }) {
  const text = Array.isArray(v) ? v.join(", ") : typeof v === "boolean" ? yesNo(v) : typeof v === "object" && v !== null ? JSON.stringify(v) : String(v);
  return (
    <>
      <dt>{humanize(k)}</dt>
      <dd className={Array.isArray(v) ? "mono" : undefined}>{text}</dd>
    </>
  );
}

function ChartPanel({ name, q, title, description, viz, span, empty }: { name: string; q: ReturnType<typeof useSecurityPanel>; title: string; description: string; viz: Viz; span: string; empty?: string }) {
  const tokens = useChartTokens();
  const height = 220;
  return (
    <Panel
      className={span}
      title={title}
      description={description}
      result={q.data}
      loading={q.loading}
      error={q.error}
      bodyHeight={height}
      note={vizNote(q.data, viz, tokens)}
      chart={q.data && <VizView result={q.data} viz={viz} height={height} title={title} empty={empty} />}
      table={q.data && <DataTable result={q.data} maxHeight={height} defaultUnit={viz.unit} />}
      dashboard={{ kind: "builtin", ref: `security/panels/${name}`, viz }}
    />
  );
}

function SecurityChart({ label, ...props }: { name: string; title: string; description: string; viz: Viz; span: string; empty?: string; label?: (v: string) => string }) {
  const q = useSecurityPanel(props.name);
  const data = useMemo(() => (q.data && label ? relabelColumn(q.data, "series", label) : q.data), [q.data, label]);
  return <ChartPanel {...props} q={{ ...q, data }} />;
}

function SecurityTable({
  name,
  title,
  description,
  span,
  columns,
  onRowClick,
  empty,
}: {
  name: string;
  title: string;
  description: string;
  span: string;
  columns: Column[];
  onRowClick?: (row: unknown[], r: Result) => void;
  empty?: string;
}) {
  const q = useSecurityPanel(name);
  return (
    <Panel
      className={span}
      title={title}
      description={description}
      result={q.data}
      loading={q.loading}
      error={q.error}
      bodyHeight={160}
      table={
        q.data &&
        (q.data.rows.length === 0 && empty ? (
          <div className="panel-state">{empty}</div>
        ) : (
          <DataTable result={q.data} columns={columns} maxHeight={360} onRowClick={onRowClick ? (row) => onRowClick(row, q.data!) : undefined} />
        ))
      }
    />
  );
}

const NO_AGENT = "Install the Visionary host agent on your machines to see SSH logins, open ports and pending updates";

function HostSecurity({ hosts, onIP }: { hosts: number; onIP: (ip: string) => void }) {
  const status = useSecurityPanel("host_status");
  const noAgent = hosts === 0 && status.data !== undefined && status.data.rows.length === 0;
  return (
    <div className="grid">
      <Section title="Host security" text="What the Visionary host agent reports from your machines: SSH logins, sudo use, keys, files, processes, ports, containers and pending updates." />
      {noAgent ? (
        <SetupCard icon={<ShieldAlert size={20} />} title="No machines report here yet" text={`${NO_AGENT}.`} topic="agent" className="span-12 sc-inline">
          <SetupOption title="Install the host agent" text="It reads the auth log or journald for SSH and sudo, watches listening ports, and checks for updates every 6 hours.">
            <AgentSteps />
          </SetupOption>
        </SetupCard>
      ) : (
        <>
          <Panel
            className="span-12"
            title="Hosts"
            description="Per host over the range: failed and successful SSH logins, sudo use, ports opened and closed, reboots, and the updates waiting in its latest report."
            result={status.data}
            loading={status.loading}
            error={status.error}
            bodyHeight={120}
            table={
              status.data && (
                <DataTable
                  result={status.data}
                  maxHeight={360}
                  columns={[
                    { key: "host", render: (v) => <span className="mono">{String(v)}</span> },
                    { key: "ssh_failures", label: "SSH failures", align: "right", render: (v) => countFlag(v, 1) },
                    { key: "ssh_logins", label: "SSH logins", align: "right", unit: "count" },
                    { key: "sudo", align: "right", unit: "count" },
                    { key: "ports_opened", label: "Ports opened", align: "right", render: (v) => countFlag(v, 1, "warn") },
                    { key: "ports_closed", label: "Ports closed", align: "right", unit: "count" },
                    { key: "reboots", align: "right", unit: "count" },
                    { key: "pending_updates", label: "Pending updates", align: "right", render: (v) => (v == null ? <span className="dim">—</span> : countFlag(v, 1, "warn")) },
                    { key: "last_event", label: "Last event", render: (v) => (v ? <span className="mono dim">{formatLogTime(String(v))}</span> : <span className="dim">—</span>) },
                  ]}
                />
              )
            }
          />
          <SecurityChart
            name="ssh_failures"
            title="SSH failures by host"
            description="Failed SSH logins per interval, per host."
            viz={{ type: "timeseries", x: "t", y: ["value"], series: "series", unit: "count", stack: true }}
            span="span-12"
            empty="No failed SSH logins in this range."
          />
          <HostEventsPanel onIP={onIP} />
        </>
      )}
    </div>
  );
}

function countFlag(v: unknown, at: number, tone: "bad" | "warn" = "bad") {
  const n = toNumber(v) ?? 0;
  return n >= at ? <span className={`flag ${tone}`}>{formatCount(n)}</span> : <span className="dim">0</span>;
}

function AuditSection({ admin }: { admin: boolean }) {
  const { resolved, tick } = useApp();
  const q = useQuery(admin ? `sec-audit?${resolved.from.toISOString()}-${resolved.to.toISOString()}#${tick}` : null, (signal) =>
    securityApi.audit(resolved.from, resolved.to, signal),
  );
  const result: Result | undefined = useMemo(() => {
    if (!q.data) return undefined;
    return {
      columns: ["created_at", "action", "user", "target", "ip"],
      rows: q.data.entries.map((e) => [e.created_at, e.action, e.user_name || e.user_id || "—", e.target, e.ip]),
      truncated: false,
      rows_read: 0,
      duration_ms: 0,
      sql: "",
      bucket: 0,
      from: "",
      to: "",
    };
  }, [q.data]);
  return (
    <>
      <Section title="Visionary audit" text="Sensitive actions in Visionary itself: sign-ins and failed sign-ins, API keys, notification channels, role mapping, secrets shown and security actions." />
      {!admin ? (
        <div className="span-12 panel">
          <div className="panel-state">Only admins can see Visionary's audit log.</div>
        </div>
      ) : (
        <Panel
          className="span-12"
          title="Recent sensitive actions"
          description="Read from Visionary's audit log; the full log is in Settings."
          result={result}
          loading={q.loading}
          error={q.error}
          bodyHeight={120}
          table={
            result &&
            (result.rows.length === 0 ? (
              <div className="panel-state">No sensitive actions in this range.</div>
            ) : (
              <DataTable
                result={result}
                maxHeight={360}
                sortable={false}
                columns={[
                  { key: "created_at", label: "Time", render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span>, width: 160 },
                  { key: "action", render: (v) => <span className={String(v).endsWith("failed") || String(v).endsWith("refused") ? "flag bad" : undefined}>{auditLabel(String(v))}</span> },
                  { key: "user" },
                  { key: "target", render: (v) => (v ? <span className="mono">{String(v)}</span> : <span className="dim">—</span>) },
                  { key: "ip", label: "IP", render: (v) => <span className="mono dim">{String(v || "—")}</span> },
                ]}
              />
            ))
          }
        />
      )}
      {admin && <AuditExport />}
    </>
  );
}
