import { useMemo, useState } from "react";
import { ListChecks } from "lucide-react";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatCount, formatPercent } from "../lib/format";
import { formatRelative } from "../lib/time";
import { formatDuration } from "../lib/ci";
import { jobsApi, type JobRow } from "../lib/jobs";
import { RefreshControl, TimeRangePicker, TopBar } from "../components/Toolbar";
import { StatTile } from "../components/StatTile";
import { DataTable, type Column } from "../components/DataTable";
import { Select } from "../components/Select";
import { ErrorNotice } from "../components/ErrorNotice";
import { SetupCard, SetupHelpButton, SetupOption } from "../components/SetupCard";
import { localResult } from "./Security.triage";
import { JobDrawer } from "./Jobs.drawer";
import "./Jobs.css";

const STATUS_LABEL: Record<string, string> = { ok: "Succeeded", failed: "Failed", retrying: "Failed, retrying", dead: "Gave up", timeout: "Timed out" };

export function JobStatus({ status }: { status: string }) {
  return <span className={`job-status ${status}`}>{STATUS_LABEL[status] ?? status}</span>;
}

/** A share of runs that never rounds a real failure down to 0%. */
function formatShare(pct: number): string {
  return pct > 0 && pct < 0.01 ? "<0.01%" : formatPercent(pct);
}

