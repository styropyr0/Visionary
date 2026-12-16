import { useEffect, useMemo, useState } from "react";
import { Logs as LogsIcon } from "lucide-react";
import { fieldTerm, logsHref } from "../lib/applogs";
import { ArrowLeft, Box, Boxes, ExternalLink, Search, Server } from "lucide-react";
import { api, rangeQuery, type Result, type Viz } from "../lib/api";
import { eventMarks, kindLabel, sizingKey, useContainerInfo, useSizing } from "../lib/containers";
import type { DeployMarker } from "../charts/option";
import { formatBytes, formatCount, titleCase, toNumber } from "../lib/format";
import { load, save, useApp } from "../lib/state";
import { formatDateTime, formatFull, formatLogTime, formatRelative } from "../lib/time";
import { useQuery } from "../lib/useQuery";
import { DataTable, type Column } from "../components/DataTable";
import { ErrorNotice } from "../components/ErrorNotice";
import { dim, formatUptime, HeadCard, Meter, type Fact } from "../components/Machine";
import { Panel } from "../components/Panel";
import { Section } from "../components/Section";
import { Select } from "../components/Select";
import { StatTile } from "../components/StatTile";
import { RefreshControl, TimeRangePicker, TopBar } from "../components/Toolbar";
import { VizView, useChartTokens, vizNote } from "../components/VizView";
import "./Containers.css";
import { AgentSteps, SetupCard, SetupHelpButton, SetupOption } from "../components/SetupCard";
import { useMachine } from "./System.machine";
import { Badges, EventDrawer, GrowthNotice, ImageVulns, ProcessTable, ProjectGroups, SetupCards, SizingCard, SizingTable } from "./Containers.parts";

/**
 * The container lives in the hash (#/containers/db-1/postgres) so it can be linked.
 * One an SDK reports (Railway, Render, Kubernetes...) carries ?source=sdk: its
 * host is the instance and its name the service.
 */
