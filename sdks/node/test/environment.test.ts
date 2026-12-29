import assert from "node:assert/strict";
import { createServer } from "node:http";
import { createRequire } from "node:module";
import type { AddressInfo } from "node:net";
import { test } from "node:test";
import sqliteLogs from "../schema/sqlite/logs.sql";
import sqliteMetrics from "../schema/sqlite/metrics.sql";
import sqliteRequests from "../schema/sqlite/requests.sql";
import sqliteSystem from "../schema/sqlite/system.sql";
import sqliteTelemetry from "../schema/sqlite/telemetry.sql";
import { Agent } from "../src/agent.js";
import { normalizeEnvironment, resolveConfig } from "../src/config.js";
import { wrap } from "../src/integrations/node-http.js";
import { logRecord } from "../src/logs/pipeline.js";
import { INFO } from "../src/logs/rules.js";
import { counter } from "../src/metrics.js";
import { openStore } from "../src/store/open.js";
import type { Table, Value } from "../src/store/sql.js";
import { ADDED_COLUMNS, PROFILE_COLUMNS, TABLE_COLUMNS, missingColumns } from "../src/store/sql.js";
import { addColumns, createSchema } from "../src/store/store.js";
import { Profiler } from "../src/telemetry/profiler.js";
import { span } from "../src/telemetry/spans.js";

const quiet = { info() {}, warn() {}, error() {} };
const nodeSqlite = createRequire(import.meta.url)("node:sqlite") as { DatabaseSync?: new (path: string) => any } | undefined;
const needsSqlite = { skip: !nodeSqlite?.DatabaseSync && "needs node:sqlite" };

test("environment names are trimmed and lowercased, never repaired", () => {
  const cases: [string | undefined, string][] = [
    ["production", "production"],
    [" Production ", "production"],
    ["STAGE", "stage"],
    ["pre-prod.eu_1", "pre-prod.eu_1"],
    ["9", "9"],
    ["a".repeat(63), "a".repeat(63)],
    ["a".repeat(64), ""],
    ["", ""],
    ["   ", ""],
    [undefined, ""],
    ["pre prod", ""],
    ["-x", ""],
    [".x", ""],
    ["prod/eu", ""],
    ["prodé", ""],
  ];
  for (const [input, want] of cases) assert.equal(normalizeEnvironment(input), want, JSON.stringify(input));
});

test("the option wins over VISIONARY_ENVIRONMENT, and nothing else is read", () => {
  assert.equal(resolveConfig({}, { VISIONARY_ENVIRONMENT: " Stage " }).environment, "stage");
  assert.equal(resolveConfig({ environment: "Production" }, { VISIONARY_ENVIRONMENT: "stage" }).environment, "production");
  assert.equal(resolveConfig({ environment: "pre prod" }, { VISIONARY_ENVIRONMENT: "stage" }).environment, "");
  assert.equal(resolveConfig({}, { NODE_ENV: "production" }).environment, "");
});

test("without an environment collection is off, with one warning", needsSqlite, async () => {
  for (const environment of [undefined, "pre prod"]) {
    const db = new nodeSqlite!.DatabaseSync!(":memory:");
    const warned: string[] = [];
    const agent = new Agent({ db, environment, version: "v1", logger: { ...quiet, warn: (m: string) => warned.push(m) } }).start();
    assert.deepEqual(warned, [
      "visionary: no environment set (set VISIONARY_ENVIRONMENT or pass `environment`, for example production or stage: " +
        "lowercase letters, digits, dots, dashes and underscores, 63 characters at most); collection is off",
    ]);
    assert.ok(!agent.active);
    assert.equal(agent.rateLimits, undefined);
    assert.ok(!agent.shouldLog("/"));
    agent.recordError(new Error("x"), true);
    counter("env_off").add(1);
    assert.deepEqual(agent.writerStats(), { queued: 0, written: 0, dropped: 0 });
    await agent.close();
    assert.equal(db.prepare("SELECT COUNT(*) AS n FROM sqlite_master").get().n, 0, "no table is created");
    db.exec("SELECT 1"); // the app's connection stays open
  }
});

test("a missing database is reported before a missing environment", () => {
  const warned: string[] = [];
  const agent = new Agent({ databaseUrl: "", d1: { accountId: "" }, logger: { ...quiet, warn: (m: string) => warned.push(m) } });
  assert.equal(warned.length, 1);
  assert.match(warned[0]!, /no database configured/);
  assert.ok(!agent.active);
});

test("every table with service has environment right after it", () => {
  const tables = Object.keys(TABLE_COLUMNS) as Table[];
  assert.equal(tables.length, 10);
  for (const t of tables) {
    const cols = TABLE_COLUMNS[t];
    assert.equal(cols.filter((c) => c === "environment").length, 1, t);
    // spans gained it later, so there it follows the original columns
    if (t !== "spans") assert.equal(cols.indexOf("environment"), cols.indexOf("service") + 1, t);
  }
  const spans = TABLE_COLUMNS.spans;
  assert.equal(spans.indexOf("environment"), spans.indexOf("row_count") + 1);
  assert.equal(TABLE_COLUMNS.api_logs.length, 35);
  assert.equal(TABLE_COLUMNS.app_logs.length, 22);
  assert.equal(TABLE_COLUMNS.metrics.length, 15);
  assert.equal(TABLE_COLUMNS.rate_limit_events.length, 14);
});

