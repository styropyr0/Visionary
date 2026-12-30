// Package visionary collects what Visionary analyses, straight from a Go
// service: one row per HTTP request (api_logs), the database and outbound HTTP
// calls each request makes (spans), panics and captured errors (errors), a
// deploy marker per release (releases), and periodic host, process, runtime,
// database-pool and throughput samples (system_metrics). Rows are written in
// batches on background goroutines to Cloudflare D1, SQLite, PostgreSQL or
// MySQL; nothing on a request path waits for the database.
//
//	agent, err := visionary.New(visionary.FromEnv())
//	if err != nil { log.Print(err) } // a nil *Agent is a no-op
//	agent.Start(ctx)
//	defer agent.Close(context.Background())
//	http.ListenAndServe(":8080", agent.Middleware(mux))
//
// Inside handlers or auth middleware, attach the signed-in user with
// visionary.SetUser(r.Context(), visionary.User{ID: "42"}).
//
// Calls become spans through hooks on the clients the application already
// uses, all keyed off the request context:
//
//	pgxCfg.ConnConfig.Tracer = visionary.PgxTracer()        // pgx v5 / pgxpool
//	db, _ := visionary.OpenDB("sqlite", dsn, "sqlite/app")  // database/sql
//	client := &http.Client{Transport: visionary.Transport(nil)}
//	end := visionary.StartSpan(ctx, visionary.KindCache, "GET session"); end(err)
//
// Panics reaching Middleware are recorded and re-panicked; handled errors are
// recorded with visionary.CaptureError(ctx, err). Custom metrics go to the
// metrics table: visionary.Counter("orders", "region", "eu").Add(1), and
// Gauge and Histogram likewise. Everything is configurable through
// VISIONARY_* environment variables (see FromEnv)
package visionary

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/styropyr0/visionary/sdks/go/d1"
	"github.com/styropyr0/visionary/sdks/go/logrules"
	"github.com/styropyr0/visionary/sdks/go/ratelimit"
)

// User is who made a request. Only ID is required; Handle and Role make the
// dashboards friendlier and let the analyst group by role.
type User struct {
	ID     string
	Handle string
	Role   string
}

// DBStats is a database pool snapshot. Counters (Acquires, EmptyAcquires,
// AcquireWait) are cumulative; the recorder turns them into per-sample deltas.
type DBStats struct {
	Total, Idle, InUse, Max int64
	Acquires, EmptyAcquires int64
	AcquireWait             time.Duration
	// noAcquires marks Acquires as unknown (database/sql has no such
	// counter), so db_acquires is stored as NULL rather than 0.
	noAcquires bool
}

// Config chooses where rows go, in this order: Database (a connection the
// app already has), DatabaseURL, then D1.
type Config struct {
	// Database is an open database/sql pool to write to; Dialect says which
	// SQL flavour it speaks. The app owns the pool and its driver.
	Database *sql.DB
	Dialect  Dialect
	// DatabaseURL (postgres://, mysql://, sqlite:///path, or d1://) is opened
	// by the SDK; see OpenURL for the drivers it needs. A visionary:// URL
	// (Settings → API keys → Data push) sends rows to the Visionary server
	// over HTTP instead, and needs no driver.
	DatabaseURL string
	D1          D1Config
	// Instance labels this server's rows (defaults to the hostname, or to
	// Service when the hostname is a container ID that each rebuild changes)
	Instance string
	Logger   *slog.Logger

	// Service names this service, for databases several services share
	// (VISIONARY_SERVICE). Environment is where it runs, such as production
	// or stage (VISIONARY_ENVIRONMENT); it is required, see
	// NormalizeEnvironment and ErrNoEnvironment. Release is the deployed version or commit
	// (VISIONARY_RELEASE, else the platform's commit variable); when set,
	// Start writes a releases row so dashboards can mark the deploy.
	Service     string
	Environment string
	Release     string

	// Spans turns on per-request call capture: db_*/http_* totals and span
	// rows on every logged request, at most SpanMax per request. Calls
	// outside a request are kept when they alone take SpanThreshold.
	Spans         bool
	SpanThreshold time.Duration
	SpanMax       int
	// InstrumentHTTP makes http.DefaultClient (http.Get, http.Post, ...)
	// record its calls; other clients need Transport.
	InstrumentHTTP bool
	// Explain lets the dashboard ask for query plans on these databases
	// (see Explainer). Off with VISIONARY_EXPLAIN=false.
	Explain []*Explainer
	// ExplainOff is VISIONARY_EXPLAIN=false.
	ExplainOff bool
	// Errors records panics that reach Middleware and CaptureError calls.
	Errors bool
	// JobArgs stores the arguments given with JobArgs, redacted
	// (VISIONARY_JOB_ARGS=true). Off, they are never stored.
	JobArgs bool
	// ProfileOff is VISIONARY_PROFILE=false: never take CPU profiles, whatever
	// the dashboard's Settings -> Profiling says. Otherwise profiling follows
	// the dashboard (off until it is turned on there).
	ProfileOff bool
	// RateLimitOff is VISIONARY_RATE_LIMIT=false: ignore Security → Rate
	// limits. Otherwise Middleware enforces the rules made there.
	RateLimitOff bool
	// PackagesOff is VISIONARY_PACKAGES=false: never report modules to app_packages
	PackagesOff bool

	Requests RequestsConfig
	System   SystemConfig
	Logs     LogsConfig
	Metrics  MetricsConfig
}