function readTarget(): { host: string; name: string; sdk: boolean } {
  const m = window.location.hash.match(/^#\/?containers\/([^/?]+)\/([^?]+)(?:\?(.*))?/);
  if (!m) return { host: "", name: "", sdk: false };
  return { host: decodeURIComponent(m[1]), name: decodeURIComponent(m[2]), sdk: new URLSearchParams(m[3] ?? "").get("source") === "sdk" };
}

const containerHref = (host: string, name: string, source?: unknown) =>
  `#/containers/${encodeURIComponent(host)}/${encodeURIComponent(name)}${source === "sdk" ? "?source=sdk" : ""}`;

export function Containers() {
  const [target, setTarget] = useState(readTarget);
  useEffect(() => {
    const onHash = () => setTarget(readTarget());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);
  return target.name ? <ContainerDetail key={`${target.host}/${target.name}/${target.sdk}`} {...target} /> : <ContainerList />;
}

function useContainers() {
  const { resolved, tick } = useApp();
  const qs = rangeQuery(resolved.from, resolved.to);
  return useQuery<Result>(`containers?${qs}#${tick}`, (signal) => api<Result>(`/api/containers?${qs}`, { signal }));
}

function useContainerData(path: string, params: Record<string, string>) {
  const { resolved, tick } = useApp();
  const qs = rangeQuery(resolved.from, resolved.to, params);
  return useQuery<Result>(`ctr-${path}?${qs}#${tick}`, (signal) => api<Result>(`/api/containers/${path}?${qs}`, { signal }));
}

/** The latest System numbers of an SDK instance: its filesystem, open files and connections. */
function useInstanceStats(instance: string | null) {
  const { resolved, tick } = useApp();
  const qs = rangeQuery(resolved.from, resolved.to, { instance: instance ?? "" });
  return useQuery<Result>(instance ? `ctr-sys-stats?${qs}#${tick}` : null, (signal) => api<Result>(`/api/system/stats?${qs}`, { signal }));
}

/** A result's rows as objects. */
function records(r: Result | undefined): Record<string, unknown>[] {
  if (!r) return [];
  return r.rows.map((row) => Object.fromEntries(r.columns.map((c, i) => [c, row[i]])));
}

const STATE_TONE: Record<string, string> = { running: "ok", restarting: "warn", paused: "warn", exited: "bad", dead: "bad", stopped: "bad", created: "muted", removing: "muted" };

/** Where a list row came from: the host agent or the service's own SDK. */
const SOURCE = 22;

function StateBadge({ state, health }: { state: unknown; health?: unknown }) {
  const s = String(state ?? "");
  const h = health ? String(health) : "";
  const tone = h === "unhealthy" ? "bad" : (STATE_TONE[s] ?? "muted");
  return (
    <span className={`ctr-state ${tone}`}>
      <span className="ctr-dot" aria-hidden />
      {titleCase(s)}
      {h && <span className="ctr-health">({titleCase(h)})</span>}
    </span>
  );
}

const bytesMB = (v: unknown) => (toNumber(v) === null ? dim : formatBytes(toNumber(v)! * 1048576));

/** sdk holds the "host/name" keys of the containers the SDKs report, so their events link to the right view. */
const eventColumns = (withContainer: boolean, sdk?: Set<string>): Column[] => [
  { key: "created_at", label: "Time", render: (v, row) => <span className="mono dim">{formatLogTime(String(row[9] ?? v))}</span> },
  ...(withContainer
    ? [
        {
          key: "container",
          label: "Container",
          render: (v: unknown, row: unknown[]) => (
            <a className="mono" href={containerHref(String(row[1]), String(v), sdk?.has(`${row[1]}/${v}`) ? "sdk" : "agent")} onClick={(e) => e.stopPropagation()}>
              {String(v)}
            </a>
          ),
        },
      ]
    : []),
  { key: "kind", label: "Event", render: (v) => kindLabel(v) },
  { key: "severity", render: (v) => <span className={`host-sev ${String(v)}`}>{titleCase(String(v))}</span> },
  { key: "exit_code", label: "Exit code", align: "right", render: (v) => (v == null ? dim : String(v)) },
  { key: "detail", render: (v) => (v ? <span className="ctr-detail">{String(v)}</span> : dim) },
  { key: "count", align: "right", unit: "count" },
];

function ContainerList() {
  const list = useContainers();
  const [saved, setHostState] = useState(() => load("va.containers.host", ""));
  const setHost = (h: string) => {
    save("va.containers.host", h);
    setHostState(h);
  };
  const [search, setSearch] = useState("");
  const [grouped, setGroupedState] = useState(() => load("va.containers.byProject", false));
  const setGrouped = (g: boolean) => {
    save("va.containers.byProject", g);
    setGroupedState(g);
  };
  const [event, setEvent] = useState<Record<string, unknown> | null>(null);
  const sizing = useSizing();
  const sizes = useMemo(() => new Map((sizing.data?.containers ?? []).map((z) => [sizingKey(z.host, z.name), z])), [sizing.data]);
  const all = records(list.data);
  const hosts = [...new Set(all.map((r) => String(r.host)))];
  const host = list.data && !hosts.includes(saved) ? "" : saved;
  const rows = all.filter((r) => !host || r.host === host);
  const events = useContainerData("events", host ? { host } : {});

  const shown = useMemo<Result | undefined>(() => {
    if (!list.data) return undefined;
    const q = search.trim().toLowerCase();
    const hi = list.data.columns.indexOf("host");
    const keys = ["name", "image", "project", "state", "health", "ports"].map((k) => list.data!.columns.indexOf(k));
    return {
      ...list.data,
      rows: list.data.rows.filter((r) => (!host || r[hi] === host) && (!q || keys.some((i) => String(r[i] ?? "").toLowerCase().includes(q)))),
    };
  }, [list.data, host, search]);

  const ev = records(events.data);
  const running = rows.filter((r) => r.state === "running").length;
  const unhealthy = rows.filter((r) => r.health === "unhealthy").length;
  const sumKind = (k: string) => ev.filter((e) => e.kind === k).reduce((a, e) => a + (toNumber(e.count) ?? 0), 0);
  const nearLimit = rows.filter((r) => (toNumber(r.mem_percent) ?? 0) >= 90).length;
  const filter: Record<string, string> = host ? { host } : {};
  const sdkKeys = useMemo(() => new Set(records(list.data).filter((r) => r.source === "sdk").map((r) => `${r.host}/${r.name}`)), [list.data]);
  const onlySDK = all.length > 0 && sdkKeys.size === all.length;

  const hasProjects = all.some((r) => r.project);
  const extra = (c: string) => list.data?.columns.indexOf(c) ?? -1;
  const open = (r: unknown[]) => (window.location.hash = containerHref(String(r[0]), String(r[1]), r[SOURCE]));
  const columns: Column[] = [
    {
      key: "name",
      label: "Container",
      render: (v, row) => (
        <span className="host-name">
          <a href={containerHref(String(row[0]), String(v), row[SOURCE])} onClick={(e) => e.stopPropagation()}>
            {String(v)}
          </a>
          <span className="mono dim ctr-image">{row[SOURCE] === "sdk" ? "Reported by the SDK" : String(row[2] ?? "")}</span>
        </span>
      ),
    },
    ...(hosts.length > 1 ? [{ key: "host", label: "Machine", render: (v: unknown) => <span className="mono">{String(v)}</span> }] : []),
    ...(hasProjects && !grouped ? [{ key: "project", label: "Project", render: (v: unknown) => (v ? String(v) : dim) }] : []),
    { key: "state", label: "State", render: (v, row) => <StateBadge state={v} health={row[5]} /> },
    {
      key: "risks",
      label: "To check",
      render: (v, row) => <Badges risks={v} update={row[extra("image_update")]} vulns={row[extra("vulns")]} sizing={sizes.get(sizingKey(row[0], row[1]))} />,
    },
    { key: "cpu_percent", label: "CPU", align: "right", render: (v) => <Meter value={v} /> },
    {
      key: "mem_used_mb",
      label: "Memory",
      align: "right",
      render: (v, row) => (
        <span className="ctr-mem">
          {bytesMB(v)}
          {toNumber(row[15]) !== null && <span className="dim"> / {formatBytes(toNumber(row[15])! * 1048576)}</span>}
        </span>
      ),
    },
    { key: "mem_percent", label: "Of limit", align: "right", render: (v) => <Meter value={v} /> },
    { key: "restarts", align: "right", render: (v) => (v == null ? dim : toNumber(v) ? <span className="host-warn">{formatCount(toNumber(v)!)}</span> : <span className="dim">0</span>) },
    {
      key: "started_at",
      label: "Up",
      align: "right",
      render: (v, row) =>
        row[4] === "running" && v ? (
          formatUptime((Date.now() - new Date(String(v)).getTime()) / 1000)
        ) : row[10] ? (
          <span className="dim" title={String(row[10])}>
            stopped {formatRelative(String(row[10]))}
          </span>
        ) : (
          dim
        ),
    },
    { key: "ports", render: (v) => (v ? <span className="mono ctr-ports">{String(v)}</span> : dim) },
    {
      key: "events",
      label: "Events",
      align: "right",
      render: (v, row) => {
        const n = toNumber(v) ?? 0;
        const w = toNumber(row[20]) ?? 0;
        return n === 0 ? <span className="dim">0</span> : <span className={w > 0 ? "host-warn" : ""}>{formatCount(n)}</span>;
      },
    },
  ];

  return (
    <>
      <TopBar
        title="Containers"
        section="System"
        actions={
          <>
            {hosts.length > 1 && (
              <Select label="Machine" icon={<Server size={14} />} value={host} onChange={setHost} options={[{ value: "", label: "All machines" }, ...hosts.map((h) => ({ value: h, label: h }))]} maxWidth={220} />
            )}
            <TimeRangePicker />
            <RefreshControl busy={list.loading} />
          </>
        }
      />
      <div className="content">
        {list.error && !list.data && <ErrorNotice title="Could not load containers" error={list.error} />}
        {list.data && list.data.rows.length === 0 && (
          <SetupCard icon={<Boxes size={20} />} title="No containers yet" text="Containers show up here from either source: CPU and memory against their limits, restarts, out-of-memory kills and health checks." topic="agent">
            <SetupOption title="On a container platform" text="Railway, Render, Kubernetes, Cloud Run, ECS. Nothing to install: the service's Visionary SDK reports its own container.">
              <SetupHelpButton topic="sdk">Add the SDK</SetupHelpButton>
            </SetupOption>
            <SetupOption title="On your own machines" text="The host agent reports every Docker or Podman container on the machine.">
              <AgentSteps />
            </SetupOption>
          </SetupCard>
        )}
        {list.data && list.data.rows.length > 0 && shown && (
          <div className="grid">
            <div className="span-3 host-tile">
              <StatTile label="Running" value={`${running} / ${rows.length}`} delta={null} deltaLabel="" upIs="neutral" loading={list.loading} footer={`${rows.length - running} not running`} />
            </div>
            <div className="span-3 host-tile">
              <StatTile
                label="Unhealthy"
                description="Containers whose health check is failing now."
                value={formatCount(unhealthy)}
                delta={null}
                deltaLabel=""
                upIs="bad"
                loading={list.loading}
                footer={nearLimit ? `${nearLimit} near the memory limit` : "None near the memory limit"}
              />
            </div>
            <div className="span-3 host-tile">
              <StatTile label="Restarts" description="Restarts by the restart policy in this range: a container that keeps crashing restarts again and again." value={formatCount(sumKind("restarted"))} delta={null} deltaLabel="" upIs="bad" loading={events.loading} footer={`${formatCount(sumKind("exited"))} exits`} />
            </div>
            <div className="span-3 host-tile">
              <StatTile label="Out-of-memory kills" description="Containers the kernel killed for going over their memory limit, in this range." value={formatCount(sumKind("oom_killed"))} delta={null} deltaLabel="" upIs="bad" loading={events.loading} footer={`${formatCount(sumKind("unhealthy"))} health check failures`} />
            </div>

            <section className="panel span-12" aria-busy={list.loading || undefined}>
              {list.loading && <div className="progress" aria-hidden />}
              <header className="panel-head ctr-head">
                <h3 className="panel-title">Containers</h3>
                <div className={`panel-actions${hasProjects ? " pinned" : ""}`}>
                  {hasProjects && (
                    <div className="segmented" role="group" aria-label="Layout">
                      <button type="button" className={grouped ? "" : "on"} aria-pressed={!grouped} onClick={() => setGrouped(false)}>
                        List
                      </button>
                      <button type="button" className={grouped ? "on" : ""} aria-pressed={grouped} onClick={() => setGrouped(true)}>
                        By project
                      </button>
                    </div>
                  )}
                  <label className="host-search">
                    <Search size={14} aria-hidden />
                    <input className="input" type="search" placeholder="Search containers" aria-label="Search containers" value={search} onChange={(e) => setSearch(e.target.value)} />
                  </label>
                </div>
              </header>
              {hasProjects && grouped ? (
                <ProjectGroups result={shown} columns={columns} rowKey={(r) => `${r[0]}/${r[1]}`} onRowClick={open} />
              ) : (
                <DataTable result={shown} columns={columns} rowKey={(r) => `${r[0]}/${r[1]}`} onRowClick={open} />
              )}
            </section>

            <Section
              title="Usage"
              text={`Each running container, from the agent's samples${sdkKeys.size ? " and the SDKs' (one series per service)" : ""}. CPU is a percent of the container's CPU limit, or of all the machine's CPUs when it has none.`}
            />
            <ContainerChart path="cpu" params={filter} title="CPU" description="Average CPU per container." viz={{ type: "timeseries", x: "t", y: ["value"], series: "series", unit: "percent" }} span="span-6" />
            <ContainerChart path="memory" params={filter} title="Memory" description="Memory in use per container, without page cache." viz={{ type: "timeseries", x: "t", y: ["value"], series: "series", unit: "bytes", stack: true }} span="span-6" />
            {!onlySDK && (
              <>
                <ContainerChart path="network" params={filter} title="Network" description="Bytes received plus sent per second, per container (agent only). Empty for containers on the host network." viz={{ type: "timeseries", x: "t", y: ["value"], series: "series", unit: "bytes_per_s" }} span="span-6" />
                <ContainerChart path="disk" params={filter} title="Disk" description="Bytes read plus written per second, per container (agent only)." viz={{ type: "timeseries", x: "t", y: ["value"], series: "series", unit: "bytes_per_s" }} span="span-6" />
              </>
            )}

            <Section title="Sizing" text="Whether each container's limits fit what it uses, and whose memory is on its way to the limit." />
            {sizing.error && !sizing.data && <ErrorNotice title="Could not compare limits" error={sizing.error} />}
            {sizing.data && <SizingTable rows={sizing.data.containers.filter((z) => !host || z.host === host)} href={(z) => containerHref(z.host, z.name, z.source)} />}

            <Section
              title="Events"
              text={onlySDK ? "Out-of-memory kills the SDKs counted in their containers. Restarts, exits and health checks need the host agent." : "Restarts, out-of-memory kills, exits and health check changes the agent saw between its reports, and the out-of-memory kills the SDKs counted."}
            />
            <Panel
              className="span-12"
              title="Container events"
              result={events.data}
              loading={events.loading}
              error={events.error}
              table={events.data && (events.data.rows.length === 0 ? <div className="panel-state">No container events in this range.</div> : <DataTable result={events.data} columns={eventColumns(true, sdkKeys)} maxHeight={420} onRowClick={(r) => setEvent(eventOf(events.data!, r))} />)}
            />
          </div>
        )}
      </div>
      {event && (
        <EventDrawer
          event={event}
          sdk={sdkKeys.has(`${event.host}/${event.container}`)}
          href={containerHref(String(event.host), String(event.container), sdkKeys.has(`${event.host}/${event.container}`) ? "sdk" : "agent")}
          onClose={() => setEvent(null)}
        />
      )}
    </>
  );
}

const eventOf = (r: Result, row: unknown[]) => Object.fromEntries(r.columns.map((c, i) => [c, row[i]]));

function ContainerChart({ path, params, title, description, viz, span, empty, marks }: { path: string; params: Record<string, string>; title: string; description: string; viz: Viz; span: string; empty?: string; marks?: DeployMarker[] }) {
  const tokens = useChartTokens();
  const q = useContainerData(`panels/${path}`, params);
  return (
    <Panel
      className={span}
      title={title}
      description={description}
      result={q.data}
      loading={q.loading}
      error={q.error}
      bodyHeight={220}
      note={vizNote(q.data, viz, tokens)}
      chart={q.data && <VizView result={q.data} viz={viz} height={220} title={title} empty={empty} marks={marks} />}
      table={q.data && <DataTable result={q.data} maxHeight={220} defaultUnit={viz.unit} />}
      dashboard={{ kind: "builtin", ref: `containers/panels/${path}`, viz, params, title: params.container ? `${params.container} · ${title}` : undefined }}
    />
  );
}

/** The facts of the container's head card. */
function containerFacts(c: Record<string, unknown>, cpuLimit: number | null, memLimit: number | null, sys?: Record<string, unknown>, layer?: Record<string, unknown>): Fact[] {
  const running = c.state === "running";
  const started = c.started_at ? new Date(String(c.started_at)) : null;
  const finished = c.finished_at ? new Date(String(c.finished_at)) : null;
  const restarts = toNumber(c.restarts) ?? 0;
  const exit = c.exit_code == null ? null : Number(c.exit_code);
  const oom = !!toNumber(c.oom_killed);
  const at = running ? started : finished;
  const up: Fact = {
    label: running ? "Up for" : "Stopped",
    value: at ? (running ? formatUptime((Date.now() - at.getTime()) / 1000) : formatRelative(at.toISOString())) : "—",
    sub: at ? `${running ? "since" : "at"} ${formatDateTime(at)}` : undefined,
    title: at ? formatFull(at) : undefined,
  };
  const limits: Fact[] = [
    { label: "CPU limit", value: cpuLimit ? `${cpuLimit} ${cpuLimit === 1 ? "core" : "cores"}` : "None" },
    { label: "Memory limit", value: memLimit ? formatBytes(memLimit * 1048576) : "None" },
  ];
  if (c.source === "sdk") {
    // The SDK sees its own process and cgroup, not the engine: no restarts, exits or ports.
    const ooms = toNumber(c.events) ?? 0;
    const n = (k: string) => toNumber(sys?.[k]);
    const [diskUsed, diskFree, fds, fdsMax, tcp] = [n("disk_now"), n("disk_free_gb"), n("fds_now"), n("fds_limit"), n("tcp_now")];
    return [
      { ...up, label: running ? "Process up for" : "Stopped reporting" },
      ...limits,
      { label: "Out-of-memory kills", value: formatCount(ooms), tone: ooms > 0 ? "bad" : undefined },
      { label: "Processes", value: toNumber(c.pids) === null ? "—" : formatCount(toNumber(c.pids)!), title: "Processes and threads in the container's cgroup" },
      {
        label: "Filesystem",
        value: diskUsed === null ? "—" : `${diskUsed.toFixed(0)}% used`,
        sub: diskFree === null ? undefined : `${formatBytes(diskFree * 1073741824)} free`,
        tone: diskUsed !== null && diskUsed >= 90 ? "bad" : diskUsed !== null && diskUsed >= 80 ? "warn" : undefined,
        title: "The filesystem the service writes to. In a container it usually sits on the machine's disk.",
      },
      {
        label: "Open files",
        value: fds === null ? "—" : formatCount(fds),
        sub: fdsMax ? `of ${formatCount(fdsMax)}` : undefined,
        tone: fds !== null && fdsMax ? (fds / fdsMax >= 0.9 ? "bad" : fds / fdsMax >= 0.75 ? "warn" : undefined) : undefined,
      },
      { label: "TCP connections", value: tcp === null ? "—" : formatCount(tcp) },
    ];
  }
  return [
    up,
    { label: "Restarts", value: formatCount(restarts), tone: restarts > 0 ? "warn" : undefined },
    {
      label: "Last exit",
      value: exit === null ? "—" : oom ? "Out of memory" : `Code ${exit}`,
      sub: exit !== null && oom ? `code ${exit}` : undefined,
      tone: oom ? "bad" : exit !== null && exit !== 0 && exit !== 143 ? "warn" : undefined,
    },
    ...limits,
    { label: "Processes", value: toNumber(c.pids) === null ? "—" : formatCount(toNumber(c.pids)!) },
    {
      label: "Writable layer",
      value: layer ? formatBytes(toNumber(layer.bytes) ?? 0) : "—",
      sub: layer ? `scanned ${formatRelative(String(layer.created_at))}` : undefined,
      title: "What the container wrote outside its volumes, from the agent's storage scan. Volumes are on the machine's System page.",
    },
    { label: "Ports", value: c.ports ? String(c.ports) : "None", mono: !!c.ports, title: c.ports ? String(c.ports) : undefined },
  ];
}

const SDK_CGROUP_ONLY = "Read from the container's cgroup by recent SDK versions. Update the SDK, or add the host agent where the platform allows it.";

function ContainerDetail({ host, name, sdk }: { host: string; name: string; sdk: boolean }) {
  const list = useContainers();
  const c = records(list.data).find((r) => r.host === host && r.name === name && (r.source === "sdk") === sdk);
  const params: Record<string, string> = sdk ? { host, container: name, source: "sdk" } : { host, container: name };
  const events = useContainerData("events", params);
  const sysStats = useInstanceStats(sdk ? host : null);
  const sys = records(sysStats.data)[0];
  const machine = useMachine(sdk ? "" : host);
  const layer = records(machine.data?.storage).find((r) => r.kind === "docker_container" && r.path === name);
  const cpuLimit = toNumber(c?.cpu_limit_cores);
  const memLimit = toNumber(c?.mem_limit_mb);
  const { resolved } = useApp();
  const marks = useMemo(() => eventMarks(records(events.data), resolved.from, resolved.to), [events.data, resolved]);
  const [event, setEvent] = useState<Record<string, unknown> | null>(null);
  const info = useContainerInfo(host, name, !sdk);
  const sizes = useSizing();
  const sizing = sizes.data?.containers.find((z) => z.host === host && z.name === name);

  return (
    <>
      <TopBar
        title={name}
        section="Containers"
        actions={
          <>
            <a className="btn ghost" href={`#/system?instance=${encodeURIComponent(host)}`}>
              <ExternalLink size={14} />
              {sdk ? "Instance in System" : "Machine in System"}
            </a>
            <a className="btn ghost" href={logsHref(sdk ? fieldTerm("instance", host) : fieldTerm("container", name))}>
              <LogsIcon size={14} />
              Logs
            </a>
            <TimeRangePicker />
            <RefreshControl busy={list.loading} />
          </>
        }
      />
      <div className="content">
        <a className="host-back" href="#/containers">
          <ArrowLeft size={14} />
          All containers
        </a>
        {list.data && !c && (
          <div className="notice">{sdk ? `Instance ${host} has not reported its container in the last hour. Its history is below.` : `This container is not in the latest report of ${host}. Its history is below.`}</div>
        )}
        <GrowthNotice sizing={sizing} />
        <div className="grid">
          {c && (
            <HeadCard
              icon={<Box size={20} />}
              title={name}
              subtitle={
                sdk ? (
                  <>
                    Reported by the service's SDK from its cgroup · instance <span className="mono">{host}</span>
                  </>
                ) : (
                  <>
                    <span className="mono">{String(c.image ?? "")}</span>
                    {c.project ? ` · Compose project ${String(c.project)}` : ""} · on {host}
                  </>
                )
              }
              badge={<StateBadge state={c.state} health={c.health} />}
              meta={`Reported ${formatRelative(String(c.last_seen))}`}
              facts={containerFacts(c, cpuLimit, memLimit, sys, layer)}
            />
          )}

          <Section title="CPU and memory" text={`CPU is a percent of the container's limit${cpuLimit ? ` (${cpuLimit} cores)` : ", or of all the machine's CPUs since it has none"}. Memory leaves out page cache, as docker stats does.`} />
          <ContainerChart path="cpu" marks={marks} params={params} title="CPU" description="Average and peak CPU per interval." viz={{ type: "timeseries", x: "t", y: ["avg_cpu", "peak_cpu"], unit: "percent" }} span="span-6" />
          <ContainerChart path="throttled" marks={marks} params={params} title="CPU throttling" description="Share of scheduling periods in which the container hit its CPU limit and had to wait." viz={{ type: "timeseries", x: "t", y: ["throttled"], unit: "percent" }} span="span-6" empty="No CPU limit, so nothing is throttled." />
          <ContainerChart path="memory" marks={marks} params={params} title="Memory" description="Memory in use against the limit (the machine's memory when there is none)." viz={{ type: "timeseries", x: "t", y: ["used", "limit_bytes"], unit: "bytes" }} span="span-6" />
          <ContainerChart path="memory_percent" marks={marks} params={params} title="Memory of limit" description="At 100% the kernel kills the container's process (out of memory)." viz={{ type: "timeseries", x: "t", y: ["avg_used", "peak_used"], unit: "percent" }} span="span-6" />

          {!sdk && (
            <ContainerChart
              path="memory_split"
              params={params}
              title="What the memory is"
              description="App memory is what the processes allocated. File cache is files the kernel keeps in memory for them and gives back when memory runs short."
              viz={{ type: "timeseries", x: "t", y: ["app_memory", "file_cache"], unit: "bytes", stack: true }}
              span="span-12"
              empty="Needs a newer host agent."
            />
          )}
          {sizing && <SizingCard sizing={sizing} />}

          {sdk ? (
            <>
              <Section
                title="I/O and processes"
                text={
                  <>
                    Network is read inside the container, so it is the container's own. Disk and processes come from its cgroup. The runtime and database pool are on the{" "}
                    <a href={`#/system?instance=${encodeURIComponent(host)}`}>System view of {host}</a>. State, health and restarts need the host agent.
                  </>
                }
              />
              <ContainerChart path="network" params={params} title="Network" description="Bytes received and sent per second." viz={{ type: "timeseries", x: "t", y: ["received", "sent"], unit: "bytes_per_s" }} span="span-4" />
              <ContainerChart path="disk" params={params} title="Disk" description="Bytes the container read and wrote per second, over all its devices." viz={{ type: "timeseries", x: "t", y: ["read_bytes", "written_bytes"], unit: "bytes_per_s" }} span="span-4" empty={SDK_CGROUP_ONLY} />
              <ContainerChart path="pids" params={params} title="Processes" description="Processes and threads in the container." viz={{ type: "timeseries", x: "t", y: ["pids"], unit: "count" }} span="span-4" empty={SDK_CGROUP_ONLY} />
            </>
          ) : (
            <>
              <Section title="I/O" text="Rates between two samples. Containers on the host network report no network of their own." />
              <ContainerChart path="network" params={params} title="Network" description="Bytes received and sent per second." viz={{ type: "timeseries", x: "t", y: ["received", "sent"], unit: "bytes_per_s" }} span="span-4" />
              <ContainerChart path="disk" params={params} title="Disk" description="Bytes read and written per second." viz={{ type: "timeseries", x: "t", y: ["read_bytes", "written_bytes"], unit: "bytes_per_s" }} span="span-4" />
              <ContainerChart path="pids" params={params} title="Processes" description="Processes and threads in the container." viz={{ type: "timeseries", x: "t", y: ["pids"], unit: "count" }} span="span-4" />
              <ContainerChart
                path="net_problems"
                params={params}
                title="Network errors and drops"
                description="Packets that failed or were dropped, both ways. A steady count points at a full queue, a bad link or a firewall."
                viz={{ type: "timeseries", x: "t", y: ["errors", "dropped"], unit: "count", stack: true }}
                span="span-12"
                empty="Needs a newer host agent."
              />
              {info.error && !info.data && <ErrorNotice title="Could not load the container's setup" error={info.error} />}
              {info.data && (
                <>
                  <ProcessTable info={info.data} />
                  <Section title="Setup and image" />
                  <SetupCards info={info.data} />
                  <ImageVulns image={info.data.image} />
                </>
              )}
            </>
          )}

          <Section title="Events" />
          <Panel
            className="span-12"
            title="Events"
            description="Restarts, out-of-memory kills, exits, redeploys and health check changes, newest first. Click one for the last log lines before it."
            result={events.data}
            loading={events.loading}
            error={events.error}
            table={events.data && (events.data.rows.length === 0 ? <div className="panel-state">No events for this container in this range.</div> : <DataTable result={events.data} columns={eventColumns(false)} maxHeight={420} onRowClick={(r) => setEvent(eventOf(events.data!, r))} />)}
          />
        </div>
      </div>
      {event && <EventDrawer event={event} sdk={sdk} onClose={() => setEvent(null)} />}
    </>
  );
}
