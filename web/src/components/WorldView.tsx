import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Minus, Pause, Play, Plus, RotateCcw } from "lucide-react";
import type { ChartTokens } from "../charts/palette";
import type { CityStats } from "../lib/locations";
import { clampCamera, loadWorld, MAX_ZOOM, project, shapeAt, type Camera, type World } from "../lib/world";

type Hit = { kind: "country"; code: string; name: string } | { kind: "city"; city: CityStats };

interface Props {
  mode: Camera["mode"];
  tokens: ChartTokens;
  /** The fill of a country, or null when nothing came from it */
  colorOf: (code: string) => string | null;
  cities: CityStats[];
  selected: string | null;
  onPick: (code: string) => void;
  /** Which countries can be picked, those with a colour unless given */
  pickAny?: (code: string) => boolean;
  label?: string;
  tip: (hit: Hit) => ReactNode;
  height: number;
}

const HOME = { lon: 20, lat: 18, zoom: 1 };
const SPIN = 4;
const clear = (rgba: string) => rgba.replace(/[\d.]+\)$/, "0)");
const reducedMotion = () => window.matchMedia("(prefers-reduced-motion: reduce)").matches;

/**
 * The world as a globe to turn or a flat map, drawn on a canvas. Countries
 * take the colour they are given, cities are dots sized by their requests
 */
