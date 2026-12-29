import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Ban, Bell, Download, EyeOff, Globe, LogOut, MapPin, Network, Plus, RefreshCw, ShieldCheck, Trash2, UserRound } from "lucide-react";
import type { Result } from "../lib/api";
import { formatCount } from "../lib/format";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { useSession } from "../lib/team";
import { cellTitle, formatDateTime, formatFull, formatLogTime, formatRelative } from "../lib/time";
import { KINDS, STATUS_LABELS, alertOnFindingHref, findingLabel, kindLabel, securityApi, type Finding, type IntelDb, type FindingStatus, type Suppression } from "../lib/security";
import { DataTable, type Column } from "../components/DataTable";
import { Drawer, Modal } from "../components/Modal";
import { InfoTip } from "../components/InfoTip";
import { Section } from "../components/Section";
import { Select } from "../components/Select";
import { useToast } from "../components/Toast";
import { linkify } from "../components/ErrorNotice";
import { SecEmpty } from "./Security.parts";

/** A table result built in the page rather than returned by a query. */
export function localResult(columns: string[], rows: unknown[][]): Result {
  return { columns, rows, truncated: false, rows_read: 0, duration_ms: 0, sql: "", bucket: 0, from: "", to: "" };
}

function errMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

/** A finding's status as a small pill. */
export function StatusPill({ status }: { status: FindingStatus }) {
  if (status === "open") return <span className="dim">Open</span>;
  return <span className={`pill sec-status ${status}`}>{STATUS_LABELS[status]}</span>;
}

/** Status, note and who triaged it, editable for editors. */
export function TriageBox({ finding, onChange }: { finding: Finding; onChange: (f: Finding) => void }) {
  const { can } = useSession();
  const toast = useToast();
  const [note, setNote] = useState(finding.note);
  const [busy, setBusy] = useState(false);
  useEffect(() => setNote(finding.note), [finding.id, finding.note]);
  const save = async (change: { status?: FindingStatus; note?: string }) => {
    setBusy(true);
    try {
      onChange(await securityApi.updateFinding(finding.id, change));
    } catch (e) {
      toast("err", errMessage(e));
    } finally {
      setBusy(false);
    }
  };
  const edit = can("edit");
  return (
    <div className="sec-triage">
      <div className="segmented" role="radiogroup" aria-label="Status">
        {(Object.keys(STATUS_LABELS) as FindingStatus[]).map((s) => (
          <button type="button" key={s} role="radio" aria-checked={finding.status === s} className={finding.status === s ? "on" : ""} disabled={!edit || busy} onClick={() => save({ status: s })}>
            {STATUS_LABELS[s]}
          </button>
        ))}
      </div>
      <textarea
        className="textarea"
        rows={2}
        value={note}
        maxLength={2000}
        disabled={!edit}
        placeholder={edit ? "Add a note: what you checked, what you did" : "No note"}
        onChange={(e) => setNote(e.target.value)}
        aria-label="Note"
      />
      {edit && note !== finding.note && (
        <div>
          <button type="button" className="btn sm" disabled={busy} onClick={() => save({ note })}>
            Save note
          </button>
        </div>
      )}
      {finding.status_by && (
        <p className="dim sec-triage-by">
          Last changed by {finding.status_by}
          {finding.status_at ? ` on ${formatFull(new Date(finding.status_at))}` : ""}.
        </p>
      )}
    </div>
  );
}

export const SUPPRESS_DAYS = [
  { value: "0", label: "Forever" },
  { value: "1", label: "For a day" },
  { value: "7", label: "For a week" },
  { value: "30", label: "For 30 days" },
  { value: "90", label: "For 90 days" },
];

