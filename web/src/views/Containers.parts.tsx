import { useMemo, useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight, ExternalLink, Logs as LogsIcon, ShieldAlert } from "lucide-react";
import { DataTable, type Column } from "../components/DataTable";
import { ErrorNotice } from "../components/ErrorNotice";
import { InfoTip } from "../components/InfoTip";
import { dim, formatUptime } from "../components/Machine";
import { Drawer } from "../components/Modal";
import { api, type Result } from "../lib/api";
import { fieldTerm, logsHref } from "../lib/applogs";
import {
  cores,
  exitMeaning,
  kindLabel,
  mb,
  seriousRisks,
  type Advice,
  type ContainerImage,
  type ContainerInfo,
  type ContainerSizing,
  type ImageVuln,
  type VulnCounts,
} from "../lib/containers";
import { formatBytes, formatCount, formatPercent, titleCase, toNumber } from "../lib/format";
import { formatDateTime, formatLogTime, formatRelative } from "../lib/time";
import { useQuery } from "../lib/useQuery";

/** Pieces of the Containers view: list badges, sizing, setup, image and the event drawer. */

const untilFull = (at: string) => {
  const s = (Date.parse(at) - Date.now()) / 1000;
  return s < 60 ? "any minute" : formatUptime(s);
};

function Card({ title, tip, span = "span-6", children }: { title: string; tip?: string; span?: string; children: ReactNode }) {
  return (
    <section className={`panel ${span}`}>
      <header className="panel-head">
        <h3 className="panel-title">{title}</h3>
        {tip && <InfoTip text={tip} />}
      </header>
      <div className="ctr-card">{children}</div>
    </section>
  );
}

export function Badges({ risks, update, vulns, sizing }: { risks: unknown; update: unknown; vulns: unknown; sizing?: ContainerSizing }) {
  const serious = seriousRisks((risks as string[] | null) ?? []);
  const counts = (vulns as VulnCounts | null) ?? {};
  const worst = counts.critical ? "critical" : counts.high ? "high" : null;
  const g = sizing?.growth;
  if (serious.length === 0 && update !== "newer" && !worst && !g) return dim;
  return (
    <span className="ctr-badges">
      {g && (
        <span className="pill ctr-pill bad" title={`Memory grows ${mb(g.mb_per_hour)} an hour`}>
          Memory full in {untilFull(g.full_at)}
        </span>
      )}
      {serious.length > 0 && (
        <span className="pill ctr-pill bad" title={`Can control its machine: ${serious.join(", ")}`}>
          {titleCase(serious[0])}
          {serious.length > 1 && ` +${serious.length - 1}`}
        </span>
      )}
      {worst && (
        <span className={`pill ctr-pill ${worst === "critical" ? "bad" : "warn"}`} title="Known vulnerabilities in the image's system packages">
          {formatCount(counts[worst]!)} {worst}
        </span>
      )}
      {update === "newer" && (
        <span className="pill" title="The registry has a newer image behind the same tag">
          Update
        </span>
      )}
    </span>
  );
}

export function GrowthNotice({ sizing }: { sizing?: ContainerSizing }) {
  const g = sizing?.growth;
  if (!g) return null;
  return (
    <div className="notice ctr-notice">
      Memory has grown steadily by about {mb(g.mb_per_hour)} an hour. At this rate it reaches {g.own_limit ? "the container's limit" : "the machine's memory"} in {untilFull(g.full_at)} ({formatDateTime(new Date(g.full_at))}).
    </div>
  );
}

const ADVICE: Record<Advice, string> = { no_limit: "No limit", lower: "Larger than needed", raise: "Too tight", ok: "Fits", "": "Not enough data" };

function AdviceText({ advice, suggest }: { advice: Advice; suggest?: string }) {
  return (
    <span className={advice === "raise" ? "host-warn" : undefined}>
      {ADVICE[advice]}
      {suggest && <span className="dim"> · try {suggest}</span>}
    </span>
  );
}

const SIZING_TIP = "The highest use in the time range against the limit. Suggestions leave a third on top of the peak and need about a day of samples, so pick a range that covers your busiest hours.";

