import assert from "node:assert/strict";
import type { RequestListener } from "node:http";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import type { TestContext } from "node:test";
import { test } from "node:test";
import { gunzipSync } from "node:zlib";
import { Agent } from "../src/agent.js";
import { resolveConfig } from "../src/config.js";
import { wrap } from "../src/integrations/node-http.js";
import { openStore } from "../src/store/open.js";
import { PUSH_MAX_JSON, PushError, PushStore, parsePushUrl, pushRetry } from "../src/store/push.js";
import { LOG_COLUMNS, insertRows, insertRowsSQL, insertSQL, purgeSQL } from "../src/store/sql.js";
import { createSchema } from "../src/store/store.js";
import { ExplainWorker } from "../src/telemetry/explain.js";
import { Writer } from "../src/writer.js";

const quiet = { info() {}, warn() {}, error() {} };

function recorder() {
  const lines: string[] = [];
  const add = (m: string) => void lines.push(m);
  return { lines, info: add, warn: add, error: add };
}

async function listen(t: TestContext, handler: RequestListener): Promise<string> {
  const server = createServer(handler);
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => {
    server.close();
    server.closeAllConnections();
  });
  return `127.0.0.1:${(server.address() as AddressInfo).port}`;
}

/** A Visionary server that answers `fail` statuses first. */
async function pushServer(t: TestContext) {
  const s = { url: "", auth: "", paths: [] as string[], bodies: [] as string[], fail: [] as number[], rejected: 0 };
  const host = await listen(t, async (req, res) => {
    const chunks: Buffer[] = [];
    for await (const c of req) chunks.push(c as Buffer);
    s.auth = req.headers.authorization ?? "";
    const path = req.url!.replace("/api/ingest/push", "");
    s.paths.push(`${req.method} ${path}`);
    if (req.headers["content-encoding"] === "gzip") s.bodies.push(gunzipSync(Buffer.concat(chunks)).toString());
    const code = s.fail.shift();
    if (code) {
      res.writeHead(code, { Location: "/elsewhere" }).end(`{"error":"No"}`);
    } else if (path.endsWith("/claim")) res.end(`{"claimed":true}`);
    else if (path.endsWith("/result")) res.end(`{"ok":true}`);
    else if (path === "/explain") res.end(`{"pending":[{"id":7,"target":"postgresql/app","statement":"SELECT 1"}]}`);
    else if (path.startsWith("/settings?name=")) res.end(`{"settings":[["ratelimit.version","3"]]}`);
    else if (path.startsWith("/settings")) res.end(`{"settings":[["requests.skip","[\\"/health\\"]"]]}`);
    else res.end(JSON.stringify({ written: 1, rejected: s.rejected }));
  });
  s.url = `visionary://vis_k@${host}`;
  return s;
}

test("a visionary:// URL gives the address and key", () => {
  for (const [raw, want] of Object.entries({
    "visionary://vis_k@vis.example.com": "https://vis.example.com",
    "visionary://vis_k@vis.example.com:8443/base/": "https://vis.example.com:8443/base",
    "visionary://vis_k@localhost:8090?environment=stage": "http://localhost:8090",
    "visionary://vis_k@app.localhost:8090": "http://app.localhost:8090",
    "visionary://vis_k@127.0.0.1:8090": "http://127.0.0.1:8090",
    "visionary://vis_k@[::1]:8090": "http://[::1]:8090",
    "visionary://vis_k@visionary:8090?tls=off": "http://visionary:8090",
    "visionary://vis_k@localhost:8090?tls=on": "https://localhost:8090",
    "VISIONARY://vis_k@localhost.example.com?environment=eu&unknown=yes": "https://localhost.example.com",
  })) {
    assert.deepEqual(parsePushUrl(raw), { base: want + "/api/ingest/push", key: "vis_k" }, raw);
  }
});

test("an invalid URL turns collection off without repeating it", () => {
  for (const raw of [
    "visionary://",
    "visionary://host",
    "visionary://vis_secret@",
    "visionary://vis_secret@h:port",
    "visionary://vis_secret@h?tls=maybe",
    "visionary://vis_secret%0Ax@h",
    "visionary://vis_secret%zz@h",
  ]) {
    const log = recorder();
    const agent = new Agent({ databaseUrl: raw, environment: "stage", logger: log });
    assert.ok(!agent.active, raw);
    assert.equal(log.lines.length, 1);
    assert.match(log.lines[0]!, /visionary:\/\/ URL.*collection is off/);
    assert.ok(!log.lines[0]!.includes("vis_secret"), raw);
  }
});

