# Collector SDK contract

Every Visionary server SDK (Go in `sdks/go`, Python in `sdks/python`, Java/Spring
Boot in `sdks/java`, Node in `sdks/node`, Ruby in `sdks/ruby`, .NET in
`sdks/dotnet`) writes the same rows to the same tables, reads the same
environment variables, and behaves the same way. The dashboards and the
analyst depend only on this contract. The Go SDK is the reference
implementation; when in doubt, match it.

## Databases

The tables can live in any of these. All SDKs support all four:

| Backend | How the SDK connects | Placeholders | Schema |
|---|---|---|---|
| Cloudflare D1 | REST API (below) | `?`, string params | `sdks/go/schema/sqlite/` |
| SQLite | the app's/driver's connection to a file | `?` | `sdks/go/schema/sqlite/` |
| PostgreSQL | the app's connection or pool | `$1, $2, ...` (Go `database/sql` + pgx), `%s` (psycopg), `?` (JDBC) | `sdks/go/schema/postgres/` |
| MySQL 8+ / MariaDB | the app's connection or pool | `?` (Go, JDBC), `%s` (PyMySQL) | `sdks/go/schema/mysql/` |

`VISIONARY_DATABASE_URL` picks the backend from its scheme: `postgres://` or
`postgresql://`, `mysql://`, `sqlite:///absolute/path.db` (or
`sqlite://relative.db`), `d1://` (or unset with the `D1_*` variables present).
`visionary://` is no database: rows go to the Visionary server over HTTP (see
Pushing over HTTP).
SDKs may also accept a connection/pool the application already has, which is
preferred: the app controls drivers and pooling.

`created_at` is stored as **text** in every backend, in the fixed format
`YYYY-MM-DDTHH:MM:SS.mmmZ`, so string comparison is time order and every
dialect filters the same way. `user_id` is text in PostgreSQL and MySQL
(UUIDs work); SQLite/D1 keep it as given.

## Tables

Create them at startup with the exact SQL in `sdks/go/schema/<dialect>/requests.sql`,
`system.sql` and `telemetry.sql` (`logs.sql`, `metrics.sql` and `jobs.sql` as their sections say), statement by statement (split on `;`). Ship copies inside each
SDK package; do not hand-edit the schema. MySQL has no `CREATE INDEX IF NOT
EXISTS`: ignore error 1061 (duplicate key name) when creating indexes.

On PostgreSQL the server may partition `api_logs`, `spans`, `app_logs`,
`metrics` and `client_events` by day (Settings → Data). The SDK's
`CREATE ... IF NOT EXISTS` statements and plain INSERTs work unchanged; the
primary key is then `(id, created_at)`, so never write `ON CONFLICT (id)`.

## The environment (`environment`, required)

One database can hold several environments of the same services (production,
stage, a preview). Every row says which one it came from, in the column
`environment`, placed right after `service` (`TEXT`; `VARCHAR(64)` on MySQL).

- **Where it comes from.** The `environment` option of the SDK's config (Go
  `Config.Environment`; each SDK names it its usual way), else
  `VISIONARY_ENVIRONMENT`. There is no default and nothing is guessed from
  `NODE_ENV`, `RAILS_ENV`, `ASPNETCORE_ENVIRONMENT` or the like.
- **Normalising.** Trim surrounding whitespace, lowercase, then the value must
  match `^[a-z0-9][a-z0-9._-]{0,62}$` (1 to 63 characters: ASCII letters,
  digits, `.`, `_` and `-`, starting with a letter or digit). ` Production `
  becomes `production`. Anything else (empty, `pre prod`, `-x`, 64
  characters) counts as missing; never repair it. Go: `NormalizeEnvironment`.
- **Missing.** Treated exactly like a missing database: collection is off,
  every call is a no-op, and the host application never fails or stops
  because of it. Say so once, through the channel the SDK already uses for
  "no database configured", in a message that names `VISIONARY_ENVIRONMENT`
  and gives an example (`production`, `stage`). The Go SDK returns
  `ErrNoEnvironment` and a nil agent from `New`, which the application logs.
  Check the database first: with neither set, report only the missing
  database. Create no table, write nothing and start no thread when the
  environment is missing.
- **Which rows.** Every row the SDK writes into a table that has `service`:
  `api_logs`, `spans`, `errors`, `releases`, `app_packages`, `system_metrics`,
  `app_logs`, `metrics`, `job_runs`, `profiles` and `rate_limit_events`.
  The value is the same on all of them and never NULL. `explain_requests`
  and `visionary_settings` have no `service` and no `environment`.
- **Existing databases.** `CREATE TABLE IF NOT EXISTS` leaves an older table
  without the column, so each of those tables needs the column added at
  startup, right after the table is created and before the first row is
  written: read the table's columns and, when `environment` is not among
  them, run `ALTER TABLE <table> ADD COLUMN environment <type>` with `TEXT`
  on SQLite, D1 and PostgreSQL and `VARCHAR(64)` on MySQL, ignoring
  "duplicate column" errors. This is the mechanism described for
  `system_metrics` below, now needed for every table in the list.
  `api_logs`, `spans` and `system_metrics` have it in their added-column
  lists (`AddedRequestColumns`, `AddedSpanColumns`, `AddedSystemColumns`);
  the others are in `AddedColumns` in `sdks/go/migrate.go`. The server
  creates `profiles` and `rate_limit_events` and adds the column itself; an
  SDK also adds it when the table already exists (the column query returns
  rows) and does nothing when it does not. Rows written before the upgrade
  keep NULL.
- **Remote settings** (`profile.services`, `logs.overrides`, `logs.drop`,
  rate limit `services`) still match on the service name alone: a rule for
  `api` applies to `api` in every environment.

## Writing rows

Build each row as **typed values** (string, integer, float, or null). Then:

- **SQL backends:** run the plain insert with the backend's placeholders and
  the typed values (null for missing).
- **D1:** the REST API takes string params, so send every value as a string
  (`""` for null) and wrap each placeholder in `NULLIF(?, '')`.

Batches:

- **D1:** one INSERT per row, at most 50 statements per `batch` call.
- **SQL backends:** group the batch's rows by table and send each table's
  rows as one multi-row statement, `INSERT INTO t (cols) VALUES (...), (...)`,
  split so that no statement binds more than 30000 parameters (SQLite allows
  32766, PostgreSQL and MySQL 65535). Run all of a batch's statements in one
  transaction. Prepare only statements that repeat; a multi-row INSERT is
  usually sent once. One statement per row is about three times slower on
  PostgreSQL and SQLite, and drops rows from a few hundred requests a second.
- **SQLite from a URL:** open it with a busy timeout (5 s) and WAL, since the
  SDK's writers and the Visionary server share the file. Without the timeout
  a writer that finds the file locked fails at once and drops its batch.

## Talking to D1

Cloudflare REST API, `Authorization: Bearer <D1_API_TOKEN>`:

- Base: `D1_API_BASE` or `https://api.cloudflare.com/client/v4`, then
  `/accounts/{D1_ACCOUNT_ID}/d1/database/{D1_DATABASE_ID}`.
- Writes and schema: `POST {base}/query` with
  `{"sql": "...", "params": ["..."]}` for one statement, or
  `{"batch": [{"sql": "...", "params": [...]}, ...]}` for many in one call.
- Success is `{"success": true, ...}`; failures have `success: false` and an
  `errors` array of `{code, message}`. Treat HTTP >= 300 or `success: false`
  as an error.
- **Params are always strings.** Column affinity converts numbers. Use `NULLIF(?, '')`
  in SQL and send `""` for NULL.
- At most 100 bound params per statement; at most 50 statements per batch.
- Retention deletes read `result[0].meta.changes` to know how many rows went.

## Pushing over HTTP (`visionary://`)

For a service that should not, or cannot, reach the database: it sends the
rows it would have written to the Visionary server. The dashboard makes the URL
(Settings → API keys → Data push), and it goes where any database URL goes:

    VISIONARY_DATABASE_URL=visionary://vis_KEY@visionary.example.com?environment=production

`sdks/go/push.go` is the reference and `sdks/go/push_test.go` the cases to
cover. It needs no driver: use the language's own HTTP client.

**URL.** `visionary://KEY@HOST[:PORT][/base/path][?environment=NAME][&tls=on|off]`,
scheme case-insensitive, unknown parameters ignored.

- `https`, except for the hosts `localhost`, `*.localhost`, `127.0.0.0/8` and
  `::1`, which use `http`. `tls=off` (or `false`, `0`) forces `http` and
  `tls=on` (or `true`, `1`) `https`; any other value is an invalid URL.
- Requests go to `<scheme>://HOST[:PORT][/base/path]/api/ingest/push/...` with
  `Authorization: Bearer KEY`.
- `environment` in the URL wins over the SDK's option and
  `VISIONARY_ENVIRONMENT`, because the server files every row under the key's
  environment anyway. Without it those apply as usual; an invalid one counts
  as missing.
- An invalid URL is reported like any other unusable database URL. **No error,
  log line or exception may contain the key or the URL.**

**Rows.** `POST /rows`, `Content-Type: application/json`, gzipped with
`Content-Encoding: gzip`:

```json
{"tables": [{"table": "spans", "columns": ["created_at", "..."], "rows": [["2026-12-30T10:00:00.000Z", "..."]]}]}
```

- The same tables, columns and typed values as on a SQL backend: numbers as
  numbers, null for missing, NaN and infinities as null. Batch size, queue
  and up to 4 batches at once as on PostgreSQL.
- The easy way is one more store that reads table, columns and rows back out
  of the SDK's own `INSERT INTO t (a, b) VALUES ...` and its parameters.
- Split a batch so that no request has more than 4 MB of uncompressed JSON
  (the server takes 16 MB). A single row larger than that goes alone.
- The answer is `200 {"written": n, "rejected": n}`. When `rejected` is above
  0 warn once per process: the server is probably older than the SDK.
- Send exactly the same bytes (before compression) when retrying. The server
  remembers what it stored for 10 minutes and answers a repeat without
  storing it twice, so a timeout is safe to retry.

**Failures.** 429, 408, 5xx, timeouts and connection errors are worth
retrying; every other status, redirects included, is not. The row writer
retries a batch for up to 60 s in total instead of 3 attempts, waiting 1, 2, 4,
8, then 10 s, or `Retry-After` when that is longer (30 s at most), then drops it. Shutdown keeps its own time limit. Everything else (release,
packages, system samples, profiles) handles a failed write as it does for a
database. Give a request 30 s. Never follow redirects. The error text is
`error` in the JSON answer.

**Schema and retention.** The server creates and migrates the tables and
deletes old rows: `CREATE`, `ALTER`, column queries and purges do nothing
here, and `VISIONARY_LOG_RETENTION_DAYS` and
`VISIONARY_SYSTEM_RETENTION_DAYS` have no effect.

**Settings.** Reads of `visionary_settings` become
`GET /settings?name=ratelimit.version` or `GET /settings?prefix=logs.`, answered
`{"settings": [["logs.level", "info"]]}`. Only the names SDKs follow can be
read: `requests.`, `logs.`, `profile.`, `ratelimit.` and
`config.sdk_system_metrics`.

**Query plans** (SDKs with an explainer): `GET /explain` →
`{"pending": [{"id", "target", "statement"}]}`, `POST /explain/{id}/claim`
`{"instance"}` → `{"claimed": bool}`, `POST /explain/{id}/result`
`{"instance", "status", "plan", "error"}` with the same instance.

The SDK's own calls here are never recorded as spans or logs.

## Request log (`api_logs`)

### Capture (in the framework middleware, on the request thread)

Keep this cheap; everything slow happens on the writer thread.