const memAdvice = (z: ContainerSizing) => z.growth ? <span className="host-warn">Still growing</span> : <AdviceText advice={z.mem_advice} suggest={z.mem_suggest_mb ? mb(z.mem_suggest_mb) : undefined} />;
const cpuAdvice = (z: ContainerSizing) => <AdviceText advice={z.cpu_advice} suggest={z.cpu_suggest_cores ? cores(z.cpu_suggest_cores) : undefined} />;

export function SizingTable({ rows, href }: { rows: ContainerSizing[]; href: (z: ContainerSizing) => string }) {
  // What needs a change first
  const rank = (z: ContainerSizing) => (z.growth ? 0 : z.mem_advice === "raise" || z.cpu_advice === "raise" ? 1 : z.mem_advice === "lower" || z.cpu_advice === "lower" ? 2 : z.mem_advice === "no_limit" ? 3 : 4);
  const sorted = useMemo(() => [...rows].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name)), [rows]);
  const result: Result = {
    columns: ["name", "mem_peak", "mem_limit", "mem", "cpu_peak", "cpu_limit", "cpu", "growth"],
    rows: sorted.map((z) => [z.name, z.mem_peak_mb, z.mem_limit_mb, z.mem_advice, z.cpu_peak_cores, z.cpu_limit_cores, z.cpu_advice, z.growth?.mb_per_hour ?? null, z]),
    truncated: false,
    rows_read: 0,
    duration_ms: 0,
    sql: "",
    bucket: 0,
    from: "",
    to: "",
  };
  const z = (row: unknown[]) => row[8] as ContainerSizing;
  const columns: Column[] = [
    { key: "name", label: "Container", render: (v, row) => <a href={href(z(row))}>{String(v)}</a> },
    { key: "mem_peak", label: "Memory peak", align: "right", render: (v) => mb(toNumber(v) ?? 0) },
    { key: "mem_limit", label: "Limit", align: "right", render: (v) => (v == null ? dim : mb(toNumber(v)!)) },
    { key: "mem", label: "Memory fit", render: (_, row) => memAdvice(z(row)) },
    { key: "cpu_peak", label: "CPU peak", align: "right", render: (v) => cores(toNumber(v) ?? 0) },
    { key: "cpu_limit", label: "Limit", align: "right", render: (v) => (v == null ? dim : cores(toNumber(v)!)) },
    { key: "cpu", label: "CPU fit", render: (_, row) => cpuAdvice(z(row)) },
    { key: "growth", label: "Memory full in", align: "right", render: (_, row) => (z(row).growth ? <span className="host-warn">{untilFull(z(row).growth!.full_at)}</span> : dim) },
  ];
  return (
    <section className="panel span-12">
      <header className="panel-head">
        <h3 className="panel-title">Limits against use</h3>
        <InfoTip text={SIZING_TIP} />
      </header>
      {rows.length === 0 ? <div className="panel-state">No samples in this range.</div> : <DataTable result={result} columns={columns} maxHeight={380} rowKey={(r) => `${z(r).host}/${z(r).name}`} />}
    </section>
  );
}

export function SizingCard({ sizing }: { sizing: ContainerSizing }) {
  return (
    <Card title="Limits against use" tip={SIZING_TIP} span="span-12">
      <dl className="kv ctr-kv">
        <dt>Memory</dt>
        <dd>
          Peak {mb(sizing.mem_peak_mb)}
          {sizing.mem_limit_mb !== null && ` of ${mb(sizing.mem_limit_mb)}`} · {memAdvice(sizing)}
        </dd>
        <dt>CPU</dt>
        <dd>
          Peak {cores(sizing.cpu_peak_cores)}
          {sizing.cpu_limit_cores !== null && ` of ${sizing.cpu_limit_cores}`} · {cpuAdvice(sizing)}
        </dd>
      </dl>
    </Card>
  );
}

const POLICY: Record<string, string> = { no: "Never", always: "Always", "unless-stopped": "Unless stopped", "on-failure": "When it fails" };

function policyText(p = "no") {
  const [name, max] = p.split(":");
  return (POLICY[name] ?? name) + (max ? `, at most ${max} times` : "");
}