test("rows of every kind carry the environment", needsSqlite, async () => {
  const db = new nodeSqlite!.DatabaseSync!(":memory:");
  const agent = new Agent({
    db,
    service: "shop",
    environment: " Stage ",
    instance: "i-1",
    version: "v1",
    spanThresholdMs: 0,
    captureUncaught: false,
    profile: false,
    packages: false,
    rateLimit: false,
    instrumentHttp: false,
    logger: quiet,
  }).start();
  assert.equal(agent.config.environment, "stage");
  const inner = agent as unknown as { logs: { capture(r: unknown): void }; recorder: { tick(): void } };
  const server = createServer(
    wrap((_req, res) => {
      span("custom", "work", () => undefined);
      agent.recordError(new Error("boom"), true);
      inner.logs.capture(logRecord(INFO, "hello"));
      res.end("ok");
    }, agent),
  );
  try {
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    await (await fetch(`http://127.0.0.1:${(server.address() as AddressInfo).port}/ok`)).text();
    counter("env_rows").add(1);
    inner.recorder.tick();
  } finally {
    await new Promise((resolve) => server.close(resolve));
    await agent.close(5000);
  }
  for (const table of ["api_logs", "spans", "errors", "releases", "app_logs", "metrics", "system_metrics"]) {
    const rows = db.prepare(`SELECT environment FROM ${table}`).all() as { environment: string | null }[];
    assert.ok(rows.length > 0, `${table} has rows`);
    for (const r of rows) assert.equal(r.environment, "stage", table);
  }
});

test("a profile row carries the environment", async () => {
  const pushed: Value[][] = [];
  const p = new Profiler({ service: "shop", environment: "stage", instance: "i-1", version: "" }, async () => [], (args) => pushed.push(args), quiet);
  await (p as unknown as { capture(ms: number, min: number): Promise<void> }).capture(20, 0);
  assert.equal(pushed.length, 1);
  assert.equal(pushed[0]!.length, PROFILE_COLUMNS.length);
  assert.equal(pushed[0]![PROFILE_COLUMNS.indexOf("environment")], "stage");
  assert.equal(pushed[0]![PROFILE_COLUMNS.indexOf("instance")], "i-1");
});

const columnsOf = (db: any, table: string): string[] => db.prepare(`SELECT name FROM pragma_table_info('${table}')`).all().map((r: any) => r.name);

test("older tables gain the environment column, once", needsSqlite, async () => {
  const db = new nodeSqlite!.DatabaseSync!(":memory:");
  // The tables as they were before the column existed
  for (const script of [sqliteRequests, sqliteSystem, sqliteTelemetry, sqliteLogs, sqliteMetrics]) {
    const old = script.replace(/^\s*environment\s+TEXT,\r?\n/gm, "");
    assert.ok(!old.includes("environment"));
    db.exec(old);
  }
  db.exec("CREATE TABLE rate_limit_events (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT NOT NULL, service TEXT, instance TEXT NOT NULL)");
  db.exec("INSERT INTO errors (created_at, service, instance, type, fingerprint, handled) VALUES ('2026-01-01T00:00:00.000Z', 'shop', 'i', 'Error', 'f', 1)");
  const tables = Object.keys(TABLE_COLUMNS) as Table[];
  for (const t of tables) assert.ok(!columnsOf(db, t).includes("environment"), t);

  const store = openStore(resolveConfig({ db }, {}), quiet)!;
  for (let pass = 0; pass < 2; pass++) {
    for (const schema of ["requests", "system", "telemetry", "logs", "metrics"] as const) await createSchema(store, schema);
    await addColumns(store, "rate_limit_events");
    for (const t of tables) assert.equal(columnsOf(db, t).filter((c) => c === "environment").length, 1, t);
  }
  assert.equal(db.prepare("SELECT environment FROM errors").get().environment, null, "old rows keep NULL");
});

test("a server table that does not exist yet is left alone", needsSqlite, async () => {
  const db = new nodeSqlite!.DatabaseSync!(":memory:");
  const store = openStore(resolveConfig({ db }, {}), quiet)!;
  await addColumns(store, "rate_limit_events");
  assert.equal(db.prepare("SELECT COUNT(*) AS n FROM sqlite_master").get().n, 0);
});

test("the added column is VARCHAR(64) on MySQL and TEXT elsewhere", () => {
  const added = ADDED_COLUMNS.app_logs!;
  assert.deepEqual(missingColumns("mysql", "app_logs", added, ["id"]), ["ALTER TABLE app_logs ADD COLUMN environment VARCHAR(64)"]);
  assert.deepEqual(missingColumns("postgres", "app_logs", added, ["id"]), ["ALTER TABLE app_logs ADD COLUMN environment TEXT"]);
  assert.deepEqual(missingColumns("sqlite", "app_logs", added, ["id"]), ["ALTER TABLE app_logs ADD COLUMN environment TEXT"]);
  assert.deepEqual(missingColumns("mysql", "app_logs", added, ["id", "Environment"]), []);
});