// MetricsConfig writes custom metrics (Counter, Gauge, Histogram) to the
// metrics table. Nothing is written until the application records one
type MetricsConfig struct {
	Enabled  bool
	Interval time.Duration
	// MaxSeries caps label sets per metric name (default 1000)
	MaxSeries int
}

// LogsConfig captures application logs into app_logs once they are routed
// here with LogHandler or CaptureStdLog. Settings → Logs decides what is kept.
type LogsConfig struct {
	Enabled bool
	// Level applies until Settings → Logs is read (VISIONARY_LOG_LEVEL, default info).
	Level string
	// QueueSize bounds lines waiting for the database (default 10000); extra ones are dropped.
	QueueSize int
}

type D1Config struct {
	AccountID, DatabaseID, APIToken string
	// APIBase overrides the Cloudflare API URL (for a proxy or a stand-in).
	APIBase string
}

type RequestsConfig struct {
	Enabled bool
	// PathPrefix limits logging to matching paths, e.g. "/api". Empty logs all.
	PathPrefix string
	// CaptureBodies stores request and response bodies (redacted, capped at
	// MaxBodyBytes). Off, only sizes are kept.
	CaptureBodies bool
	MaxBodyBytes  int
	QueueSize     int
	BatchSize     int
	FlushInterval time.Duration
	// RetentionDays, above 0, makes the SDK delete api_logs, spans, errors
	// and profiles rows older than that many days. 0 (the default) leaves
	// retention to the Visionary server's Settings → Retention.
	RetentionDays int

	// RedactHeaders and RedactFields are matched case-insensitively; values
	// are replaced with [REDACTED] before anything is stored.
	RedactHeaders []string
	RedactFields  []string
	// RedactRequestFields are redacted in request bodies only, for names that
	// carry secrets on the way in but harmless data on the way out.
	RedactRequestFields []string
	// ErrorCodeField and ErrorKeyField are dotted paths into JSON error
	// responses, stored as error_code and error_key.
	ErrorCodeField string
	ErrorKeyField  string

	// Route returns the route pattern for a request (e.g. "/users/{id}"),
	// so requests group well. Called after the handler. Defaults to the
	// Go 1.22+ ServeMux pattern when available, otherwise the path.
	Route func(r *http.Request) string
	// LookupUser fills in Handle and Role for a user ID, on the background
	// writer. Keep it cheap (a cache), it's called once per user per batch,
	// and on PostgreSQL and MySQL from up to four batches at once
	LookupUser func(ctx context.Context, id string) (User, bool)
}

type SystemConfig struct {
	Enabled  bool
	Interval time.Duration
	// RetentionDays, above 0, makes the SDK delete system_metrics rows older
	// than that many days. 0 (the default) leaves it to the server.
	RetentionDays int
	// DB reports database pool stats; optional. See PgxPool-style adapters in
	// the README, or SQLDB for database/sql.
	DB func() DBStats
	// DiskPath is the filesystem whose usage is reported (default: the
	// working directory's volume).
	DiskPath string
	// GPUOff stops the GPU columns, which run nvidia-smi once per sample
	// when it is installed
	GPUOff bool
}

