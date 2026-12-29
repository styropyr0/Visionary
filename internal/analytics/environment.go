package analytics

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/styropyr0/visionary/sdks/go"
)

// Environments (production, stage, …): the column beside service, the value
// each ingest path stores, and the dashboard's filter. The filter rides the
// workspace statement rewrite but is a view, not a restriction: it never
// limits what a person may do.

const (
	environmentCookie  = "visionary_environment"
	settingDefaultEnv  = "default_environment"
	environmentsWindow = 30 * 24 * time.Hour
)

// normEnvironment returns the stored form of v, or "" when it isn't a valid name.
func normEnvironment(v string) string {
	if e, ok := sdk.NormalizeEnvironment(v); ok {
		return e
	}
	return ""
}

// firstEnvironment is the first valid name among vals, in order of precedence.
func firstEnvironment(vals ...string) string {
	for _, v := range vals {
		if e := normEnvironment(v); e != "" {
			return e
		}
	}
	return ""
}

// ingestEnvironment is what a row gets when its payload names none: the API
// key's environment, then the default_environment setting.
func (s *Server) ingestEnvironment(key ingestKey, own ...string) string {
	if e := firstEnvironment(own...); e != "" {
		return e
	}
	return firstEnvironment(key.Environment, s.conf(settingDefaultEnv))
}

func envType(d sdk.Dialect) string {
	if d == sdk.MySQL {
		return "VARCHAR(64)"
	}
	return "TEXT"
}

// environmentTables have the column; the bool says whether created_at is there to index with it.
var environmentTables = []struct {
	name    string
	indexed bool
}{
	{"api_logs", true}, {"system_metrics", true}, {"spans", true}, {"errors", true}, {"releases", true},
	{"app_packages", true}, {"app_logs", true}, {"metrics", true}, {"job_runs", true},
	{"profiles", true}, {"log_patterns", false}, {"rate_limit_events", true}, {"host_inventory", false},
	{"security_events", true}, {"ci_pipelines", true}, {"ci_jobs", true}, {"ci_tests", true}, {"ci_flaky_tests", true},
	{"client_events", true}, {"replay_sessions", true},
}

func (s *Server) hasColumn(ctx context.Context, table, col string) (exists, has bool, err error) {
	res, err := s.db.Query(ctx, s.q.d.ColumnsQuery(table))
	if err != nil {
		return false, false, err
	}
	for _, row := range res.Rows {
		if len(row) > 0 && strings.EqualFold(toString(row[0]), col) {
			has = true
		}
	}
	return len(res.Rows) > 0, has, nil
}

func (s *Server) addEnvironmentColumns(ctx context.Context) []error {
	var errs []error
	tables := []string{"visionary_api_keys"}
	for _, t := range environmentTables {
		tables = append(tables, t.name)
	}
	for _, t := range tables {
		exists, has, err := s.hasColumn(ctx, t, "environment")
		if err == nil && exists && !has {
			err = s.db.Exec(ctx, "ALTER TABLE "+t+" ADD COLUMN environment "+envType(s.q.d))
			if err != nil && sdk.IsDuplicateColumn(err) {
				err = nil
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s environment column: %w", t, err))
		}
	}
	return errs
}

// A rollup table from before environments has a key without it, so it is
// dropped and the job builds it again from the raw rows. The spans go first:
// a table dropped with its spans left would never be refilled.
func (s *Server) dropOldRollups(ctx context.Context) []error {
	var errs []error
	for kind, table := range map[string]string{"requests": "rollup_requests", "system": "rollup_system", "edges": "rollup_edges"} {
		exists, has, err := s.hasColumn(ctx, table, "environment")
		if err != nil {
			errs = append(errs, fmt.Errorf("%s columns: %w", table, err))
			continue
		}
		if !exists || has {
			continue
		}
		s.logger.Info("rollups: rebuilding a table from raw rows to add the environment", "table", table)
		err = s.db.Exec(ctx, "DELETE FROM "+rollupStateTable+" WHERE name IN (?, ?)", spanName(kind, 60), spanName(kind, 3600))
		if err == nil {
			err = s.db.Exec(ctx, "DROP TABLE "+table)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("rebuild %s: %w", table, err))
		}
	}
	return errs
}

// environmentIndexes runs apart from the schema: on a large table an index
// takes longer than startup may.
func (s *Server) environmentIndexes(ctx context.Context) {
	ine := "IF NOT EXISTS "
	if s.q.d == sdk.MySQL {
		ine = ""
	}
	for _, t := range environmentTables {
		if !t.indexed || ctx.Err() != nil {
			continue
		}
		err := s.db.ExecScript(ctx, "CREATE INDEX "+ine+"idx_"+t.name+"_environment_created ON "+t.name+" (environment, created_at)")
		if err != nil && ctx.Err() == nil {
			s.logger.Warn("environment index not created; the environment filter is slower without it", "table", t.name, "err", err)
		}
	}
}

type ingestEnvKey struct{}

// withIngestEnv carries the environment of rows whose payload names none.
func withIngestEnv(ctx context.Context, env string) context.Context {
	return context.WithValue(ctx, ingestEnvKey{}, env)
}

