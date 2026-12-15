import { AlertOctagon, CheckCircle2, Gauge, TriangleAlert } from "lucide-react";
import { useApp } from "../../lib/state";
import { useQuery } from "../../lib/useQuery";
import { alertsApi, describeCondition, type AlertsMeta, type SeriesStateName, type SLOItem, type SLOStatus } from "../../lib/alerts";
import { formatBudgetUsed, formatCount, formatGoodShare, formatMs } from "../../lib/format";
import { formatDateTime } from "../../lib/time";
import { StateBadge } from "./bits";
import { ErrorNotice } from "../ErrorNotice";

/** The alert needs both windows of a pair over its rate. */
const PAIRS = [
  { long: "1h", short: "5m", rate: 14.4 },
  { long: "6h", short: "30m", rate: 6 },
];

export function SLOsTab({ meta, refreshKey }: { meta: AlertsMeta; refreshKey: number }) {
  const { tick } = useApp();
  const slos = useQuery(`slos#${tick}.${refreshKey}`, (signal) => alertsApi.slos(signal));
  const list = slos.data?.slos ?? [];
  if (slos.error) return <ErrorNotice title="Could not load SLOs" error={slos.error} />;
  if (slos.data && list.length === 0) {
    return (
      <div className="empty panel">
        <div className="empty-icon">
          <Gauge size={20} />
        </div>
        <h3>No SLOs yet</h3>
        <p>
          Create a rule of type "SLO burn rate" in Rules, for all traffic, a route or a service. A request is good when it succeeds within {meta.apdex_ms} ms; the
          error budget is the share the target lets be slow or fail over 30 days.
        </p>
      </div>
    );
  }
  return (
    <div className={`al-slos ${slos.loading ? "refetching" : ""}`}>
      {list.map((it) => (
        <SLOCard key={it.rule.id} item={it} meta={meta} />
      ))}
    </div>
  );
}

function SLOCard({ item, meta }: { item: SLOItem; meta: AlertsMeta }) {
  const st = item.status;
  return (
    <section className="panel al-slo">
      <div className="al-slo-head">
        <div>
          <h3>{item.rule.name}</h3>
          <p className="al-hint">{describeCondition(item.rule, meta.metrics)}</p>
        </div>
      </div>
      {item.error && <p className="form-error">{item.error}</p>}
      {st && <Budget st={st} apdexMs={meta.apdex_ms} />}
      {st && <BurnAlerts st={st} state={item.rule.enabled ? item.rule.status.state : "disabled"} />}
    </section>
  );
}

function Budget({ st, apdexMs }: { st: SLOStatus; apdexMs: number }) {
  if (st.budget_remaining === null || st.total_30d === 0) {
    return <p className="al-hint">No requests in the last 30 days, so there is nothing to measure yet.</p>;
  }
  const used = (1 - st.budget_remaining) * 100;
  const allowed = st.total_30d * (1 - st.target / 100);
  const tone = used > 100 ? "critical" : used >= 75 ? "warning" : "good";
  const verdict = used > 100 ? "Missing target" : used >= 75 ? "Close to missing" : "Meeting target";
  const Icon = tone === "good" ? CheckCircle2 : tone === "warning" ? TriangleAlert : AlertOctagon;
  const decimals = Math.max(2, (String(st.target).split(".")[1]?.length ?? 0) + 1);
  return (
    <div className="al-budget">
      <div className="al-budget-label">
        <strong>{formatGoodShare(100 * (1 - st.bad_30d / st.total_30d), decimals)}</strong>
        <span>good, target {st.target}%</span>
        <span className={`al-budget-tone ${tone}`}>
          <Icon size={13} aria-hidden />
          {verdict}
        </span>
      </div>
      <div className="al-budget-track" role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(Math.min(100, used))} aria-valuetext={`${formatBudgetUsed(used)} used`} aria-label="Error budget used">
        <div className={`al-budget-fill ${tone}`} style={{ width: `${Math.min(100, used)}%` }} />
      </div>
      <p className="al-budget-used">
        {formatBudgetUsed(used)} of the error budget used: {formatCount(st.bad_30d, false)} slow or failed, {allowed < 1 ? "fewer than 1" : formatCount(Math.floor(allowed + 1e-6), false)} allowed in{" "}
        {formatCount(st.total_30d, false)} {st.total_30d === 1 ? "request" : "requests"}.
      </p>
      <p className="al-hint">
        Good means no server error and done within {formatMs(apdexMs)}, or the route's own threshold.
        {st.since && ` Requests only go back to ${formatDateTime(new Date(st.since))}, so this covers less than 30 days.`}
        {allowed < 1 && " With this little traffic, one bad request uses the whole budget."}
      </p>
    </div>
  );
}

function BurnAlerts({ st, state }: { st: SLOStatus; state: SeriesStateName | "disabled" }) {
  return (
    <div className="al-burn-box">
      <div className="al-burn-head">
        <span>Burn rate alert</span>
        <StateBadge state={state} />
      </div>
      <table className="data al-burn">
        <thead>
          <tr>
            <th>Fires when both reach</th>
            <th className="num">Longer window</th>
            <th className="num">Shorter window</th>
          </tr>
        </thead>
        <tbody>
          {PAIRS.map((p) => {
            const hot = (st.burn[p.long] ?? 0) >= p.rate && (st.burn[p.short] ?? 0) >= p.rate;
            return (
              <tr key={p.long}>
                <td className={hot ? "al-hot" : ""}>
                  {p.rate}×{hot && ", reached"}
                </td>
                {[p.long, p.short].map((w) => (
                  <td key={w} className="num">
                    <span className={hot ? "al-hot" : ""}>{st.requests[w] ? `${(st.burn[w] ?? 0).toFixed(1)}×` : "No requests"}</span> <span className="dim">last {w}</span>
                  </td>
                ))}
              </tr>
            );
          })}
        </tbody>
      </table>
      <p className="al-hint">This is about speed, not the total: 1× uses exactly the whole budget in 30 days. The alert can be OK while the target is already missed.</p>
    </div>
  );
}
