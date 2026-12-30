import { useCallback, useEffect, useMemo, useState, type FormEvent, type ReactNode } from "react";
import { Box, Check, Circle, Clock, EarthLock, LayoutDashboard, List, Pause, Pencil, Pentagon, Play, Plus, Search, Server, Trash2, TriangleAlert, Undo2, X } from "lucide-react";
import { accessApi, hasPlaces, inForce, targetKey, targetName, type AccessCheck, type AccessMode, type AccessRule, type AccessSpec, type AccessTarget, type AccessView } from "../lib/access";
import { api } from "../lib/api";
import { CONTINENTS } from "../lib/continents";
import { formatCount } from "../lib/format";
import { auditLabel } from "../lib/security";
import { useSession, type AuditEntry, type AuditPage } from "../lib/team";
import { formatFull, formatRelative } from "../lib/time";
import { load, save, useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { AreaMap, sizeLabel, type Region } from "../components/AreaMap";
import { useConfirm } from "../components/Confirm";
import { ErrorNotice } from "../components/ErrorNotice";
import { Drawer, Modal } from "../components/Modal";
import { Section } from "../components/Section";
import { Select } from "../components/Select";
import { useToast } from "../components/Toast";
import { RefreshControl, TopBar } from "../components/Toolbar";
import { useChartTokens } from "../components/VizView";
import { WorldView } from "../components/WorldView";
import { DatabaseSetup } from "./Locations";
import { Switch } from "./Settings.profiling";
import "./Access.css";

const VISIONARY: AccessTarget = { kind: "visionary" };

const regions = new Intl.DisplayNames(["en"], { type: "region" });

const sentence = (s = "") => s.charAt(0).toUpperCase() + s.slice(1);

const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.max(0, Math.floor(s % 60))).padStart(2, "0")}`;

const nameOf = (code: string, names: Map<string, string>) => names.get(code) ?? regions.of(code) ?? code;

function listNames(codes: string[], names: Map<string, string>, max = 4): string {
  const all = codes.map((c) => nameOf(c, names));
  return all.length > max ? `${all.slice(0, max).join(", ")} and ${all.length - max} more` : all.join(", ");
}

const areaName = (a: Region, i: number) => a.name || `${a.type === "circle" ? "Circle" : "Area"} ${i + 1}`;

function listAreas(areas: Region[]): string {
  return areas.length > 3 ? `${areas.length} drawn areas` : areas.map(areaName).join(", ");
}

const placesOf = (spec: AccessSpec, names: Map<string, string>, max?: number) => (spec.areas?.length ? listAreas(spec.areas) : listNames(spec.countries, names, max));

const says = (spec: AccessSpec, names: Map<string, string>, max?: number) => `${spec.mode === "only" ? "Allows only" : "Blocks"} ${placesOf(spec, names, max)}`;

const draftKey = (s: AccessSpec) =>
  JSON.stringify([s.mode, [...s.countries].sort(), (s.areas ?? []).map((a) => [a.name ?? "", a.type, a.lat ?? 0, a.lon ?? 0, a.km ?? 0, a.points ?? []]), !!s.open]);

const KIND: Record<AccessTarget["kind"], { icon: typeof Server; label: string; covers: string }> = {
  visionary: {
    icon: LayoutDashboard,
    label: "Dashboard, API and status page",
    covers: "The dashboard, its API and the status page. Refused visitors get no answer at all, so their browser says the site can't be reached.",
  },
  host: {
    icon: Server,
    label: "Machine, every port",
    covers: "Every port of the machine, SSH included, whoever tries to sign in. Open connections and the machine's own outgoing ones keep working.",
  },
  container: {
    icon: Box,
    label: "Container",
    covers: "The ports this container publishes. A container behind a reverse proxy shares the proxy's ports: restrict the proxy's container instead.",
  },
};

type Tone = "online" | "stale" | "offline" | "off";

function ruleState(r: AccessRule, paused: boolean): { label: string; tone: Tone; detail?: string } {
  if (paused && hasPlaces(r.confirmed)) return { label: "Paused", tone: "stale", detail: "Everyone can connect until the rules are resumed." };
  if (r.state === "error") return { label: "Not applied", tone: "offline", detail: sentence(r.detail) };
  if (r.undone && !inForce(r)) return { label: "Undone", tone: "off", detail: "Nobody kept it in time, so it was rolled back. Everyone can connect." };
  if (r.state === "idle") return { label: "Not in force", tone: "off", detail: sentence(r.detail) };
  if (r.state === "waiting") return { label: "Applying", tone: "stale", detail: r.detail ?? "Waiting for the machine to apply it." };
  if (r.on_trial) return { label: "On trial", tone: "stale" };
  return { label: "In force", tone: "online", detail: r.undone ? "The last change was undone, so the rule before it is back." : undefined };
}

type Run = (what: Promise<AccessView>, done: string) => Promise<boolean>;

/** Which places may reach Visionary, a machine or a container */
export function Access() {
  const { can } = useSession();
  const { tick } = useApp();
  const toast = useToast();
  const confirm = useConfirm();
  const [n, setN] = useState(0);
  const [saved, setSaved] = useState<AccessView>();
  const [shown, setShown] = useState<AccessView>();
  const [editing, setEditing] = useState<AccessTarget | "new" | null>(null);
  const admin = can("admin");
  const q = useQuery(admin ? `access-${tick}-${n}` : null, (signal) => accessApi.view(signal));
  useEffect(() => setShown(q.data), [q.data]);
  useEffect(() => {
    if (saved) setShown(saved);
  }, [saved]);
  const view = shown;
  const busy = !!view && (view.preparing || view.rules.some((r) => r.on_trial || r.state === "waiting"));
  useEffect(() => {
    if (!busy) return;
    const id = window.setInterval(() => setN((x) => x + 1), 4000);
    return () => window.clearInterval(id);
  }, [busy]);

  const names = useMemo(() => new Map((view?.countries ?? []).map((c) => [c.code, c.name])), [view?.countries]);
  const run: Run = async (what, done) => {
    try {
      setSaved(await what);
      toast("ok", done);
      return true;
    } catch (e) {
      toast("err", sentence((e as Error).message));
      setN((x) => x + 1);
      return false;
    }
  };
  const [switching, setSwitching] = useState(false);
  const pause = async () => {
    setSwitching(true);
    if (view?.paused) await run(accessApi.resume(), "Resumed. The rules are in force again.");
    else await run(accessApi.pause(), "Paused. Everyone can connect.");
    setSwitching(false);
  };
  const remove = async (r: AccessRule) => {
    const ok = await confirm({
      title: `Remove the rule for ${targetName(r)}?`,
      message: `${targetName(r)} stops refusing anyone because of this rule. Other rules stay as they are.`,
      confirm: "Remove",
      danger: true,
    });
    if (ok) await run(accessApi.remove(r.id), "Removed.");
  };
  const closeEditor = useCallback(() => setEditing(null), []);
  const canAdd = !!view?.enabled && !view.off;

  return (
    <>
      <TopBar
        title="Access"
        section="Security"
        actions={
          <>
            {view && !view.off && (view.paused || view.rules.some(inForce)) && (
              <button
                type="button"
                className="btn"
                disabled={switching}
                title={view.paused ? "Put the kept rules back in force" : "Let everyone connect until you resume. A rule on trial is undone"}
                onClick={pause}
              >
                {view.paused ? <Play size={14} /> : <Pause size={14} />}
                {view.paused ? "Resume rules" : "Pause rules"}
              </button>
            )}
            {canAdd && (
              <button type="button" className="btn primary" onClick={() => setEditing("new")}>
                <Plus size={14} />
                New rule
              </button>
            )}
            <RefreshControl busy={q.loading} />
          </>
        }
      />
      <div className="content">
        {!admin && <div className="panel-state">Only an admin can see and change who may connect.</div>}
        {q.error && <ErrorNotice title="Could not load access rules" error={q.error} style={{ marginBottom: 12 }} />}
        {admin && !view && !q.error && <div className="panel-state">Loading…</div>}
        {view && !view.enabled && (
          <DatabaseSetup
            canAdmin
            title="Get a location database to restrict access by country"
            text="Visionary works out which addresses belong to a country from a GeoLite2 or DB-IP file on your own server. Addresses are never sent anywhere."
            onReady={() => setN((x) => x + 1)}
          />
        )}
        {view && (view.enabled || view.rules.length > 0) && (
          <>
            <Warnings view={view} />
            {view.rules.filter((r) => r.on_trial).map((r) => (
              <Trial key={r.id} rule={r} names={names} run={run} onEnd={() => setN((x) => x + 1)} />
            ))}
            <div className="grid">
              <Section
                title="Rules"
                text={`One rule for Visionary, and one for each machine or container you restrict. A new or changed rule runs on trial for ${Math.round(view.trial_s / 60)} minutes and is undone unless you keep it, so a mistake can't lock you out.`}
              />
              <div className="span-12">
                {view.rules.length === 0 ? (
                  <div className="acc-empty">
                    <span className="acc-empty-icon">
                      <EarthLock size={20} aria-hidden />
                    </span>
                    <strong>No rules, so everyone can connect</strong>
                    <span>Block countries you never expect visitors from, or allow only the ones you work in.</span>
                    {canAdd && (
                      <button type="button" className="btn primary" onClick={() => setEditing("new")}>
                        <Plus size={14} />
                        New rule
                      </button>
                    )}
                  </div>
                ) : (
                  <ul className="acc-cards">
                    {view.rules.map((r) => (
                      <RuleCard key={r.id} rule={r} paused={view.paused} names={names} canEdit={canAdd} onEdit={() => setEditing({ kind: r.kind, host: r.host, container: r.container })} onRemove={() => remove(r)} />
                    ))}
                  </ul>
                )}
              </div>
              <Section title="Addresses" text="Test where an address would land before someone tells you they can't get in, and keep the addresses no rule may ever refuse." />
              <CheckAddress view={view} />
              <Allowed view={view} onSaved={() => setN((x) => x + 1)} />
              <Section title="History" text="Every rule tried, kept, undone or removed, and every pause, with who did it." />
              <History names={names} stamp={`${tick}-${n}`} />
            </div>
          </>
        )}
      </div>
      {editing && view && <Editor view={view} names={names} run={run} initial={editing === "new" ? null : editing} onClose={closeEditor} />}
    </>
  );
}