// FromEnv builds a Config from VISIONARY_* variables. Request logging and
// system metrics are on by default; set them to false to opt out.
//
//	VISIONARY_DATABASE_URL               (postgres://, mysql://, sqlite:///path, d1://, visionary://)
//	D1_ACCOUNT_ID, D1_DATABASE_ID, D1_API_TOKEN, D1_API_BASE
//	VISIONARY_INSTANCE                   (default: hostname; in a container named by its ID, the service or go-app)
//	VISIONARY_LOG_REQUESTS=true|false    (default true)
//	VISIONARY_LOG_PATH_PREFIX            (e.g. /api; default: everything)
//	VISIONARY_LOG_BODIES=true|false      (default true)
//	VISIONARY_LOG_MAX_BODY_BYTES         (default 8192)
//	VISIONARY_LOG_RETENTION_DAYS         (default 0, off: the server applies Settings → Retention)
//	VISIONARY_LOG_REDACT_HEADERS         (comma list, added to the defaults)
//	VISIONARY_LOG_REDACT_FIELDS          (comma list, added to the defaults)
//	VISIONARY_LOG_REDACT_REQUEST_FIELDS  (comma list, request bodies only)
//	VISIONARY_LOG_ERROR_CODE_FIELD       (default error.code)
//	VISIONARY_LOG_ERROR_KEY_FIELD        (default error.key)
//	VISIONARY_SYSTEM_METRICS=true|false  (default true; Settings → Server can also turn it off)
//	VISIONARY_SYSTEM_INTERVAL            (default 15s)
//	VISIONARY_SYSTEM_RETENTION_DAYS      (default 0, off: the server applies Settings → Retention)
//	VISIONARY_SYSTEM_GPU=true|false      (default true, GPU columns through nvidia-smi or amdgpu)
//	VISIONARY_SERVICE                   (default: none)
//	VISIONARY_ENVIRONMENT                (required: production, stage, ...; a visionary:// URL carries it)
//	VISIONARY_RELEASE                    (default: RAILWAY_GIT_COMMIT_SHA, RENDER_GIT_COMMIT,
//	                                      VERCEL_GIT_COMMIT_SHA, HEROKU_SLUG_COMMIT, SOURCE_VERSION,
//	                                      GIT_COMMIT, GITHUB_SHA or K_REVISION; hashes cut to 12)
//	VISIONARY_SPANS=true|false           (default true)
//	VISIONARY_SPAN_THRESHOLD_MS          (default 100)
//	VISIONARY_SPAN_MAX                   (default 100)
//	VISIONARY_INSTRUMENT_HTTP=true|false (default true)
//	VISIONARY_EXPLAIN=true|false         (default true; needs Config.Explain)
//	VISIONARY_ERRORS=true|false          (default true)
//	VISIONARY_PROFILE=false              (never profile; default: follow the dashboard)
//	VISIONARY_LOGS=true|false            (default true; see LogHandler and CaptureStdLog)
//	VISIONARY_LOG_LEVEL                  (default info, until Settings → Logs is read)
//	VISIONARY_METRICS=true|false         (default true, see Counter, Gauge and Histogram)
//	VISIONARY_METRICS_INTERVAL           (default 15s)
//	VISIONARY_METRICS_MAX_SERIES         (default 1000 per metric name)
//	VISIONARY_RATE_LIMIT=true|false      (default true, enforce Security → Rate limits)
//	VISIONARY_PACKAGES=true|false        (default true, report modules to app_packages)
func FromEnv() Config {
	return Config{
		DatabaseURL: env("VISIONARY_DATABASE_URL", ""),
		D1: D1Config{
			AccountID:  env("D1_ACCOUNT_ID", ""),
			DatabaseID: env("D1_DATABASE_ID", ""),
			APIToken:   env("D1_API_TOKEN", ""),
			APIBase:    env("D1_API_BASE", ""),
		},
		Instance:       env("VISIONARY_INSTANCE", ""),
		Service:        env("VISIONARY_SERVICE", ""),
		Environment:    env("VISIONARY_ENVIRONMENT", ""),
		Release:        releaseFromEnv(),
		Spans:          envBool("VISIONARY_SPANS", true),
		SpanThreshold:  time.Duration(envInt("VISIONARY_SPAN_THRESHOLD_MS", 100)) * time.Millisecond,
		SpanMax:        envInt("VISIONARY_SPAN_MAX", 100),
		InstrumentHTTP: envBool("VISIONARY_INSTRUMENT_HTTP", true),
		ExplainOff:     !envBool("VISIONARY_EXPLAIN", true),
		Errors:         envBool("VISIONARY_ERRORS", true),
		JobArgs:        envBool("VISIONARY_JOB_ARGS", false),
		ProfileOff:     !envBool("VISIONARY_PROFILE", true),
		RateLimitOff:   !envBool("VISIONARY_RATE_LIMIT", true),
		PackagesOff:    !envBool("VISIONARY_PACKAGES", true),
		Requests: RequestsConfig{
			Enabled:             envBool("VISIONARY_LOG_REQUESTS", true),
			PathPrefix:          env("VISIONARY_LOG_PATH_PREFIX", ""),
			CaptureBodies:       envBool("VISIONARY_LOG_BODIES", true),
			MaxBodyBytes:        envInt("VISIONARY_LOG_MAX_BODY_BYTES", 8<<10),
			RetentionDays:       envInt("VISIONARY_LOG_RETENTION_DAYS", 0),
			RedactHeaders:       envList("VISIONARY_LOG_REDACT_HEADERS"),
			RedactFields:        envList("VISIONARY_LOG_REDACT_FIELDS"),
			RedactRequestFields: envList("VISIONARY_LOG_REDACT_REQUEST_FIELDS"),
			ErrorCodeField:      env("VISIONARY_LOG_ERROR_CODE_FIELD", "error.code"),
			ErrorKeyField:       env("VISIONARY_LOG_ERROR_KEY_FIELD", "error.key"),
		},
		System: SystemConfig{
			Enabled:       envBool("VISIONARY_SYSTEM_METRICS", true),
			Interval:      envDuration("VISIONARY_SYSTEM_INTERVAL", 15*time.Second),
			RetentionDays: envInt("VISIONARY_SYSTEM_RETENTION_DAYS", 0),
			GPUOff:        !envBool("VISIONARY_SYSTEM_GPU", true),
		},
		Logs: LogsConfig{
			Enabled: envBool("VISIONARY_LOGS", true),
			Level:   env("VISIONARY_LOG_LEVEL", "info"),
		},
		Metrics: MetricsConfig{
			Enabled:   envBool("VISIONARY_METRICS", true),
			Interval:  envDuration("VISIONARY_METRICS_INTERVAL", 15*time.Second),
			MaxSeries: envInt("VISIONARY_METRICS_MAX_SERIES", 1000),
		},
	}
}

