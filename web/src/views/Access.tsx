import { useCallback, useEffect, useMemo, useState } from "react";
import { Check, Circle, Clock, EarthLock, List, Pause, Pentagon, Play, Search, Trash2, TriangleAlert, Undo2 } from "lucide-react";
import { accessApi, hasPlaces, inForce, targetKey, targetName, type AccessCheck, type AccessMode, type AccessRule, type AccessSpec, type AccessTarget, type AccessView } from "../lib/access";
import { formatCount } from "../lib/format";
import { useSession } from "../lib/team";
import { load, save, useApp } from "../lib/state";
import { useQuery } from "../lib/useQuery";
import { AreaMap, sizeLabel, type Region } from "../components/AreaMap";
import { useConfirm } from "../components/Confirm";
import { ErrorNotice } from "../components/ErrorNotice";
import { Modal } from "../components/Modal";
import { Select } from "../components/Select";
import { useToast } from "../components/Toast";
import { RefreshControl, TopBar } from "../components/Toolbar";
import { useChartTokens } from "../components/VizView";
import { WorldView } from "../components/WorldView";
import { DatabaseSetup } from "./Locations";
import "./Access.css";

const VISIONARY: AccessTarget = { kind: "visionary" };

const regions = new Intl.DisplayNames(["en"], { type: "region" });

const sentence = (s = "") => s.charAt(0).toUpperCase() + s.slice(1);

