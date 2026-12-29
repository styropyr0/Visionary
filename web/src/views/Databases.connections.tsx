import { useState, type ReactNode } from "react";
import { AlertTriangle, CheckCircle2, Clock, Database, Pencil, Plus, PowerOff, Trash2 } from "lucide-react";
import { api, changed } from "../lib/api";
import { useApp } from "../lib/state";
import { formatRelative } from "../lib/time";
import { useSession } from "../lib/team";
import { useQuery } from "../lib/useQuery";
import { useConfirm } from "../components/Confirm";
import { ErrorNotice } from "../components/ErrorNotice";
import { Modal } from "../components/Modal";
import { Section } from "../components/Section";
import { Select } from "../components/Select";
import { InfoTip } from "../components/InfoTip";
import { useMachines } from "./System.machine";
import { Switch } from "./Settings.profiling";

export interface DBConn {
  id: number;
  name: string;
  engine: string;
  host: string;
  url: string;
  error_log: string;
  enabled: boolean;
  created_by: string;
  polled_at?: string;
  status: "off" | "waiting" | "starting" | "connected" | "problem";
  detail?: string;
  last_seen?: string;
  version?: string;
}

interface ConnList {
  connections: DBConn[];
  max: number;
}

export function useDBConns() {
  const { tick } = useApp();
  return useQuery<ConnList>(`db-conns#${tick}`, (signal) => api<ConnList>("/api/databases/connections", { signal }));
}


/** A panel frame for content that isn't a query result. */
export function Frame({ title, note, loading, error, actions, children }: { title: string; note?: string; loading?: boolean; error?: Error; actions?: ReactNode; children?: ReactNode }) {
  return (
    <section className="panel span-12" aria-busy={loading || undefined}>
      {loading && <div className="progress" aria-hidden />}
      <header className="panel-head">
        <h3 className="panel-title">{title}</h3>
        {note && <InfoTip text={note} />}
        {actions && <div className="panel-actions pinned">{actions}</div>}
      </header>
      <div className="panel-body">{error ? <ErrorNotice title="Could not load" error={error} /> : children}</div>
    </section>
  );
}

const STATE: Record<DBConn["status"], { label: string; tone: string; icon: typeof Clock; hint: string }> = {
  off: { label: "Off", tone: "off", icon: PowerOff, hint: "Switched off, so the agent leaves it alone." },
  waiting: { label: "Waiting for the agent", tone: "stale", icon: Clock, hint: "No agent on that host has asked for it yet. Check the agent is running there and up to date." },
  starting: { label: "Connecting", tone: "stale", icon: Clock, hint: "The agent has it and hasn't reported yet." },
  connected: { label: "Reading", tone: "online", icon: CheckCircle2, hint: "" },
  problem: { label: "Can't read", tone: "offline", icon: AlertTriangle, hint: "" },
};

/** The order and wording of the summary beside the title. */
const SUMMARY: { status: DBConn["status"][]; tone: string; label: string }[] = [
  { status: ["connected"], tone: "online", label: "reading" },
  { status: ["problem"], tone: "offline", label: "can't read" },
  { status: ["waiting", "starting"], tone: "stale", label: "starting" },
  { status: ["off"], tone: "off", label: "off" },
];