/** Block IP, End sessions, Ignore IP and Don't flag again. */
export function FindingActions({ finding, onTimeline, onBlock }: { finding: Finding; onTimeline: (account: string) => void; onBlock?: () => void }) {
  const { can } = useSession();
  const toast = useToast();
  const [busy, setBusy] = useState("");
  const [suppressing, setSuppressing] = useState(false);
  const [scope, setScope] = useState<"ip" | "actor">(finding.ip ? "ip" : "actor");
  const [days, setDays] = useState("0");
  const [note, setNote] = useState("");
  const account = finding.kind === "login_as_other" && finding.target ? finding.target : finding.actor;
  const run = async (action: "block_ip" | "end_sessions" | "ignore_ip" | "suppress", extra = {}, done = "") => {
    setBusy(action);
    try {
      await securityApi.action(finding.id, action, extra);
      toast("ok", done);
      setSuppressing(false);
    } catch (e) {
      toast("err", errMessage(e));
    } finally {
      setBusy("");
    }
  };
  const admin = can("admin");
  const accountish = account && !account.startsWith("role:") && finding.source !== "host";
  return (
    <>
      <div className="sec-actions">
        {accountish && (
          <button type="button" className="btn" onClick={() => onTimeline(account)}>
            <UserRound size={14} />
            Account timeline
          </button>
        )}
        {admin && finding.ip && onBlock && (
          <button type="button" className="btn" onClick={onBlock}>
            <Ban size={14} />
            Block IP
          </button>
        )}
        {admin && accountish && finding.source === "api" && (
          <button type="button" className="btn" disabled={busy !== ""} onClick={() => run("end_sessions", { account }, `Asked your webhook to end ${account}'s sessions.`)}>
            <LogOut size={14} />
            {busy === "end_sessions" ? "Sending…" : "End sessions"}
          </button>
        )}
        {admin && finding.ip && (
          <button type="button" className="btn" disabled={busy !== ""} onClick={() => run("ignore_ip", {}, `${finding.ip} is ignored by every detector from now on.`)}>
            <ShieldCheck size={14} />
            Ignore this IP
          </button>
        )}
        {can("edit") && (
          <a className="btn" href={alertOnFindingHref(finding)} title="Opens a new alert rule for findings like this one, to send to your channels">
            <Bell size={14} />
            Alert on this
          </a>
        )}
        {can("edit") && (finding.ip || finding.actor) && (
          <button type="button" className="btn" onClick={() => setSuppressing(!suppressing)} aria-expanded={suppressing}>
            <EyeOff size={14} />
            Don't flag this again
          </button>
        )}
      </div>
      {suppressing && (
        <div className="sec-suppress">
          <p className="dim">
            Marks this finding a false positive and stops {findingLabel(finding).toLowerCase()} findings for{" "}
            {scope === "ip" ? <span className="mono">{finding.ip}</span> : <span className="mono">{finding.actor}</span>}.
          </p>
          <div className="sec-suppress-row">
            {finding.ip && finding.actor && (
              <div className="segmented" role="radiogroup" aria-label="Match">
                <button type="button" role="radio" aria-checked={scope === "ip"} className={scope === "ip" ? "on" : ""} onClick={() => setScope("ip")}>
                  This IP
                </button>
                <button type="button" role="radio" aria-checked={scope === "actor"} className={scope === "actor" ? "on" : ""} onClick={() => setScope("actor")}>
                  This account
                </button>
              </div>
            )}
            <Select label="How long" align="left" value={days} options={SUPPRESS_DAYS} onChange={setDays} />
          </div>
          <input className="input" value={note} maxLength={500} placeholder="Why (optional): our load test, a partner's crawler…" onChange={(e) => setNote(e.target.value)} aria-label="Why" />
          <div>
            <button type="button" className="btn primary sm" disabled={busy !== ""} onClick={() => run("suppress", { scope, days: Number(days), note }, "Won't be flagged again.")}>
              {busy === "suppress" ? "Saving…" : "Don't flag again"}
            </button>
          </div>
        </div>
      )}
    </>
  );
}