type Level = "countries" | "areas";

const LEVEL_KEY = "va.access.level";

function Warnings({ view }: { view: AccessView }) {
  const notes: string[] = [];
  if (view.off) notes.push("Every country rule is off, because VISIONARY_ACCESS_RULES=false is set on the server. Remove it and restart to use them again.");
  if (view.paused && !view.off) notes.push("The rules are paused, so everyone can connect. Resume them in the top bar.");
  if (view.you.hidden) notes.push("Visionary is behind a proxy it isn't set to trust, so it can't see where anyone is. Turn on Behind a trusted proxy in Settings → Server → Proxy and access. Until then no rule can be added, so you can't lock yourself out.");
  else if (view.you.proxied && view.rules.some((r) => r.kind === "visionary" && inForce(r)))
    notes.push("Visionary is behind a proxy. It refuses blocked countries without a word, but the proxy may then answer with its own error page. Help shows how to make it stay silent too.");
  return (
    <>
      {notes.map((t) => (
        <div key={t} className="notice acc-note">
          <TriangleAlert size={16} />
          <div>{t}</div>
        </div>
      ))}
    </>
  );
}

function Trial({ rule, names, run, onEnd }: { rule: AccessRule; names: Map<string, string>; run: Run; onEnd: () => void }) {
  const [ends, setEnds] = useState(() => Date.now() + (rule.left_s ?? 0) * 1000);
  const [left, setLeft] = useState(rule.left_s ?? 0);
  const [busy, setBusy] = useState(false);
  useEffect(() => setEnds(Date.now() + (rule.left_s ?? 0) * 1000), [rule.left_s]);
  useEffect(() => {
    const step = () => setLeft(Math.max(0, (ends - Date.now()) / 1000));
    step();
    const id = window.setInterval(step, 500);
    return () => window.clearInterval(id);
  }, [ends]);
  const over = left <= 0;
  useEffect(() => {
    if (!over) return;
    const id = window.setTimeout(onEnd, 1000);
    return () => window.clearTimeout(id);
  }, [over]);

  const act = async (what: Promise<AccessView>, done: string) => {
    setBusy(true);
    await run(what, done);
    setBusy(false);
  };
  const before = hasPlaces(rule.confirmed) ? "the rule before it comes back" : "the rule is removed";
  const check =
    rule.state === "waiting"
      ? (rule.detail ?? "Waiting for the machine to apply it…")
      : rule.state === "error"
        ? sentence(rule.detail)
        : rule.state === "idle"
          ? sentence(rule.detail)
          : rule.kind === "visionary"
            ? "You are still connected, so it works for you. Check with anyone else who needs to get in."
            : rule.kind === "host"
              ? "Now open a new SSH session to the machine. If that works, keep the rule."
              : "Now check the container still answers for the people who need it.";
  return (
    <section className="panel acc-trial" role="status">
      <div className="acc-clock">
        <Clock size={16} />
        <strong className="mono">{clock(left)}</strong>
      </div>
      <div className="acc-trial-text">
        <strong>On trial: {targetName(rule)}.</strong> {says(rule.trial, names)}. When the time is up, {before}, unless you keep it.
        <div className={rule.state === "error" ? "flag bad" : "dim"}>{check}</div>
      </div>
      <div className="acc-actions">
        <button type="button" className="btn" disabled={busy} onClick={() => act(accessApi.undo(rule.id), "Undone.")}>
          <Undo2 size={14} />
          Undo now
        </button>
        <button type="button" className="btn primary" disabled={busy || over || rule.state === "waiting" || rule.state === "error"} onClick={() => act(accessApi.confirm(rule.id), "Kept. The rule stays until you remove it.")}>
          <Check size={14} />
          Keep it
        </button>
      </div>
    </section>
  );
}

