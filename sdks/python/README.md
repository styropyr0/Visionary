# visionary-sdk (Python)

The Python SDK for [Visionary](../../Readme.md). Add one middleware and every
request your Django, Flask or FastAPI service handles shows up in the
dashboard, with its route, status, time, user, errors, database queries and
outbound calls, plus CPU, memory and GC samples of the process.

The SDK writes straight into a database (PostgreSQL, MySQL, SQLite or
Cloudflare D1) that the Visionary server reads, or
[pushes over HTTP](#pushing-over-http) to the server itself. All slow work runs on
background threads, so requests are never blocked or slowed.

## Quick start

About 10 minutes. You need a running Visionary server (see
[Get started](../../Readme.md#get-started)) and its database URL.

**1. Install.** Python 3.9 or later. Pick the extra for your database:

```sh
pip install "visionary-sdk[postgres]"   # PostgreSQL (psycopg 3)
pip install "visionary-sdk[mysql]"      # MySQL (PyMySQL)
pip install visionary-sdk               # SQLite, Cloudflare D1 or a visionary:// URL: no extra needed
```

Add `system` (psutil) for full host metrics on macOS and Windows, or `all`
for everything: `pip install "visionary-sdk[postgres,system]"`.

**2. Point it at the database.** Use the same database as the Visionary
server:

```sh
VISIONARY_DATABASE_URL=postgres://user:pass@host:5432/visionary
VISIONARY_ENVIRONMENT=production  # required: production, stage, ...
VISIONARY_SERVICE=my-api          # any name; tells services apart
```

If the service cannot reach the database, or should not, use a
`visionary://` URL instead (see [Pushing over HTTP](#pushing-over-http)).

`VISIONARY_ENVIRONMENT` is required (a `visionary://` URL already carries
it). Without it the SDK logs one warning and
collects nothing; your app runs as usual.

**3. Add the middleware.** Django shown; Flask and FastAPI are below.

```python
# settings.py
MIDDLEWARE = [
    "visionary.integrations.django.VisionaryMiddleware",  # first, so it sees the final response
    # ...
]
```

The middleware calls `visionary.init()` the first time it loads. Nothing
else is needed.

**4. Shutdown.** `init()` registers an `atexit` handler that flushes queued
rows (waiting at most 10 s), so a normal exit or SIGTERM handled by your
server loses nothing. Forking servers (`gunicorn --preload`) are handled:
the background threads restart in each worker.

**5. Check it works.** The SDK logs to the `visionary` logger. With INFO
logging on (`logging.basicConfig(level=logging.INFO)`), it prints at start:

```text
visionary: logging requests (path_prefix='', bodies=True, retention_days=0)
visionary: recording system metrics every 15.0s
```

Send a request. It shows up on **API overview** and **Requests** within
a few seconds, and the process shows up on **System**. If the log says
`visionary: no database configured (set VISIONARY_DATABASE_URL or D1_*);
collection is off`, step 2 did not reach the process.

Optional next steps, each a line or two: [the signed-in user](#the-signed-in-user),
[outbound HTTP](#outbound-http), [database queries](#database-queries)
outside Django, [Redis and other calls](#redis-queues-and-your-own-code).

## Frameworks

Every integration names the request by its route pattern, so `/users/42` and
`/users/43` count as one route. Exceptions the framework turns into a 500 are
recorded as errors; 4xx exceptions (`Http404`, `HTTPException`, `abort(404)`)
are not.

### Django

Shown in the quick start. Works under WSGI and ASGI, with sync and async
views.

- Route: `request.resolver_match.route` with a leading `/`
  (`/users/<int:id>/`).
- User: when you don't call `set_user`, an authenticated `request.user` is
  used (`pk` as the id, `get_username()` as the handle).
- Database queries: recorded automatically for every database alias (the
  middleware adds a wrapper to `execute_wrappers`).
- Pool stats: with Django 5.1+ PostgreSQL pooling (`"OPTIONS": {"pool": ...}`)
  the `db_*` columns on **System** are filled automatically.

### Flask

```python
from flask import Flask
from visionary.integrations.flask import Visionary

app = Flask(__name__)
Visionary(app)            # or: ext = Visionary(); ext.init_app(app)
```

The route is `request.url_rule.rule` (`/users/<int:user_id>`). `send_file`
keeps its sendfile path; only its `Content-Length` is recorded.

### FastAPI, Starlette and any ASGI app

```python
from fastapi import FastAPI
from visionary.integrations.asgi import VisionaryASGIMiddleware

app = FastAPI()
app.add_middleware(VisionaryASGIMiddleware)
# any other ASGI app: app = VisionaryASGIMiddleware(app)
```

The route is the matched route's path (`/users/{user_id}`). Streaming
responses keep streaming; only the first `VISIONARY_LOG_MAX_BODY_BYTES` of a
body are copied. Spans from sync endpoints (run in a thread pool) and asyncio
tasks land on the right request.

### Other frameworks and scripts

There is no generic WSGI middleware. For a worker, script or another
framework, start the agent yourself; spans, errors and system metrics are
still recorded:

```python
import visionary

agent = visionary.init()   # reads the environment, starts, flushes at exit
```

`init()` never raises. With no database or no environment configured it logs
one warning and returns an agent that does nothing, and the integrations pass
requests straight through.

For explicit control (tests, several agents, config in code):

```python
cfg = visionary.from_env()          # or visionary.Config(...)
cfg.path_prefix = "/api"
agent = visionary.Agent(cfg).start()
app.add_middleware(VisionaryASGIMiddleware, agent=agent)   # Flask: Visionary(app, agent=agent)
...
agent.close(timeout=10)             # drains the queue and flushes samples
```

`Agent` is also a context manager (`with visionary.Agent(cfg) as agent:`).

## The signed-in user

Call `set_user` from auth middleware or a view once the user is known. Only
`id` is required:

```python
visionary.set_user(user.id, handle=user.email, role="admin")
```

It is contextvar-based, so it works from sync views, thread pools and
asyncio tasks. Outside a request handled by an integration, it does nothing.
`visionary.set_route("/custom/{pattern}")` sets the route the same way, for
routers the integration cannot see.

## Login attempts

In the login view, record the account the request tried, whether or not it
exists or the password was right. The security detectors use it to spot one
IP trying many accounts, many IPs trying one account, and a signed-in user
trying someone else's:

```python
@app.post("/login")
async def login(form: LoginForm):
    visionary.login_attempt(form.email)
    user = await authenticate(form.email, form.password)
    if user is None:
        raise HTTPException(401, "invalid credentials")
    return {"token": issue_token(user)}
```

The value is trimmed and clipped to 255 characters; outside a request handled
by an integration it does nothing.

To fill in handles and roles for ids logged without them:

```python
def lookup_user(user_id):
    u = USER_CACHE.get(user_id)          # runs on the writer thread; keep it cheap
    return (u.email, u.role) if u else None

cfg = visionary.from_env()
cfg.lookup_user = lookup_user
visionary.init(cfg)
```

## Rate limits

Rules made in the dashboard (**Security → Rate limits**) are enforced by the
integration before your view runs: a request over a limit gets `429` with
`Retry-After`, a blocked one `403`, and the view never runs. The request is
still logged like any other, and what was limited is written to
`rate_limit_events`. The SDK reads the rules at start and every 15 seconds,
so a change takes effect without a redeploy. If anything goes wrong while
checking, the request goes through.

Rules keyed on the user, the role or an attribute you pass (such as the plan)
are only checked when you call `check_rate_limit` after `set_user`. It raises
`visionary.RateLimited`, which the integration turns into the answer:

```python
visionary.set_user(user.id, role=user.role)
visionary.check_rate_limit({"plan": user.plan})   # raises RateLimited when limited
```

- **Django**: call it in a view, or in a middleware listed after
  `VisionaryMiddleware`. A view's `RateLimited` is answered by the
  middleware's `process_exception`; one raised in a middleware reaches Django
  as a 500 (which Django logs) and is replaced with the answer.
- **Flask**: call it in a `before_request` hook or a view; `Visionary(app)`
  registers the error handler.
- **FastAPI, Starlette, ASGI**: call it in a dependency or an endpoint; the
  middleware catches it and answers, unless the app had already started its
  response.

Only the first call per request counts (later calls repeat its outcome), and
outside a request handled by an integration it does nothing. To answer
yourself, catch it: `e.status`, `e.headers` (a dict) and `e.body` (bytes).

Counters live in each process. A limit of 100 a minute lets through up to
100 a minute per process: gunicorn or uwsgi workers each count separately, as
do instances behind a load balancer, so 4 workers on 2 instances allow up to
800. Set limits per process.

`VISIONARY_RATE_LIMIT=false` turns enforcement and polling off.

## Outbound HTTP

Off until you turn it on. Call this once at startup (or set
`VISIONARY_INSTRUMENT_HTTP=true`):

```python
visionary.instrument_http()   # patches requests, httpx (sync and async) and urllib3
```

That also covers boto3 and other SDKs built on `urllib3`, `requests` or
`httpx`. Each call is a span named `METHOD host`; the detail is the URL
without credentials, query or fragment. It fails on a transport error or a
5xx answer. A call through `requests` makes one span, not a second one for
urllib3.

## Distributed tracing

Every request continues the W3C trace in its `traceparent` header, or starts
one, and gets its own span id (stored on `api_logs` with the caller's span as
its parent). Spans record their own id and parent: the request, or the
`span`/`background` block they run inside. With `instrument_http()` on, each
outbound call sends `traceparent` naming its span (and passes `tracestate`
on), so a service using any Visionary or OpenTelemetry SDK joins the same
trace; a `traceparent` you set yourself is left alone. Log lines carry the
current span's trace and span id. **Traces** shows the whole tree across
services.

## Database queries

Django's ORM is automatic. For anything else, add one line where the engine
or connection is created:

**SQLAlchemy** (sync or async engine)

```python
engine = visionary.instrument_sqlalchemy(create_engine(DSN))
```

**psycopg 3 (sync or async), psycopg2, PyMySQL, sqlite3**

```python
conn = visionary.instrument_connection(psycopg.connect(DSN))   # or instrument_cursor(cur)
```

Both take an optional `target` to rename the database.

What is recorded: each statement as a span named after the first keyword and
main table (`SELECT users`, `INSERT bookings`, `BEGIN`), with the target
`system/database` (`postgresql/app`, `sqlite/app.db`). The statement is
sanitized: literals become `?`, `IN (?, ?, ...)` becomes `IN (?)`, whitespace
is collapsed. Parameter values are never stored. Until a database is
instrumented, a request's database totals stay empty ("cannot see"), not
zero.

## Redis, queues and your own code

There is no Redis or queue hook. Wrap the call in a span (also `async with`):

```python
with visionary.span("cache", "GET session"):
    session = redis.get(key)

with visionary.span("queue", "publish order.created", target="rabbitmq") as s:
    channel.basic_publish(...)
    s.set_row_count(1)       # optional; s.set_error(...) marks it failed
```

Kinds are `db`, `http`, `cache`, `queue`, `custom`, `graphql` and
`background`; anything else becomes `custom`. An exception marks the span
failed and propagates unchanged. Time no span covers shows as **Untracked**
in the request's breakdown; see
[What the middleware sees](../../Readme.md#what-the-middleware-sees-and-what-needs-code).

## Work after the response

Work a handler starts and does not wait for (an email, an image resize)
stays linked to its request. Start it with one of two helpers:

```python
# a new thread (not a daemon, so the process waits for it at exit)
visionary.background("send welcome email", send_welcome, user.id)

# work you schedule yourself: an executor, asyncio.create_task, ...
ctx = contextvars.copy_context()
def resize():
    with visionary.background_span("resize avatar"):   # also `async with`
        make_thumbnails(path)
executor.submit(ctx.run, resize)
```

Each records one `background` span covering the whole job, marked `error`
if the job raises (the exception still propagates). Its database and HTTP
calls are their own spans as usual. In the request's breakdown they appear
after the end of the request and are left out of its totals and untracked
time. Outside a request the helpers still record the span when it takes at
least `VISIONARY_SPAN_THRESHOLD_MS`.

## Errors

The integrations record every exception the framework turns into a 500
(`handled = 0`) and leave the exception and the response unchanged. To
record one you handled:

```python
try:
    charge(card)
except PaymentError:
    visionary.capture_exception()      # or capture_exception(exc)
```

Inside a request the row carries its request id, method, route, path and
user. Errors are grouped into issues on **Errors** by a fingerprint: the
first 16 hex characters of `sha1(type + "\n" + frames)`, over the 5 innermost
frames of your own code (not the standard library, `site-packages` or this
SDK), each `function@path` relative to its `sys.path` entry. If no frame is
yours, the 5 innermost frames are used; with no frames, the message with
digit runs replaced by `0`. At most 20 rows per fingerprint per minute are
kept.

## Logs

What your service logs through `logging` can show up on **Logs**, each line
linked to the request it was logged in (request id, the current span's
trace and span id, user). Turn it on once logging is configured:

```python
import logging
import visionary

logging.basicConfig(level=logging.INFO)   # or dictConfig / Django's LOGGING: first
visionary.capture_logging()
```

This adds a `visionary.LogHandler` to the root logger. What your app prints
does not change: to let debug lines reach Visionary it lowers the root
logger to DEBUG, and gives the handlers that exist at that moment a filter
so they keep printing exactly what they printed before. Call it after
`basicConfig`/`dictConfig`, which replace or skip the root logger's handlers;
handlers added later need a level of their own. You can also attach
`visionary.LogHandler()` to any logger yourself.

By default info and above are kept. Debug lines are held in the request and
kept only when it fails (5xx, an exception, `capture_exception`) or is slow
(1 s or more), so a failure comes with the lines that led to it. Extra fields
(`log.info("paid", extra={"order": {"id": 7}})`) are stored as attributes
(`order.id`), exception tracebacks are added to the message, and passwords,
tokens, keys and the redacted field names are scrubbed before writing.

**Settings → Logs** controls the rest live, read every 30 seconds: the level,
the buffer, the slow threshold, a per-minute cap (6000 lines by default),
lower or higher levels for a route or a user until a time, and drop rules.
`VISIONARY_LOG_LEVEL` is the level until those are read; `VISIONARY_LOGS=false`
turns capture off. Lines go through a queue of their own (10 000), so a flood
of them never delays request rows. For trace-level overrides capture below
DEBUG: `visionary.capture_logging(level=5)`.

## Query plans

Not supported in the Python SDK yet. **Explain** on **Queries** is answered
only by a service that registered an explainer for that database (the Go and
Node SDKs can). For a database only Python services use, the request stays
pending.

## CPU profiles

Off until someone turns them on in the dashboard (**Settings → Profiling**).
No redeploy either way: the SDK reads the switch at start and every 30
seconds, and logs `visionary: CPU profiling on (10000 ms every 300 s)` or
`visionary: CPU profiling off`. The dashboard can limit profiling to some
services (matched against `VISIONARY_SERVICE`) and set how often a profile is
taken (default every 300 s) and how long it samples (default 10 s).
**Profile now** on **CPU profiles** takes one within about 30 seconds, even
while profiling is off.

`VISIONARY_PROFILE=false` makes a service ignore the dashboard and never
profile.

How it works: a daemon thread reads every thread's Python stack about every
10 ms while a profile runs. It costs a few percent of one CPU while sampling
and nothing in between, and is skipped when no request arrived since the
last profile. Only threads using the CPU are counted. On Linux that uses
per-thread CPU clocks. On Windows and macOS it is a heuristic: a thread whose
innermost frame is in a known blocking call (`time.sleep`, lock waits,
`queue.get`, `select`, socket `accept`/`recv`, asyncio's idle `select`) is
left out. Time inside C extensions shows on the Python frame that called them.

The SDK never creates the `profiles` or `visionary_settings` tables (the
Visionary server does). Until they exist profiling stays off and the log says
`CPU profiling settings unavailable`.

## System metrics

On by default, every 15 seconds: host CPU, load, memory, disk and network;
process CPU, RSS, threads and open files; Python threads (in the `goroutines`
column), GC collections and pause time, the `tracemalloc` heap when tracing
is on; HTTP throughput seen by the integrations; and node-exporter style
columns (CPU breakdown, swap, disk I/O, TCP, processes, context switches).

Turning off **Settings → Server → Ingest → SDK system metrics** stops sampling
in every service within 30 seconds; `VISIONARY_SYSTEM_METRICS=false` turns it
off for one.

On Linux everything is read from `/proc`, with or without psutil. On macOS
and Windows install the `system` extra, or most host and process columns
stay empty. iowait, steal, disk busy, TCP and process counts are Linux only.

Also Linux only: pressure stall information (`psi_*`, from the container's
own cgroup when it runs in one), page fault, swap and reclaim rates from
`/proc/vmstat`, dirty, slab and committed memory from `/proc/meminfo`, and in
a container its CPU and memory limits and use, OOM kills, page faults and
`memory.high`/`memory.max` hits (`container_*`).

To fill the database pool columns, give it your pool's stats (counters are
cumulative; missing keys are stored empty):

```python
def db_stats():
    s = pool.get_stats()                     # e.g. psycopg_pool
    return {
        "total": s["pool_size"], "idle": s["pool_available"],
        "in_use": s["pool_size"] - s["pool_available"], "max": s["pool_max"],
        "acquires": s.get("requests_num", 0), "empty_acquires": s.get("requests_queued", 0),
        "acquire_wait_ms": s.get("requests_wait_ms", 0),
    }

cfg = visionary.from_env()
cfg.db_stats = db_stats
visionary.init(cfg)
```

## Custom metrics

Counters, gauges and histograms of your own, with labels as keyword
arguments (or a dict), show up on **Metrics**:

```python
visionary.counter("orders_placed", region="eu").add(1)    # or .inc()
visionary.gauge("queue_depth", queue="emails").set(len(q))  # or .add(-1)
visionary.histogram("checkout_ms").observe(took_ms)
visionary.describe_metric("upload_bytes", unit="bytes", buckets=[1e3, 1e6, 1e9])
```

Values add up in memory and one row per series is written to `metrics` every
15 seconds (`VISIONARY_METRICS_INTERVAL`): a counter's increase, a gauge's
current value, and a histogram's count, sum, min, max and bucket counts
(OpenTelemetry's default bounds unless `describe_metric` sets others). The
handles can be kept and reused, are thread-safe, and work before `init()`.
Each label set is one series; past 1000 per metric name
(`VISIONARY_METRICS_MAX_SERIES`) new ones are dropped with a warning, so keep
ids out of labels. The table is created when the first row is written.

## Service, environment and release

`VISIONARY_SERVICE` names the service, so several can share one database.

`VISIONARY_ENVIRONMENT` (or `Config.environment`) says where it runs:
`production`, `stage`, a preview name. It is on every row, so one Visionary
can hold several environments and show them apart. It is required and never
guessed from `DJANGO_SETTINGS_MODULE`, `FLASK_ENV` or the like. The value is
trimmed and lowercased, and must be 1 to 63 characters of `a-z`, `0-9`, `.`,
`_` and `-`, starting with a letter or digit. When it is missing or not valid
the SDK logs `no environment set ... collection is off` once and does nothing
else: no table is created, nothing is written, and the app is not affected.
Tables made by an older SDK gain the `environment` column at start; their
earlier rows keep it empty. Dashboard rules that name a service (log levels,
profiling, rate limits) apply to it in every environment.

The release is `VISIONARY_RELEASE`, else the first of
`RAILWAY_GIT_COMMIT_SHA`, `RENDER_GIT_COMMIT`, `VERCEL_GIT_COMMIT_SHA`,
`HEROKU_SLUG_COMMIT`, `SOURCE_VERSION`, `GIT_COMMIT`, `GITHUB_SHA`,
`K_REVISION`; commit hashes are cut to 12 characters. When it is known, a
`releases` row is written at start and the dashboards mark the deploy.

## Choosing the database

The app and the Visionary server must use the same database, unless the app
[pushes over HTTP](#pushing-over-http). The SDK takes
the first of these that is set:

1. **Your own connection factory**, when the app already has a driver:

   ```python
   cfg = visionary.from_env()
   cfg.connection_factory = lambda: psycopg.connect(DSN)   # returns a new DB-API connection
   cfg.dialect = "postgres"                               # "postgres", "mysql" or "sqlite"
   visionary.init(cfg)
   ```

   The SDK keeps those connections for itself (up to four for PostgreSQL
   and MySQL, one per worker thread for SQLite), reconnects through the
   factory after an error and closes them at shutdown. Each batch is one
   transaction; an autocommit connection makes batches non-atomic.

2. **`VISIONARY_DATABASE_URL`**.
3. **`D1_ACCOUNT_ID`, `D1_DATABASE_ID` and `D1_API_TOKEN`**.

| Database | `VISIONARY_DATABASE_URL` | Install |
|---|---|---|
| PostgreSQL | `postgres://user:pass@host:5432/db` (or `postgresql://`) | `visionary-sdk[postgres]` (psycopg 3) |
| MySQL 8 / MariaDB | `mysql://user:pass@host:3306/db` | `visionary-sdk[mysql]` (PyMySQL) |
| SQLite | `sqlite:///var/lib/app/visionary.db`, `sqlite:///C:/data/visionary.db` on Windows, `sqlite://relative.db` | nothing (stdlib `sqlite3`) |
| Cloudflare D1 | leave it unset, or `d1://`, and set `D1_ACCOUNT_ID`, `D1_DATABASE_ID`, `D1_API_TOKEN` | nothing |
| None: push to the Visionary server | `visionary://KEY@visionary.example.com?environment=production` | nothing |

The D1 token needs D1 edit access; `D1_API_BASE` overrides the API URL.
SQLite works only when the app and the server run on the same host; the SDK
opens it in WAL mode with a 5 s busy timeout, since both write to the file.

On SQL databases each batch (500 rows) goes out as one multi-row INSERT per
table, and PostgreSQL and MySQL write up to four batches at once, which keeps
up with several thousand requests a second. D1 takes 50 rows a call, one
INSERT each. `agent.writer_stats()` reports rows queued, written and dropped.

Tables are created at startup from the schema files in the package
(`visionary/schema/<dialect>/`), on the background threads, so a slow
database never delays boot. If the database is down, creation is retried
before each write. Older tables gain missing columns in place.

### Pushing over HTTP

With a `visionary://` URL the SDK sends its rows to the Visionary server over
HTTP, so the service needs no database access and no driver. Make the URL
under **Settings → API keys → Data push** and set it like any database URL:

```sh
VISIONARY_DATABASE_URL=visionary://vis_KEY@visionary.example.com?environment=production
VISIONARY_SERVICE=my-api
```

- The environment in the URL wins over `VISIONARY_ENVIRONMENT`.
- It uses HTTPS, except for `localhost` and other loopback addresses. Add
  `&tls=off` for a server without HTTPS on a private network, or `&tls=on` to
  force it.
- While the server is down or busy, a batch is retried for up to a minute,
  then dropped with an error log.
- The server creates the tables and deletes old rows, so
  `VISIONARY_LOG_RETENTION_DAYS` and `VISIONARY_SYSTEM_RETENTION_DAYS` have
  no effect.
- The URL contains the key: keep it secret, like a database password.

## Configuration

Every variable has a matching `visionary.Config` attribute. Set it on the
result of `visionary.from_env()` and pass that to `init()`.

| Variable | `Config` attribute | Default | What it does |
|---|---|---|---|
| `VISIONARY_DATABASE_URL` | `database_url` | | Where rows go; see above. |
| `D1_ACCOUNT_ID`, `D1_DATABASE_ID`, `D1_API_TOKEN`, `D1_API_BASE` | `d1_account_id`, `d1_database_id`, `d1_api_token`, `d1_api_base` | | Cloudflare D1. |
| | `connection_factory`, `dialect` | | Your own connection; see above. |
| `VISIONARY_SERVICE` | `service` | empty | Service name on every row. |
| `VISIONARY_ENVIRONMENT` | `environment` | none, required | Environment on every row: `production`, `stage`, ... Without a valid one collection is off. The one in a `visionary://` URL wins. |
| `VISIONARY_RELEASE` | `version` | platform commit | Release on every row and the deploy marker. |
| `VISIONARY_INSTANCE` | `instance` | hostname | Labels this process on **System**. When the hostname is a Docker container ID (new on each rebuild), the service name, else `python-app`. |
| `VISIONARY_LOG_REQUESTS` | `log_requests` | `true` | Request logging on or off. |
| `VISIONARY_LOG_PATH_PREFIX` | `path_prefix` | empty (all) | Only log paths starting with this, e.g. `/api`. |
| `VISIONARY_LOG_BODIES` | `capture_bodies` | `true` | Store request and response bodies (redacted). |
| `VISIONARY_LOG_MAX_BODY_BYTES` | `max_body_bytes` | `8192` | Body bytes kept per body. |
| `VISIONARY_LOG_REDACT_HEADERS` | `redact_headers` | | Comma list of headers added to the redacted defaults. |
| `VISIONARY_LOG_REDACT_FIELDS` | `redact_fields` | | JSON/form keys added to the redacted defaults. |
| `VISIONARY_LOG_REDACT_REQUEST_FIELDS` | `redact_request_fields` | | Keys redacted in request bodies only. |
| `VISIONARY_LOG_ERROR_CODE_FIELD` | `error_code_field` | `error.code` | Where error responses keep their code (dotted JSON path). |
| `VISIONARY_LOG_ERROR_KEY_FIELD` | `error_key_field` | `error.key` | The same, for the error key. |
| `VISIONARY_LOG_RETENTION_DAYS` | `log_retention_days` | `0` (off) | Only for a database no Visionary server reads: the SDK then deletes its own api_logs, spans, errors, profiles, app_logs and metrics older than this. |
| `VISIONARY_SYSTEM_METRICS` | `system_metrics` | `true` | System samples on or off. **Settings → Server → Ingest → SDK system metrics** turns them off for every service within 30 seconds. |
| `VISIONARY_SYSTEM_INTERVAL` | `system_interval` (seconds) | `15s` | Time between samples: `15`, `500ms`, `1m`. |
| `VISIONARY_SYSTEM_RETENTION_DAYS` | `system_retention_days` | `0` (off) | The same as the log retention, for system_metrics. |
| `VISIONARY_SPANS` | `spans` | `true` | Database and outbound call spans and totals. |
| `VISIONARY_SPAN_THRESHOLD_MS` | `span_threshold_ms` | `100` | Keep calls made outside a request at least this slow. |
| `VISIONARY_SPAN_MAX` | `span_max` | `100` | Spans kept per request; later calls still count in the totals. |
| `VISIONARY_ERRORS` | `errors` | `true` | Error capture on or off. |
| `VISIONARY_INSTRUMENT_HTTP` | `instrument_http` | `false` | Call `instrument_http()` at start. |
| `VISIONARY_PROFILE` | `profile` | `true` (follow the dashboard) | `false` never profiles. |
| `VISIONARY_LOGS` | `logs` | `true` | Capture of what the app logs (see [Logs](#logs)). |
| `VISIONARY_LOG_LEVEL` | `log_level` | `info` | Lowest level kept until **Settings → Logs** is read. |
| `VISIONARY_METRICS` | `metrics` | `true` | Custom metrics on or off (see [Custom metrics](#custom-metrics)). |
| `VISIONARY_METRICS_INTERVAL` | `metrics_interval` (seconds) | `15s` | Time between metrics rows: `15`, `1m`. |
| `VISIONARY_METRICS_MAX_SERIES` | `metrics_max_series` | `1000` | Label sets per metric name. |
| `VISIONARY_RATE_LIMIT` | `rate_limit` | `true` | Enforce **Security → Rate limits** (see [Rate limits](#rate-limits)). |
| `VISIONARY_PACKAGES` | `packages` | `true` | Report installed distributions to `app_packages`. |
| | `log_queue_size` | `10000` | Log line queue; when full, new lines are dropped and logged. |
| | `queue_size` | `5000` | Request queue entries; when full, new entries are dropped and logged. |
| | `batch_size` | `0` | Rows per write; 0 means 500 on SQL databases and when pushing (at most 2000) and 50 on D1. |
| | `flush_interval` | `3.0` | Seconds between writes. |
| | `db_stats` | | Pool stats for the `db_*` columns. |
| | `disk_path` | working directory | Filesystem reported in the disk columns. |
| | `lookup_user` | | `(id) -> (handle, role)`, see [the signed-in user](#the-signed-in-user). |

Booleans accept `true/false/1/0/yes/no`. Old rows are normally deleted by the
Visionary server, following **Settings → Data** in the dashboard.

## What is captured

Each request (`api_logs`): the request id (incoming `X-Request-ID` up to 128
characters, else a random one, echoed on the response), start time and
duration, method, path, route and query string, final status (500 when the
handler raised), client IP (first `X-Forwarded-For` hop) and user agent, the
user, request headers, bodies up to the cap with truncation flags and full
sizes, the error code and key from JSON error bodies, and the request's
database and HTTP call counts and time, and its trace id, span id and parent
span id.

Bodies are not captured for `multipart/*`, `image/*`, `video/*`, `audio/*`,
`application/octet-stream`, `application/zip` and `application/pdf`.

Redaction runs before anything is stored, case-insensitive:

- Headers `Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie`,
  `X-Api-Key`, `X-Auth-Token`, plus `VISIONARY_LOG_REDACT_HEADERS`.
- JSON and form keys `password`, `passwd`, `secret`, `client_secret`,
  `token`, `access_token`, `refresh_token`, `id_token`, `api_key`, `apikey`,
  `otp`, `pin`, `card_number`, `cvv`, `private_key`, plus
  `VISIONARY_LOG_REDACT_FIELDS`, also in bodies cut at the cap.

Writes: requests, spans, errors and the release row are batched (up to 50
every 3 s, one transaction per flush). A failed batch is retried up to 3
times (for up to a minute when [pushing](#pushing-over-http)), then dropped
with an error log. System samples are written 4 at a
time and kept (up to an hour) while the database is unreachable.

## API

| Call | What it does |
|---|---|
| `init(config=None)` | Builds, starts and returns the process-wide agent; flushes at exit. Never raises. |
| `get_agent()` | The agent from `init()`, if any. |
| `from_env()`, `Config(...)`, `Agent(config).start()`, `agent.close(timeout=10)` | Explicit setup. |
| `agent.writer_stats()` | `WriterStats(queued, written, dropped)`, summed over the request, log and metric writers, for load tests and health checks. |
| `VisionaryMiddleware` (Django), `Visionary` (Flask), `VisionaryASGIMiddleware` | Framework integrations, in `visionary.integrations.*`. |
| `set_user(id, handle=None, role=None)`, `set_route(pattern)`, `login_attempt(account)` | Annotate the current request. |
| `check_rate_limit(attrs=None)`, `RateLimited` | Check the rate limits on the user; raises `RateLimited` (`status`, `headers`, `body`) when limited. |
| `capture_exception(exc=None)` | Record a handled error. |
| `capture_logging(level=None)`, `LogHandler(level=NOTSET, agent=None)` | Send `logging` records to **Logs**. |
| `span(kind, name, target=None, detail=None)` | Custom span (`with` / `async with`). |
| `background(name, fn, *args, **kwargs)`, `background_span(name)` | Work after the response. |
| `instrument_http()` | Hook requests, httpx and urllib3; they send `traceparent`. |
| `counter(name, **labels)`, `gauge(...)`, `histogram(...)`, `describe_metric(name, unit=None, buckets=None)` | Custom metrics: `.add(n)`/`.inc()`, `.set(v)`/`.add(d)`, `.observe(v)`. |
| `instrument_sqlalchemy(engine)`, `instrument_connection(conn, target=None)`, `instrument_cursor(cur, target=None)` | Database hooks. |

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| Nothing shows up; the log says `no database configured ... collection is off` | `VISIONARY_DATABASE_URL` (or the D1 variables) is not set in the process. | Set it where the service runs (check the gunicorn/uvicorn environment, not only your shell). |
| Nothing shows up; the log says `no environment set ... collection is off` | `VISIONARY_ENVIRONMENT` is not set, or is not a valid name (`a-z`, `0-9`, `.`, `_`, `-`, at most 63 characters). | Set it where the service runs, for example `VISIONARY_ENVIRONMENT=production` or `stage`. |
| Nothing shows up; no `visionary:` lines at all | The middleware is not installed, or INFO logs are hidden. | Check the middleware is listed first. Turn on INFO for the `visionary` logger to see its start lines. |
| Nothing shows up, but the SDK logs fine | The app and the server use different databases. | Point both at the same database (same host, database name and, for D1, the same database id). |
| `PostgreSQL needs psycopg: pip install 'visionary-sdk[postgres]'` (or MySQL / PyMySQL) | The driver for the URL scheme is missing. | Install the extra. |
| `the visionary:// URL is not valid` | The URL was cut or changed. | Copy it again from **Settings → API keys**. |
| `visionary push: status 401` | The data push key expired or was revoked. | Make a new one under **Settings → API keys → Data push**. |
| `the server did not take every row` | The Visionary server is older than the SDK. | Update the server. |
| `create ... schema failed (will retry)` | The database user cannot create tables, or the database is down. | Grant `CREATE`, or check the connection. It retries before each write. |
| Requests show but no outbound calls | HTTP is not hooked by default. | Call `visionary.instrument_http()` at startup or set `VISIONARY_INSTRUMENT_HTTP=true`. |
| Requests show but no database queries (Flask, FastAPI) | The driver is not instrumented (only Django's ORM is automatic). | Add `instrument_sqlalchemy(engine)` or `instrument_connection(conn)`. |
| Some requests show large **Untracked** time | Redis, queue clients or CPU work are not wrapped. | Wrap them in `visionary.span(...)`. |
| **Explain** on **Queries** stays pending forever | The Python SDK has no explainer, so nothing claims the request. | Plans are answered only by a Go or Node service registered with an explainer for that database, whose target matches the span target (`postgresql/<dbname>`). |
| No CPU profiles | Profiling is off in the dashboard, the service is not in the chosen list, `VISIONARY_PROFILE=false`, or no requests arrived since the last profile. | Turn it on in **Settings → Profiling** and check the service name matches `VISIONARY_SERVICE`. Look for `visionary: CPU profiling on` in the log. |
| `request batch write failed ... exceeded D1's free tier daily row read limit` | Cloudflare D1's free plan allows a fixed number of row reads and writes a day; the SDK's writes and the dashboard's reads count. | Move to the Workers Paid plan, or to PostgreSQL or MySQL. Until then, write less: `VISIONARY_LOG_PATH_PREFIX=/api`, `VISIONARY_LOG_BODIES=false`, a longer `VISIONARY_SYSTEM_INTERVAL`. |
| `request queue full; N entries dropped` | Writes cannot keep up (common on SQLite or D1 under heavy traffic). | Use PostgreSQL or MySQL, or raise `queue_size` / `batch_size`. |
| The last requests before a deploy are missing | The process was killed before the `atexit` flush ran (SIGKILL, or a SIGTERM nobody handled). | Let the server shut down gracefully, or call `visionary.get_agent().close()` in your shutdown hook. A `request log flush timed out; N pending` line means 10 s was not enough. |
| `/users/42` and `/users/43` show as separate routes | No route pattern for this request. | Call `visionary.set_route("/users/{id}")` in the handler. |

Every Visionary SDK follows the same contract: [`sdks/SPEC.md`](../SPEC.md).