export function Jobs() {
  const { resolved, tick } = useApp();
  const [service, setService] = useState("");
  const [open, setOpen] = useState<JobRow | null>(null);
  const q = useQuery(`jobs?${resolved.from.toISOString()}|${resolved.to.toISOString()}|${service}#${tick}`, (signal) =>
    jobsApi.summary(resolved.from, resolved.to, { service }, signal),
  );
  const d = q.data;
  const t = d?.totals;
  const jobs = d?.jobs ?? [];
  const result = useMemo(
    () =>
      localResult(
        ["job", "runs", "failure_rate", "p50_ms", "p95_ms", "wait_p95_ms", "last", "last_ok"],
        jobs.map((j) => [j, j.runs, j.failure_rate, j.p50_ms, j.p95_ms, j.wait_p95_ms, j, j]),
      ),
    [jobs],
  );
  const columns: Column[] = [
    {
      key: "job",
      label: "Job",
      render: (v) => {
        const j = v as JobRow;
        return (
          <span>
            <span className="mono">{j.name}</span>
            <span className="dim">
              {" "}
              · {j.service || "—"}
              {j.queue ? ` · ${j.queue}` : ""}
            </span>
          </span>
        );
      },
    },
    { key: "runs", align: "right", unit: "count", width: 80 },
    {
      key: "failure_rate",
      label: "Failed",
      align: "right",
      width: 150,
      render: (v, row) => {
        const j = row[0] as JobRow;
        if (!j.failed) return <span className="dim">0</span>;
        return (
          <span className="job-failed" title={`${j.retrying} retried, ${j.dead} gave up`}>
            <span className="dim">{formatShare(Number(v))}</span>
            <b>{formatCount(j.failed, false)}</b>
          </span>
        );
      },
    },
    { key: "p50_ms", label: "p50", align: "right", width: 90, render: (v) => formatDuration(v as number | null) },
    { key: "p95_ms", label: "p95", align: "right", width: 90, render: (v) => formatDuration(v as number | null) },
    { key: "wait_p95_ms", label: "Wait p95", align: "right", width: 100, render: (v) => formatDuration(v as number | null) },
    {
      key: "last",
      label: "Last run",
      width: 210,
      render: (v) => {
        const j = v as JobRow;
        return (
          <span className="job-last">
            <JobStatus status={j.last_status} />
            <span className="dim">{formatRelative(j.last_at)}</span>
          </span>
        );
      },
    },
    {
      key: "last_ok",
      label: "Last success",
      width: 120,
      render: (v) => {
        const j = v as JobRow;
        return <span className={j.last_status === "ok" ? "dim" : undefined}>{j.last_ok_at ? formatRelative(j.last_ok_at) : "None in range"}</span>;
      },
    },
  ];
  const empty = d && t?.runs === 0 && !service;
  return (
    <>
      <TopBar
        title="Jobs"
        section="Background"
        actions={
          <>
            {(d?.services.length ?? 0) > 1 && (
              <Select
                label="Service"
                value={service}
                maxWidth={220}
                options={[{ value: "", label: "All services" }, ...(d?.services ?? []).map((s) => ({ value: s, label: s }))]}
                onChange={setService}
              />
            )}
            <TimeRangePicker />
            <RefreshControl busy={q.loading} />
          </>
        }
      />
      <div className="content">
        {q.error && <ErrorNotice title="Could not load jobs" error={q.error} />}
        {empty ? (
          <JobsSetupCard />
        ) : (
          <div className="grid">
            <div className="span-12 job-tiles">
              <StatTile label="Runs" value={t ? formatCount(t.runs) : "—"} delta={null} deltaLabel="" upIs="neutral" loading={q.loading} footer="in this range" />
              <StatTile
                label="Failed"
                value={t?.failure_rate != null ? formatShare(t.failure_rate) : "—"}
                description="Runs that failed, retried or not, among all runs."
                delta={null}
                deltaLabel=""
                upIs="bad"
                loading={q.loading}
                footer={t ? `${formatCount(t.failed, false)} ${t.failed === 1 ? "run" : "runs"}` : undefined}
              />
              <StatTile
                label="Gave up"
                value={t ? formatCount(t.dead) : "—"}
                description="Runs that failed on their last attempt: the work did not happen."
                delta={null}
                deltaLabel=""
                upIs="bad"
                loading={q.loading}
                footer="no retries left"
              />
              <StatTile label="Duration p95" value={formatDuration(t?.p95_ms)} delta={null} deltaLabel="" upIs="bad" loading={q.loading} footer="slowest 5% of runs" />
              <StatTile
                label="Wait p95"
                value={formatDuration(t?.wait_p95_ms)}
                description="From being queued to starting. Growing waits mean too few workers."
                delta={null}
                deltaLabel=""
                upIs="bad"
                loading={q.loading}
                footer="queued before starting"
              />
            </div>
            <section className="panel span-12">
              <header className="panel-head">
                <h3 className="panel-title">Jobs</h3>
              </header>
              <div className="panel-body">
                {d && jobs.length === 0 ? (
                  <div className="panel-state">No runs in this range.</div>
                ) : (
                  <DataTable result={result} columns={columns} sortable={false} maxHeight={640} rowKey={(r) => `${(r[0] as JobRow).service}\x00${(r[0] as JobRow).name}`} onRowClick={(r) => setOpen(r[0] as JobRow)} />
                )}
                {d?.truncated && <p className="dim">Only the first 100,000 runs in this range are counted; pick a shorter range for exact numbers.</p>}
              </div>
            </section>
          </div>
        )}
      </div>
      {open && <JobDrawer key={`${open.service}/${open.name}`} job={open} onClose={() => setOpen(null)} />}
    </>
  );
}

function JobsSetupCard() {
  return (
    <SetupCard
      icon={<ListChecks size={20} />}
      title="See your background jobs"
      text="Every run of every job: how long it took, how long it waited in the queue, what failed and whether it was retried, with its trace and logs."
      topic="jobs"
    >
      <SetupOption title="Wrap your jobs" text="Each SDK has a job wrapper, and hooks for Celery, RQ, Sidekiq, ActiveJob, BullMQ, Spring, Hangfire and asynq.">
        <SetupHelpButton topic="jobs">Show the code</SetupHelpButton>
      </SetupOption>
      <SetupOption title="Scheduled jobs" text="To know a cron job ran at all, give it a heartbeat check on the Cron page as well.">
        <a className="btn sm" href="#/cron">
          Open Cron
        </a>
      </SetupOption>
    </SetupCard>
  );
}
