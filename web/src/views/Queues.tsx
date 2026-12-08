import { useMemo, useState } from "react";
import { Layers, Search, TriangleAlert } from "lucide-react";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatBytes, formatCount } from "../lib/format";
import { formatRelative } from "../lib/time";
import { BROKER_KINDS, jobsApi, type Broker, type QueueRow } from "../lib/jobs";
import { RefreshControl, TimeRangePicker, TopBar } from "../components/Toolbar";
import { StatTile } from "../components/StatTile";
import { DataTable, type Column } from "../components/DataTable";
import { Select } from "../components/Select";
import { ErrorNotice } from "../components/ErrorNotice";
import { AgentSteps, SetupCard, SetupCommand, SetupOption } from "../components/SetupCard";
import { localResult } from "./Security.triage";
import { BrokerIcon, DepthSpark, FlagPills, age, brokerState, count, growth, rate } from "./Queues.parts";
import { BrokerDrawer, QueueDrawer } from "./Queues.drawer";
import "./Jobs.css";

function rateValue(v: number | null | undefined): string {
  if (v === null || v === undefined) return "—";
  return `${v < 10 ? v.toFixed(1) : formatCount(Math.round(v))}/s`;
}

export function Queues() {
  const { resolved, tick } = useApp();
  const q = useQuery(`queues?${resolved.from.toISOString()}|${resolved.to.toISOString()}#${tick}`, (signal) => jobsApi.queues(resolved.from, resolved.to, signal));
  const [search, setSearch] = useState("");
  const [broker, setBroker] = useState("");
  const [attention, setAttention] = useState(false);
  const [openQueue, setOpenQueue] = useState<QueueRow | null>(null);
  const [openBroker, setOpenBroker] = useState<Broker | null>(null);
  const d = q.data;
  const t = d?.totals;
  const brokers = d?.brokers ?? [];
  const shown = useMemo(() => {
    const s = search.trim().toLowerCase();
    return (d?.queues ?? []).filter(
      (r) => (!broker || `${r.host}/${r.broker}` === broker) && (!attention || r.flags.length > 0) && (!s || r.name.toLowerCase().includes(s) || r.broker.toLowerCase().includes(s)),
    );
  }, [d, search, broker, attention]);
  const result = useMemo(() => localResult(["queue", "waiting", "growth", "unacked", "consumers", "rates", "oldest", "drain"], shown.map((r) => [r, r, r, r.unacked, r.consumers, r, r.oldest_age_s, r])), [shown]);
  const columns: Column[] = [
    {
      key: "queue",
      label: "Queue",
      render: (v) => {
        const r = v as QueueRow;
        return (
          <div className="queue-name-cell">
            <BrokerIcon kind={r.kind} size={14} />
            <div>
              <div className="mono queue-name">{r.name}</div>
              <div className="dim queue-sub">
                <span>
                  {r.broker}
                  {r.vhost && r.vhost !== "/" ? ` · ${r.vhost}` : ""}
                </span>
                <FlagPills flags={r.flags} />
              </div>
            </div>
          </div>
        );
      },
    },
    {
      key: "waiting",
      label: "Waiting",
      width: 210,
      render: (v) => {
        const r = v as QueueRow;
        return (
          <div className="queue-depth-cell">
            <DepthSpark points={r.spark} tone={r.flags.length ? "bad" : ""} width={96} height={24} />
            <span className="num">{formatCount(r.waiting, false)}</span>
          </div>
        );
      },
    },
    { key: "growth", label: "Trend", align: "right", width: 100, render: (v) => growth((v as QueueRow).growth_per_min) },
    { key: "unacked", label: "In progress", align: "right", width: 100, render: (v) => count(v as number | null) },
    { key: "consumers", align: "right", width: 95, render: (v) => count(v as number | null) },
    {
      key: "rates",
      label: "In / out",
      align: "right",
      width: 130,
      render: (v) => {
        const r = v as QueueRow;
        return (
          <span>
            {rate(r.publish_rate)} <span className="dim">/</span> {rate(r.deliver_rate)}
          </span>
        );
      },
    },
    { key: "oldest", label: "Oldest", align: "right", width: 85, render: (v) => <span className={(v as number) >= 300 ? "flag warn" : ""}>{age(v as number | null)}</span> },
    {
      key: "drain",
      label: "Empties in",
      align: "right",
      width: 100,
      render: (v) => {
        const r = v as QueueRow;
        if (r.waiting === 0) return <span className="dim">empty</span>;
        return r.drain_s === null ? <span className="dim">not draining</span> : age(r.drain_s);
      },
    },
  ];
  const empty = d && brokers.length === 0;
  return (
    <>
      <TopBar
        title="Queues"
        section="Background"
        actions={
          <>
            <TimeRangePicker />
            <RefreshControl busy={q.loading} />
          </>
        }
      />
      <div className="content">
        {q.error && <ErrorNotice title="Could not load queues" error={q.error} />}
        {empty ? (
          <QueuesSetupCard />
        ) : (
          <div className="grid">
            <StatTile label="Waiting" value={t ? formatCount(t.waiting) : "—"} description="Messages not yet delivered, across every queue; Kafka groups count their lag." delta={null} deltaLabel="" upIs="bad" loading={q.loading} footer={t ? `in ${t.queues} queues` : undefined} />
            <StatTile label="In progress" value={t ? formatCount(t.in_progress) : "—"} description="Delivered to a consumer and not yet acknowledged." delta={null} deltaLabel="" upIs="neutral" loading={q.loading} footer="being worked on" />
            <StatTile label="Consumers" value={t ? formatCount(t.consumers) : "—"} delta={null} deltaLabel="" upIs="neutral" loading={q.loading} footer="connected now" />
            <StatTile label="In" value={rateValue(t?.publish_rate)} description="Messages published per second, all queues." delta={null} deltaLabel="" upIs="neutral" loading={q.loading} footer="published" />
            <StatTile label="Out" value={rateValue(t?.deliver_rate)} description="Messages delivered to consumers per second, all queues." delta={null} deltaLabel="" upIs="neutral" loading={q.loading} footer="delivered" />
            <StatTile
              label="Need attention"
              value={t ? formatCount(t.attention) : "—"}
              description="Queues with messages and no consumers, growing fast, holding old or dead messages, or lagging."
              delta={null}
              deltaLabel=""
              upIs="bad"
              loading={q.loading}
              footer="queues flagged"
            />
            <div className="queue-brokers span-12">
              {brokers.map((b) => (
                <BrokerCard key={`${b.host}/${b.name}`} b={b} onOpen={() => setOpenBroker(b)} />
              ))}
            </div>
            <section className="panel span-12">
              <header className="panel-head queue-table-head">
                <h3 className="panel-title">Queues</h3>
                <div className="queue-filters">
                  <label className="queue-search">
                    <Search size={14} />
                    <input className="input" placeholder="Find a queue" value={search} onChange={(e) => setSearch(e.target.value)} />
                  </label>
                  {brokers.length > 1 && (
                    <Select
                      label="Broker"
                      value={broker}
                      maxWidth={200}
                      options={[{ value: "", label: "All brokers" }, ...brokers.map((b) => ({ value: `${b.host}/${b.name}`, label: b.name }))]}
                      onChange={setBroker}
                    />
                  )}
                  <button type="button" className={`btn sm ${attention ? "on" : ""}`} aria-pressed={attention} onClick={() => setAttention(!attention)}>
                    <TriangleAlert size={13} />
                    Needs attention{t?.attention ? ` (${t.attention})` : ""}
                  </button>
                </div>
              </header>
              <div className="panel-body">
                {shown.length === 0 ? (
                  <div className="panel-state">{d?.queues.length ? "No queue matches." : "No queues read in the last 10 minutes."}</div>
                ) : (
                  <DataTable
                    result={result}
                    columns={columns}
                    sortable={false}
                    maxHeight={720}
                    rowKey={(r) => `${(r[0] as QueueRow).host}/${(r[0] as QueueRow).broker}/${(r[0] as QueueRow).name}`}
                    onRowClick={(r) => setOpenQueue(r[0] as QueueRow)}
                  />
                )}
              </div>
            </section>
          </div>
        )}
      </div>
      {openQueue && <QueueDrawer key={`${openQueue.host}/${openQueue.broker}/${openQueue.name}`} queue={openQueue} onClose={() => setOpenQueue(null)} />}
      {openBroker && (
        <BrokerDrawer
          key={`${openBroker.host}/${openBroker.name}`}
          broker={openBroker}
          queues={(d?.queues ?? []).filter((r) => r.host === openBroker.host && r.broker === openBroker.name)}
          onQueue={(r) => {
            setOpenBroker(null);
            setOpenQueue(r);
          }}
          onClose={() => setOpenBroker(null)}
        />
      )}
    </>
  );
}

