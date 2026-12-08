import { useMemo } from "react";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatBytes, formatCount } from "../lib/format";
import { formatRelative } from "../lib/time";
import { formatDuration } from "../lib/ci";
import { BROKER_KINDS, jobsApi, type Broker, type JobRow, type QueueRow } from "../lib/jobs";
import { Drawer } from "../components/Modal";
import { Panel } from "../components/Panel";
import { VizView } from "../components/VizView";
import { DataTable, type Column } from "../components/DataTable";
import { ErrorNotice } from "../components/ErrorNotice";
import { localResult } from "./Security.triage";
import { BrokerIcon, DepthSpark, FlagPills, age, brokerState, count, growth, rate } from "./Queues.parts";
import { JobStatus } from "./Jobs";

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="queue-fact">
      <div className="dim">{label}</div>
      <div className="queue-fact-value">{children}</div>
    </div>
  );
}

const FLAG_HELP: Record<string, string> = {
  no_consumers: "Messages are waiting and nothing consumes this queue: a worker is down or subscribed to the wrong queue.",
  growing: "More arrives than leaves: add consumers, or find why they are slow on Jobs.",
  old: "The oldest message has waited over 5 minutes.",
  dead: "Messages that could not be processed sit in the dead-letter set; retry or drop them once the cause is fixed.",
  lag: "The consumer group is far behind the end of the topic.",
};

/** One queue over the range: depth, rates, consumers, oldest message and the jobs it feeds. */
export function QueueDrawer({ queue, onClose }: { queue: QueueRow; onClose: () => void }) {
  const { resolved, tick } = useApp();
  const q = useQuery(`queue-hist?${queue.host}|${queue.broker}|${queue.name}|${resolved.from.toISOString()}|${resolved.to.toISOString()}#${tick}`, (signal) =>
    jobsApi.queueHistory(queue, resolved.from, resolved.to, signal),
  );
  const d = q.data;
  const jobs = useMemo(() => localResult(["job", "runs", "failure_rate", "p95_ms", "last"], (d?.jobs ?? []).map((j) => [j, j.runs, j.failure_rate, j.p95_ms, j])), [d]);
  const jobColumns: Column[] = [
    { key: "job", label: "Job", render: (v) => <span className="mono">{(v as JobRow).name}</span> },
    { key: "runs", align: "right", unit: "count", width: 80 },
    { key: "failure_rate", label: "Failed", align: "right", width: 90, render: (v) => (v ? <span className="flag bad">{String(v)}%</span> : <span className="dim">0</span>) },
    { key: "p95_ms", label: "p95", align: "right", width: 90, render: (v) => formatDuration(v as number | null) },
    { key: "last", label: "Last run", width: 200, render: (v) => <span><JobStatus status={(v as JobRow).last_status} /> <span className="dim">{formatRelative((v as JobRow).last_at)}</span></span> },
  ];
  return (
    <Drawer
      onClose={onClose}
      className="wide"
      title={
        <span className="queue-drawer-title">
          <BrokerIcon kind={queue.kind} />
          <span className="mono">{queue.name}</span>
          <span className="dim">
            {queue.broker} · {BROKER_KINDS[queue.kind] ?? queue.kind}
          </span>
        </span>
      }
    >
      {queue.flags.length > 0 && (
        <div className="queue-attention">
          {queue.flags.map((f) => (
            <div key={f}>
              <FlagPills flags={[f]} /> {FLAG_HELP[f]}
            </div>
          ))}
        </div>
      )}
      <div className="queue-facts">
        <Fact label="Waiting">{formatCount(queue.waiting, false)}</Fact>
        <Fact label="Trend">{growth(queue.growth_per_min)}</Fact>
        <Fact label="In progress">{count(queue.unacked)}</Fact>
        <Fact label="Consumers">{count(queue.consumers)}</Fact>
        <Fact label="In / out">
          {rate(queue.publish_rate)} / {rate(queue.deliver_rate)}
        </Fact>
        <Fact label="Oldest">{age(queue.oldest_age_s)}</Fact>
        <Fact label="Empties in">{queue.waiting === 0 ? "empty" : queue.drain_s === null ? "not draining" : age(queue.drain_s)}</Fact>
        {queue.retry !== null && <Fact label="Retry">{count(queue.retry)}</Fact>}
        {queue.delayed !== null && <Fact label="Scheduled">{count(queue.delayed)}</Fact>}
        {queue.dead !== null && <Fact label="Dead">{count(queue.dead)}</Fact>}
      </div>
      {q.error && <ErrorNotice title="Could not load the history" error={q.error} />}
      {!d && !q.error && <div className="panel-state">Loading…</div>}
      {d && (
        <div className="grid">
          <Panel
            className="span-6"
            title="Messages"
            description="Waiting, in progress and dead, averaged per bucket."
            result={d.depth}
            loading={q.loading}
            chart={<VizView result={d.depth} viz={{ type: "timeseries", x: "t", y: ["messages"], series: "series", unit: "count" }} height={200} title="Messages" />}
            table={<DataTable result={d.depth} maxHeight={200} />}
          />
          <Panel
            className="span-6"
            title="In and out"
            description="Published, delivered and acknowledged per second."
            result={d.rates}
            loading={q.loading}
            chart={<VizView result={d.rates} viz={{ type: "timeseries", x: "t", y: ["per_second"], series: "series" }} height={200} title="In and out" />}
            table={<DataTable result={d.rates} maxHeight={200} />}
          />
          <Panel
            className="span-6"
            title="Consumers"
            result={d.consumers}
            loading={q.loading}
            chart={<VizView result={d.consumers} viz={{ type: "timeseries", x: "t", y: ["consumers"], unit: "count" }} height={170} title="Consumers" />}
            table={<DataTable result={d.consumers} maxHeight={170} />}
          />
          <Panel
            className="span-6"
            title="Oldest message"
            description="How long the head message had waited, in seconds."
            result={d.oldest}
            loading={q.loading}
            chart={<VizView result={d.oldest} viz={{ type: "timeseries", x: "t", y: ["oldest_age_s"] }} height={170} title="Oldest message" />}
            table={<DataTable result={d.oldest} maxHeight={170} />}
          />
          <section className="panel span-12">
            <header className="panel-head">
              <h3 className="panel-title">Jobs from this queue</h3>
            </header>
            <div className="panel-body">
              {d.jobs.length === 0 ? (
                <div className="panel-state">No job runs named this queue in the range. Pass the queue to the SDK's job helper to link them.</div>
              ) : (
                <DataTable result={jobs} columns={jobColumns} sortable={false} maxHeight={260} rowKey={(r) => `${(r[0] as JobRow).service}/${(r[0] as JobRow).name}`} onRowClick={() => (window.location.hash = "#/jobs")} />
              )}
            </div>
          </section>
        </div>
      )}
    </Drawer>
  );
}