| Column | Value |
|---|---|
| `request_id` | Incoming `X-Request-ID` if present and at most 128 chars, else a random 32-hex id. Set `X-Request-ID` on the response. |
| `created_at` | Request start, UTC, `YYYY-MM-DDTHH:MM:SS.mmmZ` (always 3 fraction digits, literal `Z`). |
| `method`, `path` | As received; `path` without the query string. |
| `route` | The matched route pattern, e.g. `/users/{id}` (Django `request.resolver_match.route`, Starlette/FastAPI `scope["route"].path`, Flask `request.url_rule.rule`, Spring `HandlerMapping.BEST_MATCHING_PATTERN_ATTRIBUTE`). Empty if none. |
| `query` | Raw query string without `?`. |
| `status` | Final status the client got (500 when the handler raised and the framework turned it into a 500). |
| `duration_ms` | Wall time in ms, 3 decimals. |
| `ip` | First `X-Forwarded-For` hop if present, else the peer address without port. |
| `user_agent` | `User-Agent` header. |
| `user_id`, `user_handle`, `user_role` | From `set_user` / `setUser` (see below), else framework auth if the integration knows it, else empty. |
| `login_account` | From `login_attempt` / `loginAttempt` (see below), trimmed and clipped to 255; empty means NULL. |
| `request_headers` | JSON object of all request headers, multiple values joined with `", "`, sensitive ones replaced with `[REDACTED]`. |
| `request_content_type`, `response_content_type` | Header values. |
| `request_body`, `response_body` | Only when bodies are on and the content type is capturable (below). At most `max_body_bytes` bytes each, decoded as UTF-8 with replacement, then redacted. |
| `request_body_truncated`, `response_body_truncated` | `1` if the body was cut at the cap, else `0`. |
| `request_size`, `response_size` | Full body sizes in bytes (Content-Length or bytes actually read/written, whichever is larger). |
| `error_code`, `error_key` | Only when `status >= 400`: values at the dotted paths `VISIONARY_LOG_ERROR_CODE_FIELD` (default `error.code`) and `VISIONARY_LOG_ERROR_KEY_FIELD` (default `error.key`) in the JSON response body. Numbers are written as plain decimals. If the body isn't valid JSON (e.g. truncated), fall back to a regex on the path's last segment: `"<segment>"\s*:\s*"([^"]*)"`. |

**Capturable content types:** empty, or anything except `multipart/*`, `image/*`,
`video/*`, `audio/*`, `application/octet-stream`, `application/zip`,
`application/pdf` (case-insensitive prefix match).

Only paths starting with `VISIONARY_LOG_PATH_PREFIX` are logged (empty = all).

**Skip list** (Settings → Data): the Visionary server keeps
`requests.skip` in `visionary_settings`, a JSON array of paths. The SDK reads
`SELECT name, value FROM visionary_settings WHERE name LIKE 'requests.%'` at
start and then every 30 seconds, off the request path, while request logging
is on; a missing table or failed read keeps the last list (at first, none),
and a value that isn't a JSON array of strings means none. Entries are
trimmed and empty ones ignored. A request's raw path (no query string)
matches an entry equal to it, or, when the entry ends in `*`, one starting
with the text before the `*` (`/static/*` matches `/static/app.js`, not
`/static`). Matching is case-sensitive. A matching request is treated exactly
like a path outside the prefix: no `api_logs` row, no span rows, no request
id header; it still counts in `http_requests` and `http_errors`, and its
errors and log lines are captured as usual.
Never break or slow the response. Streaming responses must still stream; only
copy up to the cap.

### User

Each SDK exposes a way for app code (usually auth middleware) to attach the
user to the current request:

- Go: `visionary.SetUser(ctx, visionary.User{ID, Handle, Role})`
- Python: `visionary.set_user(id, handle=None, role=None)` (contextvar-based,
  works in sync and async code)
- Java: `Visionary.setUser(request, id, handle, role)` (request attribute)

A second call records the account a sign-in request tried (the username or
email typed, whether or not it exists or the password was right), for the
security detectors:

- Go: `visionary.LoginAttempt(ctx, account)`
- Python: `visionary.login_attempt(account)`
- Java: `Visionary.loginAttempt(request, account)`

Integrations may also read the framework's own user (Django `request.user`,
Spring Security principal name) when nothing was set explicitly. An optional
`lookup_user(id) -> (handle, role)` hook runs on the writer thread, once per
distinct user per batch, to fill in what's missing.

### Redaction

Defaults (case-insensitive), extended by env lists:

- Headers: `Authorization, Proxy-Authorization, Cookie, Set-Cookie, X-Api-Key, X-Auth-Token`
  + `VISIONARY_LOG_REDACT_HEADERS`.
- JSON/form keys, request **and** response: `password, passwd, secret, client_secret,
  token, access_token, refresh_token, id_token, api_key, apikey, otp, pin,
  card_number, cvv, private_key` + `VISIONARY_LOG_REDACT_FIELDS`.
- Request-only keys: `VISIONARY_LOG_REDACT_REQUEST_FIELDS`.

The JSON redaction is a regex so truncated bodies are still scrubbed:
`(?i)("(?:KEYS)"\s*:\s*)("(?:[^"\\]|\\.)*"?|[^,}\]\s]+)` → `$1"[REDACTED]"`, where
KEYS is the regex-escaped keys joined with `|`. For
`application/x-www-form-urlencoded` request bodies:
`(?i)(^|&)(KEYS)=[^&]*` → `$1$2=[REDACTED]`.

### Writer

A single background worker (thread/goroutine):

- Bounded queue of 5000 entries. When full, drop the entry and count it; log a
  warning with the dropped count on the next flush. Never block the request.
- Flush when a batch is full or every 3 s, whichever is first. A batch is 50
  entries on D1 (one `batch` call, one INSERT per row) and 500 on SQL
  backends (multi-row INSERTs, see Writing rows); an app may set up to 2000.
- On PostgreSQL and MySQL up to 4 batches may be written at once, each on its
  own connection, while the worker keeps filling the next. SQLite and D1
  take one at a time. User lookups (`LookupUser` in Go) may then run
  concurrently.
- Keep counters of rows queued, written and dropped (queue full or a batch
  that failed every retry), for load tests and health checks (Go:
  `Agent.WriterStats()`).
- On failure retry the batch up to 3 attempts total, sleeping 1 s then 2 s;
  then log an error and drop the batch.
- `close()`/shutdown drains the queue and flushes, bounded by a timeout.
- Retention is the Visionary server's job: it deletes old rows of every
  table by Settings → Retention. An SDK deletes rows itself only when
  `VISIONARY_LOG_RETENTION_DAYS` is set above 0 (default 0, off), for a
  service writing to a database no Visionary server reads. Then, 60 s after
  start and every 24 h, it deletes rows older than that in chunks:
  `DELETE FROM api_logs WHERE id IN (SELECT id FROM api_logs WHERE created_at < ? LIMIT 5000)`,
  repeating while 5000 rows were deleted (at most 200 rounds). MySQL rejects
  `LIMIT` inside `IN (subquery)`, so there use
  `DELETE FROM api_logs WHERE created_at < ? ORDER BY id LIMIT 5000`.

Insert, columns in this order (SQL backends: plain placeholders, null for
missing; D1: every placeholder as `NULLIF(?, '')`, `""` for missing):

```sql
INSERT INTO api_logs (
	request_id, created_at, method, path, route, query, status, duration_ms, ip, user_agent,
	user_id, user_handle, user_role, request_headers, request_content_type, request_body,
	request_body_truncated, request_size, response_content_type, response_body,
	response_body_truncated, response_size, error_code, error_key,
	service, environment, version, db_count, db_ms, http_count, http_ms, login_account,
	trace_id, span_id, parent_span_id
) VALUES (35 placeholders)
```

The last eleven columns were added later (`AddedRequestColumns` in
`sdks/go/migrate.go`); add them to old tables at startup exactly as described for
`system_metrics` below. `service` and `version` are the service name and release
(see Telemetry), `environment` the environment (see The environment); `db_count`/`db_ms` and `http_count`/`http_ms` are the number and
total duration of database and outbound HTTP calls the request made (0 when it
made none, NULL when the SDK cannot see that kind of call); `login_account` is
the account a sign-in tried; `trace_id`, `span_id` and `parent_span_id` place the
request in its distributed trace (see Trace context). After adding the columns,
create `idx_api_logs_trace_id ON api_logs (trace_id)` (`TraceIndex` in
`migrate.go`; MySQL without `IF NOT EXISTS`, ignoring error 1061). The index is
not in `requests.sql`, because on an older table the column only exists after
the upgrade.

Types: `status`, `*_truncated` (0/1), `*_size` are integers; `duration_ms` a
float; everything else text.

## System metrics (`system_metrics`)

