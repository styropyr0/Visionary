import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Circle, Hand, Minus, Pentagon, Plus, Undo2 } from "lucide-react";
import { loadWorld, type Line } from "../lib/world";
import { WORLD_PATH } from "../lib/worldMap";
import "./AreaMap.css";

export interface Region {
  name?: string;
  type: "circle" | "polygon";
  lat?: number;
  lon?: number;
  km?: number;
  /** [lat, lon] corners. */
  points?: [number, number][];
}

type Tool = "move" | "area" | "circle";
const W = 360;
const H = 180;
export const MAX_SHAPES = 50;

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
export const sizeLabel = (r: Region) => (r.type === "circle" ? `${Math.round(r.km ?? 0).toLocaleString()} km radius` : `${r.points?.length ?? 0} corners`);

function borderPath({ ll }: Line): string {
  let d = "";
  for (let i = 0; i < ll.length; i += 2) d += `${i ? "L" : "M"}${toX(ll[i]).toFixed(2)} ${toY(ll[i + 1]).toFixed(2)}`;
  return d;
}

interface View {
  x: number;
  y: number;
  w: number;
}

interface Props {
  shapes: Region[];
  onChange: (next: Region[]) => void;
  /** Whether the areas are blocked or the only ones allowed */
  mode: "block" | "only";
  mark: { lat: number; lon: number; out: boolean } | null;
}

/** A flat world map to draw circles and polygons on */
export function AreaMap({ shapes, onChange, mode, mark }: Props) {
  const [tool, setTool] = useState<Tool>("area");
  const [view, setView] = useState<View>({ x: 0, y: 0, w: W });
  const [draft, setDraft] = useState<[number, number][]>([]);
  const [rubber, setRubber] = useState<{ lat: number; lon: number; km: number } | null>(null);
  const [hover, setHover] = useState<[number, number] | null>(null);
  const [px, setPx] = useState(900);
  const [borders, setBorders] = useState("");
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

  const wheel = useRef((_: WheelEvent) => {});
  wheel.current = (e) => {
    const p = at(e);
    e.preventDefault();
    zoomAt(e.deltaY > 0 ? 1.25 : 0.8, p.x, p.y);
  };

  useEffect(() => {
    const el = svg.current;
    const onWheel = (e: WheelEvent) => wheel.current(e);
    el?.addEventListener("wheel", onWheel, { passive: false });
    return () => el?.removeEventListener("wheel", onWheel);
  }, []);

  useEffect(() => {
    let live = true;
    loadWorld()
      .then((w) => live && setBorders(w.borders.map(borderPath).join("")))
      .catch(() => undefined);
    return () => {
      live = false;
    };
  }, []);

  const finish = useCallback(() => {
    if (draft.length >= 3 && shapes.length < MAX_SHAPES) onChange([...shapes, { type: "polygon", points: draft.map(([la, lo]) => [round(la), round(lo)]) }]);
    setDraft([]);
  }, [draft, shapes, onChange]);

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
      const km = Math.round(distanceKm(rubber.lat, rubber.lon, p.lat, p.lon));
      if (km >= 1 && shapes.length < MAX_SHAPES) onChange([...shapes, { type: "circle", lat: round(rubber.lat), lon: round(rubber.lon), km }]);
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
  const rubberRing = useMemo(() => (rubber && rubber.km > 0 ? circlePoints(rubber.lat, rubber.lon, rubber.km) : null), [rubber]);
  const hint =
    tool === "move"
      ? "Drag to move the map. Scroll to zoom."
      : tool === "area"
        ? draft.length
          ? `${draft.length} corner${draft.length === 1 ? "" : "s"}. Click the first corner or press Enter to close; Backspace removes the last.`
          : "Click to place the corners of an area."
        : "Press where the circle is centred and drag out to its edge.";

  return (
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
          aria-label="World map with the drawn areas"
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
          <path d={borders} className="region-border" vectorEffect="non-scaling-stroke" />
          {shapes.map((r, i) => (
            <path key={i} d={pathOf(ringOf(r))} className={`region-area ${mode}`} vectorEffect="non-scaling-stroke" />
          ))}
          {rubberRing && <path d={pathOf(rubberRing)} className={`region-area draft ${mode}`} vectorEffect="non-scaling-stroke" />}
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
          {mark && (
            <g className={`region-me ${mark.out ? "out" : "ok"}`}>
              <circle cx={toX(mark.lon)} cy={toY(mark.lat)} r={dotR * 1.4} />
              <circle cx={toX(mark.lon)} cy={toY(mark.lat)} r={dotR * 2.6} className="ring" vectorEffect="non-scaling-stroke" />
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
    </div>
  );
}

const round = (n: number) => Math.round(n * 1000) / 1000;
