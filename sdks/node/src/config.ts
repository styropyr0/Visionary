import type { DbStats } from "./system/recorder.js";
import type { Explainer } from "./telemetry/explain.js";
import type { Logger } from "./log.js";
import { pushEnvironment } from "./store/push.js";

/** Who made a request. Only `id` is required. */
export interface User {
  id: string | number;
  handle?: string;
  role?: string;
}

export type Dialect = "sqlite" | "postgres" | "mysql";

/**
 * Options for `init()`. Every field is optional; anything left out comes from
 * the `VISIONARY_*` environment variables (see the README).
 *
 * Storage is chosen in this order: `db` (a pool or connection the app already
 * has), `databaseUrl`, then the `d1` credentials.
 */
export interface Options {
  /** A `pg.Pool`, a `mysql2` pool (callback or promise API), a
   * `better-sqlite3` Database or a `node:sqlite` DatabaseSync. The app keeps
   * owning it; `close()` does not end it. */
  db?: unknown;
  /** The SQL flavour of `db`; detected when left out. */
  dialect?: Dialect;
  /** postgres://, mysql://, sqlite:///abs/path.db, sqlite://relative.db, d1://, or
   * visionary:// (Settings → API keys → Data push) to send rows to the Visionary server over HTTP */
  databaseUrl?: string;
  d1?: { accountId?: string; databaseId?: string; apiToken?: string; apiBase?: string };
  /** Labels this process's rows (default: the hostname, or the service when the hostname is a container ID) */
  instance?: string;
  service?: string;
  /** Required: where this copy runs, such as production or stage (VISIONARY_ENVIRONMENT).
   * Without a valid one nothing is collected; see `normalizeEnvironment`.
   * The one in a visionary:// URL wins. */
  environment?: string;
  /** The release; defaults to the platform's commit variable. */
  version?: string;
  logger?: Logger;

  logRequests?: boolean;
  pathPrefix?: string;
  captureBodies?: boolean;
  maxBodyBytes?: number;
  /** Days of api_logs, spans, errors, profiles and app_logs the SDK keeps (VISIONARY_LOG_RETENTION_DAYS).
   * 0, the default, deletes nothing: the Visionary server applies Settings → Retention. */
  retentionDays?: number;
  redactHeaders?: string[];
  redactFields?: string[];
  redactRequestFields?: string[];
  errorCodeField?: string;
  errorKeyField?: string;
  /** Fills in handle and role for a user id, once per user per batch. Keep it cheap */
  lookupUser?: (id: string) => LookupResult | Promise<LookupResult>;
  /** Rows per write (default 500, at most 2000). D1 always takes 50 */
  batchSize?: number;

  /** Settings → Server → Ingest can also turn system metrics off for every service */
  systemMetrics?: boolean;
  /** Seconds between samples (default 15). */
  systemInterval?: number;
  /** Days of system_metrics the SDK keeps (VISIONARY_SYSTEM_RETENTION_DAYS); 0, the default, deletes nothing. */
  systemRetentionDays?: number;
  /** Pool stats for the db_* columns; see `pgPoolStats`. */
  dbStats?: () => DbStats | undefined;
  /** Filesystem reported in the disk_* columns (default: the working directory). */
  diskPath?: string;

  spans?: boolean;
  spanThresholdMs?: number;
  spanMax?: number;
  /** Record outbound fetch/undici and http/https calls (default true). */
  instrumentHttp?: boolean;
  errors?: boolean;
  /** Record uncaught exceptions with `uncaughtExceptionMonitor` (default true). */
  captureUncaught?: boolean;
  /** Databases the dashboard may ask query plans of (see explainWith). */
  explain?: Explainer[];
  /**
   * Take CPU profiles when the dashboard turns them on (Settings →
   * Profiling). Default true; false never profiles, whatever the dashboard says.
   */
  profile?: boolean;
  /** Capture app logs routed to the SDK (captureConsole, pinoStream, winstonTransport). Default true (VISIONARY_LOGS). */
  logs?: boolean;
  /** Lowest level kept until Settings → Logs has been read (VISIONARY_LOG_LEVEL, default info). */
  logLevel?: string;
  /** Write custom metrics (VISIONARY_METRICS, default true) */
  metrics?: boolean;
  /** Seconds between metrics rows (VISIONARY_METRICS_INTERVAL, default 15) */
  metricsInterval?: number;
  /** Label sets kept per metric, later ones dropped (VISIONARY_METRICS_MAX_SERIES, default 1000) */
  metricsMaxSeries?: number;
  /** Enforce the dashboard's rate limits (VISIONARY_RATE_LIMIT, default true) */
  rateLimit?: boolean;
  /** Report installed packages to app_packages (VISIONARY_PACKAGES, default true) */
  packages?: boolean;
}