// Agent runs request logging, span and error capture, and system metrics. A
// nil *Agent is a valid no-op, so callers need no checks when Visionary is not
// configured.
type Agent struct {
	cfg    Config
	db     store
	ident  identity
	writer *writer
	system *recorder
	// profiler takes the CPU profiles the dashboard asks for; nil with
	// VISIONARY_PROFILE=false.
	profiler *profiler
	limiter  errLimiter
	// logs has its own writer so a flood of lines never crowds out request rows.
	logs    *logger
	metrics *metricsRecorder
	// skip holds the paths Settings → Data leaves out.
	skip atomic.Pointer[[]string]
	// limiter enforces Security → Rate limits; nil with VISIONARY_RATE_LIMIT=false.
	rl             *ratelimit.Limiter
	rlStop, rlDone chan struct{}
	jobsTable      sync.Once
}

// ErrNotConfigured is returned when no database is configured. Callers can
// treat it as "collection off" and continue with a nil Agent.
var ErrNotConfigured = errors.New("visionary: no database configured (set VISIONARY_DATABASE_URL, pass Config.Database, or set the D1_* variables)")

// ErrNoEnvironment is returned when a database is configured but no usable
// environment. Like ErrNotConfigured it means "collection off": carry on with
// the nil Agent.
var ErrNoEnvironment = errors.New("visionary: no environment set (set VISIONARY_ENVIRONMENT or Config.Environment, for example production or stage: " +
	"lowercase letters, digits, dots, dashes and underscores, 63 characters at most)")