const SHOWN_PLACES = 8;

function RuleCard({ rule, paused, names, canEdit, onEdit, onRemove }: { rule: AccessRule; paused: boolean; names: Map<string, string>; canEdit: boolean; onEdit: () => void; onRemove: () => void }) {
  const spec = inForce(rule) ?? rule.trial;
  const st = ruleState(rule, paused);
  const kind = KIND[rule.kind];
  const Icon = kind.icon;
  const places = spec.areas?.length ? spec.areas.map(areaName) : spec.countries.map((c) => nameOf(c, names)).sort((a, b) => a.localeCompare(b));
  const name = rule.kind === "visionary" ? "Visionary" : rule.kind === "host" ? rule.host : rule.container;
  return (
    <li className={`acc-card ${st.tone === "off" ? "is-off" : ""}`}>
      <div className="acc-card-top">
        <span className={`acc-card-icon ${st.tone}`}>
          <Icon size={16} aria-hidden />
        </span>
        <div className="acc-card-id">
          <span className="acc-card-name" title={targetName(rule)}>
            {name}
          </span>
          <span className="dim">{rule.kind === "container" ? `Container on ${rule.host}` : kind.label}</span>
        </div>
        <span className={`acc-status ${st.tone}`}>{st.label}</span>
      </div>
      <div className="acc-card-rule">
        <span className="acc-card-label">{spec.mode === "only" ? "Allows only" : "Blocks"}</span>
        <div className="acc-chips" title={places.length > SHOWN_PLACES ? places.join(", ") : undefined}>
          {places.slice(0, SHOWN_PLACES).map((p) => (
            <span key={p} className="pill">
              {p}
            </span>
          ))}
          {places.length > SHOWN_PLACES && <span className="pill acc-more">+{places.length - SHOWN_PLACES} more</span>}
        </div>
      </div>
      <dl className="acc-card-facts">
        {rule.kind === "visionary" && (
          <>
            <dt>Status page and data collection</dt>
            <dd>{spec.open ? "Open to everyone" : "Follow the rule"}</dd>
          </>
        )}
        <dt>Last change</dt>
        <dd title={rule.updated_at ? formatFull(new Date(rule.updated_at)) : undefined}>
          {rule.updated_at ? formatRelative(rule.updated_at) : "Unknown"}
          {rule.updated_by ? ` by ${rule.updated_by}` : ""}
        </dd>
      </dl>
      {st.detail && <div className={`acc-card-detail ${st.tone === "offline" ? "offline" : ""}`}>{st.detail}</div>}
      <div className="acc-card-foot">
        <button type="button" className="btn sm" disabled={!canEdit} onClick={onEdit}>
          <Pencil size={13} />
          {rule.undone && !inForce(rule) ? "Try again" : "Change"}
        </button>
        <button type="button" className="icon-btn" aria-label={`Remove the rule for ${targetName(rule)}`} title="Remove" onClick={onRemove}>
          <Trash2 size={14} />
        </button>
      </div>
    </li>
  );
}