export function SetupCards({ info }: { info: ContainerInfo }) {
  const d = info.details;
  if (!d)
    return (
      <>
        <div className="panel-state span-12">This agent does not report the container's setup yet. Update the host agent.</div>
        {info.image && <ImageCard image={info.image} span="span-12" />}
      </>
    );
  const h = d.health;
  return (
    <>
      <Card title="Configuration" tip="Environment variables are listed by name only. Their values never leave the machine.">
        <dl className="kv ctr-kv">
          <dt>Command</dt>
          <dd className="mono">{d.command || "—"}</dd>
          <dt>Restarts</dt>
          <dd>{policyText(d.restart_policy)}</dd>
          <dt>User</dt>
          <dd className="mono">{d.user || "root"}</dd>
          <dt>Created</dt>
          <dd>{d.created ? formatDateTime(new Date(d.created)) : "—"}</dd>
          <dt>Networks</dt>
          <dd>{d.networks?.length ? d.networks.map((n) => <div key={n.name} className="mono">{n.name}{n.ip && <span className="dim"> {n.ip}</span>}</div>) : "None"}</dd>
          <dt>Mounts</dt>
          <dd>
            {d.mounts?.length
              ? d.mounts.map((m) => (
                  <div key={m.target} className="mono">
                    {m.target}
                    <span className="dim">
                      {" "}
                      from {m.source || m.type}
                      {m.read_only && ", read-only"}
                    </span>
                  </div>
                ))
              : "None"}
          </dd>
          <dt>Environment</dt>
          <dd className="mono ctr-env">{d.env?.length ? d.env.map((e) => <span key={e}>{e}</span>) : "None"}</dd>
        </dl>
      </Card>
      <div className="span-6 ctr-stack">
        <ImageCard image={info.image} span="" />
        {h && (
          <Card title="Health check" span="">
            <dl className="kv ctr-kv">
              <dt>Status</dt>
              <dd>
                {titleCase(h.status)}
                {!!h.failing_streak && `, failed ${formatCount(h.failing_streak)} in a row`}
              </dd>
              {h.output && (
                <>
                  <dt>Last output</dt>
                  <dd>
                    <pre className="ctr-output">{h.output}</pre>
                  </dd>
                </>
              )}
            </dl>
          </Card>
        )}
      </div>
      <Card title="Security" tip="Settings that let whoever breaks into the container reach the machine it runs on." span="span-12">
        {d.agent ? (
          <p className="dim">This is Visionary's own agent. It needs access to the machine to watch it, so it is not flagged.</p>
        ) : d.risks_off ? (
          <p className="dim">Container security checks are off on this agent.</p>
        ) : d.risks?.length ? (
          <ul className="ctr-risks">
            {d.risks.map((r) => (
              <li key={r} className={r === "runs as root" ? "" : "bad"}>
                <ShieldAlert size={14} aria-hidden />
                <span>
                  {r[0].toUpperCase() + r.slice(1)}
                  <span className="dim"> · {RISK_FIX[r] ?? "Remove it unless the container needs it."}</span>
                </span>
              </li>
            ))}
          </ul>
        ) : (
          <p>Nothing risky in its setup.</p>
        )}
      </Card>
    </>
  );
}

const RISK_FIX: Record<string, string> = {
  privileged: "It has full control of the machine. Drop privileged and add only the capabilities it needs.",
  "host network": "It shares the machine's network. Publish ports instead.",
  "host PID": "It sees and can signal every process on the machine.",
  "docker socket mounted": "It can start containers as root on the machine. Put a filtering proxy in between.",
  CAP_SYS_ADMIN: "Nearly the same as privileged.",
  "all capabilities": "Nearly the same as privileged.",
  "runs as root": "Set a non-root USER in the image, or run it with --user.",
};

const UPDATE_TEXT: Record<ContainerImage["update"], string> = {
  current: "Up to date with its tag",
  newer: "A newer image is behind this tag. Pull it and recreate the container",
  pinned: "Pinned to a digest, so it never moves",
  local: "Built on this machine",
  off: "Not checked: off on this agent",
  unknown: "Could not be checked",
};

