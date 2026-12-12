import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Circle, Hand, Minus, Pentagon, Plus, Trash2, Undo2 } from "lucide-react";
import { api } from "../lib/api";
import { WORLD_PATH } from "../lib/worldMap";
import { Modal } from "./Modal";
import "./RegionMap.css";

export interface Region {
  name?: string;
  type: "circle" | "polygon";
  lat?: number;
  lon?: number;
  km?: number;
  /** [lat, lon] corners. */
  points?: [number, number][];
}

interface Verdict {
  allowed: boolean;
  reason: string;
  place?: string;
  lat?: number;
  lon?: number;
  accuracy_km?: number;
  located: boolean;
}
interface Check {
  ip: string;
  own: boolean;
  enabled: boolean;
  verdict: Verdict;
}

type Tool = "move" | "area" | "circle";
const W = 360;
const H = 180;
const MAX_SHAPES = 50;

const toX = (lon: number) => lon + 180;
const toY = (lat: number) => 90 - lat;
const rad = (d: number) => (d * Math.PI) / 180;

function distanceKm(lat1: number, lon1: number, lat2: number, lon2: number) {
  const h = Math.sin(rad(lat2 - lat1) / 2) ** 2 + Math.cos(rad(lat1)) * Math.cos(rad(lat2)) * Math.sin(rad(lon2 - lon1) / 2) ** 2;
  return 2 * 6371 * Math.asin(Math.sqrt(Math.min(1, h)));
}

/** The ring of a circle on the map. Rings that cross the date line are drawn in pieces by clamping. */
function circlePoints(lat: number, lon: number, km: number): [number, number][] {
  const out: [number, number][] = [];
  const d = km / 6371;
  for (let i = 0; i < 72; i++) {
    const b = rad(i * 5);
    const la = Math.asin(Math.sin(rad(lat)) * Math.cos(d) + Math.cos(rad(lat)) * Math.sin(d) * Math.cos(b));
    const lo = rad(lon) + Math.atan2(Math.sin(b) * Math.sin(d) * Math.cos(rad(lat)), Math.cos(d) - Math.sin(rad(lat)) * Math.sin(la));
    let deg = (lo * 180) / Math.PI;
    deg = ((((deg + 180) % 360) + 360) % 360) - 180;
    out.push([(la * 180) / Math.PI, Math.max(-180, Math.min(180, deg))]);
  }
  return out;
}

const pathOf = (pts: [number, number][]) => "M" + pts.map(([la, lo]) => `${toX(lo).toFixed(2)} ${toY(la).toFixed(2)}`).join("L") + "Z";
const ringOf = (r: Region) => (r.type === "circle" ? circlePoints(r.lat ?? 0, r.lon ?? 0, r.km ?? 1) : (r.points ?? []));
const sizeLabel = (r: Region) => (r.type === "circle" ? `${Math.round(r.km ?? 0).toLocaleString()} km radius` : `${r.points?.length ?? 0} corners`);

export function parseRegions(v: string): Region[] {
  try {
    const x = JSON.parse(v || "[]");
    return Array.isArray(x) ? (x as Region[]) : [];
  } catch {
    return [];
  }
}

export function regionsSummary(v: string): string {
  const n = parseRegions(v).length;
  return n === 0 ? "Anywhere" : n === 1 ? "1 region" : `${n} regions`;
}

interface View {
  x: number;
  y: number;
  w: number;
}