A background sampler every `VISIONARY_SYSTEM_INTERVAL` (default 15 s), for
teams that don't run the host agent. `VISIONARY_SYSTEM_METRICS=false` turns it
off in one service; Settings → Server turns it off for every service (see
"The switch in Settings" below). It
buffers rows and writes 4 at a time in one `batch` call. Flush on shutdown.
If a write fails, keep the rows (at most one hour's worth) and try again with
the next batch. Take baseline readings at start so the first row has real
deltas. A source that fails or doesn't exist on this runtime/OS is NULL
(`""`), never an error.

Insert: all columns below in this order (same placeholder rules as requests).

The columns from `cpu_count` on were added later. At startup, after creating the
table, read its columns (SQLite/D1: `SELECT name FROM pragma_table_info('system_metrics')`;
PostgreSQL/MySQL: `information_schema.columns` for the current schema or database)
and run `ALTER TABLE system_metrics ADD COLUMN <name> <type>` for each one missing.
Types for SQLite / PostgreSQL / MySQL: counts `INTEGER` / `BIGINT` / `BIGINT`,
measurements `REAL` / `DOUBLE PRECISION` / `DOUBLE`, text `TEXT` / `TEXT` /
`VARCHAR(255)` (`environment`: `VARCHAR(64)`). Ignore "duplicate column"
errors (another instance got there first). `AddedSystemColumns` in
`sdks/go/migrate.go` is the canonical list and insert order.
Counts are integers, measurements floats, `created_at`, `instance`, `service`,
`environment`, `version`, `sdk` and `runtime` text.

| Column | Meaning | Python | Java |
|---|---|---|---|
| `created_at` | sample time, same format as above | | |
| `instance` | `VISIONARY_INSTANCE`, else the default instance (see Service and version) | | |
| `interval_s` | seconds since the previous sample (2 decimals) | | |
| `host_cpu_percent` | whole-machine CPU % since the previous sample | `psutil.cpu_percent(None)` | `/proc/stat` on Linux, else `OperatingSystemMXBean.getCpuLoad()*100` |
| `load_1/5/15` | load average | `os.getloadavg()` | `getSystemLoadAverage()` (load_1 only) |
| `host_mem_used_mb/total_mb/percent` | host memory | `psutil.virtual_memory()` | `/proc/meminfo` on Linux, else `getTotalMemorySize()/getFreeMemorySize()` |
| `disk_used_percent`, `disk_free_gb` | the working directory's filesystem | `psutil.disk_usage` | `File.getTotalSpace()/getUsableSpace()` |
| `net_rx_kbps`, `net_tx_kbps` | host network KB/s since previous sample | `psutil.net_io_counters()` | `/proc/net/dev` on Linux, else NULL |
| `proc_cpu_percent` | this process, % of one core | `Process.cpu_percent(None)` | `getProcessCpuLoad()*100*cores` |
| `proc_rss_mb` | resident memory | `memory_info().rss` | NULL unless available |
| `proc_threads` | OS threads | `num_threads()` | `ThreadMXBean.getThreadCount()` |
| `proc_open_fds` | open files/handles | `num_fds()`/`num_handles()` | `UnixOperatingSystemMXBean.getOpenFileDescriptorCount()` |
| `goroutines` | concurrency units: goroutines in Go, live threads elsewhere | `threading.active_count()` | `ThreadMXBean.getThreadCount()` |
| `heap_alloc_mb`, `heap_inuse_mb` | runtime heap used / committed | `tracemalloc` traced size in both while tracing, else NULL | `MemoryMXBean` heap used / committed |
| `heap_objects` | live heap objects | `len(gc.get_objects())` is too slow: NULL | NULL |
| `gc_count` | collections since previous sample | `gc.get_stats()` collections delta | sum of `GarbageCollectorMXBean.getCollectionCount()` deltas |
| `gc_pause_ms` | GC time since previous sample | measured with `gc.callbacks` | `getCollectionTime()` delta |
| `gc_cpu_percent` | GC time as % of the interval | derived | derived |
| `db_*` | pool stats from an optional user callback; `db_acquires`, `db_empty_acquires`, `db_acquire_wait_ms` are per-sample deltas of cumulative counters; a counter the pool doesn't have is NULL (Go `SQLDB`: `db_acquires`) | callback, else Django 5.1+ psycopg pools (`OPTIONS["pool"]`) when present | HikariCP `HikariPoolMXBean` when present |
| `http_requests`, `http_errors` | requests / 5xx finished since previous sample (counted by the middleware even when request logging is off) | | |
| `http_rps` | `http_requests / interval_s` (2 decimals) | | |
| `http_in_flight` | requests in progress now | | |
| `uptime_s` | seconds since the SDK started | | |
| `cpu_count` | logical CPUs | `psutil.cpu_count()` / `os.cpu_count()` | `Runtime.availableProcessors()` |
| `cpu_user_percent`, `cpu_system_percent` | share of all CPU time since the previous sample: user (+nice), system (+irq, softirq) | `psutil.cpu_times()` deltas over the sum of all fields | `/proc/stat` deltas on Linux, else NULL |
| `cpu_iowait_percent`, `cpu_steal_percent` | same, for iowait and steal; **Linux only**, else NULL | `cpu_times()` iowait/steal | `/proc/stat` |
| `host_mem_available_mb`, `host_mem_cached_mb` | memory available to new work; page cache (NULL when 0 or unknown) | `virtual_memory().available` / `.cached` | `/proc/meminfo` MemAvailable/Cached on Linux; available = `getFreeMemorySize()` elsewhere |
| `swap_used_mb`, `swap_total_mb` | swap | `psutil.swap_memory()` | `getTotalSwapSpaceSize() - getFreeSwapSpaceSize()` |
| `disk_total_gb`, `disk_inodes_percent` | size of the working directory's filesystem; inodes used % (NULL when unknown) | `disk_usage`; `os.statvfs` f_files/f_ffree | `File.getTotalSpace()`; inodes NULL |
| `disk_read_kbps`, `disk_write_kbps`, `disk_read_iops`, `disk_write_iops` | host disk I/O per second, summed over whole disks only (see the partition rule below) | `psutil.disk_io_counters(perdisk=True)` | `/proc/diskstats` on Linux, else NULL |
| `disk_await_ms` | (read time + write time) delta / (reads + writes) delta; NULL when there was no I/O | same | same |
| `disk_busy_percent` | the busiest whole disk's I/O-time delta / interval × 100, capped at 100; **Linux only** | `busy_time` per disk | `/proc/diskstats` field 13 |
| `net_rx_pps`, `net_tx_pps` | packets per second | `net_io_counters()` | `/proc/net/dev` on Linux, else NULL |
| `net_errors`, `net_drops` | errors in+out and drops in+out since the previous sample | same | same |
| `tcp_established` | TCP connections in ESTABLISHED now; **Linux only** | `/proc/net/snmp` Tcp CurrEstab | same |
| `tcp_retrans` | TCP segments retransmitted since the previous sample; **Linux only** | `/proc/net/snmp` Tcp RetransSegs | same |
| `host_procs`, `procs_running`, `procs_blocked` | processes on the host; running, and blocked on I/O (`/proc/stat` procs_running/procs_blocked on Linux, else NULL) | `len(psutil.pids())`; `/proc/stat` | `/proc` count and `/proc/stat` on Linux, else NULL |
| `ctx_switches_ps` | host context switches per second | `psutil.cpu_stats().ctx_switches` delta | `/proc/stat` ctxt delta on Linux, else NULL |
| `proc_read_kbps`, `proc_write_kbps` | this process's I/O per second | `Process.io_counters()` read_bytes/write_bytes | `/proc/self/io` on Linux, else NULL |
| `proc_max_fds` | soft limit on open files (NULL on Windows or when unlimited) | `resource.getrlimit(RLIMIT_NOFILE)[0]` | `UnixOperatingSystemMXBean.getMaxFileDescriptorCount()` |
| `service`, `version` | service name and release (see Telemetry) | | |
| `environment` | the environment (see The environment); inserted after `service` | | |
| `sdk` | the SDK that wrote the row: `go`, `python`, `java`, `node`, `ruby` or `dotnet` (as `releases.sdk`) | `python` | `java` |
| `runtime` | language runtime and version, as `releases.runtime` | `_errors.runtime()`, e.g. `CPython 3.13.1` | `Origin.javaRuntime()`, e.g. `OpenJDK 21.0.4` |
| `container_cpu_cores` | CPU used by the process's own cgroup, in cores, since the previous sample (3 decimals) | see Container below | same |
| `container_cpu_limit` | the cgroup's CPU limit in cores; NULL when unlimited (2 decimals) | | |
| `container_cpu_throttled_percent` | throttled CFS periods / periods since the previous sample × 100; 0 when there were no periods and a CPU limit is set, else NULL | | |
| `container_mem_used_mb` | cgroup memory in use minus its inactive page cache, as `docker stats` counts it | | |
| `container_mem_limit_mb` | the cgroup's memory limit; NULL when unlimited | | |
| `container_oom_kills` | OOM kills in the cgroup since the previous sample (integer) | | |
| `psi_cpu_some_avg10`, `psi_cpu_some_avg60` | CPU pressure: `some avg10` / `avg60` (percent of time at least one runnable task waited for a CPU), as the kernel writes it; **Linux only** | see Host statistics below | same |
| `psi_mem_some_avg10`, `psi_mem_some_avg60`, `psi_mem_full_avg10` | memory pressure: `some avg10`, `some avg60`, `full avg10` (all tasks stalled) | | |
| `psi_io_some_avg10`, `psi_io_some_avg60`, `psi_io_full_avg10` | I/O pressure, same fields | | |
| `minor_faults_ps`, `major_faults_ps` | page faults per second since the previous sample: minor = (`pgfault` − `pgmajfault`) delta, major = `pgmajfault` delta, from `/proc/vmstat` (1 decimal) | | |
| `swap_in_ps`, `swap_out_ps` | pages swapped in / out per second: `pswpin` / `pswpout` deltas | | |
| `pages_scanned_ps`, `pages_stolen_ps` | reclaim pages scanned / reclaimed per second: the sum of the `pgscan_kswapd*`, `pgscan_direct*` (not `pgscan_direct_throttle`) and `pgscan_khugepaged*` counters, and the same `pgsteal_*` ones; never `pgscan_anon`/`pgscan_file`, which split the same pages | | |
| `host_oom_kills` | `oom_kill` delta of `/proc/vmstat` (integer; NULL on kernels before 4.13) | | |
| `mem_dirty_mb`, `mem_writeback_mb`, `mem_slab_mb`, `mem_shmem_mb`, `mem_committed_mb`, `mem_commit_limit_mb` | `/proc/meminfo` `Dirty`, `Writeback`, `Slab`, `Shmem`, `Committed_AS`, `CommitLimit` (kB / 1024, 1 decimal); NULL unless `Dirty`, `Committed_AS` and `CommitLimit` are all there | | |
| `container_minor_faults_ps`, `container_major_faults_ps` | the cgroup's page faults per second, from `memory.stat` (`pgfault` − `pgmajfault`, `pgmajfault`; v1 `total_pgfault`, `total_pgmajfault`); with the other `container_*` columns | | |
| `container_mem_high_events`, `container_mem_max_events` | `high` / `max` deltas of the cgroup's `memory.events` (v2 only, else NULL; integers) | | |
| `container_pids`, `container_pids_max` | the cgroup's `pids.current` and `pids.max` (NULL when `max`): processes and threads in the container, and its limit (integers) | | |
| `container_read_kbps`, `container_write_kbps` | bytes read / written per second by the cgroup, summed over its devices, / 1024 (1 decimal): the `rbytes` / `wbytes` deltas of `io.stat` (v1: the `Read` / `Write` lines of `blkio.throttle.io_service_bytes`) | | |
| `cpu_temp_c` | the hottest CPU sensor now, °C (1 decimal): hwmon chips named `coretemp`, `k10temp`, `zenpower`, `cpu_thermal`, `cpu-thermal`, `soc_thermal` and thermal zones whose type starts with `x86_pkg_temp`, `cpu` or one of those names; NULL without one (`acpitz` alone does not count) | | |
| `cpu_mhz`, `cpu_max_mhz` | average `scaling_cur_freq` over `/sys/devices/system/cpu/cpu*/cpufreq` (kHz / 1000), else the average `cpu MHz` of `/proc/cpuinfo`; the highest `cpuinfo_max_freq` (NULL without cpufreq). Whole numbers | | |
| `cpu_throttle_events` | delta of the sum of `/sys/devices/system/cpu/cpu*/thermal_throttle/core_throttle_count` (integer; NULL when the CPU set changed or the files are missing) | | |
| `files_open`, `files_max` | `/proc/sys/fs/file-nr`: allocated − unused, and the maximum; `files_max` is NULL when 2^62 or more (no limit) | | |
| `sockets_used`, `tcp_time_wait`, `tcp_orphans` | `/proc/net/sockstat` `sockets: used`, `TCP: tw`, `TCP: orphan` now | | |
| `tcp_close_wait` | rows in state `08` of `/proc/net/tcp` plus `/proc/net/tcp6`; NULL when `sockets_used` is above 20000, so busy hosts do not walk the table | | |
| `conntrack_count`, `conntrack_max` | `/proc/sys/net/netfilter/nf_conntrack_count` / `nf_conntrack_max`; NULL when the module is not loaded | | |
| `udp_in_errors`, `udp_buf_errors` | deltas of `Udp: InErrors` and of `RcvbufErrors + SndbufErrors` in `/proc/net/snmp`, plus the `Udp6*` counters of `/proc/net/snmp6` (integers) | | |
| `gpu_count`, `gpu_util_percent`, `gpu_mem_percent`, `gpu_temp_c` | GPUs found; the highest utilization; the highest memory used / total × 100; the hottest temperature (1 decimal). NULL without a GPU. See GPUs below | | |

Container (the `container_*` columns, **Linux only**, else NULL): read the
process's own cgroup, so a service in a container reports its container's
use against its real limits (the `host_*` columns describe the machine under
it). Fill them only when the process runs in a container (`/.dockerenv` or
`/run/.containerenv` exists, a container platform's variable is set
(`KUBERNETES_SERVICE_HOST`, `RAILWAY_SERVICE_ID` for Railway,
`RENDER_SERVICE_ID` for Render, `DYNO` for Heroku, `K_SERVICE` for Cloud Run,
`ECS_CONTAINER_METADATA_URI_V4` for ECS/Fargate, `CONTAINER_APP_NAME` for
Azure Container Apps), or
`/proc/self/cgroup` mentions `docker`, `kubepods`, `containerd`, `libpod` or
`lxc`) or when its cgroup sets a CPU or memory limit; otherwise leave all six
NULL. Take a baseline at start like the other deltas. `sdks/go/cgroup.go` is
the reference.

- Find the cgroup in `/proc/self/cgroup`. A `0::<path>` line is cgroup v2:
  the directory is `/sys/fs/cgroup/<path>`, or `/sys/fs/cgroup` itself when
  that does not exist (inside a cgroup namespace the path is `/`). Otherwise
  (v1) the `memory`, `cpu` and `cpuacct` lines name each controller's path
  under `/sys/fs/cgroup/<controllers>/`, with the same fallback to the mount.
- v2: CPU limit from `cpu.max` (`max 100000` is unlimited, else quota /
  period); CPU time `usage_usec` (× 1000 for ns), `nr_periods` and
  `nr_throttled` from `cpu.stat`; memory `memory.current`, limit `memory.max`
  (`max` is unlimited), page cache `inactive_file` from `memory.stat`; OOM
  kills `oom_kill` from `memory.events`.
- v1: CPU limit `cpu.cfs_quota_us` / `cpu.cfs_period_us` (quota -1 is
  unlimited); CPU time `cpuacct.usage` (ns); `nr_periods`, `nr_throttled` from
  `cpu.stat`; memory `memory.usage_in_bytes`, limit `memory.limit_in_bytes`
  (2^62 or more is unlimited), page cache `total_inactive_file` from
  `memory.stat`; OOM kills `oom_kill` from `memory.oom_control` (newer kernels
  only, else NULL).
- A counter that went down (the cgroup was reset) gives NULL for that sample.

Host statistics (the columns from `psi_cpu_some_avg10` on, **Linux only**
except the GPU ones, else NULL; `sdks/go/hoststats` is the reference): cheap
reads of small files only, once per sample. Rates and deltas follow the rules
above: a baseline at start, NULL for a sample whose counter went down. Read
`/proc` and `/sys` under `HOST_PROC` and `HOST_SYS` when set.

- Pressure comes from `/proc/pressure/{cpu,memory,io}`. In a container (the
  test under Container below) read the cgroup v2 directory's `cpu.pressure`,
  `memory.pressure` and `io.pressure` instead, so the container reports its
  own stalls; with cgroup v1 in a container leave them NULL, since
  `/proc/pressure` is the whole machine's. Each file has a `some` line and,
  except on older kernels for CPU, a `full` line: `some avg10=1.23 avg60=0.80
  avg300=0.10 total=123`. Store the numbers as given.
- Every other host column describes the machine (`/proc/vmstat`,
  `/proc/meminfo` and the rest are not namespaced), also in a container.
- Sensors and CPU frequency files can be found once at start; the CPU set
  rarely changes.

GPUs (Linux and Windows): NVIDIA through `nvidia-smi` (on `PATH`, else
`/usr/bin`, `/usr/local/bin`, `/usr/local/nvidia/bin`, `/usr/lib/wsl/lib`,
`C:\Windows\System32` or `C:\Program Files\NVIDIA Corporation\NVSMI`; look
again at most hourly when missing), run once per sample with a 5 s timeout:
`nvidia-smi --query-gpu=index,uuid,name,utilization.gpu,utilization.memory,memory.used,memory.total,temperature.gpu,power.draw,power.limit,fan.speed,clocks.sm,clocks.max.sm --format=csv,noheader,nounits`.
`[N/A]` and `[Not Supported]` are missing values. When it fails, skip it for
one more minute per consecutive failure, up to ten. AMD (Linux): each
`/sys/class/drm/card<N>/device` whose `vendor` is `0x1002` and that has
`gpu_busy_percent`; memory from `mem_info_vram_used` / `mem_info_vram_total`
(bytes), temperature the highest `hwmon/hwmon*/temp*_input` (m°C). An SDK
may leave GPUs out (Go: `VISIONARY_SYSTEM_GPU=false`).

On D1 a row has more values than the 100 a statement may bind. Insert the
first 100 columns, then, in the same `batch`, `UPDATE system_metrics SET
<column> = NULLIF(?, ''), ... WHERE id = last_insert_rowid()` with the rest.

Partition rule: skip disk devices matching
`^((sd|vd|xvd|hd)[a-z]+\d+|nvme\d+n\d+p\d+|mmcblk\d+p\d+|loop\d+|ram\d+|zram\d+|dm-\d+|sr\d+|fd\d+|md\d+)$`,
so a partition's I/O is not counted again on top of its disk.

### The switch in Settings

Settings → Server → Ingest keeps "SDK system metrics" in `visionary_settings`
as `config.sdk_system_metrics` (`true` or `false`; missing means `true`). The
sampler reads `SELECT value FROM visionary_settings WHERE name =
'config.sdk_system_metrics'` at start and then every 30 seconds, off the
request path. When the value is `false` (any case, spaces trimmed) it stops
sampling and drops the rows it has not written yet. When it changes back, or
the row is deleted, it takes one sample to throw away (a fresh baseline for
the deltas) and carries on. A failed read (no table yet, database down)
keeps the current state. `VISIONARY_SYSTEM_METRICS=false` wins: the sampler
never starts and never reads the setting.

### Retention

Retention: the server's (Settings → Retention); with
`VISIONARY_SYSTEM_RETENTION_DAYS` above 0 (default 0, off) the SDK also
deletes on the same schedule as requests,
`DELETE FROM system_metrics WHERE id IN (SELECT id FROM system_metrics WHERE created_at < ? LIMIT 5000)`.

## Telemetry (`spans`, `errors`, `releases`)

Created at startup from `sdks/go/schema/<dialect>/telemetry.sql` (copy it like
the other schemas). Written through the same writer as requests: batched, never
blocking a request, dropped (and counted) when the queue is full. Retention:
the server's (Settings → Retention); with `VISIONARY_LOG_RETENTION_DAYS` set,
`spans` and `errors` follow it with the same chunked delete; `releases` are
kept.

### Service and version

- `service`: `VISIONARY_SERVICE`, else NULL. Lets several services share a database.
- `environment`: required, see The environment. On every row that has `service`.
- `instance`: `VISIONARY_INSTANCE`, else the hostname. When the hostname is
  Docker's container ID (it matches `^([0-9a-f]{12}|[0-9a-f]{64})$`, or is
  empty), every rebuild would make a new instance, so use `VISIONARY_SERVICE`
  instead, else `<sdk>-app` (`go-app`, `node-app`, `python-app`, `java-app`,
  `ruby-app`, `dotnet-app`). Replicas of one service then share an instance;
  give each its own `VISIONARY_INSTANCE` (or a fixed hostname) to tell them
  apart. The hostname itself still goes in `app_logs.host`.