const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.max(0, Math.floor(s % 60))).padStart(2, "0")}`;

function listNames(codes: string[], names: Map<string, string>, max = 4): string {
  const all = codes.map((c) => names.get(c) ?? regions.of(c) ?? c);
  return all.length > max ? `${all.slice(0, max).join(", ")} and ${all.length - max} more` : all.join(", ");
}

function listAreas(areas: Region[]): string {
  const named = areas.map((a, i) => a.name || `${a.type === "circle" ? "circle" : "area"} ${i + 1}`);
  return named.length > 3 ? `${named.length} drawn areas` : named.join(", ");
}

const placesOf = (spec: AccessSpec, names: Map<string, string>, max?: number) => (spec.areas?.length ? listAreas(spec.areas) : listNames(spec.countries, names, max));

const says = (spec: AccessSpec, names: Map<string, string>, max?: number) => `${spec.mode === "only" ? "Allows only" : "Blocks"} ${placesOf(spec, names, max)}`;

const draftKey = (s: AccessSpec) =>
  JSON.stringify([s.mode, [...s.countries].sort(), (s.areas ?? []).map((a) => [a.name ?? "", a.type, a.lat ?? 0, a.lon ?? 0, a.km ?? 0, a.points ?? []]), !!s.open]);

/** Which places may reach Visionary, a machine or a container, picked on the map */
export function Access() {
  const { can } = useSession();
  const { tick } = useApp();
  const toast = useToast();
  const [n, setN] = useState(0);
  const [saved, setSaved] = useState<AccessView>();
  const [shown, setShown] = useState<AccessView>();
  const [level, setLevel] = useState<Level>(() => (load<Level>(LEVEL_KEY, "countries") === "areas" ? "areas" : "countries"));
  useEffect(() => save(LEVEL_KEY, level), [level]);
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
  const run = async (what: Promise<AccessView>, done: string) => {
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
            {view?.enabled && (
              <div className="segmented" role="radiogroup" aria-label="How to choose places">
                <button type="button" role="radio" aria-checked={level === "countries"} className={level === "countries" ? "on" : ""} onClick={() => setLevel("countries")}>
                  Countries
                </button>
                <button type="button" role="radio" aria-checked={level === "areas"} className={level === "areas" ? "on" : ""} onClick={() => setLevel("areas")}>
                  Draw areas
                </button>
              </div>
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
            title="Set a location database to restrict access by country"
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
              {view.enabled && <Editor view={view} names={names} run={run} level={level} setLevel={setLevel} />}
              <Rules view={view} names={names} run={run} />
              <Allowed view={view} onSaved={() => setN((x) => x + 1)} />
            </div>
          </>
        )}
      </div>
    </>
  );
}

type Level = "countries" | "areas";

const LEVEL_KEY = "va.access.level";

type Run = (what: Promise<AccessView>, done: string) => Promise<boolean>;

function Warnings({ view }: { view: AccessView }) {
  const notes: string[] = [];
  if (view.off) notes.push("Every country rule is off, because VISIONARY_ACCESS_RULES=false is set on the server. Remove it and restart to use them again.");
  if (view.paused && !view.off) notes.push("The rules are paused, so everyone can connect. Resume them in the top bar.");
  if (view.you.hidden) notes.push("Visionary is behind a proxy it isn't set to trust, so it can't see where anyone is. Turn on Behind a trusted proxy in Settings → Server → Sessions. Until then no rule can be added, so you can't lock yourself out.");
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

function Editor({ view, names, run, level, setLevel }: { view: AccessView; names: Map<string, string>; run: Run; level: Level; setLevel: (l: Level) => void }) {
  const tokens = useChartTokens();
  const [target, setTarget] = useState<AccessTarget>(VISIONARY);
  const [mode, setMode] = useState<AccessMode>("block");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [shape, setShape] = useState<"globe" | "map">("globe");
  const [areas, setAreas] = useState<Region[]>([]);
  const [open, setOpen] = useState(false);
  const [find, setFind] = useState("");
  const [busy, setBusy] = useState(false);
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
  useEffect(() => {
    const onEdit = (e: Event) => setTarget((e as CustomEvent<AccessTarget>).detail);
    window.addEventListener("access-edit", onEdit);
    return () => window.removeEventListener("access-edit", onEdit);
  }, []);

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

  const targets = [
    { value: targetKey(VISIONARY), label: "Visionary itself", target: VISIONARY },
    ...view.hosts.flatMap((h) => [
      { value: targetKey({ kind: "host", host: h.host }), label: `Machine: ${h.host}`, target: { kind: "host", host: h.host } as AccessTarget },
      ...h.containers.map((c) => {
        const t: AccessTarget = { kind: "container", host: h.host, container: c.name };
        return { value: targetKey(t), label: `Container: ${c.name} on ${h.host}`, target: t };
      }),
    ]),
  ];
  const host = view.hosts.find((h) => h.host === target.host);
  const blocked = host && host.state !== "ok" ? host.detail : "";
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
  const about: Record<AccessTarget["kind"], string> = {
    visionary: "The dashboard, its API and the status page. Refused visitors get no answer at all, so their browser says the site can't be reached.",
    host: "Every port of the machine, SSH included, whoever tries to sign in. Open connections and the machine's own outgoing ones keep working.",
    container: "The ports this container publishes. A container behind a reverse proxy shares the proxy's ports: restrict the proxy's container instead.",
  };
  const list = view.countries.filter((c) => c.name.toLowerCase().includes(find.trim().toLowerCase()) || c.code.toLowerCase() === find.trim().toLowerCase());
  if (!find.trim()) list.sort((a, b) => Number(picked.has(b.code)) - Number(picked.has(a.code)));

  const submit = async () => {
    setBusy(true);
    await run(accessApi.try(target, spec), `On trial for ${Math.round(view.trial_s / 60)} minutes. Keep it once you know it works.`);
    setBusy(false);
  };

  return (
    <>
      <section className="panel span-8">
        <header className="panel-head loc-head">
          <h3 className="panel-title">Who may connect</h3>
          {!drawn && (
            <div className="segmented" role="radiogroup" aria-label="View">
              {(["globe", "map"] as const).map((m) => (
                <button key={m} type="button" role="radio" aria-checked={shape === m} className={shape === m ? "on" : ""} onClick={() => setShape(m)}>
                  {m === "globe" ? "Globe" : "Map"}
                </button>
              ))}
            </div>
          )}
        </header>
        <div className="acc-choose">
          <Select label="Restrict" align="left" value={key} maxWidth={340} onChange={(v) => setTarget(targets.find((t) => t.value === v)?.target ?? VISIONARY)} options={targets} />
          <div className="segmented" role="radiogroup" aria-label="What to do with the chosen places">
            <button type="button" role="radio" aria-checked={mode === "block"} className={mode === "block" ? "on" : ""} onClick={() => setMode("block")}>
              Block these
            </button>
            <button type="button" role="radio" aria-checked={mode === "only"} className={mode === "only" ? "on" : ""} onClick={() => setMode("only")}>
              Allow only these
            </button>
          </div>
          <p className="dim">{about[target.kind]}</p>
        </div>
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
            height={440}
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
        <div className="loc-legend">
          <span className="loc-key">
            <span className="loc-swatch" style={{ background: tokens.status.critical }} aria-hidden />
            Blocked
          </span>
          {drawn && you.located && <span className="loc-key">Dot: where you are, {you.place || you.name}</span>}
          <span className="loc-key">
            <span className={`loc-swatch ${mode === "only" ? "" : "none"}`} style={mode === "only" ? { background: tokens.status.good } : undefined} aria-hidden />
            Allowed
          </span>
          {!drawn && you.country && <span className="loc-key">Outlined: where you are, {you.name || you.country}</span>}
        </div>
      </section>
      <section className="panel span-4 acc-side">
        <header className="panel-head">
          <h3 className="panel-title">{drawn ? "Areas" : "Countries"}</h3>
          <span className="dim">
            {formatCount(drawn ? areas.length : picked.size)} {drawn ? "drawn" : "chosen"}
          </span>
          <button type="button" className="btn sm" disabled={!chosen} onClick={() => (drawn ? setAreas([]) : setPicked(new Set()))}>
            Clear
          </button>
        </header>
        {drawn ? (
          <div className="acc-list">
            {areas.length === 0 && <div className="panel-state">Draw an area or a circle on the map.</div>}
            <ul className="acc-areas">
              {areas.map((r, i) => (
                <li key={i}>
                  {r.type === "circle" ? <Circle size={14} /> : <Pentagon size={14} />}
                  <div>
                    <input className="input" value={r.name ?? ""} placeholder={`${r.type === "circle" ? "Circle" : "Area"} ${i + 1}`} maxLength={80} aria-label={`Name of area ${i + 1}`} onChange={(e) => setName(i, e.target.value)} />
                    <span className="dim">{sizeLabel(r)}</span>
                  </div>
                  <button type="button" className="icon-btn" aria-label={`Delete area ${i + 1}`} onClick={() => setAreas((s) => s.filter((_, j) => j !== i))}>
                    <Trash2 size={14} />
                  </button>
                </li>
              ))}
            </ul>
          </div>
        ) : (
          <>
            <label className="acc-find">
              <Search size={14} />
              <input className="input" type="search" placeholder="Find a country" aria-label="Find a country" value={find} onChange={(e) => setFind(e.target.value)} />
            </label>
            <div className="acc-list">
              {view.preparing && <div className="panel-state">Reading the location database… This takes up to a minute the first time.</div>}
              {list.map((c) => (
                <label key={c.code} className="acc-country">
                  <input type="checkbox" checked={picked.has(c.code)} onChange={() => toggle(c.code)} />
                  <span>{c.name}</span>
                  {c.code === you.country && <span className="dim">you are here</span>}
                </label>
              ))}
              {!view.preparing && list.length === 0 && <div className="panel-state">No country matches.</div>}
            </div>
          </>
        )}
        <footer className="acc-foot">
          <p>
            {!chosen ? (drawn ? "Nothing drawn yet." : "Choose countries on the map or in the list.") : `${mode === "only" ? "Allow only" : "Block"} ${placesOf(spec, names)}.`}
            {mode === "only" && chosen && <span className="dim"> {drawn ? "An address known only by its country gets in if you cover any place there. Unknown addresses are refused." : "Addresses the database can't place are refused too."}</span>}
          </p>
          {drawn && <p className="dim">Countries are more reliable: cities are often placed wrongly, and a phone can show up in another city. Draw areas generously.</p>}
          {target.kind === "visionary" && (
            <label className="acc-open">
              <input type="checkbox" checked={open} onChange={(e) => setOpen(e.target.checked)} />
              <span>
                Keep the status page and data collection open
                <span className="dim"> for everyone. Attackers can then see there is a server here. Off, only data sent with a valid key still gets in.</span>
              </span>
            </label>
          )}
          <TryAddress spec={chosen ? spec : null} />
          {blocked && <p className="flag bad">{blocked}</p>}
          {self && <p className="flag bad">That would lock you out: you are in {(drawn && you.place) || you.name || "an unknown place"}. Choose differently, or add {you.ip} to Always allowed.</p>}
          {you.private && chosen && (
            <p className="dim">
              You are on a private address, so Visionary can't tell where you are. Make sure this rule lets {target.kind === "visionary" ? "you in from outside" : "you reach the machine"} before you keep it.
            </p>
          )}
          <button type="button" className="btn primary" disabled={busy || view.paused || !chosen || self || !!blocked || you.hidden || view.preparing || same} onClick={submit}>
            <EarthLock size={14} />
            {busy ? "Starting…" : view.paused ? "Rules are paused" : same ? "In force" : `Try it for ${Math.round(view.trial_s / 60)} minutes`}
          </button>
        </footer>
      </section>
    </>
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

function TryAddress({ spec }: { spec: AccessSpec | null }) {
  const [ip, setIp] = useState("");
  const typed = ip.trim();
  const valid = /^[0-9.]{7,}$|:.*:/.test(typed);
  const v = useVerdict(valid ? typed : null, spec);
  return (
    <div className="acc-try">
      <input className="input" value={ip} onChange={(e) => setIp(e.target.value)} placeholder="Try an address: 203.0.113.9" aria-label="Address to try against this rule" disabled={!spec} spellCheck={false} />
      {v && (
        <p className={v.refused ? "flag bad" : "dim"}>
          {v.refused ? "Blocked" : "Allowed"}
          {v.place ? ` (${v.place})` : ""}
          {v.why ? `: ${v.why}` : ""}
        </p>
      )}
    </div>
  );
}

function Rules({ view, names, run }: { view: AccessView; names: Map<string, string>; run: Run }) {
  const confirm = useConfirm();
  const remove = async (r: AccessRule) => {
    if (await confirm({ title: `Remove the rule for ${targetName(r)}?`, message: "Everyone can connect again.", confirm: "Remove", danger: true })) await run(accessApi.remove(r.id), "Removed. Everyone can connect again.");
  };
  const state = (r: AccessRule): { text: string; tone: string } => {
    if (view.paused && hasPlaces(r.confirmed)) return { text: "Paused", tone: "flag warn" };
    if (r.state === "error") return { text: sentence(r.detail ?? "Not applied"), tone: "flag bad" };
    if (r.undone && !inForce(r)) return { text: "Undone: nobody kept it in time", tone: "dim" };
    if (r.state === "idle") return { text: sentence(r.detail ?? "Not in force"), tone: "dim" };
    if (r.state === "waiting") return { text: r.detail ?? "Waiting for the machine to apply it", tone: "dim" };
    if (r.on_trial) return { text: "On trial", tone: "flag warn" };
    return { text: r.undone ? "In force. The last change was undone" : "In force", tone: "flag good" };
  };
  return (
    <section className="panel span-8">
      <header className="panel-head">
        <h3 className="panel-title">Rules</h3>
      </header>
      {view.rules.length === 0 ? (
        <div className="panel-state">No rules: everyone can connect.</div>
      ) : (
        <ul className="acc-rules">
          {view.rules.map((r) => {
            const spec = inForce(r) ?? r.trial;
            const st = state(r);
            return (
              <li key={r.id}>
                <div>
                  <strong>{targetName(r)}</strong>
                  <div title={placesOf(spec, names, 300)}>
                    {says(spec, names)}
                    {spec.open && <span className="dim"> Status page and data collection stay open.</span>}
                  </div>
                  <div className={st.tone}>{st.text}</div>
                </div>
                <div className="acc-actions">
                  <button type="button" className="btn sm" onClick={() => window.dispatchEvent(new CustomEvent("access-edit", { detail: { kind: r.kind, host: r.host, container: r.container } }))}>
                    {r.undone && !inForce(r) ? "Try again" : "Change"}
                  </button>
                  <button type="button" className="btn sm" onClick={() => remove(r)}>
                    Remove
                  </button>
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

function Allowed({ view, onSaved }: { view: AccessView; onSaved: () => void }) {
  const toast = useToast();
  const [value, setValue] = useState(view.allow);
  const [busy, setBusy] = useState(false);
  const [listing, setListing] = useState(false);
  const close = useCallback(() => setListing(false), []);
  useEffect(() => setValue(view.allow), [view.allow]);
  const save = async () => {
    setBusy(true);
    try {
      await accessApi.setAllowed(value.trim());
      toast("ok", "Saved.");
      onSaved();
    } catch (e) {
      toast("err", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const saved = [...new Set(view.allow.split(",").map((v) => v.trim()).filter(Boolean))];
  return (
    <section className="panel span-4">
      <header className="panel-head">
        <h3 className="panel-title">Always allowed</h3>
      </header>
      <div className="acc-allowed">
        <p className="dim">No rule ever refuses these. Add your office, your VPN, and servers of yours in a country you block.</p>
        <textarea className="input mono" rows={2} spellCheck={false} aria-label="Addresses always allowed" placeholder="203.0.113.7, 198.51.100.0/24" value={value} onChange={(e) => setValue(e.target.value)} />
        <button type="button" className="btn" disabled={busy || value.trim() === view.allow.trim()} onClick={save}>
          {busy ? "Saving…" : "Save"}
        </button>
        <p className="dim">Added by itself: private addresses, the Visionary server, and the recent addresses of admins and agents.</p>
        <button type="button" className="btn" onClick={() => setListing(true)}>
          <List size={14} />
          See whitelisted IPs ({formatCount(saved.length + view.peers.length)})
        </button>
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
