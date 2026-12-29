package visionary

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNormalizeEnvironment(t *testing.T) {
	long := strings.Repeat("a", 63)
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"production", "production", true},
		{"  Stage ", "stage", true},
		{"EU-West.2_blue", "eu-west.2_blue", true},
		{"1", "1", true},
		{long, long, true},
		{long + "a", "", false},
		{"", "", false},
		{"   ", "", false},
		{"-stage", "", false},
		{".stage", "", false},
		{"pre prod", "", false},
		{"prod/eu", "", false},
		{"prodé", "", false},
	}
	for _, c := range cases {
		got, ok := NormalizeEnvironment(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("NormalizeEnvironment(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestNewNeedsEnvironment(t *testing.T) {
	t.Setenv("VISIONARY_DATABASE_URL", "")
	t.Setenv("D1_ACCOUNT_ID", "a")
	t.Setenv("D1_DATABASE_ID", "d")
	t.Setenv("D1_API_TOKEN", "t")

	for _, bad := range []string{"", "pre prod", "-x"} {
		t.Setenv("VISIONARY_ENVIRONMENT", bad)
		a, err := New(FromEnv())
		if a != nil || !errors.Is(err, ErrNoEnvironment) {
			t.Fatalf("environment %q: agent %v, err %v", bad, a, err)
		}
		if !strings.Contains(err.Error(), "VISIONARY_ENVIRONMENT") || !strings.Contains(err.Error(), "production") {
			t.Fatalf("the error should say what to set: %v", err)
		}
		// the nil Agent is the usual no-op
		a.Start(context.Background())
		a.Middleware(http.NotFoundHandler())
		a.Close(context.Background())
	}

	t.Setenv("VISIONARY_ENVIRONMENT", " Production ")
	a, err := New(FromEnv())
	if err != nil || a.ident.environment != "production" {
		t.Fatalf("agent %+v, err %v", a, err)
	}

	cfg := FromEnv()
	cfg.Environment = "Stage"
	if a, _ = New(cfg); a == nil || a.ident.environment != "stage" {
		t.Fatal("Config.Environment is used as given, normalised")
	}

	// no database comes first: an app without Visionary is not told about environments
	t.Setenv("D1_ACCOUNT_ID", "")
	t.Setenv("VISIONARY_ENVIRONMENT", "")
	if _, err := New(FromEnv()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("want ErrNotConfigured, got %v", err)
	}
}

func TestEnvironmentOnEveryRow(t *testing.T) {
	st := &fakeStore{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ident := identity{service: "api", environment: "stage", instance: "i", version: "v1"}
	w := newWriter(RequestsConfig{}, true, ident, st, logger)
	now := time.Now()

	a := &Agent{cfg: Config{Logger: logger}, db: st, ident: ident}
	a.writeRelease(context.Background())
	if len(st.written) != 1 {
		t.Fatal("no releases row")
	}

	rows := []struct {
		table   string
		columns []string
		row     []any
	}{
		{"api_logs", requestColumns, w.requestParams(&entry{StartedAt: now}, nil)},
		{"spans", spanColumns, w.spanParams(&spanRecord{kind: KindDB, name: "SELECT 1", start: now})},
		{"errors", errorColumns, w.errorParams(&errorRecord{at: now})},
		{"app_logs", logColumns, w.logParams(&logRecord{at: now, sev: sevInfo, message: "hi"})},
		{"metrics", metricColumns, w.metricParams(&metricRecord{at: now, name: "n", kind: "counter"})},
		{"job_runs", jobColumns, w.jobParams(&jobRecord{start: now, end: now, name: "j"})},
		{"app_packages", packageColumns, packageRows([]modulePackage{{"a", "v1"}}, "", ident)[0]},
		{"system_metrics", systemColumns, newRecorder(SystemConfig{Interval: time.Second, GPUOff: true}, ident, st, logger).sample()},
		{"releases", releaseColumns, st.written[0].args},
	}
	for _, r := range rows {
		i := slices.Index(r.columns, "environment")
		if i < 0 || len(r.row) != len(r.columns) {
			t.Errorf("%s: %d values for %d columns, environment at %d", r.table, len(r.row), len(r.columns), i)
			continue
		}
		if r.row[i] != "stage" {
			t.Errorf("%s: environment is %v", r.table, r.row[i])
		}
	}
	for table, cols := range map[string][]string{"profiles": profileColumns, "rate_limit_events": rateLimitColumns} {
		if i := slices.Index(cols, "environment"); i < 1 || cols[i-1] != "service" {
			t.Errorf("%s: environment should follow service", table)
		}
	}
}

// Every table the shared schema gives a service has an environment after it.
func TestSchemaHasEnvironmentBesideService(t *testing.T) {
	for _, d := range []Dialect{SQLite, Postgres, MySQL} {
		for _, ddl := range []string{d.RequestsSchema(), d.TelemetrySchema(), d.LogsSchema(), d.MetricsSchema(), d.JobsSchema(), d.SystemSchema()} {
			for _, table := range strings.Split(ddl, "CREATE TABLE")[1:] {
				lines := strings.Split(table, "\n")
				for i, l := range lines {
					if strings.HasPrefix(strings.TrimSpace(l), "service ") && !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "environment ") {
						t.Errorf("%v:%s has service without environment", d, lines[0])
					}
				}
			}
		}
	}
}

func TestMigrateAddsEnvironment(t *testing.T) {
	tables := []string{"api_logs", "spans", "system_metrics"}
	added := map[string][]Column{"api_logs": AddedRequestColumns, "spans": AddedSpanColumns, "system_metrics": AddedSystemColumns}
	for t, cols := range AddedColumns {
		tables = append(tables, t)
		added[t] = cols
	}
	types := map[Dialect]string{SQLite: "TEXT", Postgres: "TEXT", MySQL: "VARCHAR(64)"}
	for d, typ := range types {
		for _, table := range tables {
			var old []string
			for _, c := range added[table] {
				if c.Name != "environment" {
					old = append(old, c.Name)
				}
			}
			got := d.MissingColumns(table, added[table], append(old, "id", "created_at", "SERVICE"))
			if want := "ALTER TABLE " + table + " ADD COLUMN environment " + typ; len(got) != 1 || got[0] != want {
				t.Errorf("%v %s: %v, want %s", d, table, got, want)
			}
			if got := d.MissingColumns(table, added[table], append(old, "Environment")); len(got) != 0 {
				t.Errorf("%v %s: nothing to add, got %v", d, table, got)
			}
		}
	}

	// against a store: old tables gain the column, a table the server has not made is left alone
	st := &fakeStore{tables: map[string][]string{
		"errors":   {"id", "created_at", "service", "instance"},
		"job_runs": {"id", "created_at", "service", "environment"},
	}}
	if err := migrateAdded(context.Background(), st, "errors", "job_runs", "profiles"); err != nil {
		t.Fatal(err)
	}
	if len(st.ddl) != 1 || st.ddl[0] != "ALTER TABLE errors ADD COLUMN environment TEXT" {
		t.Fatalf("ran %v", st.ddl)
	}
}