/** One broker over the range: whether it answered, connections, memory, and its queues. */
export function BrokerDrawer({ broker, queues, onQueue, onClose }: { broker: Broker; queues: QueueRow[]; onQueue: (q: QueueRow) => void; onClose: () => void }) {
  const { resolved, tick } = useApp();
  const q = useQuery(`broker-hist?${broker.host}|${broker.name}|${resolved.from.toISOString()}|${resolved.to.toISOString()}#${tick}`, (signal) =>
    jobsApi.brokerHistory(broker, resolved.from, resolved.to, signal),
  );
  const d = q.data;
  const st = brokerState(broker);
  const result = useMemo(() => localResult(["queue", "waiting", "consumers"], queues.map((r) => [r, r, r.consumers])), [queues]);
  const columns: Column[] = [
    {
      key: "queue",
      label: "Queue",
      render: (v) => (
        <span>
          <span className="mono">{(v as QueueRow).name}</span> <FlagPills flags={(v as QueueRow).flags} />
        </span>
      ),
    },
    {
      key: "waiting",
      width: 200,
      render: (v) => (
        <div className="queue-depth-cell">
          <DepthSpark points={(v as QueueRow).spark} width={96} height={24} />
          <span className="num">{formatCount((v as QueueRow).waiting, false)}</span>
        </div>
      ),
    },
    { key: "consumers", align: "right", width: 100, render: (v) => count(v as number | null) },
  ];
  return (
    <Drawer
      onClose={onClose}
      className="wide"
      title={
        <span className="queue-drawer-title">
          <BrokerIcon kind={broker.kind} />
          <span>{broker.name}</span>
          <span className="dim">
            {BROKER_KINDS[broker.kind] ?? broker.kind} {broker.version} · {broker.host}
          </span>
          <span className={`job-status ${st.tone}`}>{st.text}</span>
        </span>
      }
    >
      <div className="queue-facts">
        <Fact label="Queues">{broker.queues}</Fact>
        <Fact label="Waiting">{formatCount(broker.waiting, false)}</Fact>
        <Fact label="Connections">{count(broker.connections)}</Fact>
        {broker.channels !== null && <Fact label="Channels">{count(broker.channels)}</Fact>}
        <Fact label="Memory">{broker.memory_bytes !== null ? formatBytes(broker.memory_bytes) : "—"}</Fact>
        <Fact label="Last read">{broker.sampled_at ? formatRelative(broker.sampled_at) : "never"}</Fact>
      </div>
      {broker.notes.length > 0 && (
        <ul className="queue-broker-notes">
          {broker.notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      )}
      {q.error && <ErrorNotice title="Could not load the history" error={q.error} />}
      {d && (
        <div className="grid">
          <Panel
            className="span-4"
            title="Answered"
            description="Share of reads that reached the broker."
            result={d.up}
            loading={q.loading}
            chart={<VizView result={d.up} viz={{ type: "timeseries", x: "t", y: ["up_pct"], unit: "percent" }} height={170} title="Answered" />}
            table={<DataTable result={d.up} maxHeight={170} />}
          />
          <Panel
            className="span-4"
            title="Connections"
            result={d.connections}
            loading={q.loading}
            chart={<VizView result={d.connections} viz={{ type: "timeseries", x: "t", y: ["connections"], unit: "count" }} height={170} title="Connections" />}
            table={<DataTable result={d.connections} maxHeight={170} />}
          />
          <Panel
            className="span-4"
            title="Memory"
            result={d.memory}
            loading={q.loading}
            chart={<VizView result={d.memory} viz={{ type: "timeseries", x: "t", y: ["memory_bytes"], unit: "bytes" }} height={170} title="Memory" />}
            table={<DataTable result={d.memory} maxHeight={170} />}
          />
          <section className="panel span-12">
            <header className="panel-head">
              <h3 className="panel-title">Its queues</h3>
            </header>
            <div className="panel-body">
              <DataTable result={result} columns={columns} sortable={false} maxHeight={360} rowKey={(r) => (r[0] as QueueRow).name} onRowClick={(r) => onQueue(r[0] as QueueRow)} />
            </div>
          </section>
        </div>
      )}
    </Drawer>
  );
}
