import type { Dialect } from "../config.js";
import mysqlLogs from "../../schema/mysql/logs.sql";
import mysqlMetrics from "../../schema/mysql/metrics.sql";
import mysqlRequests from "../../schema/mysql/requests.sql";
import mysqlSystem from "../../schema/mysql/system.sql";
import mysqlTelemetry from "../../schema/mysql/telemetry.sql";
import postgresLogs from "../../schema/postgres/logs.sql";
import postgresMetrics from "../../schema/postgres/metrics.sql";
import postgresRequests from "../../schema/postgres/requests.sql";
import postgresSystem from "../../schema/postgres/system.sql";
import postgresTelemetry from "../../schema/postgres/telemetry.sql";
import sqliteLogs from "../../schema/sqlite/logs.sql";
import sqliteMetrics from "../../schema/sqlite/metrics.sql";
import sqliteRequests from "../../schema/sqlite/requests.sql";
import sqliteSystem from "../../schema/sqlite/system.sql";
import sqliteTelemetry from "../../schema/sqlite/telemetry.sql";
import {
  ADDED_COLUMNS,
  ADDED_REQUEST_COLUMNS,
  ADDED_SPAN_COLUMNS,
  ADDED_SYSTEM_COLUMNS,
  type Kind,
  type Stmt,
  type Table,
  columnsQuery,
  insertSQL,
  isDuplicateColumn,
  missingColumns,
  statements,
  traceIndexSQL,
} from "./sql.js";

/** Where rows go: D1 over REST, the Visionary server over HTTP, or a SQL connection. */
export interface Store {
  readonly dialect: Dialect;
  /** Args travel as strings (D1). */
  readonly stringParams: boolean;
  /** Runs each statement of a schema script; MySQL's duplicate index error is ignored. */
  execScript(script: string): Promise<void>;
  /** Runs all statements in one transaction (or one D1 batch call). A pushing
   * store gives up at `until` (epoch ms). */
  batch(stmts: Stmt[], until?: number): Promise<void>;
  /** Runs one statement and reports the rows it changed. */
  execChanges(sql: string, args: Stmt["args"]): Promise<number>;
  /** Runs a query that returns one name per row. */
  columns(sql: string): Promise<string[]>;
  /** Runs a query; every value comes back as text ("" for NULL). */
  rows(sql: string, args: Stmt["args"]): Promise<string[][]>;
  close(): Promise<void>;
  /** Set when pushing over HTTP: milliseconds to wait before attempt + 1,
   * undefined when the failure is final. */
  retryDelay?(err: unknown, attempt: number): number | undefined;
}

export type Schema = "requests" | "system" | "telemetry" | "logs" | "metrics";

const SCHEMAS: Record<Dialect, Record<Schema, string>> = {
  sqlite: { requests: sqliteRequests, system: sqliteSystem, telemetry: sqliteTelemetry, logs: sqliteLogs, metrics: sqliteMetrics },
  postgres: { requests: postgresRequests, system: postgresSystem, telemetry: postgresTelemetry, logs: postgresLogs, metrics: postgresMetrics },
  mysql: { requests: mysqlRequests, system: mysqlSystem, telemetry: mysqlTelemetry, logs: mysqlLogs, metrics: mysqlMetrics },
};

const ADDED: Partial<Record<Table, [string, Kind][]>> = {
  ...ADDED_COLUMNS,
  api_logs: ADDED_REQUEST_COLUMNS,
  system_metrics: ADDED_SYSTEM_COLUMNS,
  spans: ADDED_SPAN_COLUMNS,
};

const SCHEMA_TABLES: Record<Schema, Table[]> = {
  requests: ["api_logs"],
  system: ["system_metrics"],
  telemetry: ["spans", "errors", "releases", "app_packages", "profiles"],
  logs: ["app_logs"],
  metrics: ["metrics"],
};

export async function createSchema(store: Store, schema: Schema): Promise<void> {
  await store.execScript(SCHEMAS[store.dialect][schema]);
  for (const table of SCHEMA_TABLES[schema]) {
    await addColumns(store, table);
    if (table === "api_logs" || table === "spans") await store.execScript(traceIndexSQL(store.dialect, table));
  }
}

/** Adds the columns an older table lacks. A table that does not exist is left alone. */
export async function addColumns(store: Store, table: Table): Promise<void> {
  const existing = await store.columns(columnsQuery(store.dialect, table));
  if (existing.length === 0) return;
  for (const stmt of missingColumns(store.dialect, table, ADDED[table] ?? [], existing)) {
    try {
      await store.execScript(stmt);
    } catch (e) {
      if (!isDuplicateColumn(e)) throw e;
    }
  }
}


export function insertFor(store: Store, table: Table): string {
  return insertSQL(table, store.stringParams);
}

export { statements };