test("the URL's environment wins, and an invalid one counts as missing", () => {
  const env = { VISIONARY_ENVIRONMENT: "production" };
  const at = (query: string, opts = {}) => resolveConfig({ databaseUrl: "visionary://vis_k@h" + query, ...opts }, env).environment;
  assert.equal(at("?environment=Stage"), "stage");
  assert.equal(at("?environment=stage", { environment: "dev" }), "stage");
  assert.equal(at(""), "production");
  assert.equal(at("?environment=pre%20prod"), "");
  assert.equal(at("?environment=stage", { db: {} }), "production", "db is used instead of the URL");
  assert.equal(resolveConfig({ databaseUrl: "postgres://h/db?environment=stage" }, env).environment, "production");
});

test("a batch becomes tables, columns and rows", async (t) => {
  const s = await pushServer(t);
  const store = new PushStore(s.url, quiet);
  await store.batch([
    { sql: "INSERT INTO spans (a, b) VALUES (?, ?), (?, ?), (?, ?)", args: ["x", 1, null, 2.5, NaN, Infinity] },
    { sql: "INSERT INTO errors (a) VALUES (?)", args: ["é"] },
  ]);
  await store.batch([]);
  assert.deepEqual(s.bodies, [
    `{"tables":[{"table":"spans","columns":["a","b"],"rows":[["x",1],[null,2.5],[null,null]]},{"table":"errors","columns":["a"],"rows":[["é"]]}]}`,
  ]);
  assert.deepEqual(s.paths, ["POST /rows"]);
  assert.equal(s.auth, "Bearer vis_k");
});

test("large batches split under 4 MB, and a larger row goes alone", async (t) => {
  const s = await pushServer(t);
  const store = new PushStore(s.url, quiet);
  const row = (size: number) => LOG_COLUMNS.map((_, i) => (i === 0 ? "é".repeat(size / 2) : null));
  const counts = () => s.bodies.map((b) => JSON.parse(b).tables.map((x: any) => x.rows.length));
  await store.batch(insertRows("app_logs", Array(5).fill(row(1500 << 10))));
  assert.deepEqual(counts(), [[2], [2], [1]]);
  for (const b of s.bodies) assert.ok(Buffer.byteLength(b) <= PUSH_MAX_JSON);
  s.bodies = [];
  await store.batch([...insertRows("app_logs", [row(10), row(5 << 20), row(10)]), { sql: insertSQL("errors", false), args: Array(16).fill(1) }]);
  assert.deepEqual(counts(), [[1], [1], [1, 1]]);
});

test("rejected rows are warned about once", async (t) => {
  const s = await pushServer(t);
  s.rejected = 2;
  const log = recorder();
  const store = new PushStore(s.url, log);
  for (let i = 0; i < 2; i++) await store.batch([{ sql: "INSERT INTO spans (a) VALUES (?)", args: [i] }]);
  assert.equal(log.lines.length, 1);
  assert.match(log.lines[0]!, /did not take every row/);
});

test("settings are read over HTTP; schema and purges send nothing", async (t) => {
  const s = await pushServer(t);
  const store = openStore(resolveConfig({ databaseUrl: s.url }, {}), quiet)!;
  assert.deepEqual(await store.rows("SELECT name, value FROM visionary_settings WHERE name LIKE 'requests.%'", []), [["requests.skip", `["/health"]`]]);
  assert.deepEqual(await store.rows("SELECT value FROM visionary_settings WHERE name = 'ratelimit.version'", []), [["3"]]);
  for (const schema of ["requests", "system", "telemetry", "logs", "metrics"] as const) await createSchema(store, schema);
  assert.equal(await store.execChanges(purgeSQL(store.dialect, "spans"), ["x"]), 0);
  assert.deepEqual(s.paths, ["GET /settings?prefix=requests.", "GET /settings?name=ratelimit.version"]);
  await assert.rejects(store.rows("SELECT 1", []));
});

test("the explainer claims and answers over HTTP", async (t) => {
  const s = await pushServer(t);
  const worker = new ExplainWorker([{ target: "postgresql/app", run: async () => "P" }], new PushStore(s.url, quiet), "me", quiet);
  await (worker as unknown as { poll(): Promise<void> }).poll();
  assert.deepEqual(s.paths, ["GET /explain", "POST /explain/7/claim", "POST /explain/7/result"]);
  assert.deepEqual(s.bodies.map((b) => JSON.parse(b)), [{ instance: "me" }, { instance: "me", status: "done", plan: "P", error: "" }]);
});