- `version` (the release): `VISIONARY_RELEASE`, else the first non-empty of
  `RAILWAY_GIT_COMMIT_SHA`, `RENDER_GIT_COMMIT`, `VERCEL_GIT_COMMIT_SHA`,
  `HEROKU_SLUG_COMMIT`, `SOURCE_VERSION`, `GIT_COMMIT`, `GITHUB_SHA`, `K_REVISION`;
  commit hashes are shortened to 12 characters. NULL when none is set.
- Both go on every `api_logs`, `system_metrics`, `errors` and `spans` row (spans:
  `service` only).

### Releases (deploy markers)

At start, when `version` is known, write one row:
`releases(created_at, service, environment, instance, version, sdk, sdk_version, runtime)`.
`sdk` is `go`, `python`, `java`, `node`, `ruby`, `dotnet` or `otlp`;
`runtime` is the language runtime and version, e.g. `go1.26.2`, `CPython 3.13.1`,
`OpenJDK 21.0.4`. The dashboards draw a marker at the earliest `created_at` of
each version.

### Packages (`app_packages`)

Security → Posture matches these against known vulnerabilities, so every
server SDK reports what the process runs with. About 30 seconds after start,
off the request path, write one row per installed package:
`app_packages(created_at, service, environment, instance, version, ecosystem, name, pkg_version)`,
all with the same `created_at`. `version` is the release as above (NULL when
unknown). At most 5000 rows; skip packages with no version. Do it once per
process. `VISIONARY_PACKAGES=false` turns it off.

`ecosystem` uses OSV's names so the server can look them up as they are:

| SDK | `ecosystem` | Where the list comes from | `name` |
|---|---|---|---|
| Go | `Go` | `debug.ReadBuildInfo().Deps` (a `Replace` with a version wins), plus `stdlib` at the Go version (`1.26.2`, no `go` prefix) | module path |
| Node | `npm` | every `package.json` under the app's `node_modules` (nested ones too, scoped `@scope/pkg`), deduplicated by name and version | package name |
| Python | `PyPI` | `importlib.metadata.distributions()` | distribution name |
| Ruby | `RubyGems` | `Gem.loaded_specs` | gem name |
| Java | `Maven` | `META-INF/maven/*/*/pom.properties` in every jar on the class path (Spring Boot nested jars included) | `groupId:artifactId` |
| .NET | `NuGet` | the `libraries` of type `package` in the app's `<entry>.deps.json` | package id |

Errors are logged once and never stop the app. The server keeps the newest
report per service and instance and drops rows older than 30 days.

### Spans (database and outbound calls)

A span is one call the service made while handling a request (or in background
work): a database statement, an outbound HTTP request, a cache or queue call.

- **Always**, for every logged request: count the calls and sum their durations
  into `db_count`, `db_ms`, `http_count`, `http_ms` on the `api_logs` row (kinds
  `cache`/`queue`/`custom` only become span rows).
- **Span rows** are stored for every logged request, at most
  `VISIONARY_SPAN_MAX` (default 100) per request, in start order; calls beyond
  the cap still count in the totals. Spans outside any request are stored when
  they themselves take at least `VISIONARY_SPAN_THRESHOLD_MS` (default 100),
  with `request_id` NULL.
- `VISIONARY_SPANS=false` turns span capture off (totals and rows).

Columns:

| Column | Value |
|---|---|
| `created_at` | span start, same format as everywhere |
| `request_id` | the parent request's `request_id`, NULL outside a request |
| `service`, `instance` | as above |
| `kind` | `db`, `http`, `cache`, `queue`, `custom`, `graphql` or `background` |
| `name` | short and low-cardinality, used for grouping: `db`: first keyword + main table, e.g. `SELECT users`, `INSERT bookings`, `UPDATE trips`, `BEGIN`; `http`: `METHOD host`, e.g. `POST api.stripe.com`; `graphql`: operation type and name, e.g. `query GetUser`; others: the operation |
| `target` | `db`: system and database, e.g. `postgresql/voygram`; `http`: host |
| `detail` | `db`: the statement, sanitized (below); `http`: method and URL without query string; `graphql`: the operation document with literal values removed; at most 10000 characters, so a statement can still be planned with EXPLAIN |
| `offset_ms` | start relative to the request start (NULL outside a request) |
| `duration_ms` | 3 decimals |
| `status` | `ok` or `error` (`http`: `error` on a transport error or a 5xx response) |
| `error` | short error message, at most 500 characters |
| `row_count` | rows returned or affected when the driver reports it |
| `environment` | the environment (see The environment) |
| `trace_id`, `span_id`, `parent_span_id` | the call's place in its trace (see Trace context) |

The last four columns were added later (`AddedSpanColumns` in
`sdks/go/migrate.go`): insert them after `row_count`, add them to old tables at
startup like the request columns, then create
`idx_spans_trace_id ON spans (trace_id)`.

Sanitizing statements: replace string literals (`'...'`, with doubled quotes
inside) and numeric literals with `?`, collapse `IN (?, ?, ...)` to `IN (?)`,
collapse runs of whitespace to one space, trim. Parameter values are never
stored. Hook points per stack: Go: a pgx `QueryTracer`, a `database/sql`
driver wrapper, an `http.RoundTripper`; Python: Django `execute_wrapper`,
SQLAlchemy events, psycopg/PyMySQL cursors, `requests`/`httpx`/`urllib3`;
Java: a JDBC `DataSource` proxy, `RestTemplate`/`RestClient`/`WebClient`
interceptors; Node: `pg`, `mysql2`, Prisma, `fetch`/`undici`/`http`;
Ruby: `ActiveSupport::Notifications` (`sql.active_record`), `Net::HTTP`;
.NET: `DiagnosticListener`/`ActivitySource` for `HttpClient`, ADO.NET and EF Core.

The dashboards flag N+1 patterns (one `name` repeated 10 or more times in a
request) from these rows; SDKs do not need to detect them.

#### Work a request starts in the background

Work a handler starts and does not wait for (a goroutine, a thread, a task,
a job queued in-process) keeps belonging to its request:

- Calls made in it carry the request's `request_id` and `offset_ms`, from the
  request's start, even when they start or end after the response. Those that
  end after the request was logged are not counted in its totals, and are
  stored whatever their duration, up to `VISIONARY_SPAN_MAX` of them per
  request (in addition to the spans stored with the request); further ones are
  stored only when they take at least `VISIONARY_SPAN_THRESHOLD_MS`. An
  `offset_ms + duration_ms` past the request's `duration_ms` is how the
  dashboard tells they ran after the response.