export function WorldView({ mode, tokens, colorOf, cities, selected, onPick, pickAny, label = "requests by country. The countries table lists the same numbers.", tip, height }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const cam = useRef<Camera>({ mode, ...HOME });
  const size = useRef({ w: 0, h: height });
  const frame = useRef(0);
  const flight = useRef(0);
  const drag = useRef<{ x: number; y: number; cam: Camera; moved: boolean } | null>(null);
  const hovering = useRef(false);
  const [world, setWorld] = useState<World | null>(null);
  const [failed, setFailed] = useState(false);
  const [spinning, setSpinning] = useState(() => !reducedMotion());
  const [zoom, setZoom] = useState(1);
  const [hover, setHover] = useState<{ x: number; y: number; hit: Hit } | null>(null);

  useEffect(() => {
    let live = true;
    loadWorld().then(
      (w) => live && setWorld(w),
      () => live && setFailed(true),
    );
    return () => {
      live = false;
    };
  }, []);

  const hoverCode = hover?.hit.kind === "country" ? hover.hit.code : null;
  const canPick = pickAny ?? ((code: string) => !!colorOf(code));
  const maxCity = Math.max(1, ...cities.map((c) => c.requests));
  const dotRadius = useCallback((n: number) => 2 + 7 * Math.sqrt(n / maxCity), [maxCity]);

  const draw = () => {
    const el = canvas.current;
    const ctx = el?.getContext("2d");
    const { w, h } = size.current;
    if (!el || !ctx || !w || !world) return;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    if (el.width !== Math.round(w * dpr) || el.height !== Math.round(h * dpr)) {
      el.width = Math.round(w * dpr);
      el.height = Math.round(h * dpr);
    }
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    const p = project(cam.current, w, h);
    const css = getComputedStyle(el);
    const v = (name: string) => css.getPropertyValue(`--world-${name}`).trim();
    const disc = (r: number, fill: string | CanvasGradient) => {
      ctx.fillStyle = fill;
      ctx.beginPath();
      ctx.arc(w / 2, h / 2, r, 0, 2 * Math.PI);
      ctx.fill();
    };

    if (p.radius) {
      const glow = ctx.createRadialGradient(w / 2, h / 2, p.radius, w / 2, h / 2, p.radius + 16);
      glow.addColorStop(0, v("glow"));
      glow.addColorStop(1, clear(v("glow")));
      disc(p.radius + 16, glow);
      disc(p.radius, v("sea"));
    } else {
      ctx.fillStyle = v("sea");
      ctx.fillRect(0, 0, w, h);
      const [left, right] = [p.point(-180, 0)![0], p.point(180, 0)![0]];
      ctx.save();
      ctx.beginPath();
      ctx.rect(left, 0, right - left, h);
      ctx.clip();
    }

    ctx.lineWidth = 1;
    ctx.strokeStyle = v("grid");
    ctx.beginPath();
    for (const l of world.grid) p.stroke(ctx, l);
    ctx.stroke();

    const land = v("land");
    for (const s of world.shapes) {
      ctx.beginPath();
      let any = false;
      for (const r of s.rings) any = p.fill(ctx, r) || any;
      if (!any) continue;
      ctx.fillStyle = (s.code && colorOf(s.code)) || land;
      ctx.fill("evenodd");
    }
    ctx.lineJoin = "round";
    ctx.lineWidth = 0.6;
    ctx.strokeStyle = v("border");
    ctx.beginPath();
    for (const l of world.borders) p.stroke(ctx, l);
    ctx.stroke();

    ctx.lineWidth = 1.2;
    ctx.strokeStyle = tokens.text1;
    ctx.beginPath();
    for (const s of world.shapes) if (s.code && (s.code === selected || s.code === hoverCode)) for (const r of s.rings) p.stroke(ctx, r);
    ctx.stroke();

    if (p.radius) {
      const shade = ctx.createRadialGradient(w / 2 - p.radius * 0.35, h / 2 - p.radius * 0.4, p.radius * 0.1, w / 2, h / 2, p.radius);
      shade.addColorStop(0, v("light"));
      shade.addColorStop(0.55, clear(v("light")));
      shade.addColorStop(0.55, clear(v("shade")));
      shade.addColorStop(1, v("shade"));
      disc(p.radius, shade);
    } else {
      ctx.restore();
    }

    ctx.lineWidth = 1.5;
    ctx.strokeStyle = tokens.surface;
    ctx.fillStyle = v("dot");
    for (const c of cities) {
      const at = p.point(c.lon, c.lat);
      if (!at) continue;
      ctx.beginPath();
      ctx.arc(at[0], at[1], dotRadius(c.requests), 0, 2 * Math.PI);
      ctx.fill();
      ctx.stroke();
    }
  };

  const latest = useRef(draw);
  latest.current = draw;
  const redraw = useCallback(() => {
    if (frame.current) return;
    frame.current = requestAnimationFrame(() => {
      frame.current = 0;
      latest.current();
    });
  }, []);
  const move = useCallback(
    (next: Camera) => {
      cam.current = clampCamera(next, size.current.w, size.current.h);
      setZoom(cam.current.zoom);
      redraw();
    },
    [redraw],
  );
  const land = useCallback(() => {
    cancelAnimationFrame(flight.current);
    flight.current = 0;
  }, []);

  useEffect(redraw, [world, tokens, colorOf, cities, selected, hoverCode, redraw]);
  useEffect(
    () => () => {
      cancelAnimationFrame(frame.current);
      cancelAnimationFrame(flight.current);
      frame.current = 0;
    },
    [],
  );

  useEffect(() => {
    land();
    setHover(null);
    move({ ...cam.current, mode, zoom: 1 });
  }, [mode, move, land]);

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    // Set the real size right away: waiting for the observer's first async
    // callback can leave the canvas at width 0 for a frame once the map data
    // (often already cached) arrives first, blanking the globe briefly.
    size.current = { w: el.clientWidth, h: height };
    move(cam.current);
    const ro = new ResizeObserver(() => {
      size.current = { w: el.clientWidth, h: height };
      move(cam.current);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [height, move]);

  useEffect(() => {
    if (!world || !spinning || mode !== "globe") return;
    let id = 0;
    let last = performance.now();
    const tick = (now: number) => {
      const dt = Math.min(0.1, (now - last) / 1000);
      last = now;
      if (!drag.current && !hovering.current && !flight.current) {
        cam.current = clampCamera({ ...cam.current, lon: cam.current.lon - SPIN * dt }, size.current.w, size.current.h);
        redraw();
      }
      id = requestAnimationFrame(tick);
    };
    id = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(id);
  }, [world, spinning, mode, redraw]);

  useEffect(() => {
    if (!selected || !world) return;
    const shape = world.shapes.find((s) => s.code === selected);
    const city = cities.find((c) => c.country === selected);
    const to = city ? [city.lon, city.lat] : shape?.center;
    if (!to) return;
    setSpinning(false);
    land();
    const from = cam.current;
    const target = clampCamera({ mode, lon: to[0], lat: to[1], zoom: Math.max(from.zoom, mode === "map" ? 2 : 1) }, size.current.w || 1, size.current.h);
    if (reducedMotion()) {
      move(target);
      return;
    }
    let turn = target.lon - from.lon;
    if (mode === "globe" && Math.abs(turn) > 180) turn -= Math.sign(turn) * 360;
    const start = performance.now();
    const step = (now: number) => {
      const t = Math.min(1, Math.max(0, (now - start) / 700));
      const e = 1 - (1 - t) ** 3;
      move({ mode, lon: from.lon + turn * e, lat: from.lat + (target.lat - from.lat) * e, zoom: from.zoom + (target.zoom - from.zoom) * e });
      flight.current = t < 1 ? requestAnimationFrame(step) : 0;
    };
    flight.current = requestAnimationFrame(step);
  }, [selected, world]);

  useEffect(() => {
    const el = canvas.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      const c = cam.current;
      const next = c.zoom * Math.exp(-e.deltaY * 0.0015);
      if ((c.zoom <= 1 && next < 1) || (c.zoom >= MAX_ZOOM && next > MAX_ZOOM)) return;
      e.preventDefault();
      land();
      setSpinning(false);
      move({ ...c, zoom: next });
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [move, land]);

  const hitAt = (x: number, y: number): Hit | null => {
    if (!world) return null;
    const p = project(cam.current, size.current.w, size.current.h);
    let best: CityStats | null = null;
    let near = 4;
    for (const c of cities) {
      const at = p.point(c.lon, c.lat);
      const d = at ? Math.hypot(at[0] - x, at[1] - y) - dotRadius(c.requests) : Infinity;
      if (d < near) {
        near = d;
        best = c;
      }
    }
    if (best) return { kind: "city", city: best };
    const at = p.invert(x, y);
    const s = at && shapeAt(world, at[0], at[1]);
    return s ? { kind: "country", code: s.code, name: s.name } : null;
  };

  const spot = (e: React.PointerEvent) => {
    const r = e.currentTarget.getBoundingClientRect();
    return [e.clientX - r.left, e.clientY - r.top] as const;
  };
  const onDown = (e: React.PointerEvent) => {
    if (e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    land();
    drag.current = { x: e.clientX, y: e.clientY, cam: cam.current, moved: false };
  };
  const onMove = (e: React.PointerEvent) => {
    const d = drag.current;
    if (d) {
      const dx = e.clientX - d.x;
      const dy = e.clientY - d.y;
      if (!d.moved && Math.hypot(dx, dy) < 4) return;
      d.moved = true;
      setSpinning(false);
      setHover(null);
      const k = project(d.cam, size.current.w, size.current.h).perPixel;
      move({ ...d.cam, lon: d.cam.lon - dx * k, lat: d.cam.lat + dy * k });
      return;
    }
    const [x, y] = spot(e);
    const hit = hitAt(x, y);
    hovering.current = !!hit;
    setHover(hit ? { x, y, hit } : null);
  };
  const onUp = (e: React.PointerEvent) => {
    const d = drag.current;
    drag.current = null;
    if (!d || d.moved) return;
    const hit = hitAt(...spot(e));
    const code = hit?.kind === "city" ? hit.city.country : hit?.code;
    if (code && canPick(code)) onPick(code);
  };
  const onKey = (e: React.KeyboardEvent) => {
    const c = cam.current;
    const by = 12 / c.zoom;
    const moves: Record<string, Partial<Camera>> = {
      ArrowLeft: { lon: c.lon - by },
      ArrowRight: { lon: c.lon + by },
      ArrowUp: { lat: c.lat + by },
      ArrowDown: { lat: c.lat - by },
      "+": { zoom: c.zoom * 1.4 },
      "=": { zoom: c.zoom * 1.4 },
      "-": { zoom: c.zoom / 1.4 },
    };
    if (!moves[e.key] || e.ctrlKey || e.metaKey || e.altKey) return;
    e.preventDefault();
    land();
    setSpinning(false);
    move({ ...c, ...moves[e.key] });
  };
  const zoomBy = (f: number) => {
    land();
    setSpinning(false);
    move({ ...cam.current, zoom: cam.current.zoom * f });
  };
  const pickable = hover && (hover.hit.kind === "city" || canPick(hover.hit.code));

  return (
    <div className="world" ref={box} style={{ height }}>
      <canvas
        ref={canvas}
        tabIndex={0}
        role="img"
        aria-label={`${mode === "globe" ? "Globe" : "World map"} of ${label} Arrow keys move it, plus and minus zoom.`}
        className={pickable ? "pick" : ""}
        onPointerDown={onDown}
        onPointerMove={onMove}
        onPointerUp={onUp}
        onPointerCancel={() => (drag.current = null)}
        onPointerLeave={() => {
          hovering.current = false;
          setHover(null);
        }}
        onKeyDown={onKey}
      />
      {!world && <div className="world-wait dim">{failed ? "Could not load the map. Reload the page to try again." : "Loading the map…"}</div>}
      {hover && (
        <div
          className="world-tip"
          style={{
            left: hover.x,
            top: hover.y,
            transform: `translate(${hover.x > size.current.w - 230 ? "calc(-100% - 14px)" : "14px"}, ${hover.y > height - 150 ? "calc(-100% - 8px)" : "8px"})`,
          }}
        >
          {tip(hover.hit)}
        </div>
      )}
      <div className="world-tools">
        {mode === "globe" && (
          <button type="button" className="icon-btn" title={spinning ? "Stop turning" : "Turn slowly"} aria-label={spinning ? "Stop turning" : "Turn slowly"} onClick={() => setSpinning(!spinning)}>
            {spinning ? <Pause size={14} /> : <Play size={14} />}
          </button>
        )}
        <button type="button" className="icon-btn" title="Zoom in" aria-label="Zoom in" disabled={zoom >= MAX_ZOOM} onClick={() => zoomBy(1.5)}>
          <Plus size={14} />
        </button>
        <button type="button" className="icon-btn" title="Zoom out" aria-label="Zoom out" disabled={zoom <= 1} onClick={() => zoomBy(1 / 1.5)}>
          <Minus size={14} />
        </button>
        <button
          type="button"
          className="icon-btn"
          title="Whole world"
          aria-label="Whole world"
          onClick={() => {
            land();
            move({ mode, ...HOME });
          }}
        >
          <RotateCcw size={14} />
        </button>
      </div>
    </div>
  );
}
