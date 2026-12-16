import type { Origin } from "../lib/locations";

/** Where a request came from, or why that isn't known */
export function OriginPlace({ origin }: { origin: Origin | undefined }) {
  if (!origin || origin.kind === "none") return <span className="dim">No client address recorded</span>;
  if (origin.kind === "private") return <span className="dim">Private network, so it has no location</span>;
  const network = origin.network && (
    <span className="dim">
      {origin.network}
      {origin.asn ? ` (AS${origin.asn})` : ""}
    </span>
  );
  if (!origin.enabled)
    return (
      <span>
        {network}
        {network && <span className="dim"> · </span>}
        <span className="dim">No location database is set. </span>
        <a href="#/locations">Set one up</a>
      </span>
    );
  if (!origin.place && !network) return <span className="dim">Not in the location database</span>;
  return (
    <span>
      {origin.country ? <a href={`#/locations?country=${encodeURIComponent(origin.country)}`}>{origin.place}</a> : <span className="dim">Place unknown</span>}
      {network && <span className="dim"> · </span>}
      {network}
    </span>
  );
}
