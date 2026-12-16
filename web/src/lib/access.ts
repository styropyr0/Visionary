import type { Region } from "../components/AreaMap";
import { api } from "./api";

export type AccessMode = "block" | "only";

export interface AccessSpec {
  mode: AccessMode | "";
  countries: string[];
  /** Drawn areas, used in place of countries */
  areas?: Region[];
  /** The status page and data collection answer everyone */
  open?: boolean;
}

export interface AccessTarget {
  kind: "visionary" | "host" | "container";
  host?: string;
  container?: string;
}

export interface AccessRule extends AccessTarget {
  id: number;
  updated_at: string;
  updated_by: string;
  confirmed: AccessSpec;
  trial: AccessSpec;
  on_trial: boolean;
  left_s?: number;
  /** A trial that ended without a confirmation */
  undone: boolean;
  state: "applied" | "waiting" | "error" | "idle";
  detail?: string;
}

export interface AccessHost {
  host: string;
  state: "ok" | "old" | "off" | "unsupported" | "silent";
  detail?: string;
  seen_at: string;
  ranges: number;
  containers: { name: string; state: string }[];
}

export interface AccessView {
  enabled: boolean;
  /** VISIONARY_ACCESS_RULES=false on the server */
  off: boolean;
  /** An admin paused every rule */
  paused: boolean;
  preparing: boolean;
  trial_s: number;
  rules: AccessRule[];
  hosts: AccessHost[];
  allow: string;
  peers: { kind: "admin" | "agent"; ip: string; who: string; seen_at: string }[];
  you: { ip: string; country: string; name: string; place: string; lat: number; lon: number; located: boolean; private: boolean; proxied: boolean; hidden: boolean };
  countries: { code: string; name: string }[];
}

export interface AccessCheck {
  ip: string;
  place: string;
  lat: number;
  lon: number;
  located: boolean;
  refused: boolean;
  why: string;
}

export const targetKey = (t: AccessTarget) => [t.kind, t.host ?? "", t.container ?? ""].join("|");

export const targetName = (t: AccessTarget) => (t.kind === "visionary" ? "Visionary" : t.kind === "host" ? t.host! : `${t.container} on ${t.host}`);

export const hasPlaces = (s: AccessSpec) => s.countries.length > 0 || (s.areas?.length ?? 0) > 0;

/** The spec in force now, or null when the rule does nothing */
export function inForce(r: AccessRule): AccessSpec | null {
  const spec = r.on_trial ? r.trial : r.confirmed;
  return spec.mode && hasPlaces(spec) ? spec : null;
}

export const accessApi = {
  view: (signal?: AbortSignal) => api<AccessView>("/api/access", { signal }),
  try: (target: AccessTarget, spec: AccessSpec) => api<AccessView>("/api/access/rules", { method: "POST", json: { ...target, ...spec } }),
  check: (ip: string, spec: AccessSpec, signal?: AbortSignal) => api<AccessCheck>("/api/access/check", { method: "POST", json: { ip, ...spec }, signal }),
  confirm: (id: number) => api<AccessView>(`/api/access/rules/${id}/confirm`, { method: "POST", json: {} }),
  undo: (id: number) => api<AccessView>(`/api/access/rules/${id}/undo`, { method: "POST", json: {} }),
  pause: () => api<AccessView>("/api/access/pause", { method: "POST", json: {} }),
  resume: () => api<AccessView>("/api/access/resume", { method: "POST", json: {} }),
  remove: (id: number) => api<AccessView>(`/api/access/rules/${id}`, { method: "DELETE" }),
  setAllowed: (list: string) => api("/api/settings/config", { method: "PUT", json: { access_allow_ips: list } }),
};