function BrokerCard({ b, onOpen }: { b: Broker; onOpen: () => void }) {
  const st = brokerState(b);
  return (
    <button type="button" className={`panel queue-broker ${st.tone}`} onClick={onOpen}>
      <div className="queue-broker-head">
        <BrokerIcon kind={b.kind} size={18} />
        <div className="queue-broker-title">
          <div className="queue-broker-name">{b.name}</div>
          <div className="dim">
            {BROKER_KINDS[b.kind] ?? b.kind}
            {b.version ? ` ${b.version}` : ""} · {b.host}
          </div>
        </div>
        <span className={`job-status ${st.tone}`}>{st.text}</span>
      </div>
      <div className="queue-broker-trend">
        <div>
          <div className="queue-broker-big">{formatCount(b.waiting)}</div>
          <div className="dim">waiting in {b.queues} {b.queues === 1 ? "queue" : "queues"}</div>
        </div>
        <DepthSpark points={b.spark} width={150} height={36} tone={st.tone === "up" ? "" : "bad"} />
      </div>
      <dl className="queue-broker-stats">
        <div>
          <dt>In / out</dt>
          <dd>
            {rateValue(b.publish_rate)} / {rateValue(b.deliver_rate)}
          </dd>
        </div>
        <div>
          <dt>Connections</dt>
          <dd>{b.connections != null ? formatCount(b.connections, false) : "—"}</dd>
        </div>
        <div>
          <dt>Memory</dt>
          <dd>{b.memory_bytes != null ? formatBytes(b.memory_bytes) : "—"}</dd>
        </div>
      </dl>
      {b.notes.length > 0 && (
        <ul className="queue-broker-notes">
          {b.notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      )}
      <div className="queue-broker-foot dim">Read {b.sampled_at ? formatRelative(b.sampled_at) : "never"}</div>
    </button>
  );
}

function QueuesSetupCard() {
  return (
    <SetupCard
      icon={<Layers size={20} />}
      title="Watch your message brokers"
      text="Each queue's depth, consumers and rates in and out, how old the oldest message is, and the broker's health: RabbitMQ, Redis-backed queues (Sidekiq, BullMQ, Celery, RQ) and Kafka consumer lag."
      topic="queues"
    >
      <SetupOption title="1. Install the host agent" text="On any machine that can reach the broker.">
        <AgentSteps />
      </SetupOption>
      <SetupOption title="2. Tell it which brokers to read" text="With a read-only monitoring user. name= labels one.">
        <SetupCommand code={`VISIONARY_AGENT_QUEUES="rabbitmq://monitor:<password>@mq:15672?name=orders redis://redis:6379?name=jobs kafka://kafka:9092?name=events"`} />
      </SetupOption>
    </SetupCard>
  );
}