- Each SDK offers a helper that starts the work and records it as one span of
  kind `background`, named by the caller ("send welcome email"), from when
  the work started to when it finished, failed with its error. The calls made
  inside it are its own spans as usual. The helper passes the request's
  context on but not its cancellation, so the work is not cut short when the
  response is sent:
  - Go: `visionary.Go(ctx, name, func(ctx context.Context) error)`
  - Node: `visionary.background(name, async () => ...)` (returns the promise)
  - Python: `visionary.background(name, fn, *args)` (starts a thread) and
    `with visionary.background_span(name):` for executors, Celery eager tasks
  - Ruby: `Visionary.background(name) { ... }` (starts a thread)
  - Java: `Visionary.background(name, runnable)` and
    `Visionary.wrap(name, runnable)` for an executor
  - .NET: `Visionary.Background(name, async ct => ...)` (a task)

`background` spans are not counted in `db_*`/`http_*` totals, and the
dashboard leaves them out of a request's untracked time, since the request
does not wait for them.

GraphQL operations are spans of kind `graphql`, recorded around execution:
`detail` is the document with string and number literals replaced by `?`.
The dashboard measures depth and field count from it, so SDKs need no GraphQL
library.

### Trace context (distributed tracing)

Requests and calls in different services that belong to one piece of work
share a trace, following W3C Trace Context
(<https://www.w3.org/TR/trace-context/>). The dashboard's trace view, trace
search and service map read only the three columns below, so an SDK that
fills them and propagates the headers joins traces with every other SDK and
with OpenTelemetry services. The Go SDK is the reference
(`sdks/go/tracecontext.go`, `middleware.go`, `spans.go`, `transport.go`).

Ids are lower-case hex: `trace_id` 32 characters, `span_id` and
`parent_span_id` 16. Generate them from a good random source (a seeded PRNG
is fine; they are not secrets), never all zero.

**Incoming request** (the middleware):

1. Read `traceparent`. It is valid when it splits on `-` into at least four
   fields: version (2 hex, not `ff`), trace id (32 hex), parent id (16 hex),
   flags (2 hex), all lower case, with neither id all zeros; version `00` has
   exactly four fields, later versions may have more (read the first four).
2. Valid: the request continues that trace. `trace_id` = its trace id,
   `parent_span_id` = its parent id, flags kept as received, and the
   `tracestate` header kept as received (passed on unchanged, never parsed).
   Invalid or missing: the request starts a trace with a new `trace_id`,
   `parent_span_id` NULL, flags `01`, no tracestate.
3. Either way the request gets a new `span_id`: it is the server span of
   this service. Write all three on its `api_logs` row.
4. The request's span is the current span for everything the handler does.
   Do this even when the request is not logged (path prefix, logging off), so
   outbound calls still carry the trace on.

An SDK running inside an active OpenTelemetry span (the app also uses an
OpenTelemetry SDK that already handled the header) should take the trace id
and parent from that span instead of parsing the header itself; with no
OpenTelemetry in the process, the header is the source.

**Spans:** every span row gets its own new `span_id`, the same `trace_id` as
its parent, and `parent_span_id` = the current span when it started: the
request's span, or the custom or background span it runs inside. Custom
spans that wrap other calls make themselves the current span for the code
inside them (Go: `StartSpanContext` returns a context; scope-based SDKs push
and pop it with the span). A call made outside any request or span starts a
new trace (`parent_span_id` NULL) so the service it reaches can still be
followed.

**Background work** (`visionary.Go` and the other helpers above) keeps the
request's trace: the background span's parent is the span that started it,
and calls inside it are its children, even after the response was sent.

**Outbound HTTP:** the instrumented client sets, on the request it sends,
`traceparent: 00-<trace_id>-<span_id of the http span>-<flags>`, and
`tracestate` when one was received and the request has none. A
`traceparent` the application set itself is left alone. Never modify the
caller's request object in place where the platform forbids it (Go
`RoundTripper`: clone it). When span capture is off the header is still
sent, naming the current span as the parent.

**Log lines** (`app_logs.trace_id`, `span_id`): the current span's trace and
span id, unless the line carries its own `trace_id`/`span_id` attributes.

Errors are linked to traces through their `request_id`; the `errors` table
has no trace columns. A browser or mobile SDK propagates the same way: it
starts a trace per recorded `api` call, sends `traceparent` with a new span
id (only to the app's own API origins, since other servers may reject the
header under CORS), and puts that trace id in the event's `attrs.trace_id`,
so the backend's request continues the page's trace.

### Query plans (`explain_requests`, optional)

The Visionary server creates `explain_requests (id, created_at, target,
statement, status, claimed_by, plan, error, finished_at)` and inserts a row
with `status = 'pending'` when someone asks for a statement's plan. An SDK
given an explainer for a database (matched by `target`, e.g.
`postgresql/shop`) polls about every 10 seconds:

1. `SELECT id, target, statement FROM explain_requests WHERE status = 'pending' ORDER BY id LIMIT 5`
   (a missing table means the server has not started yet: skip quietly).
2. Claim one: `UPDATE ... SET status = 'running', claimed_by = <instance> WHERE id = ? AND status = 'pending'`;
   go on only when exactly one row changed.
3. Run `EXPLAIN` on the application's database (never `EXPLAIN ANALYZE`), off
   the request path and unrecorded as a span. Accept only one statement
   starting with `SELECT`, `WITH`, `INSERT`, `UPDATE`, `DELETE`, `VALUES` or
   `TABLE`. PostgreSQL: `EXPLAIN (GENERIC_PLAN)` with each `?` numbered after
   the highest `$n`; then with the removed values as `NULL`; then plain
   `EXPLAIN` with every value `NULL`. MySQL: `EXPLAIN` with `NULL`s. SQLite:
   `EXPLAIN QUERY PLAN`. Typed literals stored as `INTERVAL ?`, `DATE ?`, ...
   get a constant of their type. A plan made with `NULL`s starts with a `--`
   note saying so.
4. Write back `status = 'done'` with `plan` (text, one line per plan line), or
   `'failed'` with `error` (500 characters), and `finished_at`.

`VISIONARY_EXPLAIN=false` turns it off.

### CPU profiles (`profiles`, every server SDK)

Profiling is **off until someone turns it on in the dashboard** (Settings →
Profiling), and can be turned off there again at any time; no redeploy is
needed either way. The Visionary server keeps the switch in
`visionary_settings (name, value, updated_at)` (it creates the table; values
are text):

| `name` | `value` | Missing means |
|---|---|---|
| `profile.enabled` | `true` or `false` | `false` |
| `profile.services` | JSON array of service names | every service |
| `profile.interval_s` | seconds between profiles | `300` |
| `profile.duration_ms` | how long each profile samples | `10000` |
| `profile.now` | a timestamp (`created_at` format), set by "Profile now" | no request |

The SDK reads `SELECT name, value FROM visionary_settings WHERE name LIKE
'profile.%'` at start and then every 30 seconds, off the request path (a
missing table or a failed read means "off", logged once at most). It takes
part when its `VISIONARY_SERVICE` is in `profile.services` (or the list is
empty or missing; a service with no name matches only an empty list).
`VISIONARY_PROFILE=false` in a service makes it ignore the dashboard and
never profile: the switch for code that must never be sampled.

When enabled it samples the CPU for `duration_ms` every `interval_s`,
skipping a turn when no request arrived since the last one, and dropping a
profile that has fewer than 20 samples. A profile is kept whether or not a
request finished during it (`routes` is then `{}`): quiet services and
background work are profiled too. A "Profile now" profile is kept with any
samples at all.
When `profile.now` changes to a value newer than the SDK's start and less
than 5 minutes old, the SDK takes one profile at once, whether or not
profiling is enabled (still honouring `profile.services` and
`VISIONARY_PROFILE=false`), and then goes back to the schedule. Only one
profile runs at a time per process; if the runtime's profiler is already in
use (Go's `pprof`), skip the turn quietly.

Sample about every 10 ms (Node: 1 ms) and count only threads that are using
the CPU: idle, sleeping and blocked threads are left out, and so are the
SDK's own threads. Sampling must cost little (a few percent of one CPU while
it runs, nothing in between) and must never fail a request.

One row per profile. Columns: `created_at` (when sampling started),
`service`, `environment`, `instance`, `version`, `sdk` (`go`, `node`, `python`, `ruby`,
`java`, `dotnet`), `duration_ms` (measured), `samples` (counted samples),
`routes` (JSON: `"METHOD route"` to the milliseconds its requests that
finished during the profile took, each at least 1) and `folded`:

- one `frame;frame;frame count` line per distinct stack, outermost caller
  first, the sampled function last, heaviest lines first (ties in text
  order), at most 90 000 bytes (UTF-8) in all. When they do not fit, keep
  the time where it was spent rather than lose it:
  1. keep whole lines, heaviest first, while the text stays within 72 000
     bytes;
  2. cut each remaining stack after the deepest frame at which some kept
     stack has the same frames so far (same first frame, same second, ...),
     and end it with an `(other)` frame: `a;b;c;d;e 3` becomes `a;b;(other) 3`
     when a kept line starts `a;b;`; sum the counts of stacks cut the same way;
  3. add those lines, heaviest first, while the text stays within 90 000
     bytes;
  4. sum everything left, and stacks that share no first frame with a kept
     one, into a last `(other) n` line;
- each frame reads `function file`, and the last (sampled) frame
  `function file:line` (`function` alone when there is no source location),
  with `;` in names replaced by `,`. Callers carry no line: the same function
  called from two lines is one frame, which keeps stacks few and the flame
  graph readable. (Node writes the line where each function starts on every
  frame, which is the same thing.);
- `file` says whose code it is, which the flame graph colours by:
  - the application's own code: the path relative to the working directory
    (or the project root);
  - third-party code: `lib:<package>/<file>`, e.g.
    `lib:github.com/jackc/pgx/v5/conn.go`, `lib:django/db/models/query.py`,
    `lib:rails/actionpack/metal.rb`, `lib:spring-webmvc/DispatcherServlet.java`,
    `lib:Npgsql/NpgsqlCommand.cs` (Node writes `npm:<package>/<file>`);
  - the language's standard library and runtime: `std:<path>`, e.g.
    `std:net/http/server.go`, `std:json/decoder.py`, `std:java/util/HashMap.java`
    (Node writes `node:...`);
  - native code, garbage collection and frames without a file: no file.

The SDK creates no table: the server creates `profiles` and
`visionary_settings`. Before the server has started, reads fail (profiling
stays off) and nothing is written. Profiles follow Settings → Retention, and
`VISIONARY_LOG_RETENTION_DAYS` when it is set.

### Errors

- Record every unhandled exception (panic) that reaches the middleware, then
  let it continue exactly as before (re-raise, re-panic): the framework's own
  handling must not change. `handled = 0`.
- Expose a manual API to record a handled error (`handled = 1`): Go
  `visionary.CaptureError(ctx, err)`, Python `visionary.capture_exception(exc=None)`,
  Java `Visionary.captureException(Throwable)`, Node
  `visionary.captureException(err)`, Ruby `Visionary.capture_exception(e)`,
  .NET `Visionary.CaptureException(ex)`. Inside a request it links to it.
- Columns: `created_at`, `service`, `environment`, `instance`, `version`, `request_id`,
  `method`, `route`, `path`, `user_id` (when inside a request), `type` (the
  exception class or Go error type, e.g. `ValueError`, `*pgconn.PgError`),
  `message` (at most 1000 characters), `stack` (formatted the language's usual
  way, at most 16 KB), `fingerprint`, `handled` (0/1), `runtime`.
- `fingerprint`: the first 16 hex characters of SHA-1 over
  `type + "\n" + frames`, where frames are the top 5 (innermost first: where the error was raised,
  then its callers) frames from the
  application's own code (skip the standard library, the SDK and installed
  packages when they can be told apart; when the stack has frames but none are
  the application's, or they cannot be told apart, the top 5 frames of any kind) written as
  `function@file` without line numbers, joined with `\n`. With no frames, use
  `type + "\n" + message` with every digit run replaced by `0`.