export function RegionMapDialog({ value, onClose, onSave }: { value: string; onClose: () => void; onSave: (json: string) => void }) {
  const [shapes, setShapes] = useState<Region[]>(() => parseRegions(value));
  const [tool, setTool] = useState<Tool>("area");
  const [view, setView] = useState<View>({ x: 0, y: 0, w: W });
  const [draft, setDraft] = useState<[number, number][]>([]);
  const [rubber, setRubber] = useState<{ lat: number; lon: number; km: number } | null>(null);
  const [hover, setHover] = useState<[number, number] | null>(null);
  const [px, setPx] = useState(900);
  const [check, setCheck] = useState<Check | null>(null);
  const [checkErr, setCheckErr] = useState("");
  const [ip, setIp] = useState("");
  const [testIp, setTestIp] = useState("");
  const svg = useRef<SVGSVGElement>(null);
  const drag = useRef<{ x: number; y: number; view: View; moved: boolean } | null>(null);

  const vh = view.w / 2;

  useEffect(() => {
    const el = svg.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setPx(Math.min(el.clientWidth, el.clientHeight * 2) || 900));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  // Where the caller (or a tested address) is, and what these areas say about it.
  useEffect(() => {
    const ctrl = new AbortController();
    const id = window.setTimeout(() => {
      api<Check>("/api/security/regions/check", { method: "POST", json: { ip, shapes }, signal: ctrl.signal })
        .then((c) => {
          setCheck(c);
          setCheckErr("");
        })
        .catch((e: Error) => !ctrl.signal.aborted && setCheckErr(e.message));
    }, 300);
    return () => {
      ctrl.abort();
      window.clearTimeout(id);
    };
  }, [shapes, ip]);

  const clamp = (v: View): View => {
    const w = Math.max(4, Math.min(W, v.w));
    return { w, x: Math.max(0, Math.min(W - w, v.x)), y: Math.max(0, Math.min(H - w / 2, v.y)) };
  };
  const zoomAt = (factor: number, cx = view.x + view.w / 2, cy = view.y + vh / 2) => {
    setView((v) => {
      const w = Math.max(4, Math.min(W, v.w * factor));
      const k = w / v.w;
      return clamp({ w, x: cx - (cx - v.x) * k, y: cy - (cy - v.y) * k });
    });
  };

  const at = (e: { clientX: number; clientY: number }) => {
    const el = svg.current!;
    const m = el.getScreenCTM();
    if (!m) return { x: 0, y: 0, lat: 0, lon: 0 };
    const p = new DOMPoint(e.clientX, e.clientY).matrixTransform(m.inverse());
    const x = Math.max(0, Math.min(W, p.x));
    const y = Math.max(0, Math.min(H, p.y));
    return { x, y, lat: 90 - y, lon: x - 180 };
  };

  const onWheel = (e: React.WheelEvent) => {
    const p = at(e);
    zoomAt(e.deltaY > 0 ? 1.25 : 0.8, p.x, p.y);
  };

  const finish = useCallback(() => {
    if (draft.length >= 3 && shapes.length < MAX_SHAPES) setShapes((s) => [...s, { type: "polygon", points: draft.map(([la, lo]) => [round(la), round(lo)]) }]);
    setDraft([]);
  }, [draft, shapes.length]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement) return;
      if (e.key === "Enter") finish();
      else if (e.key === "Backspace" && draft.length) setDraft((d) => d.slice(0, -1));
      else if (e.key === "Escape" && draft.length) {
        e.stopPropagation();
        setDraft([]);
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [finish, draft.length]);

  const onDown = (e: React.PointerEvent) => {
    if (e.button !== 0) return;
    (e.currentTarget as Element).setPointerCapture(e.pointerId);
    const p = at(e);
    drag.current = { x: e.clientX, y: e.clientY, view, moved: false };
    if (tool === "circle") setRubber({ lat: p.lat, lon: p.lon, km: 0 });
  };
  const onMove = (e: React.PointerEvent) => {
    const p = at(e);
    setHover([p.lat, p.lon]);
    const d = drag.current;
    if (!d) return;
    if (Math.hypot(e.clientX - d.x, e.clientY - d.y) > 4) d.moved = true;
    if (tool === "move" || (e.buttons & 2) !== 0) {
      const k = d.view.w / px;
      setView(clamp({ ...d.view, x: d.view.x - (e.clientX - d.x) * k, y: d.view.y - (e.clientY - d.y) * k }));
    } else if (tool === "circle" && rubber) {
      setRubber({ ...rubber, km: distanceKm(rubber.lat, rubber.lon, p.lat, p.lon) });
    }
  };
  const onUp = (e: React.PointerEvent) => {
    const d = drag.current;
    drag.current = null;
    if (!d) return;
    const p = at(e);
    if (tool === "circle" && rubber) {
      if (rubber.km >= 1 && shapes.length < MAX_SHAPES) setShapes((s) => [...s, { type: "circle", lat: round(rubber.lat), lon: round(rubber.lon), km: Math.round(rubber.km) }]);
      setRubber(null);
    } else if (tool === "area" && !d.moved) {
      const first = draft[0];
      // Clicking the first corner again closes the area.
      if (first && draft.length >= 3 && Math.hypot(toX(first[1]) - p.x, toY(first[0]) - p.y) < (9 * view.w) / px) finish();
      else if (draft.length < 200) setDraft((x) => [...x, [p.lat, p.lon]]);
    }
  };

  const dotR = (4.5 * view.w) / px;
  const stroke = Math.max(0.6, (1.6 * view.w) / px);
  const me = check?.verdict.located && check.verdict.lat !== undefined && check.verdict.lon !== undefined ? ([check.verdict.lat, check.verdict.lon] as const) : null;
  const rubberRing = useMemo(() => (rubber && rubber.km > 0 ? circlePoints(rubber.lat, rubber.lon, rubber.km) : null), [rubber]);
  const locks = !!check && shapes.length > 0 && check.own && !check.verdict.allowed;
  const noDb = check ? !check.enabled : false;
  const hint =
    tool === "move"
      ? "Drag to move the map. Scroll to zoom."
      : tool === "area"
        ? draft.length
          ? `${draft.length} corner${draft.length === 1 ? "" : "s"}. Click the first corner or press Enter to close; Backspace removes the last.`
          : "Click to place the corners of an area."
        : "Press where the circle is centred and drag out to its edge.";

  const setName = (i: number, name: string) => setShapes((s) => s.map((r, j) => (j === i ? { ...r, name: name || undefined } : r)));

  return (
    <Modal
      title="Where Visionary can be reached from"
      onClose={onClose}
      wide
      footer={
        <>
          <span className="dim region-foot">
            {shapes.length === 0 ? "No regions: every place is allowed." : `${shapes.length} region${shapes.length === 1 ? "" : "s"}. Save the settings page to apply.`}
          </span>
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="btn primary" disabled={(noDb && shapes.length > 0) || locks} onClick={() => onSave(shapes.length ? JSON.stringify(shapes) : "")}>
            Use these regions
          </button>
        </>
      }
    >
      <div className="region">
        <div className="region-tools">
          <div className="segmented" role="radiogroup" aria-label="Tool">
            {(
              [
                ["area", "Draw an area", <Pentagon size={14} key="a" />],
                ["circle", "Draw a circle", <Circle size={14} key="c" />],
                ["move", "Move the map", <Hand size={14} key="m" />],
              ] as const
            ).map(([id, label, icon]) => (
              <button key={id} type="button" role="radio" aria-checked={tool === id} className={tool === id ? "on" : ""} onClick={() => (setDraft([]), setTool(id))}>
                {icon}
                {label}
              </button>
            ))}
          </div>
          <div className="region-zoom">
            {draft.length > 0 && (
              <button type="button" className="btn sm" onClick={() => setDraft((d) => d.slice(0, -1))}>
                <Undo2 size={14} />
                Undo corner
              </button>
            )}
            <button type="button" className="icon-btn" aria-label="Zoom out" onClick={() => zoomAt(1.5)}>
              <Minus size={14} />
            </button>
            <button type="button" className="icon-btn" aria-label="Zoom in" onClick={() => zoomAt(1 / 1.5)}>
              <Plus size={14} />
            </button>
            <button type="button" className="btn sm" onClick={() => setView({ x: 0, y: 0, w: W })}>
              Whole world
            </button>
          </div>
        </div>

        <div className="region-map">
          <svg
            ref={svg}
            viewBox={`${view.x} ${view.y} ${view.w} ${vh}`}
            className={`region-svg tool-${tool}`}
            role="img"
            aria-label="World map"
            onWheel={onWheel}
            onPointerDown={onDown}
            onPointerMove={onMove}
            onPointerUp={onUp}
            onPointerLeave={() => setHover(null)}
            onContextMenu={(e) => e.preventDefault()}
            onDoubleClick={() => tool === "area" && finish()}
          >
            <rect x={0} y={0} width={W} height={H} className="region-sea" />
            {[-60, -30, 0, 30, 60].map((la) => (
              <line key={`la${la}`} x1={0} x2={W} y1={toY(la)} y2={toY(la)} className="region-grid" vectorEffect="non-scaling-stroke" />
            ))}
            {[-150, -120, -90, -60, -30, 0, 30, 60, 90, 120, 150].map((lo) => (
              <line key={`lo${lo}`} y1={0} y2={H} x1={toX(lo)} x2={toX(lo)} className="region-grid" vectorEffect="non-scaling-stroke" />
            ))}
            <path d={WORLD_PATH} className="region-land" vectorEffect="non-scaling-stroke" />
            {shapes.map((r, i) => (
              <path key={i} d={pathOf(ringOf(r))} className="region-area" vectorEffect="non-scaling-stroke" />
            ))}
            {rubberRing && <path d={pathOf(rubberRing)} className="region-area draft" vectorEffect="non-scaling-stroke" />}
            {draft.length > 0 && (
              <>
                <polyline
                  className="region-draft"
                  vectorEffect="non-scaling-stroke"
                  points={[...draft, ...(hover ? [hover] : [])].map(([la, lo]) => `${toX(lo)},${toY(la)}`).join(" ")}
                />
                {draft.map(([la, lo], i) => (
                  <circle key={i} cx={toX(lo)} cy={toY(la)} r={i === 0 ? dotR * 1.3 : dotR * 0.8} className={`region-dot ${i === 0 ? "first" : ""}`} strokeWidth={stroke / 2} />
                ))}
              </>
            )}
            {me && (
              <g className={`region-me ${check?.verdict.allowed ? "ok" : "out"}`}>
                <circle cx={toX(me[1])} cy={toY(me[0])} r={dotR * 1.4} />
                <circle cx={toX(me[1])} cy={toY(me[0])} r={dotR * 2.6} className="ring" vectorEffect="non-scaling-stroke" />
              </g>
            )}
          </svg>
          <div className="region-hint dim">{hint}</div>
          {hover && (
            <div className="region-coords dim mono">
              {hover[0].toFixed(1)}°, {hover[1].toFixed(1)}°
            </div>
          )}
        </div>

        <div className={`region-verdict ${check ? (check.verdict.allowed ? "ok" : "out") : ""}`} role="status">
          {checkErr ? (
            <span>{checkErr}</span>
          ) : !check ? (
            <span className="dim">Checking where you are…</span>
          ) : noDb ? (
            <span>Regions need a location database: set one under Settings → Server → Threat intelligence, save it, then come back.</span>
          ) : (
            <span>
              <strong>{check.own ? "You" : check.ip}</strong>
              {check.own && <span className="mono"> ({check.ip})</span>}
              {check.verdict.place ? ` · ${check.verdict.place}` : ""}: {check.verdict.reason}
              {locks && " Saving would lock you out; draw an area around where you are."}
            </span>
          )}
          <form
            className="region-test"
            onSubmit={(e) => {
              e.preventDefault();
              setIp(testIp.trim());
            }}
          >
            <input className="input" value={testIp} onChange={(e) => setTestIp(e.target.value)} placeholder="Try another address, e.g. 203.0.113.9" aria-label="Address to try" />
            <button type="button" className="btn sm" onClick={() => (setTestIp(""), setIp(""))} disabled={!ip}>
              Back to me
            </button>
            <button type="submit" className="btn sm">
              Try it
            </button>
          </form>
        </div>

        {shapes.length > 0 && (
          <ul className="region-list">
            {shapes.map((r, i) => (
              <li key={i}>
                {r.type === "circle" ? <Circle size={14} /> : <Pentagon size={14} />}
                <input className="input" value={r.name ?? ""} placeholder={r.type === "circle" ? `Circle ${i + 1}` : `Area ${i + 1}`} maxLength={80} aria-label={`Name of region ${i + 1}`} onChange={(e) => setName(i, e.target.value)} />
                <span className="dim">{sizeLabel(r)}</span>
                <button type="button" className="icon-btn" aria-label={`Delete region ${i + 1}`} onClick={() => setShapes((s) => s.filter((_, j) => j !== i))}>
                  <Trash2 size={14} />
                </button>
              </li>
            ))}
          </ul>
        )}
        <p className="dim region-note">
          Places come from the location database on the server, never from the browser, so they can't be faked by a script or by changing a setting in the browser. A VPN or proxy that exits inside a region can still pass. Visionary itself and private addresses always get in, and so does anything allowed under "Allow Visionary only from".
        </p>
      </div>
    </Modal>
  );
}

const round = (n: number) => Math.round(n * 1000) / 1000;
