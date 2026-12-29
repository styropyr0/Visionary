import type { ReactNode } from "react";
import { formatCount } from "../lib/format";
import { cellTitle, formatRelative } from "../lib/time";

/** "1 finding", "2 findings". */
export function count(n: number, one: string, many: string): string {
  return `${formatCount(n, false)} ${n === 1 ? one : many}`;
}

/** How long ago, with the full time on hover. */
export function When({ at }: { at?: string }) {
  if (!at) return <span className="sec-when" />;
  return (
    <time className="sec-when" dateTime={at} title={cellTitle(at)}>
      {formatRelative(at)}
    </time>
  );
}

/** A calm empty state: an icon tile, a line saying so and a line of help. */
export function SecEmpty({ icon, title, tone = "", children }: { icon: ReactNode; title: string; tone?: string; children?: ReactNode }) {
  return (
    <div className="sec-empty">
      <span className={`sec-tile ${tone}`}>{icon}</span>
      <div>
        <strong>{title}</strong>
        {children && <p>{children}</p>}
      </div>
    </div>
  );
}