- At most 20 rows per fingerprint per minute per process; drop the rest.
- `VISIONARY_ERRORS=false` turns error capture off.

## Application logs (`app_logs`)

Lines the application logs through its usual logger, linked to the request
whose context they were logged in. Created at startup from
`sdks/go/schema/<dialect>/logs.sql` (copy it like the other schemas).
`VISIONARY_LOGS=false` turns capture off. The Go SDK is the reference
(`sdks/go/logs.go`, `logs_slog.go`).

### Hooks

Capture starts only where the application routes its logs to the SDK; it
never changes what the application prints:

| SDK | Hook |
|---|---|
| Go | `visionary.LogHandler(next slog.Handler)` (forwards to `next` unchanged), `agent.CaptureStdLog()` (tees the `log` package) |
| Node | `visionary.captureConsole()` (wraps `console.*`, still prints), `visionary.pinoStream()` / `visionary.winstonTransport()` |
| Python | `visionary.LogHandler` (a `logging.Handler`), `visionary.capture_logging(level=None)` adds it to the root logger |
| Ruby | `Visionary.logger(inner = nil)` (a `Logger` that also forwards), `Visionary.capture_rails_logger` (broadcasts `Rails.logger`) |
| Java | `io.github.styropyr0.visionary.VisionaryLogbackAppender`, declared in `logback-spring.xml`, or added to the root logger by the Spring Boot starter when `VISIONARY_LOG_CAPTURE=true` |
| .NET | `builder.Logging.AddVisionary()` (an `ILoggerProvider`); `services.AddVisionary()` alone captures nothing |

No SDK captures logs until the application opts in like this, so upgrading
an SDK never starts writing lines nobody asked for.

### Columns

Insert, columns in this order (same placeholder rules as requests):

```sql
INSERT INTO app_logs (
	created_at, service, environment, instance, version, source, host, container, level, severity, logger,
	message, attrs, request_id, trace_id, span_id, user_id, session_id, code_file, code_line,
	code_func, size
) VALUES (22 placeholders)
```

| Column | Value |
|---|---|
| `created_at` | when the line was logged, same format as everywhere |
| `service`, `environment`, `instance`, `version` | as on every row |
| `source` | the SDK: `go`, `node`, `python`, `ruby`, `java`, `dotnet` |
| `host` | the machine's hostname; `container` NULL (the agent fills it for container output) |
| `level` | `trace`, `debug`, `info`, `warn`, `error` or `fatal` |
| `severity` | 1 trace, 2 debug, 3 info, 4 warn, 5 error, 6 fatal (integer) |
| `logger` | logger/category name (Python `record.name`, Java logger name, .NET category), or an attribute named `logger`; NULL when none |
| `message` | the formatted message, secrets scrubbed (below), at most 8 KB (UTF-8, cut on a character boundary) |
| `attrs` | the line's structured fields as one flat JSON object: nested groups become dotted keys (`user.id`); values are strings, numbers or booleans (anything else as its string form; times RFC 3339); secrets redacted; at most 16 KB: when larger, cut each string value to 1024 bytes plus `…`, and if still larger keep keys in sorted order while they fit, with `"_truncated": true`. NULL when there are none |
| `request_id` | the request's `request_id` when logged inside a logged request (or an attribute `request_id`) |
| `trace_id`, `span_id` | attributes `trace_id`/`span_id`, else the current span's (see Trace context): inside a request at least its trace and server span, inside a custom or background span that span, or the active OpenTelemetry span |
| `user_id` | the request's user (`set_user`), or attribute `user_id` |
| `session_id` | attribute `session_id` |
| `code_file`, `code_line`, `code_func` | where the line was logged, when the logger records it cheaply (Go slog PC, Python `pathname`/`lineno`/`funcName`, Logback caller data when enabled, Ruby `caller_locations(…, 1)`); `code_file` is named like CPU profile frames (application files relative to the project, `lib:`/`std:` otherwise). NULL otherwise |
| `size` | bytes of `message` plus `attrs` as stored |

The attributes `request_id`, `trace_id`, `span_id`, `user_id`,
`session_id` and `logger` move to their columns and are not repeated in
`attrs`. `pattern` is left NULL: the Visionary server fills it.

Level mapping: names as `trace trc finest finer verbose` → trace,
`debug dbg fine config` → debug, `info inf information informational notice log` → info,
`warn warning wrn` → warn, `error err severe` → error,
`fatal critical crit alert emerg emergency panic` → fatal. Numeric levels:
Go slog `< -4` trace, `< 0` debug, `< 4` info, `< 8` warn, `< 12` error,
else fatal; Python `< 10` trace, `< 20` debug, `< 30` info, `< 40` warn,
`< 50` error, else fatal.

Plain text with no level of its own (`console.log`, the Go `log` package,
`puts`) is info unless it states one at its start: a `level=`/`lvl=`/`severity=`
field in the first 200 bytes, or one of the first four whitespace-separated
words (after words that are only a date or time, `^[\[(]?[0-9][0-9/:.,\-TZ+]*[\])]?$`)
is a level name that is upper case, or bracketed (`[warn]`, `<error>`), or
followed by `:` or `|`. A bare lower-case word is not a level
(`error rate is low` is info). When the line starts with the upper-case
level word followed by text (`INFO started`, `WARNING: disk`), that word is
removed from the message.

### Secrets

Before writing, values of attributes whose last dotted key is one of the
redacted field names (the request redaction defaults plus
`VISIONARY_LOG_REDACT_FIELDS`, case-insensitive) become `"[REDACTED]"`, and
these patterns are replaced in the message and in every string attribute,
in this order:

| Pattern | Replacement |
|---|---|
| `-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----\|$)` | `[REDACTED:private-key]` |
| `\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}` | `[REDACTED:jwt]` |
| `(?i)\b(bearer\|basic)\s+[A-Za-z0-9._~+/=-]{8,}` | `$1 [REDACTED]` |
| `\b(AKIA\|ASIA)[0-9A-Z]{16}\b` | `[REDACTED:aws-key]` |
| `(?i)\b(password\|passwd\|pwd\|secret\|token\|api[_-]?key\|access[_-]?token\|refresh[_-]?token\|client[_-]?secret)\b(["']?\s*[=:]\s*)("[^"]*"\|'[^']*'\|[^\s,;&"']+)` | `$1$2[REDACTED]` |

The SDK's own messages (starting `visionary: `) are never captured, so a
failed write is not queued behind itself.

### What is kept (Settings → Logs)

The dashboard keeps these in `visionary_settings`; the SDK reads
`SELECT name, value FROM visionary_settings WHERE name LIKE 'logs.%'` at
start and every 30 seconds, off the request path, keeping its previous
values (at first the defaults) when the read fails:

| `name` | `value` | Missing means |
|---|---|---|
| `logs.enabled` | `true`/`false` | `true` |
| `logs.level` | the lowest level kept | `VISIONARY_LOG_LEVEL`, else `info` |
| `logs.buffer` | keep a failed or slow request's lower lines | `true` |
| `logs.buffer_level` | the lowest level the buffer keeps | `debug` |
| `logs.slow_ms` | a request at least this slow counts as slow | `1000` |
| `logs.rate` | lines per minute per process, 0 for no cap | `6000` |
| `logs.overrides` | JSON `[{"service","route","user","level","until"}]` | none |
| `logs.drop` | JSON `[{"service","logger","contains","level"}]` | none |

- **Overrides** change the level for part of the traffic, until `until`
  (a timestamp; empty is no end; expired ones are ignored). Empty fields
  match anything; `service` must equal `VISIONARY_SERVICE`; `route` is a
  route pattern, or a prefix ending in `*`; `user` is a `user_id`. For a
  line, the level is `logs.level`, replaced by the last matching override
  with neither route nor user, then by the last matching one with a route,
  then by the last matching one with a user (most specific wins).
- **Drop rules** drop matching lines: every non-empty field must match
  (`logger` equal, `contains` a substring of the message, `level` drops
  lines at or below it).
- **Inside a request**, a line is written at once when its level is at least
  the highest level any service-wide override or route/user override could
  give this request (`logs.level` when there are none). Otherwise it is held
  in the request (at most 500 lines; past that the oldest are dropped). When
  the request ends, each held line is written when it reaches the level for
  the request's final route and user, or, when `logs.buffer` is on and the
  request failed (status ≥ 500, a panic/exception, or an error captured in
  it) or took at least `logs.slow_ms`, when it reaches `logs.buffer_level`.
  The rest are dropped. Lines logged by work the request left running, after
  it ended, are decided at once with its route and user.
- **Outside requests**, a line is kept when it reaches the level (overrides
  without route and user apply).
- **Rate:** count lines per wall-clock minute per process. Past `logs.rate`,
  lines below error are dropped; error and fatal are dropped only past ten
  times the rate. When a minute had drops, write one `warn` line with
  `logger` = `visionary`: `visionary: N log lines dropped over the cap of R a
  minute (Settings → Logs)`.

### Writer

A separate background worker from the requests writer, so a flood of lines
never crowds out request rows: the same batching (a batch or 3 s, retries),
with a queue of 10000 lines, dropped and counted when full. With
`VISIONARY_LOG_RETENTION_DAYS` set it also purges `app_logs` the same way.

## Custom metrics (`metrics`)

Counters, gauges and histograms the application defines. The SDK adds them up
in memory and writes one row per series per interval; recording never waits
for the database. The Go SDK is the reference (`sdks/go/metrics.go`).
`VISIONARY_METRICS=false` turns it off (every call a no-op).

### API

Each SDK offers the three kinds in its language's idiom, with labels as
key/value pairs (or a map), returning handles that can be kept and reused:

| SDK | Shape |
|---|---|
| Go | `visionary.Counter(name, "k", "v", ...).Add(n)` / `.Inc()`, `visionary.Gauge(...).Set(v)` / `.Add(d)`, `visionary.Histogram(...).Observe(v)`, `visionary.DescribeMetric(name, visionary.MetricOptions{Unit, Buckets})` |
| Others | the same three and a describe call (unit, buckets), named per the language: `visionary.counter("orders", region="eu").add(1)` in Python, `Visionary.counter("orders", region: "eu").add(1)` in Ruby, `visionary.counter("orders", { region: "eu" }).add(1)` in Node |

They work before the agent starts and when no database is configured
(nothing is written then). Rules:

- **Name:** trimmed, at most 200 bytes (cut on a character boundary); an
  empty name records nothing. Names are free text; `snake_case` with a unit
  suffix (`checkout_ms`, `upload_bytes`) reads best.
- **Labels:** string keys and values. Empty keys are dropped; keys are cut to
  100 bytes, values to 200; only the first 20 keys in byte order are kept. A
  key given without a value gets `""`.
- **Counter `add(n)`:** ignored unless `n` is positive and finite. **Gauge
  `set(v)` / `add(d)`:** ignored when not finite; `add` starts from 0.
  **Histogram `observe(v)`:** ignored when not finite.
- **Kinds** are separate series: the same name and labels as a counter and as
  a gauge are two series.
- **Cardinality:** at most `VISIONARY_METRICS_MAX_SERIES` (1000) series per
  metric name for the life of the process. A new label set past that records
  nothing and is counted; each interval with drops logs one warning per name
  (`visionary: metric series dropped over the limit`, with the name, the count
  and the limit). Series are never forgotten.

### Labels and series

