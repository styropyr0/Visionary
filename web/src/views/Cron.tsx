import { useMemo, useState } from "react";
import { CalendarClock, Plus } from "lucide-react";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { formatRelative } from "../lib/time";
import { listChecks, type CheckList } from "../lib/uptime";
import { RefreshControl, TopBar } from "../components/Toolbar";
import { DataTable, type Column } from "../components/DataTable";
import { ErrorNotice } from "../components/ErrorNotice";
import { SetupCard, SetupHelpButton, SetupOption } from "../components/SetupCard";
import { DayBars, StateBadge } from "./Uptime.parts";
import { heartbeatSchedule } from "./Uptime.kinds";
import { CheckDrawer } from "./Uptime.form";
import { localResult } from "./Security.triage";
import "./Uptime.css";
import "./Jobs.css";

type Item = CheckList["checks"][number];

/** Scheduled work: the Uptime heartbeat checks, the same checks and alerts. */
export function Cron() {
  const { tick } = useApp();
  const [n, setN] = useState(0);
  const [adding, setAdding] = useState(false);
  const q = useQuery(`cron#${tick}-${n}`, (signal) => listChecks(signal));
  const items = useMemo(() => (q.data?.checks ?? []).filter((c) => c.check.kind === "heartbeat"), [q.data]);
  const result = useMemo(() => localResult(["state", "name", "days", "last", "id"], items.map((it) => [it, it, it, it, it.check.id])), [items]);
  const columns: Column[] = [
    { key: "state", label: "", width: 90, render: (v) => <StateBadge state={(v as Item).state.state} /> },
    {
      key: "name",
      label: "Job",
      render: (v) => {
        const it = v as Item;
        return (
          <span>
            {it.check.name}
            <div className="dim mono">{heartbeatSchedule(it.check.heartbeat)}</div>
          </span>
        );
      },
    },
    { key: "days", label: "Last 90 days", width: 260, render: (v) => <DayBars days={(v as Item).state.days} /> },
    {
      key: "last",
      label: "Last ping",
      width: 220,
      render: (v) => {
        const s = (v as Item).state;
        return (
          <span title={s.last_at}>
            {s.last_at ? formatRelative(s.last_at) : "never"}
            {s.state === "down" && s.last_error && <div className="dim job-last-ok">{s.last_error}</div>}
          </span>
        );
      },
    },
  ];
  const empty = q.data && items.length === 0;
  const canEdit = q.data?.can_edit ?? false;
  return (
    <>
      <TopBar
        title="Cron"
        section="Background"
        actions={
          <>
            {canEdit && !empty && (
              <button type="button" className="btn primary" onClick={() => setAdding(true)}>
                <Plus size={14} />
                New cron monitor
              </button>
            )}
            <RefreshControl busy={q.loading} />
          </>
        }
      />
      <div className="content">
        {q.error && <ErrorNotice title="Could not load cron monitors" error={q.error} />}
        {empty ? (
          <SetupCard
            icon={<CalendarClock size={20} />}
            title="Know your scheduled jobs ran"
            text="A cron job, a nightly backup or a scheduled task pings a URL when it starts, succeeds or fails. You hear when a run is late, missing, failed or ran too long."
            topic="heartbeat"
          >
            <SetupOption title="Add a cron monitor" text="Give it the job's schedule and a grace time, then call its URL from the job.">
              {canEdit && (
                <button type="button" className="btn sm" onClick={() => setAdding(true)}>
                  <Plus size={13} /> New cron monitor
                </button>
              )}
            </SetupOption>
            <SetupOption title="From your code" text="An SDK job with a schedule reports its runs here as well as on Jobs.">
              <SetupHelpButton topic="jobs">Show the code</SetupHelpButton>
            </SetupOption>
          </SetupCard>
        ) : (
          <section className="panel span-12">
            <header className="panel-head">
              <h3 className="panel-title">Cron monitors</h3>
            </header>
            <div className="panel-body">
              <DataTable result={result} columns={columns} sortable={false} maxHeight={720} rowKey={(r) => String(r[4])} onRowClick={(r) => (window.location.hash = `#/uptime?check=${String(r[4])}`)} />
              <p className="dim">These are Uptime heartbeat checks: they alert and open incidents like any check. Click one for its pings and history.</p>
            </div>
          </section>
        )}
      </div>
      {adding && (
        <CheckDrawer
          kind="heartbeat"
          onClose={() => setAdding(false)}
          onSaved={(c) => {
            setAdding(false);
            setN(n + 1);
            window.location.hash = `#/uptime?check=${c.id}`;
          }}
        />
      )}
    </>
  );
}
