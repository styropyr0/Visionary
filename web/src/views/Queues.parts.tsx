import { Database, Rabbit, Server, Waves, type LucideIcon } from "lucide-react";
import { formatCount, toNumber } from "../lib/format";
import { FLAG_LABEL, type Broker, type QueueFlag } from "../lib/jobs";

const KIND_ICON: Record<string, LucideIcon> = { rabbitmq: Rabbit, redis: Database, kafka: Waves };

export function BrokerIcon({ kind, size = 16 }: { kind: string; size?: number }) {
  const Icon = KIND_ICON[kind] ?? Server;
  return (
    <span className={`queue-kind-icon ${kind}`} aria-hidden>
      <Icon size={size} />
    </span>
  );
}

export function brokerState(b: Broker): { tone: string; text: string } {
  if (b.stale) return { tone: "stale", text: "Not reporting" };
  if (!b.up) return { tone: "down", text: "Unreachable" };
  if (b.alarms.length) return { tone: "degraded", text: `Alarm: ${b.alarms.join(", ")}` };
  return { tone: "up", text: "Healthy" };
}

/** A trend from zero, so a flat queue looks flat. */
export function DepthSpark({ points, width = 120, height = 28, tone = "" }: { points: (number | null)[]; width?: number; height?: number; tone?: string }) {
  const vals = points.filter((p): p is number => p !== null);
  if (vals.length < 2) return <span className="dim queue-spark-empty">—</span>;
  const max = Math.max(...vals, 1);
  const x = (i: number) => (i / (points.length - 1)) * width;
  const y = (v: number) => height - 2 - (v / max) * (height - 4);
  const pts = points.flatMap((p, i) => (p === null ? [] : [`${x(i).toFixed(1)},${y(p).toFixed(1)}`]));
  const firstX = x(points.findIndex((p) => p !== null)).toFixed(1);
  const lastX = x(points.length - 1 - [...points].reverse().findIndex((p) => p !== null)).toFixed(1);
  // gaps between samples are joined: depth changes between reads anyway
  const line = `M${pts.join("L")}`;
  const area = `${line}L${lastX},${height}L${firstX},${height}Z`;
  return (
    <svg className={`queue-spark ${tone}`} width={width} height={height} viewBox={`0 0 ${width} ${height}`} aria-hidden>
      <path className="area" d={area} />
      <path className="line" d={line} />
    </svg>
  );
}

export function FlagPills({ flags }: { flags: QueueFlag[] }) {
  if (!flags.length) return null;
  return (
    <span className="queue-flags">
      {flags.map((f) => (
        <span key={f} className={`queue-flag ${f}`}>
          {FLAG_LABEL[f] ?? f}
        </span>
      ))}
    </span>
  );
}

export function num(v: unknown): number | null {
  return toNumber(v) ?? null;
}

export function count(v: number | null | undefined) {
  return v === null || v === undefined ? <span className="dim">—</span> : formatCount(v, false);
}

export function rate(v: number | null | undefined) {
  if (v === null || v === undefined) return <span className="dim">—</span>;
  return `${v < 10 ? v.toFixed(1) : formatCount(Math.round(v), false)}/s`;
}

export function age(s: number | null | undefined): string {
  if (s === null || s === undefined) return "—";
  if (s < 60) return `${Math.round(s)} s`;
  if (s < 3600) return `${Math.round(s / 60)} min`;
  if (s < 86400) return `${(s / 3600).toFixed(1)} h`;
  return `${(s / 86400).toFixed(1)} d`;
}

export function growth(g: number | null | undefined) {
  if (g === null || g === undefined || Math.abs(g) < 0.5) return <span className="dim">steady</span>;
  const up = g > 0;
  return (
    <span className={up ? "queue-growth up" : "queue-growth down"}>
      {up ? "+" : "−"}
      {formatCount(Math.abs(Math.round(g)), false)}/min
    </span>
  );
}
