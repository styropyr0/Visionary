/** Country shapes and the two projections the Locations page draws them in */

export interface Shape {
  code: string;
  name: string;
  rings: Line[];
  /** Centre of the biggest ring, as lon, lat */
  center: [number, number];
}

/** Points as lon, lat pairs and as x, y, z on the unit sphere. Longitudes run on past 180 across the date line */
export interface Line {
  ll: Float32Array;
  xyz: Float32Array;
  box: [number, number, number, number];
}

export interface World {
  shapes: Shape[];
  borders: Line[];
  grid: Line[];
}

type Point = [number, number];

const RAD = Math.PI / 180;
const STEP = 3;

function unwrap(points: Point[]): Point[] {
  let shift = 0;
  return points.map(([lon, lat], i) => {
    const d = i ? lon - points[i - 1][0] : 0;
    if (d > 180) shift -= 360;
    else if (d < -180) shift += 360;
    return [lon + shift, lat];
  });
}

function ring(points: Point[]): Line {
  const pts = unwrap(points);
  const [first, last] = [pts[0], pts[pts.length - 1]];
  return line(Math.abs(last[0] - first[0]) > 180 ? [...pts, [last[0], -90], [first[0], -90], first] : pts);
}

function line(points: Point[]): Line {
  const dense: Point[] = [];
  points.forEach((p, i) => {
    if (i) {
      const q = points[i - 1];
      const n = Math.ceil(Math.max(Math.abs(p[0] - q[0]), Math.abs(p[1] - q[1])) / STEP);
      for (let k = 1; k < n; k++) dense.push([q[0] + ((p[0] - q[0]) * k) / n, q[1] + ((p[1] - q[1]) * k) / n]);
    }
    dense.push(p);
  });
  const ll = new Float32Array(dense.length * 2);
  const xyz = new Float32Array(dense.length * 3);
  const box: Line["box"] = [Infinity, Infinity, -Infinity, -Infinity];
  dense.forEach(([lon, lat], i) => {
    ll[i * 2] = lon;
    ll[i * 2 + 1] = lat;
    const c = Math.cos(lat * RAD);
    xyz[i * 3] = c * Math.sin(lon * RAD);
    xyz[i * 3 + 1] = Math.sin(lat * RAD);
    xyz[i * 3 + 2] = c * Math.cos(lon * RAD);
    box[0] = Math.min(box[0], lon);
    box[1] = Math.min(box[1], lat);
    box[2] = Math.max(box[2], lon);
    box[3] = Math.max(box[3], lat);
  });
  return { ll, xyz, box };
}

const onMapEdge = (a: Point, b: Point) => (Math.abs(a[0]) > 179.9 && Math.abs(b[0]) > 179.9) || (a[1] < -89 && b[1] < -89);

let loaded: Promise<World> | undefined;

export function loadWorld(): Promise<World> {
  loaded ??= import("./countries")
    .then(({ BORDER_ARCS, COUNTRY_RINGS }) => build(BORDER_ARCS, COUNTRY_RINGS))
    .catch((e) => {
      loaded = undefined;
      throw e;
    });
  return loaded;
}

function build(arcText: string, ringText: string): World {
  const arcs = arcText.split(",").map((s) => {
    const n = s.split(" ").map(Number);
    const out: Point[] = [];
    let x = 0;
    let y = 0;
    for (let i = 0; i < n.length; i += 2) {
      x += n[i];
      y += n[i + 1];
      out.push([x / 20, y / 20]);
    }
    return out;
  });

  const shapes = ringText.split(";").map((s): Shape => {
    const [code, name, rings] = s.split("|");
    const lines = rings.split(",").map((r) => {
      const pts: Point[] = [];
      for (const id of r.split(" ").map(Number)) {
        const a = id < 0 ? [...arcs[~id]].reverse() : arcs[id];
        pts.push(...(pts.length ? a.slice(1) : a));
      }
      return ring(pts);
    });
    const size = (l: Line) => (l.box[2] - l.box[0]) * (l.box[3] - l.box[1]);
    const main = lines.reduce((a, b) => (size(b) > size(a) ? b : a));
    return { code, name, rings: lines, center: [(main.box[0] + main.box[2]) / 2, (main.box[1] + main.box[3]) / 2] };
  });

  const borders: Line[] = [];
  for (const a of arcs) {
    let run: Point[] = [a[0]];
    for (let i = 1; i < a.length; i++) {
      if (onMapEdge(a[i - 1], a[i])) {
        if (run.length > 1) borders.push(line(unwrap(run)));
        run = [];
      }
      run.push(a[i]);
    }
    if (run.length > 1) borders.push(line(unwrap(run)));
  }

  const grid: Line[] = [];
  for (let lon = -180; lon < 180; lon += 30) grid.push(line([[lon, -80], [lon, 80]]));
  for (let lat = -60; lat <= 60; lat += 30) grid.push(line([[-180, lat], [180, lat]]));
  return { shapes, borders, grid };
}