func ingestEnvFrom(ctx context.Context) string {
	e, _ := ctx.Value(ingestEnvKey{}).(string)
	return e
}

type envKey struct{}

func environmentFrom(ctx context.Context) string {
	e, _ := ctx.Value(envKey{}).(string)
	return e
}

func withEnvironment(ctx context.Context, env string) context.Context {
	return context.WithValue(ctx, envKey{}, env)
}

// filtered reports a request that sees part of the data, by workspace or environment.
func filtered(ctx context.Context) bool {
	return scopeFrom(ctx) != nil || environmentFrom(ctx) != ""
}

// filterKey tells cached answers of different workspaces and environments apart.
func filterKey(ctx context.Context) string {
	return scopeFrom(ctx).key() + "\x00" + environmentFrom(ctx)
}

func selectedEnvironment(r *http.Request) string {
	if c, err := r.Cookie(environmentCookie); err == nil {
		return normEnvironment(c.Value)
	}
	return ""
}

// envPred is the filter of one table. The name passed normEnvironment, so it quotes safely.
func envPred(table, env string) (string, bool) {
	eq := "environment = '" + env + "'"
	if table == "SECURITY_EVENTS" {
		// The built-in detectors record no environment, and a finding must not hide for that
		return "(" + eq + " OR environment IS NULL)", true
	}
	if envColumnTables[table] {
		return eq, true
	}
	switch r := scopedTables[table]; {
	case r.by == byHost:
		return "host IN (SELECT host FROM host_inventory WHERE " + eq + ")", true
	case r.by == byReplay:
		return "session_id IN (SELECT session_id FROM replay_sessions WHERE " + eq + ")", true
	}
	return "", false
}

var envColumnTables = func() map[string]bool {
	out := map[string]bool{"ROLLUP_REQUESTS": true, "ROLLUP_SYSTEM": true, "ROLLUP_EDGES": true}
	for _, t := range environmentTables {
		out[strings.ToUpper(t.name)] = true
	}
	return out
}()

func (s *Server) environmentRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/environments", s.authed(s.handleEnvironments))
}

type envList struct {
	names []string
	unset bool
	at    time.Time
}

var envLists sync.Map // *Server -> *sync.Map of workspace key -> envList

// environmentTimeTables are read for the list; each has the (environment, created_at) index.
var environmentTimeTables = []string{"api_logs", "spans", "errors", "app_logs", "metrics", "system_metrics", "job_runs", "client_events"}

// knownEnvironments lists the names seen in the window and whether rows
// without one exist, read without the environment filter and kept a minute.
func (s *Server) knownEnvironments(ctx context.Context) ([]string, bool) {
	ctx = withEnvironment(ctx, "")
	v, _ := envLists.LoadOrStore(s, &sync.Map{})
	cache := v.(*sync.Map)
	key := scopeFrom(ctx).key()
	if c, ok := cache.Load(key); ok && time.Since(c.(envList).at) < time.Minute {
		return c.(envList).names, c.(envList).unset
	}
	since := time.Now().UTC().Add(-environmentsWindow).Format(tsLayout)
	seen := map[string]bool{}
	unset := false
	for _, t := range environmentTimeTables {
		// One index seek per name instead of a scan of the window
		last := ""
		for range 50 {
			res, err := s.db.Query(ctx, `SELECT environment FROM `+t+` WHERE environment > ? ORDER BY environment LIMIT 1`, last)
			if err != nil || len(res.Rows) == 0 || len(res.Rows[0]) == 0 {
				break
			}
			last = toString(res.Rows[0][0])
			if last == "" {
				break
			}
			if seen[last] {
				continue
			}
			if res, err := s.db.Query(ctx, `SELECT 1 FROM `+t+` WHERE environment = ? AND created_at >= ? LIMIT 1`, last, since); err == nil && len(res.Rows) > 0 {
				seen[last] = true
			}
		}
		if !unset {
			res, err := s.db.Query(ctx, `SELECT 1 FROM `+t+` WHERE environment IS NULL AND created_at >= ? LIMIT 1`, since)
			unset = err == nil && len(res.Rows) > 0
		}
	}
	if res, err := s.db.Query(ctx, `SELECT DISTINCT environment FROM host_inventory WHERE last_seen >= ?`, since); err == nil {
		for _, row := range res.Rows {
			if len(row) == 0 {
				continue
			}
			if e := toString(row[0]); e != "" {
				seen[e] = true
			} else {
				unset = true
			}
		}
	}
	names := make([]string, 0, len(seen))
	for e := range seen {
		names = append(names, e)
	}
	sort.Strings(names)
	cache.Store(key, envList{names, unset, time.Now()})
	return names, unset
}

func (s *Server) handleEnvironments(w http.ResponseWriter, r *http.Request) {
	names, unset := s.knownEnvironments(r.Context())
	selected := selectedEnvironment(r)
	writeJSON(w, http.StatusOK, map[string]any{"environments": names, "selected": selected, "unset": unset})
}