/** Databases added here, read by the agent on the chosen host from that machine. */
export function ConnectionsSection() {
  const { can } = useSession();
  const q = useDBConns();
  const confirm = useConfirm();
  const [editing, setEditing] = useState<DBConn | "new" | null>(null);
  const list = q.data?.connections ?? [];
  const admin = can("admin");

  const remove = async (c: DBConn) => {
    const ok = await confirm({
      title: `Remove ${c.name}?`,
      message: "The agent stops reading it. Past samples and errors stay until they age out.",
      confirm: "Remove",
      danger: true,
    });
    if (!ok) return;
    await changed(api(`/api/databases/connections/${c.id}`, { method: "DELETE" }));
  };

  const toggle = async (c: DBConn, on: boolean) => {
    await changed(api(`/api/databases/connections/${c.id}`, { method: "PUT", json: { name: c.name, url: "", host: c.host, error_log: c.error_log, enabled: on } }));
  };

  return (
    <>
      <Section
        title="Databases you added"
        text="Add a PostgreSQL or MySQL server here and the agent on the host you pick connects to it from that machine, so the database only has to be reachable from there, not from Visionary or the internet."
      />
      <div className="span-12 db-conns-wrap" aria-busy={q.loading || undefined}>
        {q.error && <ErrorNotice title="Could not load" error={q.error} />}
        {q.data && list.length > 0 && (
          <div className="db-conn-summary">
            <span className="dim">
              {list.length} of {q.data.max} used
            </span>
            {SUMMARY.map((g) => {
              const n = list.filter((c) => g.status.includes(c.status)).length;
              return n > 0 ? (
                <span key={g.label} className={`db-status ${g.tone}`}>
                  {n} {g.label}
                </span>
              ) : null;
            })}
          </div>
        )}
        {q.data &&
          (list.length === 0 ? (
            <div className="db-conns-empty">
              Nothing added yet.{admin ? " Add a database to start reading it, or set VISIONARY_AGENT_DATABASES on the agent." : ""}
            </div>
          ) : (
            <ul className="db-conns">
              {list.map((c) => {
                const s = STATE[c.status];
                const Icon = s.icon;
                const detail = c.detail || s.hint;
                return (
                  <li key={c.id} className={`db-conn ${c.enabled ? "" : "is-off"}`}>
                    <div className="db-conn-top">
                      <span className={`db-conn-icon ${s.tone}`}>
                        <Database size={16} aria-hidden />
                      </span>
                      <div className="db-conn-id">
                        <span className="db-server-name" title={c.name}>
                          {c.name}
                        </span>
                        <span className="dim">{c.version || (c.engine === "mysql" ? "MySQL / MariaDB" : "PostgreSQL")}</span>
                      </div>
                      <span className={`db-status ${s.tone}`}>
                        <Icon size={13} aria-hidden />
                        {s.label}
                      </span>
                    </div>
                    <dl className="db-conn-facts">
                      <dt>Agent host</dt>
                      <dd>{c.host}</dd>
                      <dt>Address</dt>
                      <dd className="mono" title={c.url}>
                        {c.url}
                      </dd>
                      <dt>Error log</dt>
                      <dd className={c.error_log ? "mono" : "dim"} title={c.error_log || undefined}>
                        {c.error_log || "Asked from the server"}
                      </dd>
                      <dt>Last report</dt>
                      <dd className={c.last_seen ? "" : "dim"}>{c.last_seen ? formatRelative(c.last_seen) : "None yet"}</dd>
                    </dl>
                    {detail && (
                      <div className={`db-conn-detail ${c.status === "problem" ? "offline" : ""}`}>
                        {detail.split("\n").map((line) => (
                          <div key={line}>{line}</div>
                        ))}
                      </div>
                    )}
                    {admin && (
                      <div className="db-conn-foot">
                        <Switch on={c.enabled} label={`Read ${c.name}`} onChange={(on) => toggle(c, on)} />
                        <span className="dim">{c.enabled ? "Reading is on" : "Reading is off"}</span>
                        <button type="button" className="icon-btn" aria-label={`Edit ${c.name}`} title="Edit" onClick={() => setEditing(c)}>
                          <Pencil size={14} />
                        </button>
                        <button type="button" className="icon-btn" aria-label={`Remove ${c.name}`} title="Remove" onClick={() => remove(c)}>
                          <Trash2 size={14} />
                        </button>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          ))}
      </div>
      {editing && <ConnectionForm conn={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
    </>
  );
}

/** The "Add database" button for the empty state. */
export function AddDatabaseButton() {
  const { can } = useSession();
  const [open, setOpen] = useState(false);
  if (!can("admin")) return null;
  return (
    <>
      <button type="button" className="btn" onClick={() => setOpen(true)}>
        <Plus size={14} />
        Add database
      </button>
      {open && <ConnectionForm conn={null} onClose={() => setOpen(false)} />}
    </>
  );
}

function ConnectionForm({ conn, onClose }: { conn: DBConn | null; onClose: () => void }) {
  const machines = useMachines();
  const hosts = (machines.data?.rows ?? []).map((r) => String(r[0]));
  const [name, setName] = useState(conn?.name ?? "");
  const [url, setUrl] = useState("");
  const [host, setHost] = useState(conn?.host ?? "");
  const [errorLog, setErrorLog] = useState(conn?.error_log ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error>();
  const hostValue = host || (hosts.length === 1 ? hosts[0] : "");

  const save = async () => {
    setBusy(true);
    setError(undefined);
    try {
      const body = { name: name.trim(), url: url.trim(), host: hostValue, error_log: errorLog.trim(), enabled: conn?.enabled ?? true };
      if (conn) await changed(api(`/api/databases/connections/${conn.id}`, { method: "PUT", json: body }));
      else await changed(api("/api/databases/connections", { method: "POST", json: body }));
      onClose();
    } catch (e) {
      setError(e as Error);
      setBusy(false);
    }
  };

  const ready = name.trim() && hostValue && (conn || url.trim());

  return (
    <Modal
      title={conn ? `Edit ${conn.name}` : "Add database"}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="btn primary" disabled={!ready || busy} onClick={save}>
            {conn ? "Save" : "Add database"}
          </button>
        </>
      }
    >
      <div className="db-form">
        <div className="notice db-form-note">
          <AlertTriangle size={14} aria-hidden />
          <div>
            The agent on the host you pick opens this connection, so the address must work from that host. <span className="mono">localhost</span> means that host.
          </div>
        </div>
        {error && <ErrorNotice title="Could not save" error={error} />}
        <label className="field">
          <span>Name</span>
          <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder="orders-db" autoFocus />
        </label>
        <div className="field">
          <span>Agent host</span>
          <Select
            label="Agent host"
            align="left"
            value={hostValue}
            onChange={setHost}
            options={[{ value: "", label: hosts.length ? "Choose a host" : "No hosts reporting yet" }, ...hosts.map((h) => ({ value: h, label: h }))]}
          />
          <span className="dim db-form-help">The machine whose agent reads this database. The URL below is tried from that machine, so pick one that can reach it. Only machines with a running agent are listed.</span>
        </div>
        <label className="field">
          <span>Connection URL</span>
          <input
            className="input mono"
            value={url}
            type="text"
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setUrl(e.target.value)}
            placeholder={conn ? `${conn.url} (leave empty to keep the saved password)` : "postgres://monitor:password@localhost:5432/app"}
          />
          <span className="dim db-form-help">
            Use a read-only monitoring user (grants are in Help). Examples:
            <br />
            <span className="mono">postgres://monitor:pw@localhost:5432/app</span>
            <br />
            <span className="mono">postgres://monitor:pw@10.0.0.12/app?sslmode=require</span>
            <br />
            <span className="mono">mysql://monitor:pw@db:3306/shop</span> (a Docker service name, agent on the same network)
            <br />
            <span className="mono">mysql://monitor:pw@/shop?socket=/var/run/mysqld/mysqld.sock</span> (agent on the same machine)
            <br />
            The password is stored encrypted and is never shown again.
          </span>
        </label>
        <label className="field">
          <span>Error log path (optional)</span>
          <input className="input mono" value={errorLog} onChange={(e) => setErrorLog(e.target.value)} placeholder="/var/log/postgresql/postgresql-16-main.log" />
          <span className="dim db-form-help">
            Where the database server writes its own errors, on the agent's machine. The agent reads new lines from it so failed migrations and constraint errors show under Errors. Left empty it asks MySQL for its log, and PostgreSQL for the current one if it can.
          </span>
        </label>
      </div>
    </Modal>
  );
}