export interface Camera {
  mode: "globe" | "map";
  lon: number;
  lat: number;
  zoom: number;
}

export const MAX_ZOOM = 14;
const MAP_TOP = 84;
const MAP_BOTTOM = -58;

const mapScale = (w: number, h: number) => Math.min(w / 360, h / (MAP_TOP - MAP_BOTTOM));

/** Keeps the camera over the world, and the flat map's edges at the edges */
export function clampCamera(c: Camera, w: number, h: number): Camera {
  const zoom = Math.min(MAX_ZOOM, Math.max(1, c.zoom));
  if (c.mode === "globe") return { ...c, zoom, lat: Math.max(-85, Math.min(85, c.lat)), lon: ((((c.lon + 180) % 360) + 360) % 360) - 180 };
  const k = mapScale(w, h) * zoom;
  const within = (v: number, lo: number, hi: number, half: number) => (hi - lo <= 2 * half ? (lo + hi) / 2 : Math.max(lo + half, Math.min(hi - half, v)));
  return { ...c, zoom, lon: within(c.lon, -180, 180, w / 2 / k), lat: within(c.lat, MAP_BOTTOM, MAP_TOP, h / 2 / k) };
}

export interface Projection {
  /** Globe radius in pixels, 0 on the flat map */
  radius: number;
  /** Degrees moved per pixel dragged */
  perPixel: number;
  fill: (ctx: CanvasRenderingContext2D, l: Line) => boolean;
  stroke: (ctx: CanvasRenderingContext2D, l: Line) => void;
  point: (lon: number, lat: number) => Point | null;
  invert: (x: number, y: number) => Point | null;
}

export function project(c: Camera, w: number, h: number): Projection {
  return c.mode === "map" ? flat(c, w, h) : globe(c, w, h);
}

function flat(c: Camera, w: number, h: number): Projection {
  const k = mapScale(w, h) * c.zoom;
  const X = (lon: number) => w / 2 + (lon - c.lon) * k;
  const Y = (lat: number) => h / 2 - (lat - c.lat) * k;
  const trace = (ctx: CanvasRenderingContext2D, l: Line) => {
    if (Y(l.box[1]) < 0 || Y(l.box[3]) > h) return false;
    let drawn = false;
    for (const turn of [-360, 0, 360]) {
      const [left, right] = [l.box[0] + turn, l.box[2] + turn];
      if (left >= 180 || right <= -180 || X(right) < 0 || X(left) > w) continue;
      ctx.moveTo(X(l.ll[0] + turn), Y(l.ll[1]));
      for (let i = 2; i < l.ll.length; i += 2) ctx.lineTo(X(l.ll[i] + turn), Y(l.ll[i + 1]));
      drawn = true;
    }
    return drawn;
  };
  return {
    radius: 0,
    perPixel: 1 / k,
    fill: trace,
    stroke: trace,
    point: (lon, lat) => [X(lon), Y(lat)],
    invert: (x, y) => {
      const lon = c.lon + (x - w / 2) / k;
      const lat = c.lat - (y - h / 2) / k;
      return Math.abs(lon) <= 180 && Math.abs(lat) <= 90 ? [lon, lat] : null;
    },
  };
}

/**
 * An orthographic globe. Points behind it slide to its edge when filling, so a
 * country cut by the horizon still closes
 */
