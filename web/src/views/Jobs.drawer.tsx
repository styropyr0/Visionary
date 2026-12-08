import { useMemo } from "react";
import { ListChecks, Waypoints } from "lucide-react";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatCount } from "../lib/format";
import { formatLogTime, formatRelative } from "../lib/time";
import { formatDuration } from "../lib/ci";
import { traceHref } from "../lib/traces";
import { jobsApi, type JobRow } from "../lib/jobs";
import { Drawer } from "../components/Modal";
import { Panel } from "../components/Panel";
import { VizView } from "../components/VizView";
import { DataTable, type Column } from "../components/DataTable";
import { ErrorNotice } from "../components/ErrorNotice";
import { JobStatus } from "./Jobs";

const RUN_COLS = ["created_at", "status", "attempt", "duration_ms", "wait_ms", "queue", "instance", "error", "request_id", "trace_id", "parent_request_id"];

/** One job: outcomes and duration over the range, its errors and its runs. */
export function JobDrawer({ job, onClose }: { job: JobRow; onClose: () => void }) {
  const { resolved, tick } = useApp();
  const q = useQuery(`job-runs?${job.service}|${job.name}|${resolved.from.toISOString()}|${resolved.to.toISOString()}#${tick}`, (signal) =>
    jobsApi.runs(job.name, job.service, resolved.from, resolved.to, signal),
  );
  const d = q.data;
  const col = (c: string) => RUN_COLS.indexOf(c);
  const columns: Column[] = useMemo(
    () => [
      { key: "created_at", label: "Started", width: 150, render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span> },
      { key: "status", width: 130, render: (v) => <JobStatus status={String(v)} /> },
      { key: "attempt", align: "right", width: 70, render: (v) => (v == null ? <span className="dim">—</span> : String(v)) },
      { key: "duration_ms", label: "Took", align: "right", width: 80, render: (v) => formatDuration(v as number | null) },
      { key: "wait_ms", label: "Waited", align: "right", width: 80, render: (v) => formatDuration(v as number | null) },
      { key: "instance", width: 110, render: (v) => <span className="mono dim">{String(v ?? "")}</span> },
      { key: "error", render: (v) => (v ? <span className="mono">{String(v)}</span> : <span className="dim">—</span>) },
      {
        key: "trace_id",
        label: "",
        width: 90,
        render: (v) =>
          v ? (
            <a className="btn sm" href={traceHref(String(v))} onClick={(e) => e.stopPropagation()}>
              <Waypoints size={13} /> Trace
            </a>
          ) : null,
      },
    ],
    [],
  );
  return (
    <Drawer
      onClose={onClose}
      className="wide"
      title={
        <span style={{ display: "inline-flex", gap: 10, alignItems: "center" }}>
          <ListChecks size={16} />
          <span className="mono">{job.name}</span>
          <span className="dim">{[job.service, job.queue].filter(Boolean).join(" · ")}</span>
        </span>
      }
    >
      {q.error && <ErrorNotice title="Could not load the runs" error={q.error} />}
      {!d && !q.error && <div className="panel-state">Loading…</div>}
      {d && (
        <div className="grid">
          <Panel
            className="span-6"
            title="Runs by outcome"
            result={d.outcomes}
            loading={q.loading}
            chart={<VizView result={d.outcomes} viz={{ type: "timeseries", x: "t", y: ["runs"], series: "outcome", stack: true, unit: "count" }} height={200} title="Runs by outcome" />}
            table={<DataTable result={d.outcomes} maxHeight={200} />}
          />
          <Panel
            className="span-6"
            title="Duration"
            result={d.durations}
            loading={q.loading}
            chart={<VizView result={d.durations} viz={{ type: "timeseries", x: "t", y: ["p50_ms", "p95_ms"], unit: "ms" }} height={200} title="Duration" />}
            table={<DataTable result={d.durations} maxHeight={200} />}
          />
          {d.errors.length > 0 && (
            <section className="panel span-12">
              <header className="panel-head">
                <h3 className="panel-title">Why it failed</h3>
              </header>
              <ul className="job-errors">
                {d.errors.map((e) => (
                  <li key={`${e.type}\u0000${e.message}`}>
                    <span className="job-error-count">{formatCount(e.count, false)}×</span>
                    <div>
                      <div>
                        <b className="mono">{e.type || "Error"}</b> <span className="mono">{e.message}</span>
                      </div>
                      <div className="dim">last {formatRelative(e.last_at)}</div>
                    </div>
                  </li>
                ))}
              </ul>
            </section>
          )}
          <section className="panel span-12">
            <header className="panel-head">
              <h3 className="panel-title">Latest runs</h3>
            </header>
            <div className="panel-body">
              {d.runs.rows.length === 0 ? (
                <div className="panel-state">No runs in this range.</div>
              ) : (
                <DataTable result={d.runs} columns={columns} sortable={false} maxHeight={420} rowKey={(r) => String(r[col("request_id")])} />
              )}
            </div>
          </section>
        </div>
      )}
    </Drawer>
  );
}