func openStore(cfg Config) (store, error) {
	switch {
	case cfg.Database != nil:
		if cfg.Dialect == "" {
			return nil, errUnknownDialect
		}
		return sqlStore{db: cfg.Database, d: cfg.Dialect}, nil
	case isPushURL(cfg.DatabaseURL):
		return newPushStore(cfg.DatabaseURL, cfg.Logger)
	case cfg.DatabaseURL != "" && !strings.HasPrefix(strings.ToLower(cfg.DatabaseURL), "d1:"):
		db, d, err := OpenURL(cfg.DatabaseURL)
		if err != nil {
			return nil, err
		}
		return sqlStore{db: db, d: d, owned: true}, nil
	}
	c := d1.New(cfg.D1.APIBase, cfg.D1.AccountID, cfg.D1.DatabaseID, cfg.D1.APIToken)
	if c == nil {
		return nil, ErrNotConfigured
	}
	return d1Store{c: c}, nil
}

func New(cfg Config) (*Agent, error) {
	db, err := openStore(cfg)
	if err != nil {
		return nil, err
	}
	if p, ok := db.(*pushStore); ok && p.environment != "" {
		cfg.Environment = p.environment
	}
	environment, ok := NormalizeEnvironment(cfg.Environment)
	if !ok {
		_ = db.close()
		return nil, ErrNoEnvironment
	}
	cfg.Environment = environment
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Instance == "" {
		cfg.Instance = defaultInstance(hostname(), cfg.Service)
	}
	if cfg.SpanMax <= 0 {
		cfg.SpanMax = 100
	}
	cfg.Release = shortRelease(cfg.Release)
	a := &Agent{cfg: cfg, db: db, ident: identity{service: cfg.Service, environment: cfg.Environment, instance: cfg.Instance, version: cfg.Release}}
	a.rl = newLimiter(cfg)
	if cfg.Requests.Enabled || cfg.Spans || cfg.Errors {
		a.writer = newWriter(cfg.Requests, cfg.Requests.Enabled, a.ident, db, cfg.Logger)
	}
	if cfg.System.Enabled && cfg.System.Interval > 0 {
		a.system = newRecorder(cfg.System, a.ident, db, cfg.Logger)
	}
	if !cfg.ProfileOff {
		a.profiler = newProfiler(a.ident, db, cfg.Logger, cfg.Requests.RetentionDays)
	}
	if cfg.Logs.Enabled {
		lc := cfg.Requests
		lc.QueueSize = cfg.Logs.QueueSize
		if lc.QueueSize <= 0 {
			lc.QueueSize = 10000
		}
		w := newWriter(lc, false, a.ident, db, cfg.Logger)
		w.logsOnly = true
		w.logSecrets = logrules.SecretKeys(cfg.Requests.RedactFields)
		a.logs = newLogger(a, w, ParseLevel(cfg.Logs.Level))
	}
	if cfg.Metrics.Enabled {
		mc := cfg.Requests
		mc.QueueSize = 20000
		w := newWriter(mc, false, a.ident, db, cfg.Logger)
		w.metricsOnly = true
		a.metrics = newMetricsRecorder(cfg.Metrics, w, db, cfg.Logger)
	}
	return a, nil
}