function globe(c: Camera, w: number, h: number): Projection {
  const cx = w / 2;
  const cy = h / 2;
  const R = Math.max(10, Math.min(w, h) / 2 - 16) * c.zoom;
  const sl = Math.sin(c.lon * RAD);
  const cl = Math.cos(c.lon * RAD);
  const sp = Math.sin(c.lat * RAD);
  const cp = Math.cos(c.lat * RAD);
  const turn = (x: number, y: number, z: number): [number, number, number] => {
    const z1 = x * sl + z * cl;
    return [x * cl - z * sl, y * cp - z1 * sp, y * sp + z1 * cp];
  };
  return {
    radius: R,
    perPixel: 1 / (R * RAD),
    fill: (ctx, l) => {
      const pts: [number, number, number][] = [];
      let seen = false;
      for (let i = 0; i < l.xyz.length; i += 3) {
        const p = turn(l.xyz[i], l.xyz[i + 1], l.xyz[i + 2]);
        if (p[2] > 0) seen = true;
        pts.push(p);
      }
      if (!seen) return false;
      let edge: number | null = null;
      let begun = false;
      const to = (x: number, y: number) => {
        if (begun) ctx.lineTo(cx + x * R, cy - y * R);
        else ctx.moveTo(cx + x * R, cy - y * R);
        begun = true;
      };
      for (const [x, y, z] of pts) {
        if (z > 0) {
          to(x, y);
          edge = null;
          continue;
        }
        const a = Math.atan2(y, x);
        if (edge !== null) {
          let d = a - edge;
          if (d > Math.PI) d -= 2 * Math.PI;
          if (d < -Math.PI) d += 2 * Math.PI;
          const steps = Math.floor(Math.abs(d) / 0.15);
          for (let k = 1; k <= steps; k++) to(Math.cos(edge + (d * k) / (steps + 1)), Math.sin(edge + (d * k) / (steps + 1)));
        }
        to(Math.cos(a), Math.sin(a));
        edge = a;
      }
      ctx.closePath();
      return true;
    },
    stroke: (ctx, l) => {
      let down = false;
      for (let i = 0; i < l.xyz.length; i += 3) {
        const [x, y, z] = turn(l.xyz[i], l.xyz[i + 1], l.xyz[i + 2]);
        if (z <= 0) {
          down = false;
          continue;
        }
        if (down) ctx.lineTo(cx + x * R, cy - y * R);
        else ctx.moveTo(cx + x * R, cy - y * R);
        down = true;
      }
    },
    point: (lon, lat) => {
      const c2 = Math.cos(lat * RAD);
      const [x, y, z] = turn(c2 * Math.sin(lon * RAD), Math.sin(lat * RAD), c2 * Math.cos(lon * RAD));
      return z > 0.02 ? [cx + x * R, cy - y * R] : null;
    },
    invert: (px, py) => {
      const x = (px - cx) / R;
      const y = (cy - py) / R;
      const r = x * x + y * y;
      if (r > 1) return null;
      const z = Math.sqrt(1 - r);
      const y0 = y * cp + z * sp;
      const z1 = z * cp - y * sp;
      return [Math.atan2(x * cl + z1 * sl, z1 * cl - x * sl) / RAD, Math.asin(Math.max(-1, Math.min(1, y0))) / RAD];
    },
  };
}

export function shapeAt(world: World, lon: number, lat: number): Shape | null {
  for (const s of world.shapes) {
    let inside = false;
    for (const { ll, box } of s.rings) {
      const x = [lon, lon + 360, lon - 360].find((v) => v >= box[0] && v <= box[2]);
      if (x === undefined || lat < box[1] || lat > box[3]) continue;
      for (let i = 0, j = ll.length - 2; i < ll.length; j = i, i += 2) {
        if (ll[i + 1] > lat !== ll[j + 1] > lat && x < ((ll[j] - ll[i]) * (lat - ll[i + 1])) / (ll[j + 1] - ll[i + 1]) + ll[i]) inside = !inside;
      }
    }
    if (inside) return s;
  }
  return null;
}
