import { useMemo } from "react";
import { Inbox, Server } from "lucide-react";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatBytes, formatCount, toNumber } from "../lib/format";
import { formatRelative } from "../lib/time";
import { BROKER_KINDS, jobsApi, type Broker } from "../lib/jobs";
import { RefreshControl, TopBar } from "../components/Toolbar";
import { DataTable, type Column } from "../components/DataTable";
import { ErrorNotice } from "../components/ErrorNotice";
import { AgentSteps, SetupCard, SetupCommand, SetupOption } from "../components/SetupCard";
import { localResult } from "./Security.triage";
import "./Jobs.css";

function brokerState(b: Broker): { tone: string; text: string } {
  if (b.stale) return { tone: "stale", text: "Not reporting" };
  if (!b.up) return { tone: "down", text: "Unreachable" };
  if (b.alarms.length) return { tone: "degraded", text: `Alarm: ${b.alarms.join(", ")}` };
  return { tone: "up", text: "Up" };
}

function num(v: unknown): number | null {
  return toNumber(v) ?? null;
}

function countCell(v: unknown) {
  const n = num(v);
  return n === null ? <span className="dim">—</span> : formatCount(n, false);
}

function rateCell(v: unknown) {
  const n = num(v);
  return n === null ? <span className="dim">—</span> : `${n < 10 ? n.toFixed(1) : Math.round(n)}/s`;
}

function ageCell(v: unknown) {
  const s = num(v);
  if (s === null) return <span className="dim">—</span>;
  if (s < 60) return `${Math.round(s)} s`;
  if (s < 3600) return `${Math.round(s / 60)} min`;
  return `${(s / 3600).toFixed(1)} h`;
}

export function Queues() {
  const { tick } = useApp();
  const q = useQuery(`queues#${tick}`, (signal) => jobsApi.queues(signal));
  const d = q.data;
  const brokers = d?.brokers ?? [];
  const result = useMemo(() => {
    const cols = d?.queue_columns ?? [];
    const at = (row: unknown[], c: string) => row[cols.indexOf(c)];
    return localResult(
      ["queue", "ready", "unacked", "consumers", "publish_rate", "deliver_rate", "oldest_age_s", "flags"],
      (d?.queues ?? []).map((r) => [r, at(r, "ready") ?? at(r, "lag"), at(r, "unacked"), at(r, "consumers"), at(r, "publish_rate"), at(r, "deliver_rate"), at(r, "oldest_age_s"), r]),
    );
  }, [d]);
  const cols = d?.queue_columns ?? [];
  const field = (row: unknown, c: string) => (row as unknown[])[cols.indexOf(c)];
  const columns: Column[] = [
    {
      key: "queue",
      label: "Queue",
      render: (v) => (
        <span>
          <span className="mono">{String(field(v, "queue"))}</span>
          <span className="dim">
            {" "}
            · {String(field(v, "broker"))}
            {field(v, "vhost") && field(v, "vhost") !== "/" ? ` · ${String(field(v, "vhost"))}` : ""}
          </span>
        </span>
      ),
    },
    { key: "ready", label: "Waiting", align: "right", width: 100, render: countCell },
    { key: "unacked", label: "In progress", align: "right", width: 100, render: countCell },
    { key: "consumers", align: "right", width: 100, render: countCell },
    { key: "publish_rate", label: "In", align: "right", width: 80, render: rateCell },
    { key: "deliver_rate", label: "Out", align: "right", width: 80, render: rateCell },
    { key: "oldest_age_s", label: "Oldest", align: "right", width: 90, render: ageCell },
    {
      key: "flags",
      label: "",
      width: 200,
      render: (v) => {
        const waiting = num(field(v, "ready")) ?? num(field(v, "lag")) ?? 0;
        const flags: string[] = [];
        if (num(field(v, "consumers")) === 0 && waiting > 0) flags.push("no consumers");
        const dead = num(field(v, "dead")) ?? 0;
        if (dead > 0) flags.push(`${formatCount(dead, false)} dead`);
        return flags.length ? <span className="flag bad">{flags.join(" · ")}</span> : null;
      },
    },
  ];
  const empty = d && brokers.length === 0;
  return (
    <>
      <TopBar title="Queues" section="Background" actions={<RefreshControl busy={q.loading} />} />
      <div className="content">
        {q.error && <ErrorNotice title="Could not load queues" error={q.error} />}
        {empty ? (
          <QueuesSetupCard />
        ) : (
          <div className="grid">
            <div className="queue-brokers span-12">
              {brokers.map((b) => {
                const st = brokerState(b);
                return (
                  <section key={`${b.host}/${b.name}`} className="panel queue-broker">
                    <div className="queue-broker-head">
                      <Server size={16} />
                      <div>
                        <div className="queue-broker-name">{b.name}</div>
                        <div className="dim">
                          {BROKER_KINDS[b.kind] ?? b.kind}
                          {b.version ? ` ${b.version}` : ""} · read from {b.host}
                        </div>
                      </div>
                      <span className={`job-status ${st.tone}`}>{st.text}</span>
                    </div>
                    <dl>
                      {b.connections != null && (
                        <>
                          <dt>Connections</dt>
                          <dd>{formatCount(b.connections, false)}</dd>
                        </>
                      )}
                      {b.channels != null && (
                        <>
                          <dt>Channels</dt>
                          <dd>{formatCount(b.channels, false)}</dd>
                        </>
                      )}
                      {b.memory_bytes != null && (
                        <>
                          <dt>Memory</dt>
                          <dd>{formatBytes(b.memory_bytes)}</dd>
                        </>
                      )}
                      <dt>Last read</dt>
                      <dd>{b.sampled_at ? formatRelative(b.sampled_at) : "never"}</dd>
                    </dl>
                    {b.notes.length > 0 && (
                      <ul className="queue-broker-notes">
                        {b.notes.map((n) => (
                          <li key={n}>{n}</li>
                        ))}
                      </ul>
                    )}
                  </section>
                );
              })}
            </div>
            <section className="panel span-12">
              <header className="panel-head">
                <h3 className="panel-title">Queues</h3>
              </header>
              <div className="panel-body">
                {result.rows.length === 0 ? (
                  <div className="panel-state">No queues read in the last 10 minutes.</div>
                ) : (
                  <DataTable result={result} columns={columns} sortable={false} maxHeight={640} rowKey={(r) => `${String(field(r[0], "host"))}/${String(field(r[0], "broker"))}/${String(field(r[0], "queue"))}`} />
                )}
              </div>
            </section>
          </div>
        )}
      </div>
    </>
  );
}

function QueuesSetupCard() {
  return (
    <SetupCard
      icon={<Inbox size={20} />}
      title="Watch your message brokers"
      text="Each queue's depth, consumers and rates in and out, how old the oldest message is, and the broker's health: RabbitMQ, Redis-backed queues (Sidekiq, BullMQ, Celery, RQ) and Kafka consumer lag."
      topic="queues"
    >
      <SetupOption title="1. Install the host agent" text="On any machine that can reach the broker.">
        <AgentSteps />
      </SetupOption>
      <SetupOption title="2. Tell it which brokers to read" text="With a read-only monitoring user. name= labels one.">
        <SetupCommand code={`VISIONARY_AGENT_QUEUES="rabbitmq://monitor:<password>@mq:15672?name=orders redis://redis:6379?name=jobs"`} />
      </SetupOption>
    </SetupCard>
  );
}
