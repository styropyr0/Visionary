import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { MapPin, ScrollText } from "lucide-react";
import type { Meta, Viz } from "../lib/api";
import { formatCount, formatMs, formatPercent, toNumber } from "../lib/format";
import { asResult, locationsApi, rampColor, scaleOf, type CityStats, type CountryStats, type LocationStats, type LocationsView, type Metric } from "../lib/locations";
import { useConnected } from "../lib/meta";
import { securityApi } from "../lib/security";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { ConnectCard } from "../components/ConnectCard";
import { DataTable, type Column } from "../components/DataTable";
import { ErrorNotice, linkify } from "../components/ErrorNotice";
import { Drawer } from "../components/Modal";
import { Select } from "../components/Select";
import { SetupCard, SetupOption } from "../components/SetupCard";
import { StatTile } from "../components/StatTile";
import { RefreshControl, TimeRangePicker, TopBar } from "../components/Toolbar";
import { useChartTokens, VizView } from "../components/VizView";
import { WorldView } from "../components/WorldView";
import "./Locations.css";

const METRICS: { key: Metric; label: string }[] = [
  { key: "requests", label: "Volume" },
  { key: "avg_ms", label: "Avg latency" },
  { key: "p95_ms", label: "p95 latency" },
  { key: "error_rate", label: "Server errors" },
];

const REQUESTS: Viz = { type: "timeseries", x: "t", y: ["requests", "errors"], unit: "count" };
const LATENCY: Viz = { type: "timeseries", x: "t", y: ["avg_ms"], unit: "ms" };

const show = (metric: Metric, v: number | null) => (v === null ? "—" : metric === "requests" ? formatCount(v) : metric === "error_rate" ? formatPercent(v) : formatMs(v));

function linkedCountry(): string | null {
  const c = new URLSearchParams(window.location.hash.split("?")[1] ?? "").get("country");
  return c && /^[a-z]{2}$/i.test(c) ? c.toUpperCase() : null;
}