// Start creates the tables if needed, writes the releases row and launches
// the background workers. They stop when ctx ends; call Close to flush what
// is queued. The started Agent also records spans and errors that happen
// outside any request.
func (a *Agent) Start(ctx context.Context) {
	if a == nil {
		return
	}
	schemaCtx, cancel := context.WithTimeout(quiet(ctx), 20*time.Second)
	defer cancel()
	d := a.db.dialect()
	if a.cfg.Requests.Enabled {
		if err := a.db.execScript(schemaCtx, d.RequestsSchema()); err != nil {
			a.cfg.Logger.Error("visionary: create api_logs failed", "err", err)
		}
		if err := migrateRequests(schemaCtx, a.db); err != nil {
			a.cfg.Logger.Error("visionary: add api_logs columns failed", "err", err)
		}
	}
	if a.writer != nil || a.ident.version != "" || !a.cfg.PackagesOff {
		if err := a.db.execScript(schemaCtx, d.TelemetrySchema()); err != nil {
			a.cfg.Logger.Error("visionary: create telemetry tables failed", "err", err)
		}
		if err := migrateSpans(schemaCtx, a.db); err != nil {
			a.cfg.Logger.Error("visionary: add spans columns failed", "err", err)
		}
		if err := migrateAdded(schemaCtx, a.db, "errors", "releases", "app_packages"); err != nil {
			a.cfg.Logger.Error("visionary: add telemetry columns failed", "err", err)
		}
		a.writeRelease(schemaCtx)
	}
	if !a.cfg.PackagesOff {
		go a.reportPackages(ctx)
	}
	if a.writer != nil {
		a.writer.start(ctx)
		active.Store(a)
		if a.cfg.Spans && a.cfg.InstrumentHTTP {
			instrumentDefaultClient()
		}
		if len(a.cfg.Explain) > 0 && !a.cfg.ExplainOff {
			go a.explainLoop(ctx)
		}
		if a.cfg.Requests.Enabled {
			go a.skipLoop(ctx)
		}
	}
	if a.system != nil {
		if err := a.db.execScript(schemaCtx, d.SystemSchema()); err != nil {
			a.cfg.Logger.Error("visionary: create system_metrics failed", "err", err)
		}
		if err := migrateSystem(schemaCtx, a.db); err != nil {
			a.cfg.Logger.Error("visionary: add system_metrics columns failed", "err", err)
		}
		a.system.start(ctx)
	}
	if a.profiler != nil || a.rl != nil {
		if err := migrateAdded(schemaCtx, a.db, "profiles", "rate_limit_events"); err != nil {
			a.cfg.Logger.Error("visionary: add profiles and rate_limit_events columns failed", "err", err)
		}
	}
	if a.profiler != nil {
		a.profiler.start(ctx)
	}
	if a.logs != nil {
		if err := a.db.execScript(schemaCtx, d.LogsSchema()); err != nil {
			a.cfg.Logger.Error("visionary: create app_logs failed", "err", err)
		}
		if err := migrateAdded(schemaCtx, a.db, "app_logs"); err != nil {
			a.cfg.Logger.Error("visionary: add app_logs columns failed", "err", err)
		}
		a.logs.w.start(ctx)
		a.logs.start(ctx)
		active.Store(a)
	}
	if a.metrics != nil {
		a.metrics.start(ctx)
	}
	if a.rl != nil {
		a.rlStop, a.rlDone = make(chan struct{}), make(chan struct{})
		go a.rateLimitLoop(ctx)
	}
}

// Close flushes queued rows and buffered samples, waiting until ctx ends at
// most.
func (a *Agent) Close(ctx context.Context) {
	if a == nil {
		return
	}
	active.CompareAndSwap(a, nil)
	if a.rlStop != nil {
		close(a.rlStop)
		select {
		case <-a.rlDone:
		case <-ctx.Done():
		}
	}
	if a.profiler != nil {
		a.profiler.close(ctx)
	}
	if a.writer != nil {
		a.writer.close(ctx)
	}
	if a.logs != nil {
		a.logs.close()
		a.logs.w.close(ctx)
	}
	if a.metrics != nil {
		a.metrics.close(ctx)
	}
	if a.system != nil {
		a.system.close(ctx)
	}
	_ = a.db.close()
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	if v, err := strconv.ParseBool(env(k, "")); err == nil {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(env(k, "")); err == nil && v >= 0 {
		return v
	}
	return def
}

func envDuration(k string, def time.Duration) time.Duration {
	v := env(k, "")
	if v == "" {
		return def
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Second
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	return def
}

func envList(k string) []string {
	var out []string
	for _, s := range strings.Split(env(k, ""), ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// WriterStats is a snapshot of the background writers for request rows,
// logs and metrics, summed
type WriterStats struct {
	Queued int
	// Dropped rows met a full queue or a write that failed three times
	Written, Dropped int64
}

// WriterStats reports how far behind the database the writers are, for load
// tests and health checks
func (a *Agent) WriterStats() WriterStats {
	var st WriterStats
	if a == nil {
		return st
	}
	for _, w := range []*writer{a.writer, a.logWriter(), a.metricsWriter()} {
		if w != nil {
			st.Queued += len(w.queue)
			st.Written += w.written.Load()
			st.Dropped += w.lost.Load()
		}
	}
	return st
}

func (a *Agent) logWriter() *writer {
	if a.logs == nil {
		return nil
	}
	return a.logs.w
}

func (a *Agent) metricsWriter() *writer {
	if a.metrics == nil {
		return nil
	}
	return a.metrics.w
}