function Group({ title, note, children }: { title: string; note?: ReactNode; children: ReactNode }) {
  return (
    <section className="acc-group">
      <header>
        <h3>{title}</h3>
        {note && <span className="dim">{note}</span>}
      </header>
      {children}
    </section>
  );
}

/** The side panel that adds a rule or changes the one a target has */
function Editor({ view, names, run, initial, onClose }: { view: AccessView; names: Map<string, string>; run: Run; initial: AccessTarget | null; onClose: () => void }) {
  const tokens = useChartTokens();
  const targets = useMemo(
    () => [
      { value: targetKey(VISIONARY), label: "Visionary itself", target: VISIONARY },
      ...view.hosts.flatMap((h) => [
        { value: targetKey({ kind: "host", host: h.host }), label: `Machine: ${h.host}`, target: { kind: "host", host: h.host } as AccessTarget },
        ...h.containers.map((c) => {
          const t: AccessTarget = { kind: "container", host: h.host, container: c.name };
          return { value: targetKey(t), label: `Container: ${c.name} on ${h.host}`, target: t };
        }),
      ]),
    ],
    [view.hosts],
  );
  const [target, setTarget] = useState<AccessTarget>(() => {
    if (initial) return initial;
    const taken = new Set(view.rules.map(targetKey));
    return targets.find((t) => !taken.has(t.value))?.target ?? VISIONARY;
  });
  const [mode, setMode] = useState<AccessMode>("block");
  const [level, setLevel] = useState<Level>(() => (load<Level>(LEVEL_KEY, "countries") === "areas" ? "areas" : "countries"));
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [shape, setShape] = useState<"globe" | "map">("globe");
  const [areas, setAreas] = useState<Region[]>([]);
  const [open, setOpen] = useState(false);
  const [find, setFind] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => save(LEVEL_KEY, level), [level]);
  const key = targetKey(target);
  const rule = view.rules.find((r) => targetKey(r) === key);
  const stored = rule ? (inForce(rule) ?? (rule.undone ? rule.trial : null)) : null;
  const storedKey = stored ? draftKey(stored) : "";

  useEffect(() => {
    setMode(stored?.mode || "block");
    setPicked(new Set(stored?.countries ?? []));
    setAreas(stored?.areas ?? []);
    if (stored) setLevel(stored.areas?.length ? "areas" : "countries");
    setOpen(!!stored?.open);
  }, [key, storedKey]);

  const toggle = useCallback((code: string) => {
    setPicked((old) => {
      const next = new Set(old);
      if (!next.delete(code)) next.add(code);
      return next;
    });
  }, []);
  const known = names.size > 0;
  const refused = useCallback((code: string) => picked.size > 0 && picked.has(code) !== (mode === "only"), [picked, mode]);
  const colorOf = useCallback(
    (code: string) => {
      if (picked.size === 0 || (known && !names.has(code))) return null;
      if (refused(code)) return tokens.status.critical;
      return mode === "only" ? tokens.status.good : null;
    },
    [picked, refused, mode, tokens, names, known],
  );

  const host = view.hosts.find((h) => h.host === target.host);
  const blocked = host && host.state !== "ok" ? (host.detail ?? "This machine's agent can't apply rules.") : "";
  const you = view.you;
  const drawn = level === "areas";
  const spec: AccessSpec = useMemo(
    () => ({ mode, countries: drawn ? [] : [...picked], areas: drawn ? areas : undefined, open: target.kind === "visionary" && open }),
    [mode, drawn, picked, areas, open, target.kind],
  );
  const chosen = hasPlaces(spec);
  const mine = useVerdict("", drawn ? spec : null);
  const self = !you.private && !you.hidden && (drawn ? !!mine?.refused : refused(you.country));
  const same = !!rule && !rule.undone && draftKey(spec) === storedKey;
  const setName = (i: number, name: string) => setAreas((s) => s.map((r, j) => (j === i ? { ...r, name: name || undefined } : r)));
  const needle = find.trim().toLowerCase();
  const list = view.countries.filter((c) => c.name.toLowerCase().includes(needle) || c.code.toLowerCase() === needle);
  const chips = [...picked].map((code) => ({ code, name: nameOf(code, names) })).sort((a, b) => a.name.localeCompare(b.name));
  const continents = useMemo(() => CONTINENTS.map((c) => ({ name: c.name, codes: c.codes.filter((code) => names.has(code)) })).filter((c) => c.codes.length > 0), [names]);
  const toggleAll = (codes: string[]) =>
    setPicked((old) => {
      const next = new Set(old);
      const all = codes.every((c) => next.has(c));
      for (const c of codes) all ? next.delete(c) : next.add(c);
      return next;
    });
  const minutes = Math.round(view.trial_s / 60);

  const submit = async () => {
    setBusy(true);
    const ok = await run(accessApi.try(target, spec), `On trial for ${minutes} minutes. Keep it once you know it works.`);
    setBusy(false);
    if (ok) onClose();
  };

  const stop = blocked
    ? blocked
    : you.hidden
      ? "Visionary can't see where anyone is yet. See the note on the page."
      : view.paused
        ? "The rules are paused. Resume them to try a change."
        : view.preparing
          ? "Still reading the location database."
          : !chosen
            ? drawn
              ? "Draw at least one area on the map."
              : "Choose at least one country."
            : self
              ? "This would lock you out."
              : same
                ? "This is the rule already in force. Change something to try it."
                : "";

  return (
    <Drawer title={rule ? `Change the rule for ${targetName(target)}` : "New rule"} onClose={onClose} className="acc-drawer">
      <div className="acc-editor">
        <div className="acc-map">
          <div className="acc-map-head">
            <div className="segmented" role="radiogroup" aria-label="How to choose places">
              <button type="button" role="radio" aria-checked={!drawn} className={!drawn ? "on" : ""} onClick={() => setLevel("countries")}>
                Countries
              </button>
              <button type="button" role="radio" aria-checked={drawn} className={drawn ? "on" : ""} onClick={() => setLevel("areas")}>
                Draw areas
              </button>
            </div>
            {!drawn && (
              <div className="segmented" role="radiogroup" aria-label="View">
                {(["globe", "map"] as const).map((m) => (
                  <button key={m} type="button" role="radio" aria-checked={shape === m} className={shape === m ? "on" : ""} onClick={() => setShape(m)}>
                    {m === "globe" ? "Globe" : "Map"}
                  </button>
                ))}
              </div>
            )}
          </div>
          <div className="acc-map-box">
            {drawn ? (
              <AreaMap key={key} shapes={areas} onChange={setAreas} mode={mode} mark={you.located ? { lat: you.lat, lon: you.lon, out: self } : null} />
            ) : (
              <WorldView
                mode={shape}
                tokens={tokens}
                colorOf={colorOf}
                cities={NO_CITIES}
                selected={you.country || null}
                onPick={toggle}
                pickAny={known ? (code) => names.has(code) : () => false}
                label="access by country. The countries list does the same with check boxes."
                height={420}
                tip={(hit) => {
                  if (hit.kind !== "country") return null;
                  return (
                    <>
                      <strong>{names.get(hit.code) ?? hit.name}</strong>
                      <div className="dim">
                        {known && !names.has(hit.code) ? "Not in the location database" : picked.size === 0 ? "Allowed. Click to choose" : refused(hit.code) ? "Blocked" : "Allowed"}
                        {hit.code === you.country ? " · you are here" : ""}
                      </div>
                    </>
                  );
                }}
              />
            )}
          </div>
          <div className="loc-legend">
            <span className="loc-key">
              <span className="loc-swatch" style={{ background: tokens.status.critical }} aria-hidden />
              Blocked
            </span>
            <span className="loc-key">
              <span className={`loc-swatch ${mode === "only" ? "" : "none"}`} style={mode === "only" ? { background: tokens.status.good } : undefined} aria-hidden />
              Allowed
            </span>
            {drawn && you.located && <span className="loc-key">Dot: where you are, {you.place || you.name}</span>}
            {!drawn && you.country && <span className="loc-key">Outlined: where you are, {you.name || you.country}</span>}
          </div>
          {drawn && <p className="acc-hint">Countries are more reliable: cities are often placed wrongly, and a phone can show up in another city. Draw areas generously.</p>}
        </div>

        <div className="acc-form">
          <Group title="Applies to">
            {initial ? (
              <div className="acc-target">
                <strong>{targetName(target)}</strong>
              </div>
            ) : (
              <Select label="Applies to" align="left" value={key} maxWidth={360} onChange={(v) => setTarget(targets.find((t) => t.value === v)?.target ?? VISIONARY)} options={targets} />
            )}
            <p className="acc-hint">{KIND[target.kind].covers}</p>
            {!initial && rule && <p className="acc-hint">It already has a rule, shown here. Trying this replaces it.</p>}
          </Group>

          <Group title="What to do">
            <div className="segmented acc-wide" role="radiogroup" aria-label="What to do with the chosen places">
              <button type="button" role="radio" aria-checked={mode === "block"} className={mode === "block" ? "on" : ""} onClick={() => setMode("block")}>
                Block these
              </button>
              <button type="button" role="radio" aria-checked={mode === "only"} className={mode === "only" ? "on" : ""} onClick={() => setMode("only")}>
                Allow only these
              </button>
            </div>
            <p className="acc-hint">
              {mode === "block"
                ? "Everywhere else stays allowed."
                : drawn
                  ? "Everywhere else is refused. An address known only by its country gets in if you cover any place there; addresses the database can't place are refused."
                  : "Everywhere else is refused, and so are addresses the location database can't place."}
            </p>
          </Group>

          {drawn ? (
            <Group
              title="Areas"
              note={
                <>
                  {formatCount(areas.length)} drawn
                  <button type="button" className="btn sm" disabled={areas.length === 0} onClick={() => setAreas([])}>
                    Clear
                  </button>
                </>
              }
            >
              {areas.length === 0 ? (
                <p className="acc-hint">Draw an area or a circle on the map.</p>
              ) : (
                <ul className="acc-areas">
                  {areas.map((r, i) => (
                    <li key={i}>
                      {r.type === "circle" ? <Circle size={14} /> : <Pentagon size={14} />}
                      <div>
                        <input className="input" value={r.name ?? ""} placeholder={areaName({ ...r, name: undefined }, i)} maxLength={80} aria-label={`Name of area ${i + 1}`} onChange={(e) => setName(i, e.target.value)} />
                        <span className="dim">{sizeLabel(r)}</span>
                      </div>
                      <button type="button" className="icon-btn" aria-label={`Delete area ${i + 1}`} onClick={() => setAreas((s) => s.filter((_, j) => j !== i))}>
                        <Trash2 size={14} />
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </Group>
          ) : (
            <Group
              title="Countries"
              note={
                <>
                  {formatCount(picked.size)} chosen
                  <button type="button" className="btn sm" disabled={picked.size === 0} onClick={() => setPicked(new Set())}>
                    Clear
                  </button>
                </>
              }
            >
              {chips.length > 0 && (
                <div className="acc-chips acc-chosen">
                  {chips.map((c) => (
                    <span key={c.code} className="pill acc-chip">
                      {c.name}
                      <button type="button" aria-label={`Remove ${c.name}`} onClick={() => toggle(c.code)}>
                        <X size={11} />
                      </button>
                    </span>
                  ))}
                </div>
              )}
              <div className="acc-presets" role="group" aria-label="Whole continents">
                {continents.map((c) => {
                  const on = c.codes.every((code) => picked.has(code));
                  return (
                    <button key={c.name} type="button" className={`acc-preset ${on ? "on" : ""}`} aria-pressed={on} title={`${on ? "Remove" : "Add"} all ${c.codes.length} countries`} onClick={() => toggleAll(c.codes)}>
                      {on && <Check size={12} />}
                      {c.name}
                    </button>
                  );
                })}
              </div>
              <label className="acc-find">
                <Search size={14} />
                <input className="input" type="search" placeholder="Find a country" aria-label="Find a country" value={find} onChange={(e) => setFind(e.target.value)} />
              </label>
              <div className="acc-list">
                {view.preparing && <div className="acc-list-note">Reading the location database… This takes up to a minute the first time.</div>}
                {list.map((c) => (
                  <label key={c.code} className="acc-country">
                    <input type="checkbox" checked={picked.has(c.code)} onChange={() => toggle(c.code)} />
                    <span>{c.name}</span>
                    {c.code === you.country && <span className="dim">you are here</span>}
                  </label>
                ))}
                {!view.preparing && list.length === 0 && <div className="acc-list-note">No country matches.</div>}
              </div>
            </Group>
          )}

          {target.kind === "visionary" && (
            <Group title="Status page and data collection">
              <div className="acc-option">
                <Switch on={open} label="Keep the status page and data collection open to everyone" onChange={setOpen} />
                <div>
                  <strong>{open ? "Open to everyone" : "Follow the rule"}</strong>
                  <p className="acc-hint">
                    {open
                      ? "Anyone can open the status page and send data, wherever they are. Blocked places can then tell there is a server here."
                      : "Blocked places can't open the status page. Data sent with a valid key still gets in from anywhere."}
                  </p>
                </div>
              </div>
            </Group>
          )}

          <Group title="Try an address">
            <TryAddress spec={chosen ? spec : null} />
          </Group>
        </div>
      </div>

      <footer className="acc-editor-foot">
        <div className="acc-summary">
          <strong>{chosen ? `${mode === "only" ? "Allow only" : "Block"} ${placesOf(spec, names)}` : "Nothing chosen yet"}</strong>
          {self && (
            <span className="flag bad">
              You are in {(drawn && you.place) || you.name || "an unknown place"}. Choose differently, or add {you.ip} to Always allowed.
            </span>
          )}
          {!self && you.private && chosen && (
            <span className="dim">
              You are on a private address, so Visionary can't tell where you are. Make sure this lets {target.kind === "visionary" ? "you in from outside" : "you reach the machine"} before you keep it.
            </span>
          )}
          {!self && stop && <span className={blocked ? "flag bad" : "dim"}>{stop}</span>}
          {!stop && <span className="dim">Runs for {minutes} minutes, then is undone unless you keep it.</span>}
        </div>
        <button type="button" className="btn" onClick={onClose}>
          Cancel
        </button>
        <button type="button" className="btn primary" disabled={busy || !!stop} onClick={submit}>
          <EarthLock size={14} />
          {busy ? "Starting…" : `Try it for ${minutes} minutes`}
        </button>
      </footer>
    </Drawer>
  );
}

const NO_CITIES: never[] = [];

/** What a draft would do with an address, empty for the person asking */
function useVerdict(ip: string | null, spec: AccessSpec | null): AccessCheck | null {
  const [out, setOut] = useState<AccessCheck | null>(null);
  const key = ip === null || !spec || !hasPlaces(spec) ? null : JSON.stringify([ip, spec]);
  useEffect(() => {
    setOut(null);
    if (key === null) return;
    const ctrl = new AbortController();
    const id = window.setTimeout(() => {
      accessApi
        .check(ip!, spec!, ctrl.signal)
        .then(setOut)
        .catch(() => undefined);
    }, 250);
    return () => {
      ctrl.abort();
      window.clearTimeout(id);
    };
  }, [key]);
  return out;
}

const looksLikeAddress = (s: string) => /^[0-9.]{7,}$|:.*:/.test(s);

function Verdict({ v }: { v: AccessCheck }) {
  return (
    <span className={`acc-status ${v.refused ? "offline" : "online"}`}>
      {v.refused ? <X size={12} /> : <Check size={12} />}
      {v.refused ? "Blocked" : "Allowed"}
    </span>
  );
}

/** Tests an address against the draft in the editor */
function TryAddress({ spec }: { spec: AccessSpec | null }) {
  const [ip, setIp] = useState("");
  const typed = ip.trim();
  const v = useVerdict(looksLikeAddress(typed) ? typed : null, spec);
  return (
    <div className="acc-try">
      <input className="input mono" value={ip} onChange={(e) => setIp(e.target.value)} placeholder="203.0.113.9" aria-label="Address to try against this rule" disabled={!spec} spellCheck={false} />
      {!spec && <p className="acc-hint">Choose places first, then type an address to see what this rule would do with it.</p>}
      {spec && !v && <p className="acc-hint">Type an address to see what this rule would do with it, before you try it for real.</p>}
      {v && (
        <div className="acc-verdict">
          <Verdict v={v} />
          <span>
            {v.place || "Place unknown"}
            {v.why ? <span className="dim"> · {sentence(v.why)}</span> : null}
          </span>
        </div>
      )}
    </div>
  );
}

/** Tests an address against every rule in force */
function CheckAddress({ view }: { view: AccessView }) {
  const rules = view.rules.filter(inForce);
  const [ip, setIp] = useState("");
  const [busy, setBusy] = useState(false);
  const [out, setOut] = useState<{ ip: string; rows: { rule: AccessRule; check: AccessCheck }[] } | { error: string } | null>(null);
  const typed = ip.trim();
  const run = async (addr: string) => {
    if (!looksLikeAddress(addr)) return setOut({ error: "That doesn't look like an IPv4 or IPv6 address." });
    setBusy(true);
    try {
      const rows = await Promise.all(rules.map(async (rule) => ({ rule, check: await accessApi.check(addr, inForce(rule)!) })));
      setOut({ ip: addr, rows });
    } catch (err) {
      setOut({ error: sentence((err as Error).message) });
    } finally {
      setBusy(false);
    }
  };
  const mine = view.you.ip && !view.you.hidden ? view.you.ip : "";
  const result = out && "rows" in out ? out : null;
  const refusing = result?.rows.filter((r) => r.check.refused) ?? [];
  const first = result?.rows[0]?.check;
  // One rule says it all in the summary; several get a line each
  const reasons = result && result.rows.length === 1 && first?.why ? sentence(first.why) : "";
  return (
    <section className="panel span-6 acc-panel">
      <header className="panel-head">
        <h3 className="panel-title">Check an address</h3>
      </header>
      <div className="acc-panel-body">
        <p className="acc-hint">For someone who says they can't get in, or an address you saw in the logs.</p>
        <form
          className="acc-check"
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            void run(typed);
          }}
        >
          <input className="input mono" value={ip} onChange={(e) => setIp(e.target.value)} placeholder="203.0.113.9" aria-label="Address to check" spellCheck={false} disabled={rules.length === 0} />
          <button type="submit" className="btn primary" disabled={busy || rules.length === 0 || !typed}>
            {busy ? "Checking…" : "Check"}
          </button>
        </form>
        {rules.length === 0 ? (
          <p className="acc-hint">No rule is in force, so every address gets in.</p>
        ) : (
          mine &&
          mine !== result?.ip && (
            <p className="acc-hint">
              You are on <span className="mono">{mine}</span>.{" "}
              <button
                type="button"
                className="acc-link"
                disabled={busy}
                onClick={() => {
                  setIp(mine);
                  void run(mine);
                }}
              >
                Check it
              </button>
            </p>
          )
        )}
        {out && "error" in out && <p className="flag bad">{out.error}</p>}
        {result && (
          <div className={`acc-result ${refusing.length ? "bad" : "ok"}`} role="status">
            <span className="acc-result-icon">{refusing.length ? <X size={16} /> : <Check size={16} />}</span>
            <div className="acc-result-text">
              <strong>
                <span className="mono">{result.ip}</span>{" "}
                {refusing.length === 0
                  ? "gets in"
                  : result.rows.length === 1
                    ? "is refused"
                    : refusing.length === result.rows.length
                      ? "is refused everywhere"
                      : `is refused by ${refusing.length} of ${result.rows.length} rules`}
              </strong>
              <span>{[first?.place, reasons].filter(Boolean).join(" · ") || "Not in the location database"}</span>
            </div>
          </div>
        )}
        {result && result.rows.length > 1 && (
          <ul className="acc-check-rows">
            {result.rows.map(({ rule, check: c }) => (
              <li key={rule.id}>
                <span title={targetName(rule)}>{targetName(rule)}</span>
                {c.why && <span className="dim">{sentence(c.why)}</span>}
                <Verdict v={c} />
              </li>
            ))}
          </ul>
        )}
        {result && view.paused && <p className="acc-hint">The rules are paused, so this address gets in until they are resumed.</p>}
      </div>
    </section>
  );
}

const allowList = (s: string) => [...new Set(s.split(/[\s,]+/).map((v) => v.trim()).filter(Boolean))];

function Allowed({ view, onSaved }: { view: AccessView; onSaved: () => void }) {
  const toast = useToast();
  const [entry, setEntry] = useState("");
  const [busy, setBusy] = useState(false);
  const [listing, setListing] = useState(false);
  const close = useCallback(() => setListing(false), []);
  const saved = allowList(view.allow);
  const store = async (list: string[], done: string) => {
    setBusy(true);
    try {
      await accessApi.setAllowed(list.join(", "));
      toast("ok", done);
      setEntry("");
      onSaved();
    } catch (e) {
      toast("err", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const adding = allowList(entry).filter((v) => !saved.includes(v));
  const add = (e: FormEvent) => {
    e.preventDefault();
    if (adding.length === 0) return setEntry("");
    const wrong = adding.find((v) => !looksLikeAddress(v.split("/")[0]) || !/^[^/]+(\/\d{1,3})?$/.test(v));
    if (wrong) return toast("err", `${wrong} is not an address or a range such as 198.51.100.0/24.`);
    void store([...saved, ...adding], adding.length === 1 ? `${adding[0]} is always allowed now.` : `${adding.length} addresses are always allowed now.`);
  };
  const mine = view.you.ip && !view.you.hidden && !view.you.private && !saved.includes(view.you.ip) ? view.you.ip : "";
  return (
    <section className="panel span-6 acc-panel">
      <header className="panel-head">
        <h3 className="panel-title">Always allowed</h3>
        <span className="dim acc-count">{saved.length === 0 ? "None added" : `${formatCount(saved.length)} added`}</span>
      </header>
      <div className="acc-panel-body">
        <p className="acc-hint">No rule ever refuses these. Add your office, your VPN and servers of yours in a country you block.</p>
        {saved.length > 0 && (
          <ul className="acc-allow">
            {saved.map((ip) => (
              <li key={ip}>
                <span className="mono">{ip}</span>
                <span className="dim">{ip.includes("/") ? "range" : "address"}</span>
                <button type="button" className="icon-btn" aria-label={`Stop always allowing ${ip}`} title="Remove" disabled={busy} onClick={() => void store(saved.filter((v) => v !== ip), `${ip} follows the rules again.`)}>
                  <X size={14} />
                </button>
              </li>
            ))}
          </ul>
        )}
        <form className="acc-check" onSubmit={add}>
          <input className="input mono" value={entry} onChange={(e) => setEntry(e.target.value)} placeholder="203.0.113.7 or 198.51.100.0/24" aria-label="Address or range to always allow" spellCheck={false} />
          <button type="submit" className="btn primary" disabled={busy || !entry.trim()}>
            <Plus size={14} />
            Add
          </button>
        </form>
        {mine && (
          <p className="acc-hint">
            You are on <span className="mono">{mine}</span>.{" "}
            <button type="button" className="acc-link" disabled={busy} onClick={() => void store([...saved, mine], `${mine} is always allowed now.`)}>
              Add it
            </button>
          </p>
        )}
        <div className="acc-auto">
          <p className="acc-hint">Never refused without being added: private addresses, the Visionary server, and the recent addresses of admins and agents.</p>
          <button type="button" className="btn sm" onClick={() => setListing(true)}>
            <List size={14} />
            See whitelisted IPs ({formatCount(saved.length + view.peers.length)})
          </button>
        </div>
      </div>
      {listing && (
        <Modal title="Whitelisted IPs" narrow onClose={close}>
          <div className="acc-peers" tabIndex={0} role="region" aria-label="Whitelisted IPs">
            <ul>
              {saved.map((ip) => (
                <li key={ip}>
                  <span className="mono">{ip}</span>
                  <span className="dim">added by hand</span>
                </li>
              ))}
              {view.peers.map((p) => (
                <li key={p.kind + p.ip}>
                  <span className="mono">{p.ip}</span>
                  <span className="dim">
                    {p.kind === "admin" ? "admin" : "agent"}
                    {p.who ? ` ${p.who}` : ""}
                  </span>
                </li>
              ))}
              {saved.length + view.peers.length === 0 && <li className="dim">None yet</li>}
            </ul>
          </div>
        </Modal>
      )}
    </section>
  );
}

const HISTORY_PAGE = 20;

const HISTORY_TONE: Record<string, Tone> = {
  "access.rule_tried": "stale",
  "access.rule_confirmed": "online",
  "access.rule_undone": "off",
  "access.rule_removed": "offline",
  "access.paused": "stale",
  "access.resumed": "online",
};

/** What the rule said at the time, from the audit entry's detail */
function historyText(e: AuditEntry, names: Map<string, string>): string {
  const d = (e.detail ?? {}) as { mode?: string; countries?: string[]; areas?: number };
  if (!d.mode) return "";
  const places = d.areas ? `${d.areas} drawn ${d.areas === 1 ? "area" : "areas"}` : listNames(d.countries ?? [], names, 6);
  return places ? `${d.mode === "only" ? "Allow only" : "Block"} ${places}` : "";
}

function History({ names, stamp }: { names: Map<string, string>; stamp: string }) {
  const url = (before?: number) => `/api/team/audit?action=access&limit=${HISTORY_PAGE}${before ? `&before=${before}` : ""}`;
  const q = useQuery(`access-history-${stamp}`, (signal) => api<AuditPage>(url(), { signal }));
  const [older, setOlder] = useState<AuditEntry[]>([]);
  const [more, setMore] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (!q.data) return;
    setOlder([]);
    setMore(q.data.more);
  }, [q.data]);
  const entries = [...(q.data?.entries ?? []), ...older];
  const loadMore = async () => {
    const last = entries[entries.length - 1];
    if (!last) return;
    setBusy(true);
    try {
      const page = await api<AuditPage>(url(last.id));
      setOlder((old) => [...old, ...page.entries]);
      setMore(page.more);
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="panel span-12 acc-panel" aria-busy={q.loading || undefined}>
      {q.error && <ErrorNotice title="Could not load the history" error={q.error} />}
      {q.data && entries.length === 0 && <div className="acc-list-note">Nothing has been changed yet.</div>}
      {entries.length > 0 && (
        <ul className="acc-history">
          {entries.map((e) => {
            const text = historyText(e, names);
            return (
              <li key={e.id}>
                <span className={`acc-dot ${HISTORY_TONE[e.action] ?? "off"}`} aria-hidden />
                <div className="acc-history-what">
                  <span>
                    <strong>{auditLabel(e.action).replace(/^Access /, "").replace(/^./, (c) => c.toUpperCase())}</strong>
                    {e.target ? ` · ${e.target}` : ""}
                  </span>
                  {text && <span className="dim">{text}</span>}
                </div>
                <span className="acc-history-who">{e.user_name || "System"}</span>
                <span className="dim acc-history-when" title={formatFull(new Date(e.created_at))}>
                  {formatRelative(e.created_at)}
                </span>
              </li>
            );
          })}
        </ul>
      )}
      {more && (
        <div className="acc-history-more">
          <button type="button" className="btn sm" disabled={busy} onClick={loadMore}>
            {busy ? "Loading…" : "Show older"}
          </button>
        </div>
      )}
    </section>
  );
}