/** Where requests come from, on a globe or a map and by country and city */
export function Locations({ meta }: { meta: Meta | undefined }) {
  const connected = useConnected("requests");
  const { resolved, tick } = useApp();
  const [service, setService] = useState("");
  const [route, setRoute] = useState("");
  const [mode, setMode] = useState<"globe" | "map">("globe");
  const [metric, setMetric] = useState<Metric>("requests");
  const [open, setOpenState] = useState<string | null>(linkedCountry);
  const [again, setAgain] = useState(0);
  const filters = useMemo(() => ({ service, route }), [service, route]);
  const q = useQuery(`locations-${resolved.from.toISOString()}-${resolved.to.toISOString()}-${service}-${route}-${tick}-${again}`, (signal) =>
    locationsApi.all(resolved.from, resolved.to, filters, signal),
  );
  const view = q.data?.enabled ? q.data : undefined;

  const setOpen = useCallback((code: string | null) => {
    setOpenState(code);
    window.history.replaceState(null, "", code ? `#/locations?country=${code}` : "#/locations");
  }, []);
  useEffect(() => {
    const onHash = () => window.location.hash.startsWith("#/locations") && setOpenState(linkedCountry());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  const services = [...new Set([...(view?.services ?? []), ...(service ? [service] : [])])];

  return (
    <>
      <TopBar
        title="Locations"
        section="API"
        actions={
          <>
            <TimeRangePicker />
            <RefreshControl busy={q.loading} />
          </>
        }
      />
      <div className="content">
        {q.error && <ErrorNotice title="Could not load locations" error={q.error} style={{ marginBottom: 12 }} />}
        {!q.data && !q.error && <div className="panel-state">Loading…</div>}
        {q.data && !q.data.enabled && <DatabaseSetup canAdmin={q.data.can_admin} onReady={() => setAgain((n) => n + 1)} />}
        {view && !connected && (
          <ConnectCard title="Connect your API to see where its requests come from" text="Requests by country and city, with how fast and how reliable your API is for each, on a globe or a map." />
        )}
        {view && connected && (
          <>
            <div className="filter-row">
              <Select label="Service" align="left" value={service} onChange={setService} options={[{ value: "", label: "All services" }, ...services.map((s) => ({ value: s, label: s }))]} />
              <Select label="Route" align="left" value={route} onChange={setRoute} maxWidth={280} options={[{ value: "", label: "All routes" }, ...(meta?.routes ?? []).map((r) => ({ value: r, label: r }))]} />
            </div>
            {view.cut && (
              <p className="dim loc-note">
                Too many addresses to read them all: places cover the busiest, {formatPercent((100 * view.covered) / Math.max(1, view.total.requests))} of requests. A shorter range covers more.
              </p>
            )}
            <div className="grid">
              <Tiles view={view} loading={q.loading} />
              <WorldPanel view={view} metric={metric} setMetric={setMetric} mode={mode} setMode={setMode} open={open} setOpen={setOpen} loading={q.loading} />
              <section className="panel span-4">
                <header className="panel-head">
                  <h3 className="panel-title">Countries</h3>
                </header>
                <Countries view={view} metric={metric} open={open} setOpen={setOpen} />
              </section>
              <section className="panel span-12">
                <header className="panel-head">
                  <h3 className="panel-title">Cities</h3>
                </header>
                {view.cities.some((c) => c.city) ? (
                  <Cities cities={view.cities} onOpen={setOpen} />
                ) : (
                  <div className="panel-state">{view.countries.length ? "No cities known for these requests. A City database adds them where it has them." : "No located requests in this range."}</div>
                )}
              </section>
            </div>
          </>
        )}
      </div>
      {view && open && <CountryDrawer code={open} filters={filters} onClose={() => setOpen(null)} />}
    </>
  );
}

const change = (now: number | null, before: number | null) => (now !== null && before ? (now - before) / before : null);

function Tiles({ view, loading }: { view: LocationsView; loading: boolean }) {
  const { total, previous, unknown, countries } = view;
  const missing = unknown.none + unknown.private + unknown.unlisted;
  const reasons = (
    [
      [unknown.private, "private network"],
      [unknown.none, "no address"],
      [unknown.unlisted, "not in the database"],
    ] as const
  )
    .filter(([n]) => n > 0)
    .map(([n, what]) => `${formatCount(n)} ${what}`);
  const top = countries[0];
  const plain = { delta: null, deltaLabel: "", upIs: "neutral", loading } as const;
  const against = { deltaLabel: "vs previous", loading } as const;
  return (
    <>
      <StatTile label="Requests" value={formatCount(total.requests)} delta={change(total.requests, previous.requests)} upIs="neutral" {...against} />
      <StatTile label="Countries" value={formatCount(countries.length)} footer={top ? `${top.name} leads, ${formatPercent((100 * top.requests) / Math.max(1, view.located))}` : "None located"} {...plain} />
      <StatTile label="Avg latency" value={show("avg_ms", total.avg_ms)} delta={change(total.avg_ms, previous.avg_ms)} upIs="bad" {...against} />
      <StatTile label="p95 latency" value={show("p95_ms", total.p95_ms ?? null)} footer="95% were faster" {...plain} />
      <StatTile label="Server errors" value={show("error_rate", total.error_rate)} delta={change(total.error_rate, previous.error_rate)} upIs="bad" {...against} />
      <StatTile
        label="Unknown location"
        description="Requests with no address, a private one, or one the database doesn't list. Mostly private addresses usually means a proxy in front of the service isn't passing on X-Forwarded-For."
        value={view.covered ? formatPercent((100 * missing) / view.covered) : "—"}
        footer={reasons.join(", ") || "All located"}
        {...plain}
      />
    </>
  );
}

interface WorldPanelProps {
  view: LocationsView;
  metric: Metric;
  setMetric: (m: Metric) => void;
  mode: "globe" | "map";
  setMode: (m: "globe" | "map") => void;
  open: string | null;
  setOpen: (code: string) => void;
  loading: boolean;
}

function WorldPanel({ view, metric, setMetric, mode, setMode, open, setOpen, loading }: WorldPanelProps) {
  const tokens = useChartTokens();
  const byCode = useMemo(() => new Map(view.countries.map((c) => [c.code, c])), [view]);
  const scale = useMemo(() => scaleOf(view.countries.map((c) => c[metric] ?? NaN), metric), [view, metric]);
  const colorOf = useCallback(
    (code: string) => {
      const c = byCode.get(code);
      return c ? rampColor(tokens.seq, scale.at(c[metric] ?? 0)) : null;
    },
    [byCode, scale, metric, tokens],
  );

  return (
    <section className="panel span-8" aria-busy={loading || undefined}>
      {loading && <div className="progress" aria-hidden />}
      <header className="panel-head loc-head">
        <h3 className="panel-title">Where requests come from</h3>
        <div className="segmented" role="radiogroup" aria-label="Colour by">
          {METRICS.map((m) => (
            <button key={m.key} type="button" role="radio" aria-checked={metric === m.key} className={metric === m.key ? "on" : ""} onClick={() => setMetric(m.key)}>
              {m.label}
            </button>
          ))}
        </div>
        <div className="segmented" role="radiogroup" aria-label="View">
          {(["globe", "map"] as const).map((m) => (
            <button key={m} type="button" role="radio" aria-checked={mode === m} className={mode === m ? "on" : ""} onClick={() => setMode(m)}>
              {m === "globe" ? "Globe" : "Map"}
            </button>
          ))}
        </div>
      </header>
      <WorldView
        mode={mode}
        tokens={tokens}
        colorOf={colorOf}
        cities={view.cities}
        selected={open}
        onPick={setOpen}
        height={480}
        tip={(hit) => {
          const stats = hit.kind === "city" ? hit.city : byCode.get(hit.code);
          const name = hit.kind === "city" ? [hit.city.city, hit.city.country_name].filter(Boolean).join(", ") : (byCode.get(hit.code)?.name ?? hit.name);
          return (
            <>
              <strong>{name}</strong>
              {stats ? <Facts stats={stats} /> : <div className="dim">No requests</div>}
            </>
          );
        }}
      />
      <div className="loc-legend">
        {view.countries.length > 0 && (
          <span className="loc-key">
            {show(metric, scale.min)}
            <span className="loc-ramp" style={{ background: `linear-gradient(90deg, ${tokens.seq.join(", ")})` }} aria-hidden />
            {show(metric, scale.max)}
          </span>
        )}
        <span className="loc-key">
          <span className="loc-swatch none" aria-hidden />
          No requests
        </span>
        {view.cities.length > 0 && (
          <span className="loc-key">
            <span className="loc-swatch city" aria-hidden />
            City, sized by requests
          </span>
        )}
        <Attribution source={view.source} />
      </div>
    </section>
  );
}

/** Both free databases ask for a credit where their data is shown */
function Attribution({ source }: { source: string }) {
  const [href, text] = /^dbip/i.test(source)
    ? ["https://db-ip.com", "IP Geolocation by DB-IP"]
    : /^geolite/i.test(source)
      ? ["https://www.maxmind.com", "Includes GeoLite2 data created by MaxMind"]
      : [];
  return href ? (
    <a className="loc-source" href={href} target="_blank" rel="noreferrer">
      {text}
    </a>
  ) : null;
}

function Facts({ stats }: { stats: LocationStats }) {
  return (
    <dl>
      <dt>Requests</dt>
      <dd>{formatCount(stats.requests, false)}</dd>
      <dt>Avg latency</dt>
      <dd>{show("avg_ms", stats.avg_ms)}</dd>
      <dt>p95 latency</dt>
      <dd>{show("p95_ms", stats.p95_ms)}</dd>
      <dt>Server errors</dt>
      <dd>{formatPercent(stats.error_rate)}</dd>
    </dl>
  );
}

const ms = (v: unknown) => {
  const n = toNumber(v);
  return n === null ? <span className="dim">—</span> : formatMs(n);
};
const rate = (v: unknown) => {
  const n = toNumber(v) ?? 0;
  return <span className={n >= 5 ? "flag bad" : n > 0 ? "flag warn" : "dim"}>{formatPercent(n)}</span>;
};
const count = (v: unknown) => formatCount(toNumber(v) ?? 0);

const VOLUME: Column = { key: "requests", align: "right", render: count, width: 84 };
const AVG: Column = { key: "avg_ms", label: "Avg", align: "right", render: ms, width: 68 };
const P95: Column = { key: "p95_ms", label: "p95", align: "right", render: ms, width: 68 };
const ERRORS: Column = { key: "error_rate", label: "Errors", align: "right", render: rate, width: 72 };
const ADDRESSES: Column = { key: "ips", label: "Addresses", align: "right", render: count, width: 90 };
const STATS = [VOLUME, AVG, P95, ERRORS];

function Countries({ view, metric, open, setOpen }: { view: LocationsView; metric: Metric; open: string | null; setOpen: (c: string) => void }) {
  const { seq } = useChartTokens();
  const result = useMemo(() => asResult<CountryStats>(view.countries, ["name", "requests", "avg_ms", "p95_ms", "error_rate", "code"]), [view]);
  const colors = useMemo(() => {
    const scale = scaleOf(view.countries.map((c) => c[metric] ?? NaN), metric);
    return new Map(view.countries.map((c) => [c.code, rampColor(seq, scale.at(c[metric] ?? 0))]));
  }, [view, metric, seq]);
  if (view.countries.length === 0) return <div className="panel-state">No located requests in this range.</div>;
  return (
    <DataTable
      result={result}
      maxHeight={540}
      rowKey={(r) => r[5]}
      selectedKey={open ?? undefined}
      onRowClick={(r) => setOpen(String(r[5]))}
      columns={[
        {
          key: "name",
          label: "Country",
          render: (v, r) => (
            <span className="loc-name">
              <span className="loc-swatch" style={{ background: colors.get(String(r[5])) }} aria-hidden />
              {String(v)}
            </span>
          ),
        },
        VOLUME,
        metric === "p95_ms" ? P95 : AVG,
        ERRORS,
      ]}
    />
  );
}

function Cities({ cities, onOpen }: { cities: CityStats[]; onOpen?: (code: string) => void }) {
  const result = useMemo(
    () =>
      asResult<CityStats>(
        cities.filter((c) => c.city),
        ["city", "country_name", "ips", "requests", "avg_ms", "p95_ms", "error_rate", "country"],
      ),
    [cities],
  );
  return (
    <DataTable
      result={result}
      maxHeight={420}
      onRowClick={onOpen && ((r) => onOpen(String(r[7])))}
      rowKey={(r) => `${r[7]}/${r[0]}`}
      columns={[{ key: "city" }, ...(onOpen ? [{ key: "country_name", label: "Country" }] : []), ADDRESSES, ...STATS]}
    />
  );
}

function CountryDrawer({ code, filters, onClose }: { code: string; filters: Record<string, string>; onClose: () => void }) {
  const { resolved, tick } = useApp();
  const q = useQuery(`location-${code}-${resolved.from.toISOString()}-${resolved.to.toISOString()}-${JSON.stringify(filters)}-${tick}`, (signal) =>
    locationsApi.country(code, resolved.from, resolved.to, filters, signal),
  );
  const d = q.data?.code === code ? q.data : undefined;
  return (
    <Drawer
      onClose={onClose}
      className="wide loc-drawer"
      title={
        <span style={{ display: "inline-flex", gap: 10, alignItems: "center" }}>
          <MapPin size={16} />
          {d?.name ?? code}
        </span>
      }
    >
      {q.error && <div className="panel-state error">{linkify(q.error.message)}</div>}
      {!d && !q.error && <div className="panel-state">Loading…</div>}
      {d && d.total.requests === 0 && <div className="panel-state">No requests came from here in this range.</div>}
      {d && d.total.requests > 0 && (
        <>
          <div className="loc-facts">
            {[
              ["Requests", formatCount(d.total.requests)],
              ["Avg latency", show("avg_ms", d.total.avg_ms)],
              ["p95 latency", show("p95_ms", d.total.p95_ms)],
              ["Server errors", formatPercent(d.total.error_rate)],
              ["Addresses", formatCount(d.ips)],
            ].map(([k, v]) => (
              <div key={k}>
                <span>{k}</span>
                <strong>{v}</strong>
              </div>
            ))}
          </div>
          <div className="loc-statuses">
            {Object.entries(d.statuses)
              .sort()
              .map(([k, n]) => (
                <span key={k} className={`status s${k[0]}`}>
                  <span className="dot" aria-hidden />
                  {k} {formatCount(n)}
                </span>
              ))}
          </div>
          {d.ips_covered < d.ips && (
            <p className="dim">
              Charts, routes and status codes cover the busiest {formatCount(d.ips_covered, false)} of {formatCount(d.ips, false)} addresses.
            </p>
          )}
          <div className="section-label">Requests and server errors</div>
          <VizView result={d.series} viz={REQUESTS} height={180} title={`Requests from ${d.name}`} />
          <div className="section-label">Average latency</div>
          <VizView result={d.series} viz={LATENCY} height={160} title={`Average latency for ${d.name}`} />
          {d.cities.some((c) => c.city) && (
            <>
              <div className="section-label">Cities</div>
              <Cities cities={d.cities} />
            </>
          )}
          <div className="section-label">Routes</div>
          <DataTable
            result={d.routes}
            maxHeight={300}
            columns={[
              { key: "method", render: (v) => <span className="method">{String(v)}</span>, width: 70 },
              { key: "route", render: (v) => <span className="mono">{String(v)}</span> },
              VOLUME,
              AVG,
              ERRORS,
            ]}
          />
          {d.networks.length > 0 && (
            <>
              <div className="section-label">Networks</div>
              <DataTable result={asResult(d.networks, ["network", "ips", "requests", "avg_ms", "p95_ms", "error_rate"])} maxHeight={300} columns={[{ key: "network" }, ADDRESSES, ...STATS]} />
            </>
          )}
          <div className="section-label">Busiest addresses</div>
          <DataTable
            result={asResult(d.addresses, ["ip", "city", "requests", "avg_ms", "p95_ms", "error_rate"])}
            maxHeight={360}
            columns={[
              {
                key: "ip",
                label: "IP address",
                render: (v) => (
                  <a className="mono loc-name" href={`#/logs?ip=${encodeURIComponent(String(v))}`} title="Open its requests">
                    <ScrollText size={13} />
                    {String(v)}
                  </a>
                ),
              },
              { key: "city" },
              ...STATS,
            ]}
          />
        </>
      )}
    </Drawer>
  );
}

/** Shown instead of the page until a location database opens */
export function DatabaseSetup({
  canAdmin,
  onReady,
  title = "Get a location database to see where requests come from",
  text = "Visionary looks each address up in a GeoLite2 or DB-IP file on your own server, so addresses are never sent anywhere. Requests already stored get a place too.",
}: {
  canAdmin: boolean;
  onReady: () => void;
  title?: string;
  text?: string;
}) {
  const [value, setValue] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [n, setN] = useState(0);
  const q = useQuery(`locations-db-${n}`, (signal) => securityApi.intel(false, signal));
  const db = q.data?.city;
  const problem = db?.downloading ? undefined : db?.fetch_error || db?.error;
  const waiting = !!db?.path && !db.open && !problem;
  const opened = !!db?.open;

  useEffect(() => {
    if (opened) onReady();
  }, [opened]);
  useEffect(() => {
    if (!waiting) return;
    const id = window.setTimeout(() => setN((x) => x + 1), 2000);
    return () => window.clearTimeout(id);
  }, [waiting, n, q.data]);

  const save = async (set: () => Promise<unknown>) => {
    setSaving(true);
    setError("");
    try {
      await set();
      setN((x) => x + 1);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setSaving(false);
    }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    void save(() => locationsApi.setDatabase(value.trim()));
  };
  const download = () =>
    save(async () => {
      await locationsApi.useDefaultDatabase();
      await securityApi.intel(true);
    });

  if (waiting)
    return (
      <SetupCard
        icon={<MapPin size={20} />}
        title={db?.downloading ? "Downloading the location database" : "Getting the location database ready"}
        text="This takes a minute or so the first time, and the page opens by itself when it's done. Addresses are looked up on your own server and never sent anywhere."
        topic="locationdb"
      >
        {null}
      </SetupCard>
    );

  return (
    <SetupCard
      icon={<MapPin size={20} />}
      title={title}
      text={text}
      topic="locationdb"
    >
      <SetupOption
        title="Let Visionary download it"
        text={
          canAdmin
            ? "GeoLite2 City, about 50 MB from GitHub, refreshed every day."
            : "Only an admin can set this. Ask one to open this page, or Settings → Server → Threat intelligence → Location database."
        }
      >
        {canAdmin && (
          <div className="loc-links">
            <button type="button" className="btn primary" disabled={saving} onClick={() => void download()}>
              Download GeoLite2 City
            </button>
          </div>
        )}
        {error && <div className="loc-set-state flag bad">{error}</div>}
        {!error && problem && <div className="loc-set-state flag bad">The database set now can't be used: {problem}</div>}
      </SetupOption>
      {canAdmin && (
        <SetupOption
          title="Or use your own file"
          text={
            <>
              A GeoLite2 City or <a href="https://db-ip.com/db/download/ip-to-city-lite" target="_blank" rel="noreferrer">DB-IP City Lite</a> file: a path on the server Visionary runs on, or a link to download it from. Compressed .gz and .tar.gz downloads work too.
            </>
          }
        >
          <form className="loc-set" onSubmit={submit}>
            <input className="input mono" value={value} onChange={(e) => setValue(e.target.value)} placeholder="/data/GeoLite2-City.mmdb" aria-label="Path or URL of the location database" spellCheck={false} />
            <button type="submit" className="btn" disabled={saving || !value.trim()}>
              {saving ? "Saving…" : "Use it"}
            </button>
          </form>
        </SetupOption>
      )}
    </SetupCard>
  );
}
