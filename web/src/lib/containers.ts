import type { DeployMarker } from "../charts/option";
import { api, rangeQuery, type Result } from "./api";
import { formatBytes, titleCase, toNumber } from "./format";
import { useApp } from "./state";
import { useQuery } from "./useQuery";

export interface ContainerSizing {
  host: string;
  name: string;
  source: "agent" | "sdk";
  hours: number;
  mem_peak_mb: number;
  mem_limit_mb: number | null;
  mem_advice: Advice;
  mem_suggest_mb?: number;
  cpu_peak_cores: number;
  cpu_limit_cores: number | null;
  cpu_advice: Advice;
  cpu_suggest_cores?: number;
  growth?: { mb_per_hour: number; full_at: string; own_limit: boolean };
}

export type Advice = "no_limit" | "lower" | "raise" | "ok" | "";

export interface ContainerInfo {
  details: {
    created?: string;
    restart_policy?: string;
    command?: string;
    user?: string;
    mounts?: { type: string; source?: string; target: string; read_only?: boolean }[];
    networks?: { name: string; ip?: string }[];
    env?: string[];
    risks?: string[];
    risks_off?: boolean;
    agent?: boolean;
    health?: { status: string; failing_streak?: number; exit_code: number; output?: string };
  } | null;
  image: ContainerImage | null;
  processes: Result;
  processes_at?: string;
}

export interface ContainerImage {
  id: string;
  name: string;
  bytes: number;
  created?: string;
  os?: string;
  arch?: string;
  update: "current" | "newer" | "pinned" | "local" | "off" | "unknown";
  update_note?: string;
  ecosystem?: string;
  packages: number;
  packages_note?: string;
  checked_at: string;
  vuln_counts?: VulnCounts;
  vulns?: ImageVuln[];
  vulns_checked?: string;
  lookup_enabled: boolean;
}

export type VulnSeverity = "critical" | "high" | "medium" | "low" | "unknown";
export type VulnCounts = Partial<Record<VulnSeverity | "total" | "fixable", number>>;

export interface ImageVuln {
  id: string;
  osv: string;
  package: string;
  version: string;
  severity: VulnSeverity;
  fixed?: string;
  summary?: string;
}

export const KIND_LABEL: Record<string, string> = {
  restarted: "Restarted",
  oom_killed: "Out of memory",
  exited: "Exited",
  unhealthy: "Unhealthy",
  healthy: "Healthy again",
  deployed: "New image",
  recreated: "Recreated",
};

export const kindLabel = (k: unknown) => KIND_LABEL[String(k)] ?? titleCase(String(k));

export function useSizing() {
  const { resolved, tick } = useApp();
  const qs = rangeQuery(resolved.from, resolved.to);
  return useQuery<{ containers: ContainerSizing[]; min_hours: number }>(`ctr-sizing?${qs}#${tick}`, (signal) => api(`/api/containers/sizing?${qs}`, { signal }));
}

/** An agent container's setup, image and processes; nothing for one an SDK reports. */
export function useContainerInfo(host: string, container: string, on: boolean) {
  const { tick } = useApp();
  const qs = new URLSearchParams({ host, container });
  return useQuery<ContainerInfo>(on ? `ctr-info?${qs}#${tick}` : null, (signal) => api(`/api/containers/detail?${qs}`, { signal }));
}

export const sizingKey = (host: unknown, name: unknown) => `${String(host)}/${String(name)}`;

export const mb = (v: number) => formatBytes(v * 1048576);
export const cores = (v: number) => `${v} ${v === 1 ? "core" : "cores"}`;

/** Runs as root is common and says little on its own; the rest hand over the host. */
export const seriousRisks = (risks: string[]) => risks.filter((r) => r !== "runs as root");

const EXIT_MEANING: Record<number, string> = {
  0: "finished normally",
  1: "the program failed",
  125: "the engine could not start it",
  126: "the command is not executable",
  127: "command not found",
  134: "the program aborted (SIGABRT)",
  137: "killed (SIGKILL): out of memory, or stopped too slowly",
  139: "crashed with a memory error (SIGSEGV)",
  143: "asked to stop (SIGTERM)",
};

export const exitMeaning = (code: number) => EXIT_MEANING[code];

/** Container events as chart markers; ones too close together to label apart share a marker. */
export function eventMarks(events: Record<string, unknown>[], from: Date, to: Date): DeployMarker[] {
  const near = (to.getTime() - from.getTime()) / 40;
  const out: { ts: number; kinds: Map<string, number> }[] = [];
  const sorted = events
    .filter((e) => e.kind !== "healthy")
    .map((e) => ({ kind: String(e.kind), n: toNumber(e.count) ?? 1, ts: Date.parse(String(e.happened_at ?? e.created_at)) }))
    .filter((e) => Number.isFinite(e.ts))
    .sort((a, b) => a.ts - b.ts);
  for (const e of sorted) {
    let mark = out[out.length - 1];
    if (!mark || e.ts - mark.ts >= near) out.push((mark = { ts: e.ts, kinds: new Map() }));
    mark.kinds.set(e.kind, (mark.kinds.get(e.kind) ?? 0) + e.n);
  }
  return out.map((m) => ({
    version: "",
    service: "",
    deployed_at: new Date(m.ts).toISOString(),
    text: [...m.kinds].map(([k, n]) => kindLabel(k) + (n > 1 ? ` ×${n}` : "")).join(", "),
  }));
}
