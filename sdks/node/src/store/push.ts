import { promisify } from "node:util";
import { constants, gzip } from "node:zlib";
import { quietly } from "../context.js";
import type { Logger } from "../log.js";
import { errMessage } from "../log.js";
import type { Stmt, Value } from "./sql.js";
import type { Store } from "./store.js";

// Pushing over HTTP: a visionary:// URL sends rows to the Visionary server
// instead of a database (sdks/SPEC.md, "Pushing over HTTP"). PushStore reads
// table, columns and rows back out of the SDK's own statements; the server
// creates the tables and deletes old rows itself.

const PUSH_PATH = "/api/ingest/push";
/** Uncompressed JSON per request; the server takes 16 MB. */
export const PUSH_MAX_JSON = 4 << 20;
const MAX_REPLY = 4 << 20;
const TIMEOUT_MS = 30_000;
const BODY_START = `{"tables":[`;
const BODY_END = "]}";

const BAD_URL =
  "visionary: the visionary:// URL is not valid; copy it again from Settings → API keys (visionary://KEY@host?environment=production)";

const gzipAsync = promisify(gzip);

/** An answer other than 200, or status 0 when none came. */
export class PushError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly retryAfterMs = 0,
  ) {
    super(status ? `visionary push: status ${status}: ${message}` : `visionary push: ${message}`);
  }
}

function parse(raw: string): URL | undefined {
  try {
    const u = new URL(raw.trim());
    return u.protocol === "visionary:" ? u : undefined;
  } catch {
    return undefined;
  }
}

/** The environment a visionary:// URL names, "" for none or another URL. */
export function pushEnvironment(raw: string): string {
  return parse(raw)?.searchParams.get("environment") ?? "";
}

function loopback(host: string): boolean {
  return host === "localhost" || host.endsWith(".localhost") || /^127(\.\d{1,3}){3}$/.test(host) || host === "[::1]";
}

/** The address and key in a visionary:// URL. Its errors never repeat the URL. */
export function parsePushUrl(raw: string): { base: string; key: string } {
  const u = parse(raw);
  if (!u?.hostname || !u.username) throw new Error(BAD_URL);
  let scheme = loopback(u.hostname.toLowerCase()) ? "http" : "https";
  switch ((u.searchParams.get("tls") ?? "").toLowerCase()) {
    case "":
      break;
    case "off":
    case "false":
    case "0":
      scheme = "http";
      break;
    case "on":
    case "true":
    case "1":
      scheme = "https";
      break;
    default:
      throw new Error("visionary: tls in the visionary:// URL must be on or off");
  }
  const base = `${scheme}://${u.host}${u.pathname.replace(/\/+$/, "")}${PUSH_PATH}`;
  let key: string;
  try {
    key = decodeURIComponent(u.username);
    new URL(base);
  } catch {
    throw new Error(BAD_URL);
  }
  // fetch would repeat a key it cannot send as a header
  if (!/^[\x21-\x7e]+$/.test(key)) throw new Error(BAD_URL);
  return { base, key };
}

/** How long to wait before sending again, undefined when that cannot help. */
export function pushRetry(err: unknown, attempt: number): number | undefined {
  if (!(err instanceof PushError)) return undefined;
  const { status } = err;
  if (status !== 0 && status !== 429 && status !== 408 && status < 500) return undefined;
  return Math.max(Math.min(1000 * 2 ** (attempt - 1), 10_000), Math.min(err.retryAfterMs, 30_000));
}

/** The Visionary server over HTTP, for services that cannot reach the database. */
export class PushStore implements Store {
  /** Rows travel as on PostgreSQL; no SQL reaches the server. */
  readonly dialect = "postgres" as const;
  readonly stringParams = false;
  readonly retryDelay = pushRetry;
  private readonly base: string;
  private readonly key: string;
  private readonly calls = new Set<AbortController>();
  private closed = false;
  private rejected = false;
  /** Who claimed the plan request being answered. */
  private instance = "";

  constructor(url: string, private readonly logger: Logger) {
    const { base, key } = parsePushUrl(url);
    this.base = base;
    this.key = key;
  }

  async execScript(): Promise<void> {}

  async columns(): Promise<string[]> {
    return [];
  }