const SEVERITIES = ["critical", "high", "medium", "low", "unknown"] as const;
const SEV_TONE: Record<string, string> = { critical: "bad", high: "warn" };

function ImageCard({ image, span }: { image: ContainerImage | null; span: string }) {
  if (!image)
    return (
      <Card title="Image" span={span}>
        <p className="dim">The agent looks at each image about once a day, starting a minute or two after it starts.</p>
      </Card>
    );
  return (
    <Card title="Image" span={span}>
      <dl className="kv ctr-kv">
        <dt>Image</dt>
        <dd className="mono">{image.name}</dd>
        <dt>Version</dt>
        <dd>
          <span className={image.update === "newer" ? "host-warn" : undefined}>{UPDATE_TEXT[image.update] ?? image.update}</span>
          {image.update_note && <div className="dim">{image.update_note}</div>}
        </dd>
        <dt>Built</dt>
        <dd>{image.created ? `${formatRelative(image.created)} (${formatDateTime(new Date(image.created))})` : "—"}</dd>
        <dt>Size</dt>
        <dd>{image.bytes ? formatBytes(image.bytes) : "—"}</dd>
        <dt>System</dt>
        <dd>{[image.os, image.arch].filter(Boolean).join(" · ") || "—"}</dd>
        <dt>Checked</dt>
        <dd>{formatRelative(image.checked_at)}</dd>
      </dl>
    </Card>
  );
}

export function ImageVulns({ image }: { image: ContainerImage | null }) {
  const [fixable, setFixable] = useState(false);
  const shown = useMemo(() => (image?.vulns ?? []).filter((v) => !fixable || v.fixed), [image, fixable]);
  if (!image) return null;
  const counts = image.vuln_counts;
  const result: Result = {
    columns: ["severity", "id", "package", "version", "fixed", "summary"],
    rows: shown.map((v) => [v.severity, v.id, v.package, v.version, v.fixed ?? null, v.summary ?? null, v]),
    truncated: false,
    rows_read: 0,
    duration_ms: 0,
    sql: "",
    bucket: 0,
    from: "",
    to: "",
  };
  const columns: Column[] = [
    { key: "severity", render: (v) => <span className={`flag ${SEV_TONE[String(v)] ?? ""}`}>{titleCase(String(v))}</span> },
    {
      key: "id",
      label: "Vulnerability",
      render: (v, row) => (
        <a className="mono" href={`https://osv.dev/vulnerability/${encodeURIComponent((row[6] as ImageVuln).osv)}`} target="_blank" rel="noreferrer">
          {String(v)} <ExternalLink size={11} aria-hidden />
        </a>
      ),
    },
    { key: "package", render: (v) => <span className="mono">{String(v)}</span> },
    { key: "version", label: "Installed", render: (v) => <span className="mono">{String(v)}</span> },
    { key: "fixed", label: "Fixed in", render: (v) => (v ? <span className="mono">{String(v)}</span> : <span className="dim">No fix yet</span>) },
    ...(shown.some((v) => v.summary) ? [{ key: "summary", render: (v: unknown) => (v ? String(v) : dim) }] : []),
  ];
  let empty = "";
  if (!image.packages) empty = image.packages_note ?? "The image's packages are not known.";
  else if (!image.lookup_enabled) empty = "Looking up vulnerable packages is off in Settings.";
  else if (!counts) empty = "Waiting for the first check, usually a few minutes.";
  else if (!counts.total) empty = "No known vulnerabilities in the image's system packages.";
  else if (shown.length === 0) empty = "None of them has a fix yet.";
  return (
    <>
      <section className="panel span-12">
        <header className="panel-head ctr-head">
          <h3 className="panel-title">Known vulnerabilities</h3>
          <InfoTip text="The image's Debian, Ubuntu or Alpine packages, looked up on osv.dev every day. Packages your app installs itself (npm, pip and so on) are under Security → Posture. Kernel packages are left out, since a container uses the machine's kernel." />
          <div className="panel-actions pinned">
            {!!counts?.total && (
              <div className="segmented" role="group" aria-label="Which vulnerabilities">
                <button type="button" className={fixable ? "" : "on"} aria-pressed={!fixable} onClick={() => setFixable(false)}>
                  All {formatCount(counts.total)}
                </button>
                <button type="button" className={fixable ? "on" : ""} aria-pressed={fixable} onClick={() => setFixable(true)}>
                  With a fix {formatCount(counts.fixable ?? 0)}
                </button>
              </div>
            )}
          </div>
        </header>
        {!!counts?.total && (
          <div className="ctr-sevs">
            {SEVERITIES.filter((s) => counts[s]).map((s) => (
              <span key={s} className={`pill ctr-pill ${SEV_TONE[s] ?? ""}`}>
                {formatCount(counts[s]!)} {s}
              </span>
            ))}
            {counts.total > (image.vulns?.length ?? 0) && <span className="dim">The {formatCount(image.vulns?.length ?? 0)} most severe are listed.</span>}
          </div>
        )}
        {empty ? <div className="panel-state">{empty}</div> : <DataTable result={result} columns={columns} maxHeight={420} rowKey={(r) => `${r[1]}/${r[2]}/${r[3]}`} />}
      </section>
    </>
  );
}

