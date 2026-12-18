import { sentence } from "./format";
/** bytes_per_s is a rate: shown as "12.4 MB/s". */
export type Unit = "count" | "ms" | "percent" | "bytes" | "bytes_per_s" | "none";
export type VizType = "timeseries" | "bar" | "pie" | "sankey" | "stat" | "table";

export interface Viz {
  type: VizType;
  x?: string;
  y?: string[];
  series?: string;
  stack?: boolean;
  unit?: Unit;
  /** Color bars by HTTP status class instead of a series color. */
  colorBy?: "status";
  mark?: "line" | "area" | "step" | "bars";
  connect?: boolean;
  fill?: "zero";
  orient?: "vertical";
  /** sankey: the row's flow columns in order, source stage first. */
  stages?: string[];
  /** sankey: the row's column holding each link's weight. */
  value?: string;
}

export interface Result {
  columns: string[];
  rows: unknown[][];
  truncated: boolean;
  rows_read: number;
  duration_ms: number;
  sql: string;
  bucket: number;
  from: string;
  to: string;
}

export interface Answer {
  title: string;
  description: string;
  viz: Viz;
  query: string;
  result: Result;
  attempts: number;
  model: string;
}

export interface Panel {
  id: number;
  title: string;
  description: string;
  prompt: string;
  query: string;
  viz: Viz;
  created_at: string;
}

export interface Meta {
  ask_enabled: boolean;
  app_name: string;
  model: string;
  routes: string[];
  max_rows: number;
  max_range_days: number;
  /** Apdex threshold T in ms: satisfied within T, tolerating within 4T. */
  apdex_ms: number;
  /** SLO: target percent of requests that succeed within T. */
  slo_target: number;
  /** Which kinds of SDK data have ever been written. */
  sources?: { requests: boolean; spans: boolean; system: boolean; errors: boolean; profiles: boolean; logs: boolean; metrics?: boolean };
  /** Why sign-in is off ("" while it is on): VISIONARY_ENABLE_AUTH=false, or not set up yet. */
  sign_in_open?: "" | "disabled" | "unconfigured";
}

export interface SessionUser {
  id: string;
  name: string;
  handle: string;
  roles: string[];
}

/** How sign-in works, served by the server from its auth config. */
export interface AuthConfig {
  provider: string;
  type: "otp" | "password" | "shared" | "accounts" | "sso" | "none";
  identifier: {
    label: string;
    placeholder?: string;
    input?: "tel" | "email" | "text";
    normalize?: "digits" | "lowercase" | "trim";
    pattern_hint?: string;
  };
  code_length?: number;
  resend_seconds?: number;
  location: "none" | "optional" | "required";
  allowed_roles: string[];
  /** Why sign-in is off, when type is "none". */
  open?: "disabled" | "unconfigured";
  /** A saved setup that can't be used: nobody can sign in until it is fixed. */
  error?: string;
  sso?: { id: string; name: string; kind: "oidc" | "saml" }[];
}

export interface SessionInfo {
  user: SessionUser;
  expires_at: string;
}

export interface StatsResponse {
  current: Result;
  previous: Result | null;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    /** The parsed error body, for answers that carry more than a message. */
    public data?: Record<string, unknown>,
  ) {
    super(message);
  }
}

export const UNAUTHORIZED_EVENT = "va:unauthorized";

/** Fired when the server wants two-step sign-in set up before anything else. */
export const TWO_STEP_SETUP_EVENT = "va:two-step-setup";

/** Fired after a change, so open panels read again */
export const CHANGED_EVENT = "va:changed";

export async function changed<T>(p: Promise<T>): Promise<T> {
  const v = await p;
  window.dispatchEvent(new Event(CHANGED_EVENT));
  return v;
}

export async function api<T>(path: string, init: RequestInit & { json?: unknown } = {}): Promise<T> {
  const { json, headers, ...rest } = init;
  const res = await fetch(path, {
    credentials: "same-origin",
    ...rest,
    headers: {
      Accept: "application/json",
      ...(json !== undefined ? { "Content-Type": "application/json" } : {}),
      ...headers,
    },
    body: json !== undefined ? JSON.stringify(json) : rest.body,
  });
  if (res.status === 204) {
    return undefined as T;
  }
  let body: unknown = null;
  try {
    body = await res.json();
  } catch {
    // Non-JSON error pages fall through to the status message.
  }
  if (!res.ok) {
    const msg =
      body && typeof body === "object" && "error" in body ? String((body as { error: unknown }).error) : res.statusText;
    const data = body && typeof body === "object" ? (body as Record<string, unknown>) : undefined;
    if (res.status === 401 && !path.startsWith("/api/auth/")) {
      window.dispatchEvent(new CustomEvent<string>(UNAUTHORIZED_EVENT, { detail: msg }));
    }
    if (res.status === 403 && data?.two_step_setup) {
      window.dispatchEvent(new CustomEvent(TWO_STEP_SETUP_EVENT));
    }
    throw new ApiError(res.status, sentence(msg || `Request failed (${res.status})`), data);
  }
  return body as T;
}

export function rangeQuery(from: Date, to: Date, extra: Record<string, string> = {}): string {
  const p = new URLSearchParams({ from: from.toISOString(), to: to.toISOString(), ...extra });
  for (const [k, v] of [...p.entries()]) {
    if (v === "") p.delete(k);
  }
  return p.toString();
}