`labels` is the canonical JSON object of the labels: keys sorted by byte
order, no whitespace, strings escaped only where JSON requires (`"` as `\"`,
`\` as `\\`, bytes below 0x20 as `\u00XX` with lower-case hex; everything else,
non-ASCII and `<>&` included, written as is). No labels is `{}`.

`series` is the first 16 lower-case hex digits of SHA-256 over the UTF-8 bytes
of the name, a newline and `labels`. Check an implementation against
`orders_placed` with `{"region":"eu"}`, which gives `da4f5c6244c4f3e4`.

### Rows

The table is created from `sdks/go/schema/<dialect>/metrics.sql` at the first
interval that has something to write, so services without custom metrics
never get it. Every `VISIONARY_METRICS_INTERVAL` (15 s), take each series'
interval and reset it:

| Kind | Written when | `value` | `count`, `sum`, `min`, `max`, `buckets` |
|---|---|---|---|
| `counter` | it increased in the interval | the increase | NULL |
| `gauge` | every interval once it has been set | the current value | NULL |
| `histogram` | it had observations in the interval | `sum / count` | the interval's observations, their sum, smallest and largest, and `{"bounds":[...],"counts":[...]}` |

Histogram buckets: `bounds` are increasing upper bounds (default
`0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500, 10000`,
OpenTelemetry's; the describe call sets others, sorted and de-duplicated, for
series created after it). `counts` has one more entry than `bounds`: entry
`i` counts values `<= bounds[i]` and above the bound before it; the last
counts values above every bound. Write `buckets` as compact JSON in that key
order.

Insert, columns in this order (same placeholder rules as requests):

```sql
INSERT INTO metrics (
	created_at, service, environment, instance, name, kind, unit, labels, series, value, count, sum, min, max, buckets
) VALUES (15 placeholders)
```

`created_at` is the end of the interval; `service`, `environment` and `instance` as on every
row; `unit` from the describe call, else NULL.

### Writer

A separate background worker, like logs: the same batching (a batch or 3 s,
retries), a queue of 20000 rows, dropped and counted when full. On shutdown,
write the last interval before flushing. With `VISIONARY_LOG_RETENTION_DAYS`
set it also purges `metrics` the same way.

## Job runs (`job_runs`)

Background work that is its own unit, not part of a request: a queued job,
a scheduled task, a consumer handling one message. Create the table with
`jobs.sql` when the app first records a run. One row per run, written when
it ends (so a run still going is not visible yet).

### API

A wrapper runs the function, times it and writes the row; it returns or
re-raises what the function did:

- Go: `visionary.Job(ctx, name, func(ctx context.Context) error, opts...)`
- Node: `visionary.job(name, async () => ..., opts?)`
- Python: `@visionary.job(name)` and `with visionary.job_run(name):`
- Ruby: `Visionary.job(name, **opts) { ... }`
- Java: `Visionary.job(name, callable, opts)`
- .NET: `Visionary.Job(name, async ct => ..., opts)`

Options: `queue`, `run_id`, `attempt`, `max_attempts`, `enqueued_at`,
`parent_request_id`, `args`. Framework hooks (Celery, RQ, Sidekiq,
ActiveJob, BullMQ, Spring, Hangfire, asynq) fill them from the framework.

### Columns

- `created_at` when the run started; `ended_at` when it ended;
  `duration_ms` the difference.
- `service`, `environment`, `instance`, `version` as on every row.
- `name` the job (the class, task or handler name, never with arguments),
  up to 255; `queue` and `run_id` when known.
- `attempt` 1 for the first try.
- `status`: `ok`; `failed` (no retry is known to follow); `retrying` (failed
  and `attempt < max_attempts`, or the framework says it will retry);
  `dead` (failed on the last attempt); `timeout` (the framework's time
  limit). Without `max_attempts` a failure is `failed`.
- `wait_ms` from `enqueued_at` to the start, when known, never negative.
- `error`, `error_type` the exception's message (clipped to 2000) and type.
  A failed run is also captured in `errors` with `route` = `job:` + name and
  the run's `request_id`, so Errors groups it and links back.
- `request_id` a new id per run, used as the run's trace: spans recorded
  inside the wrapper carry it as their `request_id`, like a request's;
  `trace_id` the W3C trace id those spans share, so the run opens as a trace.
  `parent_request_id` the request that enqueued it, when the framework
  carries it (pass it in the job's headers or metadata).
- `args` empty unless `VISIONARY_JOB_ARGS=true`: then the arguments as JSON,
  redacted with the request body rules and clipped to 2 KB.

### Writer

The request writer's queue and batching; job rows are few next to requests.
With `VISIONARY_LOG_RETENTION_DAYS` set it also purges `job_runs`.

## Client ingest API (browser and mobile)

Browser and mobile SDKs do not write to the database; they post to the
Visionary server, which writes `client_events`.

`POST /api/ingest/client`, `Content-Type: application/json` (or
`text/plain`, for `navigator.sendBeacon`). The key is a public client key
(a client key created in Settings → API keys, or listed under Settings →
Server → Ingest → Client keys), sent as
`Authorization: Bearer <key>` or, where headers cannot be set, as `?key=<key>`.
Browsers are also checked against Settings → Server → Ingest → Allowed web
origins (comma list; empty allows any origin). The server answers `204`, `400` for a bad payload,
`401` for a bad key, `413` over 64 KB, and `429` when a client sends too much;
SDKs drop the batch on 4xx and retry once later on 5xx.

```json
{
  "app": "web | android | ios",
  "app_version": "2.4.1",
  "version": "a1b2c3d4e5f6",
  "session_id": "random per app launch or browser tab",
  "user_id": "optional",
  "device": "Pixel 8 | iPhone15,2 | Chrome 141 on macOS",
  "os": "Android 16 | iOS 26.1 | macOS",
  "events": [
    {
      "ts": "2026-10-17T09:30:12.345Z",
      "kind": "page_load | web_vital | screen | api | error | custom",
      "name": "LCP | /checkout | CheckoutActivity | GET /api/trips | TypeError",
      "url": "https://app.example.com/checkout",
      "method": "GET",
      "status": 200,
      "duration_ms": 412.5,
      "value": 2350,
      "message": "error message",
      "stack": "stack trace",
      "attrs": { "any": "flat string or number values" }
    }
  ]
}
```

Bodies may be gzip-compressed (`Content-Encoding: gzip`); the 64 KB limit applies
after decompression.

Ids in `api` names: replace a path segment with `:id` when it is all digits, a
UUID, 16 or more hex characters, or 20 or more characters containing a digit
(e.g. `/api/trips/8412/photos/3f2a9c...` becomes `/api/trips/:id/photos/:id`).

At most 100 events per request. Kinds:

| Kind | name | Fields |
|---|---|---|
| `page_load` | path, e.g. `/checkout` | `duration_ms` (navigation start to load), `attrs`: `ttfb`, `fcp`, `dom_interactive` |
| `web_vital` | `LCP`, `INP`, `CLS`, `FCP` or `TTFB` | `value` (ms, CLS unitless), `url`, `attrs.rating`: `good`/`needs-improvement`/`poor` |
| `screen` | screen or activity name | `duration_ms`: time to first draw (mobile) |
| `api` | `METHOD /path` with ids replaced by `:id` | `url` (no query string), `method`, `status` (0 on network failure), `duration_ms`, `attrs.request_id`: the response's `X-Request-ID` when it has one, which links the call to the server's request and logs |
| `error` | error type | `message`, `stack`, `url` |
| `custom` | any | `value`, `duration_ms`, `attrs` |
| `log` | the level: `debug`, `info`, `warn` or `error` | `message` (at most 8 KB), `url`, `attrs`; stored in `app_logs` with the session and user, not in `client_events` |

The server stores one `client_events` row per event and computes `fingerprint`
for errors.

### Session replay chunks

`POST /api/ingest/replay?sid=&seq=&start=&end=&enc=&app=&reason=&url=&user=`,
the same key and origin rules. The body is a JSON array of recorder events
(`[time_ms, type, data]`, as `sdks/browser/src/replay/record.ts` writes them),
gzipped when `enc=gzip`, at most 512 KB as sent and 16 MB unzipped. `seq`
counts up per session; `start` and `end` are epoch milliseconds; `reason` is
`sample` or `error`. Answers: `204`, `400`, `401`, `403` (replays off in
Settings → Server → Ingest), `413`, `429`, `507` (the storage cap is reached).

## Rate limits (`ratelimit.*`, `rate_limit_events`)

Rules made in the dashboard (Security → Rate limits) that every server SDK
enforces in its request middleware, before the application's handler runs:
a request over a limit gets `429` with `Retry-After`, a blocked one `403`.
The Go package `sdks/go/ratelimit` is the reference (the server validates
rules with it too), and `sdks/go/ratelimit/testdata/cases.json` holds the
cases every SDK's tests run (below). `VISIONARY_RATE_LIMIT=false` turns
enforcement and polling off.

**Counters live in each process.** A limit of 100 a minute on a service
running 4 instances (or 4 worker processes) lets through up to 400 a minute
in all, split however the load balancer spreads the traffic. Set limits per
instance; there is no shared counter store.

### Rules (`visionary_settings`)

The server keeps two rows:

| `name` | `value` |
|---|---|
| `ratelimit.version` | an opaque text the server changes on every save |
| `ratelimit.config` | the JSON document below |

The SDK reads `SELECT value FROM visionary_settings WHERE name = 'ratelimit.version'`
at start and then every 15 seconds, off the request path. Only when the
value differs from the last one read does it read
`SELECT value FROM visionary_settings WHERE name = 'ratelimit.config'` and
parse it, so unchanged rules cost one small read. No row (or no table)
means no rules: enforcement stops. A failed read keeps the rules in force. A
document that is not valid JSON keeps the rules in force and is logged once
per version.

```json
{
  "enabled": true,
  "ip_header": "CF-Connecting-IP",
  "country_headers": ["CF-IPCountry"],
  "rules": [
    {
      "id": "k3x9a1", "name": "Export API", "enabled": true,
      "mode": "enforce", "action": "limit",
      "services": [], "methods": ["POST"], "paths": ["/api/export*"],
      "ips": [], "countries": [], "match": {},
      "key": "ip", "limit": 10, "window_s": 60, "algorithm": "sliding", "burst": 0,
      "limit_by": "", "limits": {},
      "status": 0, "body": "", "content_type": ""
    }
  ]
}
```

Top level: `enabled` (missing means `true`; `false` turns every rule off),
`ip_header` and `country_headers` (see Client IP and country), `rules` in
priority order (first is evaluated first). Unknown fields are ignored. An
SDK skips a rule it cannot use (missing or malformed `id`, unknown `action`, `mode`,
`algorithm` or property, `window_s` outside 1 to 86400 on a limit rule)
and keeps the others; the server refuses to save one. Zero values (`0`,
`""`, `[]`, `{}`, `null`) mean the same as a missing field.

| Field | Meaning | Missing means |
|---|---|---|
| `id` | stable id the server gives a rule, `[A-Za-z0-9_-]{1,32}` | rule skipped |
| `name` | label for the dashboard and `rate_limit_events.rule_name` | `id` |
| `enabled` | `false` skips the rule | `true` |
| `mode` | `enforce` answers for the rule; `monitor` only records what it would have done (dry run) | `enforce` |
| `action` | `limit` counts requests per key; `block` answers every matching request; `allow` exempts matching requests from every later rule | rule skipped |
| `services` | service names (`VISIONARY_SERVICE`) the rule applies to; a service with no name matches only an empty list | every service |
| `methods` | methods, compared upper-cased | any method |
| `paths` | globs over the raw path (no query string): `*` matches any run of characters, `/` included; everything else is literal and case-sensitive; the whole path must match (`/api/export*` matches `/api/export` and `/api/export/7`) | any path |
| `ips` | IPs and CIDRs, IPv4 and IPv6 (`203.0.113.9`, `10.0.0.0/8`, `2001:db8::/32`); the client IP must be in one. An IPv4-mapped IPv6 address (`::ffff:1.2.3.4`) is compared as IPv4. Entries that do not parse are ignored | any IP |
| `countries` | ISO 3166 alpha-2 codes, compared upper-cased; the request's country must be one of them. A request whose country is unknown matches no list | any country |
| `match` | object of property → list of values: the property's value must equal one of them (case-sensitive); an empty list means the property is present and not empty. Every entry must hold | always |
| `key` | `limit` only: the property whose value names the counter (one counter per value). A request whose key value is empty is not counted by the rule | `ip` |
| `limit` | `limit` only: requests per window (0 answers every matching request) | `0` |
| `window_s` | `limit` only: window in seconds, 1 to 86400 | rule skipped |
| `algorithm` | `sliding`, `fixed` or `token_bucket` | `sliding` |
| `burst` | `token_bucket` only: the bucket's size | `limit` |
| `limit_by` | dynamic limits: a property whose value picks the limit from `limits` | none |
| `limits` | object of value → limit; a value not listed uses `limit`; a negative limit means no limit for that value | none |
| `status` | the answer's status, 400 to 599 | 429 for `limit`, 403 for `block` |
| `body` | the answer's body; `{retry_after}` in it becomes the seconds (`0` for block) | the default body below |
| `content_type` | the answer's `Content-Type` | `application/json` for the default body; for a custom body `application/json` when it starts with `{` or `[` (after spaces), else `text/plain; charset=utf-8` |

**Properties** (in `key`, `limit_by` and the names in `match`):

| Property | Value |
|---|---|
| `ip` | the client IP (below) |
| `country` | the request's country (below), `""` when unknown |
| `method`, `path` | as received (method upper-cased), path without the query string |
| `header:<Name>` | the request header's first value, name case-insensitive |
| `query:<name>` | the first value of the URL-decoded query parameter |
| `global` | `*` for every request: one counter for the whole rule |
| `user` | the request's user id (`set_user`) |
| `role` | the request's user role |
| `attr:<name>` | an attribute the application passes to the user check (below) |

Anything else (an unknown name, `header:` with no name) makes the rule
unusable.

### When rules are checked

`user`, `role` and `attr:*` are only known once the application's auth code
has run, which is usually inside the SDK's middleware. So rules are checked
in two phases:

1. **Request phase**, in the middleware before the handler: every rule
   whose `key`, `limit_by` and `match` use none of `user`, `role`, `attr:*`.
2. **User phase**, when the application calls the SDK's check after
   `set_user` (in its auth middleware or handler): the remaining rules. Rules
   in this phase never run for an application that does not call the check.

| SDK | User check |
|---|---|
| Go | `visionary.RateLimited(w, r, attrs) bool` answers and returns `true` when limited; `visionary.RateLimitUsers(next)` wraps a handler with it |
| Node | `visionary.rateLimited(req, res, attrs?) => boolean`, the same |
| Python | `visionary.check_rate_limit(attrs=None)` raises `visionary.RateLimited` (with `status`, `headers`, `body`), which the Django, Flask and ASGI integrations turn into the answer |
| Ruby | `Visionary.check_rate_limit!(attrs = {})` raises `Visionary::RateLimited` (with `status`, `headers`, `body`), which the Rack middleware (and, in Rails, a `rescue_from` the Railtie adds) turns into the answer |
| Java | `Visionary.checkRateLimit(request, response, attrs)` answers and returns `true` when limited |
| .NET | `await Visionary.RateLimitedAsync(httpContext, attrs)` answers and returns `true` when limited |

The user check runs once per request (later calls repeat the first
outcome), and does nothing when the request phase already answered or
matched an `allow` rule. `attrs` is a map of text to text, e.g.
`{"plan": "pro"}`; null or missing is empty. Outside a request handled by
the middleware it does nothing.

### Evaluation

In each phase, go through that phase's rules in order, skipping disabled
ones, ones whose `services` exclude this service, and ones whose `methods`,
`paths`, `ips`, `countries` or `match` do not hold:

- `allow`, mode `enforce`: stop; the request passes and the user phase is
  skipped. In `monitor` mode an allow rule does nothing.
- `block`: record `blocked` and answer (mode `enforce`), or record
  `would_block` and go on (`monitor`).
- `limit`: take the key value (skip the rule when empty) and the limit
  (`limits[value of limit_by]` when present, else `limit`; skip the rule when
  negative), then take one hit on the counter `(rule id, key value)`. Over
  the limit: record `limited` and answer (`enforce`) or record
  `would_limit` and go on (`monitor`). A request that passes a limit rule
  still goes on to later rules, and stays counted even when a later rule
  answers it.

`ratelimit.config.enabled = false`, no rules, or anything going wrong while
checking (a bug, a bad value) lets the request through: rate limiting fails
open and never fails a request on its own.

**Counters** (`t` is the wall clock in seconds with fractions, `W` the
window, `L` the limit):

- A limit of 0 answers every matching request with `Retry-After: W`,
  whatever the algorithm, and keeps no counter.
- `fixed` and `sliding` keep `(win, curr, prev)` per counter. On a hit,
  `w = floor(t / W)`; when the counter is new, `prev = curr = 0`; when
  `w = win + 1`, `prev = curr` and `curr = 0`; when `w > win + 1`,
  `prev = curr = 0`; then `win = w`.
  - `fixed`: over when `curr >= L`; otherwise `curr += 1`.
  - `sliding`: `e = t - w * W`; over when `prev * (W - e) / W + curr + 1 > L`;
    otherwise `curr += 1`.
  - `Retry-After` is `max(1, ceil((w + 1) * W - t))`.
- `token_bucket` keeps `(tokens, last)`; capacity `C = burst > 0 ? burst : L`,
  refill rate `R = L / W` per second. A new counter starts with `tokens = C,
  last = t`. On a hit, when `t > last`: `tokens = min(C, tokens + (t - last) * R)`
  and `last = t`. Over when `tokens < 1`, with `Retry-After`
  `max(1, ceil((1 - tokens) / R))`; otherwise `tokens -= 1`.
- Requests that are over are not counted (the counter only moves when the
  request passes the rule). Monitor-mode rules count the same way, so a
  would-be block shows exactly what enforcing would do.

Keep at most 10000 counters per rule. When a new key would go past that,
first drop the rule's idle counters (`fixed`/`sliding` with `win < w - 1`;
`token_bucket` whose bucket would be full again), and if it is still full,
drop all of that rule's counters. Also drop idle counters at every poll.
When new rules are read, a rule keeps its counters (matched by `id`) unless
its `key`, `window_s`, `algorithm` or `burst` changed; counters of removed
rules are dropped.

### Client IP and country

- **IP**: when `ip_header` is set and the request has it, its first
  comma-separated value, trimmed; otherwise the IP the SDK logs (first
  `X-Forwarded-For` hop, else the peer). `X-Forwarded-For` is whatever the
  client sent unless a proxy in front overwrites it, so behind a CDN or load
  balancer name its header (`CF-Connecting-IP`, `True-Client-IP`,
  `X-Real-IP`, ...) in `ip_header`, or IP rules can be dodged.
- **Country**: the first non-empty header among `country_headers`
  (empty or missing: `CF-IPCountry`, `CloudFront-Viewer-Country`,
  `X-Vercel-IP-Country`, `Fastly-Geo-Country`, `X-AppEngine-Country`,
  `X-Country-Code`), trimmed and upper-cased. CDNs and edge platforms set
  these from their own IP data, so SDKs carry no GeoIP database. Without
  such a header the country is unknown and country rules match nothing; a
  proxy you run can add `X-Country-Code` from its own GeoIP module.

### The answer

Status per the rule; headers `Content-Type` and, for `limit`,
`Retry-After: <seconds>`. Default bodies (exact):

- limit: `{"error":{"code":"rate_limited","key":"<rule id>","message":"Too many requests"}}`
- block: `{"error":{"code":"blocked","key":"<rule id>","message":"Forbidden"}}`

The request is still logged like any other (an `api_logs` row with the
status, and `error_code` `rate_limited` or `blocked` from the default body);
the handler never runs.

### Recording (`rate_limit_events`)

Every `limited`, `blocked`, `would_limit` and `would_block` outcome is
counted in memory, aggregated by `(rule id, outcome, key value, ip)`, and
written every 15 seconds (at the poll) and at shutdown. At most 1000
aggregates are held between writes; outcomes for a new aggregate past that
add to one per `(rule id, outcome)` with key value `(other)` and no IP.
The server creates the table; when it is missing the rows are dropped
(logged once). Insert, columns in this order, as one batch (see Writing
rows):

```sql
INSERT INTO rate_limit_events (
	created_at, service, environment, instance, rule_id, rule_name, outcome, key_value, ip,
	country, method, path, user_id, hits
) VALUES (14 placeholders)
```

`created_at` is the aggregate's first outcome; `key_value` the counter's
key value clipped to 200 characters, NULL for `block`; for a key on a header
whose name is redacted (the request redaction header list) it is
`sha256:` plus the first 12 hex digits of the value's SHA-256, never the
value. `country`, `method`, `path` (clipped to 300) and `user_id` are the
first request's (NULL when empty); `hits` the count.

### Shared test cases

`sdks/go/ratelimit/testdata/cases.json` is a list of cases, each with a
`name`, a `config` (the JSON above), a `service` (optional) and `steps`, run
in order against one fresh limiter. Each step is one request:
`{"t", "method", "path", "remote_ip", "headers", "query", "user", "attrs"}`
(`user` is `{"id", "role"}`; the user phase sees `user` and `attrs`), run
through the request phase and then the user phase, and `expect`s
`{"status", "rule", "retry_after", "body", "content_type"}` (`status` 0
when it passes; fields left out are not checked) and the `records` made, as
`"<rule id>:<outcome>"` in order. Every SDK's test suite runs all of them
with a fixed clock.

## Environment

| Variable | Default |
|---|---|
| `VISIONARY_DATABASE_URL` | see Databases; may be omitted when the app passes its own connection, or when `D1_*` is set |
| `D1_ACCOUNT_ID`, `D1_DATABASE_ID`, `D1_API_TOKEN`, `D1_API_BASE` | for D1 only |
| `VISIONARY_INSTANCE` | hostname; in a container named by its ID, the service, else `<sdk>-app` (see Service and version) |
| `VISIONARY_LOG_REQUESTS` | `true` |
| `VISIONARY_LOG_PATH_PREFIX` | empty (log everything) |
| `VISIONARY_LOG_BODIES` | `true` |
| `VISIONARY_LOG_MAX_BODY_BYTES` | `8192` |
| `VISIONARY_LOG_RETENTION_DAYS` | `0` (off: the server applies Settings → Retention) |
| `VISIONARY_LOG_REDACT_HEADERS`, `_REDACT_FIELDS`, `_REDACT_REQUEST_FIELDS` | empty (comma lists) |
| `VISIONARY_LOG_ERROR_CODE_FIELD`, `_ERROR_KEY_FIELD` | `error.code`, `error.key` |
| `VISIONARY_SYSTEM_METRICS` | `true` (`false` never samples; Settings → Server can also turn it off for every service) |
| `VISIONARY_SYSTEM_INTERVAL` | `15s` (plain number = seconds; also `500ms`, `1m`) |
| `VISIONARY_SYSTEM_RETENTION_DAYS` | `0` (off: the server applies Settings → Retention) |
| `VISIONARY_SERVICE` | empty (NULL) |
| `VISIONARY_ENVIRONMENT` | none, required: `production`, `stage`, ... (see The environment); without it collection is off |
| `VISIONARY_RELEASE` | from the platform's commit variable (see Telemetry), else NULL |
| `VISIONARY_SPANS` | `true` |
| `VISIONARY_SPAN_THRESHOLD_MS` | `100` |
| `VISIONARY_SPAN_MAX` | `100` |
| `VISIONARY_ERRORS` | `true` |
| `VISIONARY_EXPLAIN` | `true` (only with an explainer given in code) |
| `VISIONARY_PROFILE` | follow the dashboard; `false` never profiles |
| `VISIONARY_LOGS` | `true` (capture where the app routes its logs; see Application logs) |
| `VISIONARY_LOG_LEVEL` | `info` (until Settings → Logs is read) |
| `VISIONARY_METRICS` | `true` (custom metrics; see Custom metrics) |
| `VISIONARY_METRICS_INTERVAL` | `15s` (plain number = seconds) |
| `VISIONARY_METRICS_MAX_SERIES` | `1000` (label sets per metric name) |
| `VISIONARY_RATE_LIMIT` | `true` (enforce Security → Rate limits; see Rate limits) |
| `VISIONARY_PACKAGES` | `true` (report installed packages; see Packages) |

Booleans accept `true/false/1/0/yes/no`. No database configured means
"collection off": log one warning and make every API a no-op, never crash the
host application. A database that is down must not affect requests either:
writes fail on the background worker and are logged.
