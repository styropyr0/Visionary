import type { Result, Unit } from "./api";

const compactFmt = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });
const intFmt = new Intl.NumberFormat("en");
const smallFmt = new Intl.NumberFormat("en", { maximumSignificantDigits: 2 });

// Ticks below 1 (load per core, small rates) keep two significant digits; compact
// formatting would round them all to 0.
const tick = (n: number) => (Math.abs(n) < 1 ? smallFmt.format(n) : compactFmt.format(n));

export function toNumber(v: unknown): number | null {
  if (typeof v === "number") return Number.isFinite(v) ? v : null;
  if (typeof v === "string" && v.trim() !== "") {
    const n = Number(v);
    return Number.isFinite(n) ? n : null;
  }
  return null;
}

/** A message shown to people, with a capital first letter whatever produced it. */
export function sentence(msg: string): string {
  return msg ? msg[0].toUpperCase() + msg.slice(1) : msg;
}

export function formatCount(n: number, compact = true): string {
  if (compact && Math.abs(n) >= 10_000) return compactFmt.format(n);
  if (Number.isInteger(n)) return intFmt.format(n);
  return n.toFixed(Math.abs(n) < 10 ? 2 : 1);
}

export function formatMs(n: number): string {
  if (Math.abs(n) >= 1000) return `${(n / 1000).toFixed(Math.abs(n) >= 10_000 ? 1 : 2)} s`;
  if (Math.abs(n) >= 100) return `${Math.round(n)} ms`;
  if (Math.abs(n) >= 10) return `${n.toFixed(1)} ms`;
  return `${n.toFixed(2)} ms`;
}

export function formatPercent(n: number): string {
  return `${n.toFixed(Math.abs(n) >= 10 ? 1 : 2)}%`;
}

/** A share of good requests, cut rather than rounded so 99.96% never reads as 100%. */
export function formatGoodShare(n: number, decimals = 2): string {
  const f = 10 ** decimals;
  return `${(Math.floor(n * f + 1e-6) / f).toFixed(decimals)}%`;
}

/** Error budget used, in percent. Never rounds onto or across 100%. */
export function formatBudgetUsed(n: number): string {
  if (n > 0 && n < 0.1) return "<0.1%";
  const v = n < 100 ? Math.floor(n * 10 + 1e-6) / 10 : Math.ceil(n * 10 - 1e-6) / 10;
  return `${v.toLocaleString("en-US", { maximumFractionDigits: v >= 1000 ? 0 : 1 })}%`;
}

export function formatBytes(n: number): string {
  const units = ["B", "KB", "MB", "GB"];
  let i = 0;
  let v = n;
  while (Math.abs(v) >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? Math.round(v) : v.toFixed(1)} ${units[i]}`;
}

export function formatValue(v: unknown, unit: Unit = "none"): string {
  const n = toNumber(v);
  if (typeof v === "boolean") return yesNo(v);
  if (n === null) return v === null || v === undefined ? "—" : String(v);
  switch (unit) {
    case "ms":
      return formatMs(n);
    case "percent":
      return formatPercent(n);
    case "bytes":
      return formatBytes(n);
    case "bytes_per_s":
      return `${formatBytes(n)}/s`;
    case "count":
      return formatCount(n);
    default:
      return formatCount(n, false);
  }
}

/** Axis ticks: always compact, so labels stay narrow. */
export function formatAxis(n: number, unit: Unit = "none"): string {
  switch (unit) {
    case "ms":
      return n >= 1000 ? `${compactFmt.format(n / 1000)}s` : `${tick(n)}ms`;
    case "percent":
      return `${tick(n)}%`;
    case "bytes":
      return formatBytes(n);
    case "bytes_per_s":
      return `${formatBytes(n)}/s`;
    default:
      return tick(n);
  }
}

export function bucketLabel(seconds: number): string {
  if (seconds >= 3600) return `${+(seconds / 3600).toFixed(1)} h`;
  if (seconds >= 60) return `${+(seconds / 60).toFixed(1)} min`;
  return `${seconds} s`;
}

/** Split a formatted value into number and unit so tiles can style the unit. */
export function splitUnit(text: string): [string, string] {
  const m = text.match(/^(-?[\d.,]+[KMBT]?)\s*(.*)$/);
  return m ? [m[1], m[2]] : [text, ""];
}

/** Guess a column's unit from its name, for tables and LLM results. */
export function unitForColumn(name: string, fallback: Unit = "none"): Unit {
  const n = name.toLowerCase();
  if (/(^|_)(ms|latency|duration|p\d{2}|avg_ms|p50|p95|p99)($|_)/.test(n) || n.endsWith("_ms")) return "ms";
  if (/(rate|pct|percent|share)($|_)/.test(n)) return "percent";
  if (/speed$/.test(n)) return "bytes_per_s";
  if (/(size|bytes)($|_)/.test(n)) return "bytes";
  if (/(count|requests|errors|occurrences|users|hits|total|calls|^n$)/.test(n)) return "count";
  return fallback;
}

export function isTimeColumn(name: string): boolean {
  return /(^|_)(created_at|last_seen|first_seen|time|timestamp|at)$/.test(name.toLowerCase());
}

export function humanize(col: string): string {
  const special: Record<string, string> = {
    p50: "p50",
    p90: "p90",
    p95: "p95",
    p99: "p99",
    p50_ms: "p50",
    p95_ms: "p95",
    p99_ms: "p99",
    max_ms: "Max",
    avg_ms: "Avg",
    error_rate: "5xx rate",
    client_error_rate: "4xx rate",
    server_errors: "5xx",
    client_errors: "4xx",
    user_id: "User ID",
    t: "Time",
  };
  if (special[col]) return special[col];
  const words = col.split("_").map((w) => ACRONYMS[w] ?? w);
  const s = words.join(" ");
  return s.charAt(0).toUpperCase() + s.slice(1);
}

// Abbreviations shown in capitals wherever a column name becomes a label.
const ACRONYMS: Record<string, string> = Object.fromEntries(
  ["api", "cpu", "db", "dns", "gc", "http", "https", "id", "ids", "io", "ip", "js", "jvm", "os", "ram", "rss", "rps", "sdk", "slo", "sql", "ssl", "tcp", "tls", "ttfb", "ui", "url", "uuid", "lcp", "inp", "cls", "fcp", "otlp", "iops", "kb", "mb", "gb"].map((w) => [w, w.toUpperCase()]),
);

/** An enum-like word as a label: "auth_bruteforce" → "Auth bruteforce", "warning" → "Warning". */
export function titleCase(s: string): string {
  const t = s.replace(/[_-]+/g, " ").trim();
  return t.charAt(0).toUpperCase() + t.slice(1);
}

/** A result with one column's values turned into labels, e.g. enum series names for a chart legend. */
export function relabelColumn(res: Result, column: string, label: (v: string) => string): Result {
  const i = res.columns.indexOf(column);
  if (i < 0) return res;
  return { ...res, rows: res.rows.map((r) => r.map((v, j) => (j === i && v != null ? label(String(v)) : v))) };
}

/** A boolean as a label. */
export function yesNo(v: unknown): string {
  return v ? "Yes" : "No";
}

export function escapeHtml(s: string): string {
  return s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);
}