/** What Visionary knows about one address. */
export function IPCard({ ip }: { ip: string }) {
  const q = useQuery(`sec-ip-${ip}`, (signal) => securityApi.ip(ip, signal));
  if (q.error) return <div className="panel-state error">{linkify(q.error.message)}</div>;
  if (!q.data) return <div className="panel-state">Loading…</div>;
  const d = q.data;
  const t = d.traffic;
  return (
    <div className="sec-ipcard">
      <dl className="kv">
        <dt>Where</dt>
        <dd>{!d.public ? "A private or local address" : d.place || <span className="dim">Unknown; add a location database in Settings → Server → Threat intelligence</span>}</dd>
        {d.geo.org && (
          <>
            <dt>Network</dt>
            <dd>
              {d.geo.org}
              {d.geo.asn ? <span className="dim"> · AS{d.geo.asn}</span> : null}
            </dd>
          </>
        )}
        <dt>Blocklists</dt>
        <dd>{d.listed_in?.length ? <span className="flag bad">{d.listed_in.join(", ")}</span> : <span className="dim">Not listed{d.ignored ? " · ignored by the detectors" : ""}</span>}</dd>
        {t && (
          <>
            <dt>Last {t.days} days</dt>
            <dd>
              {formatCount(t.requests, false)} requests, {formatCount(t.failed_logins, false)} failed and {formatCount(t.logins, false)} successful sign-ins, {formatCount(t.accounts, false)} account(s),{" "}
              {formatCount(t.user_agents, false)} user agent(s)
              {t.requests > 0 && (
                <div className="dim">
                  {formatLogTime(t.first)} to {formatLogTime(t.last)}
                </div>
              )}
            </dd>
          </>
        )}
        {d.portal && (d.portal.failed_sign_ins > 0 || d.portal.sign_ins > 0) && (
          <>
            <dt>Visionary sign-ins</dt>
            <dd>
              {formatCount(d.portal.sign_ins, false)} signed in, {formatCount(d.portal.failed_sign_ins, false)} failed
            </dd>
          </>
        )}
        {d.findings && d.findings.length > 0 && (
          <>
            <dt>Findings (90 days)</dt>
            <dd>{d.findings.map((f) => `${kindLabel(f.kind)} × ${f.findings}`).join(", ")}</dd>
          </>
        )}
        {d.accounts && d.accounts.length > 0 && (
          <>
            <dt>Accounts</dt>
            <dd className="mono">{d.accounts.map((a) => `${a.account}${a.failed_logins ? ` (${a.failed_logins} failed)` : ""}`).join(", ")}</dd>
          </>
        )}
      </dl>
    </div>
  );
}

const TIMELINE_DAYS = [
  { value: "7", label: "Last 7 days" },
  { value: "30", label: "Last 30 days" },
  { value: "90", label: "Last 90 days" },
];

/** One account's sign-ins, findings and known places and devices. */
export function AccountDrawer({ account, onClose, onFinding }: { account: string; onClose: () => void; onFinding: (f: Finding) => void }) {
  const [days, setDays] = useState("30");
  const q = useQuery(`sec-account-${account}-${days}`, (signal) => securityApi.account(account, Number(days), signal));
  const d = q.data;
  const logins = useMemo(
    () => localResult(["at", "result", "ip", "place", "device", "route"], (d?.logins ?? []).map((l) => [l.at, l.failed ? "failed" : l.status < 400 ? "signed in" : String(l.status), l.ip, l.place, l.device, l.route])),
    [d],
  );
  const findings = useMemo(() => localResult(["id", "created_at", "kind", "summary"], (d?.findings ?? []).map((f) => [f.id, f.created_at, f.kind, f.summary])), [d]);
  const byId = useMemo(() => new Map((d?.findings ?? []).map((f) => [f.id, f])), [d]);
  const loginColumns: Column[] = [
    { key: "at", label: "Time", render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span>, width: 150 },
    { key: "result", render: (v) => (v === "failed" ? <span className="flag bad">Failed</span> : v === "signed in" ? "Signed in" : String(v)), width: 90 },
    { key: "ip", label: "IP", render: (v) => <span className="mono">{String(v)}</span> },
    { key: "place", render: (v) => (v ? String(v) : <span className="dim">—</span>) },
    { key: "device", render: (v) => (v ? String(v) : <span className="dim">—</span>) },
  ];
  return (
    <Drawer onClose={onClose} className="sec-drawer" title={<span className="mono">{account}</span>}>
      <div className="sec-actions">
        <Select label="Range" align="left" value={days} options={TIMELINE_DAYS} onChange={setDays} />
      </div>
      {q.error && <div className="panel-state error">{linkify(q.error.message)}</div>}
      {!d && !q.error && <div className="panel-state">Loading…</div>}
      {d && (
        <>
          <p className="sec-summary">
            {formatCount(d.sign_ins, false)} sign-in(s) and {formatCount(d.failed_sign_ins, false)} failed attempt(s) from {formatCount(d.ips, false)} address(es) in the last {d.days} days
            {d.findings?.length ? `, and ${d.findings.length} finding(s)` : ""}.
          </p>
          {!d.geo && <p className="dim">Add a location database in Settings → Server → Threat intelligence to see where each sign-in came from.</p>}
          <div className="section-label">Sign-ins</div>
          {logins.rows.length === 0 ? (
            <p className="dim">No sign-ins for this account in the range. Sign-ins count when the app records the account tried (LoginAttempt) or the user on its login route.</p>
          ) : (
            <DataTable result={logins} columns={loginColumns} sortable={false} maxHeight={320} />
          )}
          <div className="section-label">Findings</div>
          {findings.rows.length === 0 ? (
            <p className="dim">No findings name this account.</p>
          ) : (
            <DataTable
              result={findings}
              sortable={false}
              maxHeight={260}
              rowKey={(r) => r[0]}
              onRowClick={(r) => onFinding(byId.get(Number(r[0]))!)}
              columns={[
                { key: "created_at", label: "Time", render: (v) => <span className="mono dim">{formatLogTime(String(v))}</span>, width: 150 },
                { key: "kind", render: (v) => kindLabel(String(v)), width: 170 },
                { key: "summary", label: "What happened" },
              ]}
            />
          )}
          {d.known && d.known.length > 0 && (
            <>
              <div className="section-label">Signed in from before</div>
              <dl className="kv">
                {d.known.map((k) => (
                  <KnownRow key={k.kind + k.value} kind={k.kind} value={k.value} first={k.first_seen} last={k.last_seen} hits={k.hits} />
                ))}
              </dl>
            </>
          )}
        </>
      )}
    </Drawer>
  );
}