const PROCESS_COLUMNS: Column[] = [
  {
    key: "name",
    label: "Process",
    render: (v, row) => (
      <span className="host-name">
        <span>{String(v)}</span>
        {row[5] ? (
          <span className="mono dim ctr-image" title={String(row[5])}>
            {String(row[5])}
          </span>
        ) : null}
      </span>
    ),
  },
  { key: "pid", label: "PID", align: "right", render: (v) => <span className="mono">{String(v)}</span> },
  { key: "username", label: "User", render: (v) => (v ? <span className="mono">{String(v)}</span> : dim) },
  { key: "cpu_percent", label: "CPU", align: "right", render: (v) => (toNumber(v) === null ? dim : formatPercent(toNumber(v)!)) },
  { key: "rss_mb", label: "Memory", align: "right", render: (v) => (toNumber(v) === null ? dim : mb(toNumber(v)!)) },
];

export function ProcessTable({ info }: { info: ContainerInfo }) {
  return (
    <section className="panel span-12">
      <header className="panel-head">
        <h3 className="panel-title">Processes inside</h3>
        <InfoTip text="The busiest and largest processes at the agent's latest report. CPU is a percent of one core. PIDs are the machine's, not the ones seen inside the container." />
      </header>
      {info.processes.rows.length === 0 ? (
        <div className="panel-state">No processes in the agent's latest reports.</div>
      ) : (
        <DataTable result={info.processes} columns={PROCESS_COLUMNS} rowKey={(r) => r[0]} maxHeight={360} />
      )}
    </section>
  );
}