  async batch(stmts: Stmt[], until = Infinity): Promise<void> {
    let body = "";
    let size = 0;
    const send = async () => {
      if (!body) return;
      const answer = await this.call("POST", "/rows", BODY_START + body + "]}" + BODY_END, until);
      body = "";
      if (answer.rejected > 0 && !this.rejected) {
        this.rejected = true;
        this.logger.warn(`visionary: the server did not take every row; it may be older than this SDK (rejected=${answer.rejected})`);
      }
    };
    for (const { sql, args } of stmts) {
      const m = /^INSERT INTO (\w+) \(([^)]*)\)/.exec(sql);
      if (!m) throw new Error("visionary push: not an insert");
      const cols = m[2]!.split(", ");
      const head = `{"table":"${m[1]}","columns":${JSON.stringify(cols)},"rows":[`;
      let open = false;
      for (let i = 0; i + cols.length <= args.length; i += cols.length) {
        // NaN and infinities become null
        const row = JSON.stringify(args.slice(i, i + cols.length));
        const bytes = Buffer.byteLength(row);
        // 16 covers the punctuation around tables and rows
        if (body && size + bytes + (open ? 0 : head.length) + 16 > PUSH_MAX_JSON) {
          await send();
          open = false;
        }
        if (!body) size = BODY_START.length;
        if (open) {
          body += "," + row;
          size += bytes + 1;
        } else {
          body += (body ? "]}," : "") + head + row;
          size += head.length + bytes + 3;
          open = true;
        }
      }
    }
    await send();
  }

  /** The reads the SDK makes: settings and pending plan requests. */
  async rows(sql: string): Promise<string[][]> {
    if (sql.includes("FROM explain_requests")) {
      const answer = await this.call("GET", "/explain");
      return (answer.pending ?? []).map((r: any) => [String(r.id), String(r.target), String(r.statement)]);
    }
    const m = /FROM visionary_settings WHERE name (LIKE|=) '([^'%]*)%?'$/.exec(sql);
    if (!m) throw new Error("visionary push: this read is not available");
    const byName = m[1] === "=";
    const answer = await this.call("GET", `/settings?${byName ? "name" : "prefix"}=${encodeURIComponent(m[2]!)}`);
    return (answer.settings ?? []).map(([name, value]: [string, string]) => (byName ? [value] : [name, value]));
  }

  /** Claims and answers plan requests. Deleting old rows is the server's job. */
  async execChanges(sql: string, args: Value[]): Promise<number> {
    if (!sql.startsWith("UPDATE explain_requests")) return 0;
    if (sql.includes("claimed_by = ")) {
      const [instance, id] = args;
      this.instance = String(instance);
      const answer = await this.call("POST", `/explain/${id}/claim`, JSON.stringify({ instance: this.instance }));
      return answer.claimed === true ? 1 : 0;
    }
    const [status, plan, error, , id] = args;
    await this.call("POST", `/explain/${id}/result`, JSON.stringify({ instance: this.instance, status, plan, error }));
    return 1;
  }

  /** Gives up on requests still in flight. */
  async close(): Promise<void> {
    this.closed = true;
    for (const c of this.calls) c.abort();
  }

  private call(method: string, path: string, json?: string, until = Infinity): Promise<any> {
    return quietly(async () => {
      const headers: Record<string, string> = { Authorization: "Bearer " + this.key };
      let body: Buffer | undefined;
      if (json !== undefined) {
        headers["Content-Type"] = "application/json";
        headers["Content-Encoding"] = "gzip";
        body = await gzipAsync(json, { level: constants.Z_BEST_SPEED });
      }
      if (this.closed) throw new Error("visionary push: closed");
      const abort = new AbortController();
      const timer = setTimeout(() => abort.abort(), Math.max(0, Math.min(TIMEOUT_MS, until - Date.now())));
      this.calls.add(abort);
      let res: Response;
      let text: string;
      try {
        // A redirect would turn the POST into a GET, or take the key elsewhere
        res = await fetch(this.base + path, { method, headers, body, redirect: "manual", signal: abort.signal });
        text = await res.text();
      } catch (e) {
        if (this.closed) throw new Error("visionary push: closed");
        const cause = (e as { cause?: unknown }).cause;
        throw new PushError(0, abort.signal.aborted ? "timed out" : errMessage(cause ?? e));
      } finally {
        clearTimeout(timer);
        this.calls.delete(abort);
      }
      let answer: any;
      try {
        if (text.length <= MAX_REPLY) answer = JSON.parse(text);
      } catch {
        // said below
      }
      if (res.status !== 200) throw failure(res, answer);
      if (!answer || typeof answer !== "object" || Array.isArray(answer)) {
        throw new PushError(404, "the answer is not from a Visionary server with data push; check the host in the URL and the server's version");
      }
      return answer;
    });
  }
}

function failure(res: Response, answer: any): PushError {
  let message = res.statusText || "no reason given";
  if (res.status >= 300 && res.status < 400) {
    message = "the server redirects; use the address it redirects to in the visionary:// URL";
  } else if (typeof answer?.error === "string" && answer.error) {
    message = answer.error;
  }
  const after = res.headers.get("retry-after") ?? "";
  return new PushError(res.status, message, /^\d+$/.test(after) ? Number(after) * 1000 : 0);
}
