import { useState, type ReactNode } from "react";
import { Ban, Check, ChevronDown, ChevronRight, DoorOpen, Globe, LogOut, Package, Server, ShieldAlert, ShieldCheck, TriangleAlert, UserRound, type LucideIcon } from "lucide-react";
import { formatCount } from "../lib/format";
import { useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { useSession } from "../lib/team";
import { formatFull, formatLogTime, formatRelative } from "../lib/time";
import { kindLabel, securityApi, type Finding, type FindingSeverity, type Incident, type Outcome, type Posture, type PostureItem } from "../lib/security";
import { Drawer } from "../components/Modal";
import { InfoTip } from "../components/InfoTip";
import { Section } from "../components/Section";
import { useToast } from "../components/Toast";
import { linkify } from "../components/ErrorNotice";
import { BlockModal, BlockState, SevBadge } from "./Security.blocks";
import { SecEmpty, When, count } from "./Security.parts";

const OUTCOME: Record<Outcome, { label: string; tone: string }> = {
  succeeded: { label: "Got through", tone: "critical" },
  attempted: { label: "Tried", tone: "warning" },
  blocked: { label: "Blocked", tone: "ok" },
};

export function OutcomePill({ outcome }: { outcome: Outcome }) {
  return <span className={`sec-outcome ${OUTCOME[outcome].tone}`}>{OUTCOME[outcome].label}</span>;
}

function whoIcon(by: Incident["by"], size = 14) {
  if (by === "ip") return <Globe size={size} />;
  if (by === "host") return <Server size={size} />;
  return <UserRound size={size} />;
}

function incidentTitle(inc: Incident): string {
  const kinds = inc.kinds.map(kindLabel);
  return kinds.length <= 3 ? kinds.join(", ") : `${kinds.slice(0, 3).join(", ")} and ${kinds.length - 3} more`;
}

export function useIncidents() {
  const { resolved, tick } = useApp();
  return useQuery(`sec-incidents-${resolved.from.toISOString()}-${resolved.to.toISOString()}#${tick}`, (signal) => securityApi.incidents(resolved.from, resolved.to, signal));
}

export function usePosture() {
  const { tick } = useApp();
  return useQuery(`sec-posture#${tick}`, (signal) => securityApi.posture(signal));
}

export function useNeeds() {
  const { tick } = useApp();
  return useQuery(`sec-needs#${tick}`, (signal) => securityApi.needs(signal));
}

/** One incident as a row. With todo it leads with what to do about it, for the list of what needs you. */
function IncidentRow({ inc, onOpen, todo }: { inc: Incident; onOpen: (i: Incident) => void; todo?: boolean }) {
  const kinds = incidentTitle(inc);
  const steps = todo ? inc.steps.map((s) => s.text.replace(/\.$/, "")).join(". ") : "";
  return (
    <li>
      <button type="button" className={`sec-row${inc.open ? "" : " done"}`} onClick={() => onOpen(inc)}>
        <span className={`sec-tile ${OUTCOME[inc.outcome].tone}`}>{whoIcon(inc.by, 16)}</span>
        <span className="sec-row-main">
          <span className="sec-row-title">{inc.why[0] ?? kinds}</span>
          {inc.why.slice(1).map((w) => (
            <span key={w} className="sec-row-text">
              {w}
            </span>
          ))}
          {steps && (
            <span className="sec-row-text clamp">
              <span className="sec-row-label">To do</span>
              {steps}.
            </span>
          )}
          <span className="sec-row-meta">
            <span className="mono sec-row-who">{inc.value}</span>
            <span className={`sec-sevtext ${inc.severity}`}>{inc.severity}</span>
            {inc.why.length > 0 && <span>{kinds}</span>}
            <span>{count(inc.findings.length, "finding", "findings")}</span>
            {!inc.open && <span>Triaged</span>}
          </span>
        </span>
        <span className="sec-row-aside">
          <OutcomePill outcome={inc.outcome} />
          <When at={inc.last} />
          <ChevronRight size={14} className="sec-row-chev" />
        </span>
      </button>
    </li>
  );
}

/**
 * The first thing on the page: what got through and what is badly exposed in
 * the last 30 days, each a row that opens its details.
 */
export function NeedsYou({ q, onIncident }: { q: ReturnType<typeof useNeeds>; onIncident: (i: Incident) => void }) {
  const [exposed, setExposed] = useState<PostureItem | null>(null);
  const d = q.data;
  if (!d) {
    return (
      <section className="panel span-12 sec-attn" aria-busy={!q.error || undefined}>
        <div className="sec-quiet">{q.error ? linkify(q.error.message) : "Checking the last 30 days…"}</div>
      </section>
    );
  }
  const n = d.through.length + d.exposed.length;
  const calm = n === 0;
  const what = [
    d.through.length > 0 && count(d.through.length, "attack got through", "attacks got through"),
    d.exposed.length > 0 && count(d.exposed.length, "weak spot is badly exposed", "weak spots are badly exposed"),
  ].filter(Boolean);
  const quiet = d.tried + d.blocked + d.noise_addresses === 0;
  return (
    <section className={`panel span-12 sec-attn ${calm ? "ok" : "bad"}`}>
      <header className="sec-attn-head">
        <span className={`sec-tile lg ${calm ? "ok" : "critical"}`}>{calm ? <ShieldCheck size={18} /> : <TriangleAlert size={18} />}</span>
        <div>
          <h3 className="sec-attn-title">{calm ? "Nothing needs you" : `${n} thing${n === 1 ? " needs" : "s need"} you`}</h3>
          <p className="sec-attn-sub">{calm ? "No attack got through and nothing is badly exposed in the last 30 days." : `${what.join(" and ")} in the last 30 days.`}</p>
        </div>
      </header>
      {!calm && (
        <ul className="sec-list">
          {d.through.map((inc) => (
            <IncidentRow key={inc.key} inc={inc} onOpen={onIncident} todo />
          ))}
          {d.exposed.map((p) => (
            <li key={p.key}>
              <button type="button" className="sec-row" onClick={() => setExposed(p)}>
                <span className="sec-tile critical">
                  <ShieldAlert size={16} />
                </span>
                <span className="sec-row-main">
                  <span className="sec-row-title">{p.title}</span>
                  <span className="sec-row-text clamp">
                    <span className="sec-row-label">To do</span>
                    {p.fix}
                  </span>
                </span>
                <span className="sec-row-aside">
                  <span className="sec-outcome critical">Exposed</span>
                  <When at={p.last} />
                  <ChevronRight size={14} className="sec-row-chev" />
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <footer className="sec-foot">
        {quiet ? (
          <span>No attacks or scanning seen in the last 30 days.</span>
        ) : (
          <>
            <span>{calm ? "In the last 30 days" : "Also in the last 30 days"}</span>
            <ul className="sec-facts">
              <li>
                <strong>{formatCount(d.tried, false)}</strong> {d.tried === 1 ? "attack" : "attacks"} tried and failed
              </li>
              <li>
                <strong>{formatCount(d.blocked, false)}</strong> blocked
              </li>
              <li>
                <strong>{formatCount(d.noise_addresses, false)}</strong> {d.noise_addresses === 1 ? "address" : "addresses"} only scanning
              </li>
            </ul>
          </>
        )}
      </footer>
      {exposed && <PostureDrawer item={exposed} onClose={() => setExposed(null)} link />}
    </section>
  );
}

const OUTCOME_FILTERS: { key: Outcome | ""; label: string }[] = [
  { key: "", label: "All" },
  { key: "succeeded", label: "Got through" },
  { key: "attempted", label: "Tried" },
  { key: "blocked", label: "Blocked" },
];

/** Attacks grouped by who did them, the ones that worked first. */
export function IncidentsPanel({ q, onIncident, limit, className = "span-12" }: { q: ReturnType<typeof useIncidents>; onIncident: (i: Incident) => void; limit?: number; className?: string }) {
  const [all, setAll] = useState(false);
  const [outcome, setOutcome] = useState<Outcome | "">("");
  const list = q.data?.incidents ?? [];
  const matching = outcome ? list.filter((i) => i.outcome === outcome) : list;
  const shown = limit && !all ? matching.slice(0, limit) : matching;
  const noise = q.data?.noise;
  return (
    <section className={`panel ${className}`} aria-busy={q.loading || undefined}>
      {q.loading && <div className="progress" aria-hidden />}
      <header className="sec-head">
        <div className="sec-head-text">
          <div className="sec-head-title">
            <h3>Incidents</h3>
            <InfoTip text="Findings grouped by the address, account or host behind them, split after an hour of quiet. Got through means Visionary saw it work: a probe answered 2xx, a sign-in after the failed ones, an SSH login after a brute force, or a change after a risky sign-in." />
          </div>
          <p>Attacks in the selected time range, grouped by who did them. What worked comes first.</p>
        </div>
        {list.length > 0 && (
          <div className="segmented" role="radiogroup" aria-label="Outcome">
            {OUTCOME_FILTERS.map((f) => {
              const n = f.key ? list.filter((i) => i.outcome === f.key).length : list.length;
              return (
                <button type="button" key={f.key} role="radio" aria-checked={outcome === f.key} className={outcome === f.key ? "on" : ""} disabled={n === 0} onClick={() => setOutcome(f.key)}>
                  {f.label}
                  <span className="sec-seg-n">{n}</span>
                </button>
              );
            })}
          </div>
        )}
      </header>
      {q.error && !q.data && <div className="sec-quiet error">{linkify(q.error.message)}</div>}
      {!q.data && !q.error && <div className="sec-quiet">Loading…</div>}
      {q.data && list.length === 0 && (
        <SecEmpty icon={<ShieldCheck size={16} />} title="No incidents in this range">
          Nothing here was grouped into an attack. Pick a longer time range to look further back.
        </SecEmpty>
      )}
      {shown.length > 0 && (
        <ul className="sec-list">
          {shown.map((inc) => (
            <IncidentRow key={inc.key} inc={inc} onOpen={onIncident} />
          ))}
        </ul>
      )}
      {q.data && ((noise && noise.incidents > 0) || (limit !== undefined && matching.length > limit)) && (
        <footer className="sec-foot">
          {noise && noise.incidents > 0 && (
            <span>
              Left out as background noise: {count(noise.addresses, "address", "addresses")} that scanned or tried injections and never got a 2xx. Their {count(noise.findings, "finding is", "findings are")} under{" "}
              <a href="#/security?tab=findings">Findings</a>.
            </span>
          )}
          {limit !== undefined && matching.length > limit && (
            <button type="button" className="btn sm" onClick={() => setAll(!all)}>
              {all ? "Show fewer" : `Show all ${matching.length}`}
            </button>
          )}
        </footer>
      )}
    </section>
  );
}

/** One incident: why it counts, what to do, and the findings and activity behind it. */
export function IncidentDrawer({ incident, onClose, onFinding, onIP }: { incident: Incident; onClose: () => void; onFinding: (f: Finding) => void; onIP: (ip: string) => void }) {
  const { can } = useSession();
  const toast = useToast();
  const [blocking, setBlocking] = useState(false);
  const [blocked, setBlocked] = useState(incident.block);
  const from = new Date(new Date(incident.first).getTime() - 60_000);
  const to = new Date(new Date(incident.last).getTime() + 3_600_000);
  const filter = incident.by === "ip" ? { ip: incident.value } : incident.by === "host" ? { host: incident.value } : incident.by === "account" ? { actor: incident.value } : {};
  const findings = useQuery(`sec-inc-findings-${incident.key}`, (signal) => securityApi.findings(from, to, filter, signal));
  const ids = new Set(incident.findings);
  const own = (findings.data?.findings ?? []).filter((f) => ids.has(f.id));
  const lastFinding = incident.findings[incident.findings.length - 1];
  const endSessions = async (account: string) => {
    try {
      await securityApi.action(lastFinding, "end_sessions", { account });
      toast("ok", `Asked your webhook to end ${account}'s sessions.`);
    } catch (e) {
      toast("err", e instanceof Error ? e.message : String(e));
    }
  };
  return (
    <Drawer
      onClose={onClose}
      className="wide sec-drawer"
      title={
        <span style={{ display: "inline-flex", gap: 10, alignItems: "center" }}>
          <OutcomePill outcome={incident.outcome} />
          <span className="mono">{incident.value}</span>
        </span>
      }
    >
      <div className={`sec-verdict ${OUTCOME[incident.outcome].tone}`}>
        {incident.outcome === "succeeded" ? <TriangleAlert size={16} /> : <ShieldCheck size={16} />}
        <div>
          <strong>
            {incident.outcome === "succeeded" ? "It got through" : incident.outcome === "blocked" ? "Blocked" : "Tried, and nothing worked that Visionary can see"}
          </strong>
          {incident.why.length > 0 && (
            <ul className="sec-bullets">
              {incident.why.map((w) => (
                <li key={w}>{w}</li>
              ))}
            </ul>
          )}
        </div>
      </div>
      {blocked && <BlockState block={blocked} onChange={() => setBlocked(null)} />}
      {incident.steps.length > 0 && (
        <>
          <div className="section-label">What to do</div>
          <ol className="sec-todo">
            {incident.steps.map((st) => (
              <li key={st.text}>
                <span>{st.text}</span>
                {st.action === "block_ip" && can("admin") && !blocked && (
                  <button type="button" className="btn sm" onClick={() => setBlocking(true)}>
                    <Ban size={14} />
                    Block
                  </button>
                )}
                {st.action === "end_sessions" && can("admin") && st.target && (
                  <button type="button" className="btn sm" onClick={() => endSessions(st.target!)}>
                    <LogOut size={14} />
                    End sessions
                  </button>
                )}
              </li>
            ))}
          </ol>
          {blocking && !blocked && incident.by === "ip" && (
            <BlockModal
              address={incident.value}
              findingId={lastFinding}
              reason={incident.why[0] ?? incidentTitle(incident)}
              onClose={() => setBlocking(false)}
              onDone={(b) => {
                setBlocking(false);
                setBlocked(b);
              }}
            />
          )}
        </>
      )}
      <div className="section-label">Details</div>
      <dl className="kv">
        <dt>When</dt>
        <dd>
          {formatFull(new Date(incident.first))} to {formatFull(new Date(incident.last))}
        </dd>
        <dt>What</dt>
        <dd>{incident.kinds.map(kindLabel).join(", ")}</dd>
        {incident.hosts.length > 0 && (
          <>
            <dt>Hosts</dt>
            <dd className="mono">{incident.hosts.join(", ")}</dd>
          </>
        )}
        {incident.accounts.length > 0 && (
          <>
            <dt>Accounts</dt>
            <dd className="mono">{incident.accounts.join(", ")}</dd>
          </>
        )}
      </dl>
      {incident.by === "ip" && (
        <div className="sec-actions">
          <button type="button" className="btn" onClick={() => onIP(incident.value)}>
            <Globe size={14} />
            Everything from this IP
          </button>
        </div>
      )}
      <div className="section-label">Findings</div>
      {findings.error && <div className="panel-state error">{linkify(findings.error.message)}</div>}
      {!findings.data && !findings.error && <div className="panel-state">Loading…</div>}
      <ul className="sec-incident-findings">
        {own.map((f) => (
          <li key={f.id}>
            <button type="button" className="sec-incident" onClick={() => onFinding(f)}>
              <SevBadge severity={f.severity} />
              <span className="sec-incident-main">
                <span>{kindLabel(f.kind)}</span>
                <span className="dim">{f.summary || f.target}</span>
              </span>
              <span className="mono dim">{formatLogTime(f.created_at)}</span>
            </button>
          </li>
        ))}
      </ul>
    </Drawer>
  );
}

const SEVERITIES: FindingSeverity[] = ["critical", "warning", "info"];
const SEV_LABEL: Record<FindingSeverity, string> = { critical: "Critical", warning: "Warning", info: "Info" };

interface Area {
  key: string;
  label: string;
  icon: LucideIcon;
  kinds: string[];
  text: string;
}

const AREAS: Area[] = [
  {
    key: "exposed",
    label: "Exposed to the internet",
    icon: DoorOpen,
    kinds: ["exposed_path", "debug_endpoint", "anonymous_change"],
    text: "Scanner paths that answered, debug routes reachable from outside and changes that work without signing in. Read from your traffic over the last 7 days.",
  },
  { key: "packages", label: "Vulnerable packages", icon: Package, kinds: ["vulnerable_package"], text: "The packages your services report, looked up on osv.dev." },
  { key: "sites", label: "Websites", icon: Globe, kinds: ["missing_headers", "tls_expiry", "no_tls"], text: "Security headers and certificates of the sites your uptime checks watch." },
  {
    key: "hosts",
    label: "Hosts and containers",
    icon: Server,
    kinds: ["updates_pending", "container_privileged", "container_root", "port_opened"],
    text: "Pending security updates, privileged or root containers and newly opened ports, from the host agent.",
  },
];

const OTHER: Area = { key: "other", label: "Other", icon: ShieldAlert, kinds: [], text: "Weak spots that fit none of the groups above." };

function areaOf(kind: string): Area {
  return AREAS.find((a) => a.kinds.includes(kind)) ?? OTHER;
}

/** When an area was last checked, or why it has not been. off means its result can't be trusted as clean. */
function areaCheck(area: Area, p: Posture): { off: boolean; text: ReactNode } | null {
  if (area.key === "packages") {
    if (!p.osv_enabled) {
      return {
        off: true,
        text: (
          <>
            Package checks are off. Turn them on in <a href="#/settings?tab=server">Settings → Server → Threat intelligence</a>.
          </>
        ),
      };
    }
    if (!p.osv_checked) return { off: true, text: "Checked every 6 hours once your services report their packages. An older SDK needs an update first." };
    return { off: false, text: `Last checked ${formatRelative(p.osv_checked)}.` };
  }
  if (area.key === "sites") {
    if (!p.headers_checked) return { off: true, text: "Checked hourly once an uptime check watches a URL." };
    return { off: false, text: `Last checked ${formatRelative(p.headers_checked)}.` };
  }
  return null;
}

const OPEN_AREAS = "visionary.posture.open";

function openAreas(): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(OPEN_AREAS) || "[]");
    return Array.isArray(v) ? v.filter((k): k is string => typeof k === "string") : [];
  } catch {
    return [];
  }
}

function PostureArea({ area, items, total, posture, onOpen }: { area: Area; items: PostureItem[]; total: number; posture: Posture; onOpen: (i: PostureItem) => void }) {
  const check = areaCheck(area, posture);
  const worst = SEVERITIES.find((s) => items.some((i) => i.severity === s)) ?? "info";
  const Icon = area.icon;
  const [shown, setShown] = useState(() => openAreas().includes(area.key));
  const folds = items.length > 0;
  const open = folds && shown;
  const toggle = () => {
    const now = !shown;
    setShown(now);
    try {
      localStorage.setItem(OPEN_AREAS, JSON.stringify(now ? [...openAreas(), area.key] : openAreas().filter((k) => k !== area.key)));
    } catch {
      // private mode: the choice lasts until the page reloads
    }
  };
  return (
    <section className="panel span-12">
      <header className={`sec-head${open ? "" : " bare"}${folds ? " folds" : ""}`} onClick={folds ? toggle : undefined}>
        <span className="sec-tile">
          <Icon size={16} />
        </span>
        <div className="sec-head-text">
          <div className="sec-head-title">
            <h3>{area.label}</h3>
          </div>
          <p>
            {area.text} {check?.text}
          </p>
        </div>
        {total > 0 ? (
          <span className={`sec-outcome ${worst === "info" ? "neutral" : worst}`}>{formatCount(total, false)} to fix</span>
        ) : check?.off ? (
          <span className="sec-outcome neutral">Not checked yet</span>
        ) : (
          <span className="sec-outcome ok">
            <Check size={13} />
            Nothing found
          </span>
        )}
        {folds && (
          <button
            type="button"
            className="icon-btn sec-fold"
            aria-expanded={open}
            aria-label={`${open ? "Hide" : "Show"} ${area.label}`}
            onClick={(e) => {
              e.stopPropagation();
              toggle();
            }}
          >
            <ChevronDown size={15} className={open ? "" : "shut"} />
          </button>
        )}
      </header>
      {open && (
        <ul className="sec-list">
          {items.map((it) => (
            <li key={it.key}>
              <button type="button" className="sec-row sec-px-row" onClick={() => onOpen(it)}>
                <SevBadge severity={it.severity} />
                <span className="sec-row-main">
                  <span className="sec-row-title">{it.title}</span>
                  <span className="sec-row-text clamp">{it.fix}</span>
                </span>
                <span className="sec-row-aside">
                  <When at={it.last} />
                  <ChevronRight size={14} className="sec-row-chev" />
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

/** Weak spots that stay until fixed, grouped by where they are. A row opens its fix. */
export function PosturePanel({ q }: { q: ReturnType<typeof usePosture> }) {
  const [severity, setSeverity] = useState<FindingSeverity | "">("");
  const [open, setOpen] = useState<PostureItem | null>(null);
  const d = q.data;
  const items = d?.items ?? [];
  const present = SEVERITIES.filter((s) => items.some((i) => i.severity === s));
  const active = severity && present.includes(severity) ? severity : "";
  const order = (a: PostureItem, b: PostureItem) => SEVERITIES.indexOf(a.severity) - SEVERITIES.indexOf(b.severity) || (b.last ?? "").localeCompare(a.last ?? "");
  const areas = [...AREAS, OTHER]
    .map((area) => {
      const all = items.filter((i) => areaOf(i.kind) === area);
      return { area, all, shown: all.filter((i) => !active || i.severity === active).sort(order) };
    })
    .filter((a) => (a.area === OTHER ? a.all.length > 0 : true))
    .filter((a) => !active || a.shown.length > 0);
  return (
    <>
      <div className="span-12 sec-px-top">
        <Section title="Weak spots" text="What is weak right now, not what happened. Each one stays here until it is fixed. Open one for how to fix it." />
        {present.length > 1 && (
          <div className="segmented" role="radiogroup" aria-label="Severity">
            <button type="button" role="radio" aria-checked={active === ""} className={active === "" ? "on" : ""} onClick={() => setSeverity("")}>
              All
              <span className="sec-seg-n">{items.length}</span>
            </button>
            {present.map((s) => (
              <button type="button" key={s} role="radio" aria-checked={active === s} className={active === s ? "on" : ""} onClick={() => setSeverity(s)}>
                {SEV_LABEL[s]}
                <span className="sec-seg-n">{items.filter((i) => i.severity === s).length}</span>
              </button>
            ))}
          </div>
        )}
      </div>
      {!d && (
        <section className="panel span-12" aria-busy={!q.error || undefined}>
          {q.loading && <div className="progress" aria-hidden />}
          <div className={`sec-quiet${q.error ? " error" : ""}`}>{q.error ? linkify(q.error.message) : "Loading…"}</div>
        </section>
      )}
      {d && areas.map((a) => <PostureArea key={a.area.key} area={a.area} items={a.shown} total={a.all.length} posture={d} onOpen={setOpen} />)}
      {open && <PostureDrawer item={open} onClose={() => setOpen(null)} />}
    </>
  );
}

/** One weak spot: how to fix it, what it covers and since when. */
export function PostureDrawer({ item, onClose, link }: { item: PostureItem; onClose: () => void; link?: boolean }) {
  const vulns = (item.detail?.vulns as string[] | undefined) ?? [];
  const services = (item.detail?.services as string[] | undefined)?.filter(Boolean) ?? [];
  return (
    <Drawer
      onClose={onClose}
      className="sec-drawer"
      title={
        <span style={{ display: "inline-flex", gap: 10, alignItems: "center" }}>
          <SevBadge severity={item.severity} />
          <span>{areaOf(item.kind).label}</span>
        </span>
      }
    >
      <p className="sec-summary">{item.title}</p>
      <div className="section-label">How to fix it</div>
      <p className="sec-fix">{item.fix}</p>
      {vulns.length > 0 && (
        <>
          <div className="section-label">Known vulnerabilities</div>
          <ul className="sec-vulns">
            {vulns.map((v) => (
              <li key={v} className="mono">
                {v}
              </li>
            ))}
          </ul>
        </>
      )}
      <div className="section-label">Details</div>
      <dl className="kv">
        {item.target && (
          <>
            <dt>Where</dt>
            <dd className="mono">{item.target}</dd>
          </>
        )}
        {services.length > 0 && services.join() !== item.target && (
          <>
            <dt>{services.length === 1 ? "Service" : "Services"}</dt>
            <dd className="mono">{services.join(", ")}</dd>
          </>
        )}
        <dt>What it is</dt>
        <dd>{kindLabel(item.kind)}</dd>
        {item.since && (
          <>
            <dt>First seen</dt>
            <dd>{formatFull(new Date(item.since))}</dd>
          </>
        )}
        {item.last && (
          <>
            <dt>Last seen</dt>
            <dd>{formatFull(new Date(item.last))}</dd>
          </>
        )}
      </dl>
      {link && (
        <div className="sec-actions">
          <a className="btn" href="#/security?tab=posture" onClick={onClose}>
            <ShieldAlert size={14} />
            Every weak spot
          </a>
        </div>
      )}
    </Drawer>
  );
}