test("only failures worth it are retried", () => {
  const cases: [number, boolean][] = [[0, true], [408, true], [429, true], [500, true], [503, true], [301, false], [400, false], [401, false], [404, false], [413, false]];
  for (const [status, again] of cases) assert.equal(pushRetry(new PushError(status, ""), 1) !== undefined, again, String(status));
  assert.deepEqual([1, 2, 3, 4, 5, 9].map((n) => pushRetry(new PushError(0, ""), n)), [1000, 2000, 4000, 8000, 10_000, 10_000]);
  assert.equal(pushRetry(new PushError(429, "", 5000), 1), 5000);
  assert.equal(pushRetry(new PushError(429, "", 90_000), 1), 30_000);
  assert.equal(pushRetry(new Error("a bug"), 1), undefined);
});

test("failures say what happened, never the key", async (t) => {
  const s = await pushServer(t);
  const store = new PushStore(s.url, quiet);
  const send = () => store.batch([{ sql: insertRowsSQL("releases", 1), args: Array(8).fill("x") }]);
  s.fail = [401, 307];
  await assert.rejects(send(), { status: 401, message: "visionary push: status 401: No" });
  await assert.rejects(send(), /status 307: the server redirects/);
  assert.equal(s.paths.length, 2, "redirects are not followed");

  const page = await listen(t, (_req, res) => res.end("<html>"));
  await assert.rejects(new PushStore(`visionary://vis_k@${page}`, quiet).rows("SELECT value FROM visionary_settings WHERE name = 'x'"), /not from a Visionary server/);
  await assert.rejects(new PushStore("visionary://vis_k@127.0.0.1:1", quiet).rows("SELECT value FROM visionary_settings WHERE name = 'x'"), (e: PushError) => {
    assert.equal(e.status, 0);
    assert.ok(!e.message.includes("vis_k"));
    return true;
  });
});

test("the writer batches as on PostgreSQL and gives up at once on a refusal", async (t) => {
  const s = await pushServer(t);
  s.fail = [401];
  const log = recorder();
  const w = new Writer(resolveConfig({}, {}), new PushStore(s.url, quiet), async () => true, log);
  assert.equal(w.batchSize, 500);
  assert.equal(w.parallel, 4);
  w.push({ table: "releases", args: Array(8).fill("x") });
  await w.close(5000);
  assert.deepEqual(w.stats(), { queued: 0, written: 0, dropped: 1 });
  assert.equal(s.paths.length, 1);
  assert.match(log.lines[0]!, /1 rows dropped: visionary push: status 401: No/);
});

const agentOptions = { service: "shop", environment: "production", systemMetrics: false, logs: false, metrics: false, profile: false, packages: false, version: "", rateLimit: false, captureUncaught: false, instrumentHttp: false };

test("a pushing writer retries more than 3 times, with the same bytes", { timeout: 20_000 }, async (t) => {
  const s = await pushServer(t);
  const agent = new Agent({ ...agentOptions, databaseUrl: s.url + "?environment=stage", logger: quiet }).start();
  assert.equal(agent.config.environment, "stage");
  while (s.paths.length < 1) await new Promise((r) => setTimeout(r, 5)); // the skip list
  s.fail = [503, 429, 502];
  const app = await listen(t, wrap((_req, res) => res.writeHead(201).end(), agent));
  await (await fetch(`http://${app}/things`)).text();
  await agent.close(15_000);
  assert.deepEqual(agent.writerStats(), { queued: 0, written: 1, dropped: 0 });
  assert.equal(s.bodies.length, 4);
  assert.equal(new Set(s.bodies).size, 1);
  assert.ok(s.bodies[0]!.includes(`"/things"`) && s.bodies[0]!.includes(`"stage"`));
});

test("close keeps its time limit when the server hangs", async (t) => {
  const host = await listen(t, () => undefined);
  const agent = new Agent({ ...agentOptions, systemMetrics: true, databaseUrl: `visionary://vis_k@${host}`, logger: quiet }).start();
  agent.recordError(new Error("x"), true);
  const from = Date.now();
  await agent.close(300);
  assert.ok(Date.now() - from < 2000);
});