/** One container event: what happened, and the last lines the container logged before it. */
export function EventDrawer({ event, sdk, href, onClose }: { event: Record<string, unknown>; sdk: boolean; href?: string; onClose: () => void }) {
  const host = String(event.host);
  const name = String(event.container);
  const at = String(event.happened_at ?? event.created_at);
  const qs = new URLSearchParams({ host, container: name, at, ...(sdk ? { source: "sdk" } : {}) });
  const logs = useQuery<Result>(`ctr-event-logs?${qs}`, (signal) => api(`/api/containers/events/logs?${qs}`, { signal }));
  const code = toNumber(event.exit_code);
  const when = new Date(at);
  const term = sdk ? fieldTerm("instance", host) : fieldTerm("container", name);
  return (
    <Drawer title={`${kindLabel(event.kind)}: ${name}`} onClose={onClose} className="wide">
      <dl className="kv">
        <dt>When</dt>
        <dd>{formatDateTime(when)}</dd>
        <dt>Container</dt>
        <dd>{href ? <a href={href}>{name}</a> : name}</dd>
        <dt>Machine</dt>
        <dd className="mono">{host}</dd>
        {event.image ? (
          <>
            <dt>Image</dt>
            <dd className="mono">{String(event.image)}</dd>
          </>
        ) : null}
        {code !== null && (
          <>
            <dt>Exit code</dt>
            <dd>
              {code}
              {exitMeaning(code) && <span className="dim"> · {exitMeaning(code)}</span>}
            </dd>
          </>
        )}
        {(toNumber(event.count) ?? 1) > 1 && (
          <>
            <dt>Times</dt>
            <dd>{formatCount(toNumber(event.count)!)}</dd>
          </>
        )}
        {event.detail ? (
          <>
            <dt>Detail</dt>
            <dd>
              <pre className="ctr-output">{String(event.detail)}</pre>
            </dd>
          </>
        ) : null}
      </dl>
      <div className="ctr-logs-head">
        <h3>Last log lines before it</h3>
        <a className="btn sm" href={logsHref(term, { from: new Date(when.getTime() - 15 * 60_000), to: new Date(when.getTime() + 5 * 60_000) })}>
          <LogsIcon size={13} aria-hidden />
          Open in Logs
        </a>
      </div>
      {logs.error && <ErrorNotice title="Could not load the log lines" error={logs.error} />}
      {logs.data &&
        (logs.data.rows.length === 0 ? (
          <p className="dim">
            No lines from this container in the hour before. {sdk ? "Logs come from the service's SDK." : "To collect every container's output, start the host agent with VISIONARY_AGENT_LOGS=docker."}
          </p>
        ) : (
          <ul className="ctr-loglines">
            {logs.data.rows.map((l) => (
              <li key={String(l[0])}>
                <span className="dim">{formatLogTime(String(l[1]))}</span>
                <span className={l[2] === "error" || l[2] === "fatal" ? "bad" : l[2] === "warn" ? "warn" : ""}>{String(l[3])}</span>
              </li>
            ))}
          </ul>
        ))}
      {logs.loading && !logs.data && <div className="panel-state">Loading…</div>}
    </Drawer>
  );
}

/** The list split by Compose project, each with its totals. */
export function ProjectGroups({ result, columns, rowKey, onRowClick }: { result: Result; columns: Column[]; rowKey: (r: unknown[]) => string; onRowClick: (r: unknown[]) => void }) {
  const [closed, setClosed] = useState<Set<string>>(new Set());
  const i = (c: string) => result.columns.indexOf(c);
  const groups = useMemo(() => {
    const by = new Map<string, unknown[][]>();
    for (const r of result.rows) {
      const p = String(r[i("project")] ?? "");
      by.set(p, [...(by.get(p) ?? []), r]);
    }
    return [...by].sort(([a], [b]) => (a === "" ? 1 : b === "" ? -1 : a.localeCompare(b)));
  }, [result]);
  const sum = (rows: unknown[][], c: string) => rows.reduce((n, r) => n + (toNumber(r[i(c)]) ?? 0), 0);
  if (groups.length === 0) return <div className="panel-state">No containers match.</div>;
  return (
    <>
      {groups.map(([name, rows]) => {
        const open = !closed.has(name);
        const running = rows.filter((r) => r[i("state")] === "running").length;
        const restarts = sum(rows, "restarts");
        return (
          <div key={name} className="ctr-group">
            <button
              type="button"
              className="ctr-group-head"
              aria-expanded={open}
              onClick={() =>
                setClosed((c) => {
                  const next = new Set(c);
                  if (!next.delete(name)) next.add(name);
                  return next;
                })
              }
            >
              {open ? <ChevronDown size={14} aria-hidden /> : <ChevronRight size={14} aria-hidden />}
              <strong>{name || "No project"}</strong>
              <span className={running < rows.length ? "host-warn" : "dim"}>
                {running} of {rows.length} running
              </span>
              <span className="dim">{cores(Math.round(sum(rows, "cpu_cores") * 100) / 100)}</span>
              <span className="dim">{mb(sum(rows, "mem_used_mb"))}</span>
              {restarts > 0 && <span className="host-warn">{formatCount(restarts)} restarts</span>}
            </button>
            {open && <DataTable result={{ ...result, rows }} columns={columns} rowKey={rowKey} onRowClick={onRowClick} />}
          </div>
        );
      })}
    </>
  );
}