export type LookupResult = { handle?: string; role?: string } | null | undefined;

export interface Config {
  db: unknown;
  dialect: Dialect | "";
  databaseUrl: string;
  d1: { accountId: string; databaseId: string; apiToken: string; apiBase: string };
  instance: string;
  service: string;
  /** Normalised; empty when missing or not a valid name. */
  environment: string;
  version: string;
  logRequests: boolean;
  pathPrefix: string;
  captureBodies: boolean;
  maxBodyBytes: number;
  retentionDays: number;
  redactHeaders: string[];
  redactFields: string[];
  redactRequestFields: string[];
  errorCodeField: string;
  errorKeyField: string;
  lookupUser?: Options["lookupUser"];
  batchSize: number;
  systemMetrics: boolean;
  systemInterval: number;
  systemRetentionDays: number;
  dbStats?: Options["dbStats"];
  diskPath: string;
  spans: boolean;
  spanThresholdMs: number;
  spanMax: number;
  instrumentHttp: boolean;
  errors: boolean;
  captureUncaught: boolean;
  explain: Explainer[];
  profile: boolean;
  logs: boolean;
  logLevel: string;
  metrics: boolean;
  metricsInterval: number;
  metricsMaxSeries: number;
  rateLimit: boolean;
  packages: boolean;
}

type Env = Record<string, string | undefined>;

// The hostname Docker gives a container, new on every rebuild
const CONTAINER_ID = /^([0-9a-f]{12}|[0-9a-f]{64})$/;

/** The hostname, or the service (else node-app) when the hostname is a container ID */
export function defaultInstance(host: string, service: string): string {
  if (host !== "" && !CONTAINER_ID.test(host)) return host;
  return service || "node-app";
}

const ENVIRONMENT_NAME = /^[a-z0-9][a-z0-9._-]{0,62}$/;

/** Trims and lowercases an environment name (production, stage). Returns ""
 * for one that is empty or not made of a-z, 0-9, dots, dashes and
 * underscores, starting with a letter or digit, 63 at most. */
export function normalizeEnvironment(value: string | undefined): string {
  const v = String(value ?? "").trim().toLowerCase();
  return ENVIRONMENT_NAME.test(v) ? v : "";
}