function KnownRow({ kind, value, first, last, hits }: { kind: string; value: string; first: string; last: string; hits: number }) {
  return (
    <>
      <dt>{kind === "country" ? "Country" : "Device"}</dt>
      <dd>
        {value}
        <div className="dim">
          {formatCount(hits, false)} sign-in(s), {formatLogTime(first)} to {formatLogTime(last)}
        </div>
      </dd>
    </>
  );
}

/** The "don't flag again" rules, with a window for adding one. */
export function SuppressionsPanel({ className = "span-6" }: { className?: string }) {
  const { tick } = useApp();
  const { can } = useSession();
  const toast = useToast();
  const [run, setRun] = useState(0);
  const q = useQuery(`sec-suppressions#${tick}-${run}`, (signal) => securityApi.suppressions(signal));
  const [adding, setAdding] = useState(false);
  const list = q.data?.suppressions ?? [];
  const now = new Date().toISOString();
  const remove = async (id: number) => {
    try {
      await securityApi.deleteSuppression(id);
      setRun((n) => n + 1);
    } catch (e) {
      toast("err", errMessage(e));
    }
  };
  const edit = can("edit");
  return (
    <section className={`panel ${className}`} aria-busy={q.loading || undefined}>
      {q.loading && <div className="progress" aria-hidden />}
      <header className="sec-head">
        <div className="sec-head-text">
          <div className="sec-head-title">
            <h3>Not flagged</h3>
            <InfoTip text="Made with Don't flag this again or Ignore this IP on a finding, or here." />
          </div>
          <p>Addresses and accounts the detectors skip.</p>
        </div>
        {edit && (
          <button type="button" className="btn sm" onClick={() => setAdding(true)}>
            <Plus size={14} />
            Add
          </button>
        )}
      </header>
      {adding && (
        <SuppressModal
          onClose={() => setAdding(false)}
          onDone={() => {
            setAdding(false);
            setRun((n) => n + 1);
          }}
        />
      )}
      {q.error && !q.data && <div className="sec-quiet error">{linkify(q.error.message)}</div>}
      {!q.data && !q.error && <div className="sec-quiet">Loading…</div>}
      {q.data && list.length === 0 && (
        <SecEmpty icon={<EyeOff size={16} />} title="Nothing is skipped">
          Every address and account is checked by every detector.
        </SecEmpty>
      )}
      {list.length > 0 && (
        <ul className="sec-list tight scroll">
          {list.map((s: Suppression) => {
            const expired = !!s.expires_at && s.expires_at < now;
            return (
              <li key={s.id}>
                <div className={`sec-row${expired ? " done" : ""}`}>
                  <span className="sec-row-icon">{s.ip ? <Globe size={15} /> : <UserRound size={15} />}</span>
                  <span className="sec-row-main" title={s.note || undefined}>
                    <span className="sec-row-title mono">{s.ip || s.actor}</span>
                    <span className="sec-row-meta sec-line">
                      {s.note && <span>{s.note}</span>}
                      <span>{s.kind === "*" ? "Every kind of finding" : kindLabel(s.kind)}</span>
                      <span>{!s.expires_at ? "for good" : expired ? "expired" : <span title={cellTitle(s.expires_at)}>until {formatDateTime(new Date(s.expires_at))}</span>}</span>
                      {s.created_by && <span>added by {s.created_by}</span>}
                    </span>
                  </span>
                </div>
                {edit && (
                  <span className="sec-row-act">
                    <button type="button" className="icon-btn" aria-label={`Stop skipping ${s.ip || s.actor}`} title="Remove" onClick={() => remove(s.id)}>
                      <Trash2 size={14} />
                    </button>
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

function SuppressModal({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [form, setForm] = useState({ kind: "*", match: "", days: "0", note: "" });
  const [busy, setBusy] = useState(false);
  const m = form.match.trim();
  const add = async () => {
    if (!m) return;
    const isIP = /^[0-9a-f.:]+(\/\d+)?$/i.test(m);
    setBusy(true);
    try {
      await securityApi.addSuppression({ kind: form.kind, ...(isIP ? { ip: m } : { actor: m }), note: form.note, days: Number(form.days) });
      onDone();
    } catch (e) {
      toast("err", errMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal
      narrow
      title="Skip an address or account"
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="btn primary" disabled={busy || !m} onClick={add}>
            {busy ? "Adding…" : "Add"}
          </button>
        </>
      }
    >
      <label className="field">
        <span>IP, CIDR range or account</span>
        <input className="input mono" autoFocus placeholder="203.0.113.7, 10.0.0.0/8 or an account" value={form.match} onChange={(e) => setForm({ ...form, match: e.target.value })} />
        <small className="sec-field-help">The detectors stop raising findings for it.</small>
      </label>
      <div className="sec-field-pair">
        <div className="field">
          <span>Kind of finding</span>
          <Select
            label="Kind"
            align="left"
            maxWidth={200}
            value={form.kind}
            onChange={(v) => setForm({ ...form, kind: v })}
            options={[{ value: "*", label: "Every kind" }, ...Object.entries(KINDS).map(([k, v]) => ({ value: k, label: v.label }))]}
          />
        </div>
        <div className="field">
          <span>How long</span>
          <Select label="How long" align="left" value={form.days} options={SUPPRESS_DAYS} onChange={(v) => setForm({ ...form, days: v })} />
        </div>
      </div>
      <label className="field">
        <span>Why (optional)</span>
        <input className="input" placeholder="Our uptime vendor's prober" value={form.note} maxLength={500} onChange={(e) => setForm({ ...form, note: e.target.value })} />
      </label>
    </Modal>
  );
}

function intelState(v: IntelDb | undefined): { tone: string; label: string; error?: string } {
  if (!v?.path) return { tone: "neutral", label: "Not set" };
  if (v.open) return { tone: "ok", label: "In use" };
  if (v.downloading) return { tone: "neutral", label: "Downloading…" };
  if (v.error || v.fetch_error) return { tone: "critical", label: "Failed", error: v.error || v.fetch_error };
  if (v.source === "url") return { tone: "neutral", label: "Waiting to download" };
  return { tone: "critical", label: "Couldn't open" };
}

/** Whether the location and network databases opened, and what each blocklist holds. */
export function IntelPanel({ className = "span-6" }: { className?: string }) {
  const { can } = useSession();
  const [refresh, setRefresh] = useState(0);
  const q = useQuery(`sec-intel-${refresh}`, (signal) => securityApi.intel(refresh > 0, signal));
  const d = q.data;
  const db = (label: string, what: string, icon: ReactNode, v: IntelDb | undefined) => {
    const st = intelState(v);
    return (
      <li>
        <div className="sec-row">
          <span className="sec-row-icon">{icon}</span>
          <span className="sec-row-main">
            <span className="sec-row-title" title={what}>
              {label}
            </span>
            {v?.path ? (
              <span className="sec-row-meta sec-line" title={v.path}>
                {v.updated && <span>downloaded {formatRelative(v.updated)}</span>}
                <span className="mono">{v.path}</span>
              </span>
            ) : (
              <span className="sec-row-meta sec-line">{what}</span>
            )}
            {st.error && <span className="sec-row-text bad">{st.error}</span>}
            {v?.open && v.fetch_error && <span className="sec-row-text bad">Last refresh failed: {v.fetch_error}</span>}
          </span>
          <span className="sec-row-aside">
            <span className={`sec-outcome ${st.tone}`}>{st.label}</span>
          </span>
        </div>
      </li>
    );
  };
  return (
    <section className={`panel ${className}`} aria-busy={q.loading || undefined}>
      {q.loading && <div className="progress" aria-hidden />}
      <header className="sec-head">
        <div className="sec-head-text">
          <div className="sec-head-title">
            <h3>Threat intelligence</h3>
            <InfoTip text="Findings get the place and network of their address; a listed address raises a finding one level." />
          </div>
          <p>
            Where the detectors look up an address. Set in <a href="#/settings?tab=server">Settings → Server → Threat intelligence</a>.
          </p>
        </div>
        {can("admin") && (
          <button type="button" className="btn ghost sm" onClick={() => setRefresh((n) => n + 1)} disabled={q.loading}>
            <RefreshCw size={14} />
            Fetch now
          </button>
        )}
      </header>
      {q.error && !d && <div className="sec-quiet error">{linkify(q.error.message)}</div>}
      {!d && !q.error && <div className="sec-quiet">Loading…</div>}
      {d && (
        <>
          <ul className="sec-list tight">
            {db("Location database", "Places on findings, new-location and impossible-travel checks.", <MapPin size={15} />, d.city)}
            {db("Network database", "The network and owner behind an address.", <Network size={15} />, d.asn)}
          </ul>
          <div className="sec-sub">
            <div className="sec-sub-label">
              Blocklists
              {d.fetched && <span title={cellTitle(d.fetched)}>fetched {formatRelative(d.fetched)}</span>}
            </div>
            {!d.blocklists?.length ? (
              <p className="sec-sub-none">None set. A blocklist raises findings from the addresses it names.</p>
            ) : (
              <ul className="sec-lists">
                {d.blocklists.map((b) => (
                  <li key={b.url}>
                    <span className={`sec-host-dot ${b.error ? "bad" : "ok"}`} aria-hidden />
                    <span className="sec-lists-name">{b.name}</span>
                    {b.error ? <span className="sec-lists-err">{b.error}</span> : <span className="sec-lists-n">{formatCount(b.entries, false)} entries</span>}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </>
      )}
    </section>
  );
}

/** Export the audit log as signed lines, and check an export. */
export function AuditExport() {
  const { resolved } = useApp();
  const toast = useToast();
  const [result, setResult] = useState<Awaited<ReturnType<typeof securityApi.verifyAudit>> | null>(null);
  const [busy, setBusy] = useState(false);
  const verify = async (file: File) => {
    setBusy(true);
    setResult(null);
    try {
      setResult(await securityApi.verifyAudit(await file.text()));
    } catch (e) {
      toast("err", errMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Section title="Audit export" text="Every line of an export hashes the one before it, and the last line signs the chain with this installation's key: a changed, removed or reordered line shows when you check it." />
      <div className="span-12 panel sec-export">
        <a className="btn" href={securityApi.auditExportUrl(resolved.from, resolved.to)} download>
          <Download size={14} />
          Export the range shown
        </a>
        <label className="btn">
          <ShieldCheck size={14} />
          {busy ? "Checking…" : "Check an export"}
          <input type="file" accept=".jsonl,.json,.txt" hidden onChange={(e) => e.target.files?.[0] && verify(e.target.files[0])} />
        </label>
        {result &&
          (result.valid ? (
            <span className="flag ok">
              Intact: {formatCount(result.entries ?? 0, false)} entries from {formatLogTime(result.from ?? "")} to {formatLogTime(result.to ?? "")}, exported by {result.exported_by || "—"}.
            </span>
          ) : (
            <span className="flag bad">
              Not intact{result.line ? ` at line ${result.line}` : ""}: {result.error}
            </span>
          ))}
      </div>
    </>
  );
}