/** The configuration from the environment, with `opts` taking precedence. */
export function resolveConfig(opts: Options = {}, env: Env = process.env): Config {
  const s = (key: string, def = ""): string => (env[key] ?? "").trim() || def;
  const databaseUrl = opts.databaseUrl ?? s("VISIONARY_DATABASE_URL");
  // The server files every row under the key's environment
  const pushed = opts.db ? "" : pushEnvironment(databaseUrl);
  return {
    db: opts.db,
    dialect: opts.dialect ?? "",
    databaseUrl,
    d1: {
      accountId: opts.d1?.accountId ?? s("D1_ACCOUNT_ID"),
      databaseId: opts.d1?.databaseId ?? s("D1_DATABASE_ID"),
      apiToken: opts.d1?.apiToken ?? s("D1_API_TOKEN"),
      apiBase: opts.d1?.apiBase ?? s("D1_API_BASE"),
    },
    instance: opts.instance ?? s("VISIONARY_INSTANCE"),
    service: opts.service ?? s("VISIONARY_SERVICE"),
    environment: normalizeEnvironment(pushed || (opts.environment ?? s("VISIONARY_ENVIRONMENT"))),

    version: opts.version ?? releaseFromEnv(env),
    logRequests: opts.logRequests ?? parseBool(s("VISIONARY_LOG_REQUESTS"), true),
    pathPrefix: opts.pathPrefix ?? s("VISIONARY_LOG_PATH_PREFIX"),
    captureBodies: opts.captureBodies ?? parseBool(s("VISIONARY_LOG_BODIES"), true),
    maxBodyBytes: positive(opts.maxBodyBytes ?? parseInt0(s("VISIONARY_LOG_MAX_BODY_BYTES"), 8192), 8192),
    retentionDays: opts.retentionDays ?? parseInt0(s("VISIONARY_LOG_RETENTION_DAYS"), 0),
    redactHeaders: opts.redactHeaders ?? parseList(s("VISIONARY_LOG_REDACT_HEADERS")),
    redactFields: opts.redactFields ?? parseList(s("VISIONARY_LOG_REDACT_FIELDS")),
    redactRequestFields: opts.redactRequestFields ?? parseList(s("VISIONARY_LOG_REDACT_REQUEST_FIELDS")),
    errorCodeField: opts.errorCodeField ?? s("VISIONARY_LOG_ERROR_CODE_FIELD", "error.code"),
    errorKeyField: opts.errorKeyField ?? s("VISIONARY_LOG_ERROR_KEY_FIELD", "error.key"),
    lookupUser: opts.lookupUser,
    batchSize: opts.batchSize ?? 0,
    systemMetrics: opts.systemMetrics ?? parseBool(s("VISIONARY_SYSTEM_METRICS"), true),
    systemInterval: opts.systemInterval ?? parseDuration(s("VISIONARY_SYSTEM_INTERVAL"), 15),
    systemRetentionDays: opts.systemRetentionDays ?? parseInt0(s("VISIONARY_SYSTEM_RETENTION_DAYS"), 0),
    dbStats: opts.dbStats,
    diskPath: opts.diskPath ?? "",
    spans: opts.spans ?? parseBool(s("VISIONARY_SPANS"), true),
    spanThresholdMs: opts.spanThresholdMs ?? parseInt0(s("VISIONARY_SPAN_THRESHOLD_MS"), 100),
    spanMax: opts.spanMax ?? parseInt0(s("VISIONARY_SPAN_MAX"), 100),
    instrumentHttp: opts.instrumentHttp ?? true,
    errors: opts.errors ?? parseBool(s("VISIONARY_ERRORS"), true),
    captureUncaught: opts.captureUncaught ?? true,
    explain: parseBool(s("VISIONARY_EXPLAIN"), true) ? (opts.explain ?? []) : [],
    profile: opts.profile ?? parseBool(s("VISIONARY_PROFILE"), true),
    logs: opts.logs ?? parseBool(s("VISIONARY_LOGS"), true),
    logLevel: opts.logLevel ?? s("VISIONARY_LOG_LEVEL", "info"),
    metrics: opts.metrics ?? parseBool(s("VISIONARY_METRICS"), true),
    metricsInterval: positive(opts.metricsInterval ?? parseDuration(s("VISIONARY_METRICS_INTERVAL"), 15), 15),
    metricsMaxSeries: positive(opts.metricsMaxSeries ?? parseInt0(s("VISIONARY_METRICS_MAX_SERIES"), 1000), 1000),
    rateLimit: opts.rateLimit ?? parseBool(s("VISIONARY_RATE_LIMIT"), true),
    packages: opts.packages ?? parseBool(s("VISIONARY_PACKAGES"), true),
  };
}

const COMMIT_VARS = [
  "RAILWAY_GIT_COMMIT_SHA",
  "RENDER_GIT_COMMIT",
  "VERCEL_GIT_COMMIT_SHA",
  "HEROKU_SLUG_COMMIT",
  "SOURCE_VERSION",
  "GIT_COMMIT",
  "GITHUB_SHA",
  "K_REVISION",
];

/** VISIONARY_RELEASE, else the platform's commit variable; commit hashes are
 * shortened to 12 characters. */
export function releaseFromEnv(env: Env = process.env): string {
  for (const key of ["VISIONARY_RELEASE", ...COMMIT_VARS]) {
    const v = (env[key] ?? "").trim();
    if (v) return /^[0-9a-f]{13,}$/i.test(v) ? v.slice(0, 12) : v;
  }
  return "";
}

export function parseBool(value: string, def: boolean): boolean {
  const v = value.trim().toLowerCase();
  if (v === "true" || v === "1" || v === "yes") return true;
  if (v === "false" || v === "0" || v === "no") return false;
  return def;
}

function parseInt0(value: string, def: number): number {
  if (!/^\d+$/.test(value.trim())) return def;
  return Number(value.trim());
}

function positive(n: number, def: number): number {
  return n > 0 ? n : def;
}

export function parseList(value: string): string[] {
  return value
    .split(",")
    .map((p) => p.trim())
    .filter(Boolean);
}

const UNITS: Record<string, number> = { ns: 1e-9, us: 1e-6, "µs": 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 };

/** Seconds from "15", "15s", "500ms" or "1m30s" (Go duration syntax). */
export function parseDuration(value: string, def: number): number {
  const v = value.trim();
  if (!v) return def;
  if (/^\d+$/.test(v)) return Number(v);
  const re = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/gy;
  let total = 0;
  let pos = 0;
  for (let m = re.exec(v); m; m = re.exec(v)) {
    total += Number(m[1]) * UNITS[m[2]!]!;
    pos = re.lastIndex;
  }
  return pos === v.length && pos > 0 ? total : def;
}
