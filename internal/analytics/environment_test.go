package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	sdk "github.com/styropyr0/visionary/sdks/go"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"

	"github.com/styropyr0/visionary/internal/agentapi"
)

func TestNormEnvironment(t *testing.T) {
	for in, want := range map[string]string{
		" Production ": "production", "stage-2": "stage-2", "eu.west_1": "eu.west_1", "": "", "-x": "", "a b": "",
		"prod'": "", strings.Repeat("a", 63): strings.Repeat("a", 63), strings.Repeat("a", 64): "",
	} {
		if got := normEnvironment(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := firstEnvironment("", "not valid", "Stage", "production"); got != "stage" {
		t.Fatalf("first valid name: %q", got)
	}
}

func envTestServer(t *testing.T) *Server {
	t.Helper()
	s := logsTestServer(t, nil)
	return s
}

func oneValue(t *testing.T, s *Server, ctx context.Context, q string, args ...any) string {
	t.Helper()
	res, err := s.db.Query(ctx, q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	if len(res.Rows) == 0 || len(res.Rows[0]) == 0 {
		return ""
	}
	return toString(res.Rows[0][0])
}

// Every table that holds the column has it on a new database, and gets it on one made before environments
func TestEnvironmentColumns(t *testing.T) {
	s := envTestServer(t)
	ctx := context.Background()
	tables := []string{"visionary_api_keys", "rollup_requests", "rollup_system", "rollup_edges"}
	for _, e := range environmentTables {
		tables = append(tables, e.name)
	}
	check := func(when string) {
		for _, table := range tables {
			if _, has, err := s.hasColumn(ctx, table, "environment"); err != nil || !has {
				t.Errorf("%s: %s has no environment column (%v)", when, table, err)
			}
		}
	}
	check("new database")
	if onSharedTestDatabase() {
		return
	}
	for _, table := range []string{"profiles", "security_events", "client_events", "host_inventory", "visionary_api_keys", "app_logs"} {
		if err := s.db.Exec(ctx, "ALTER TABLE "+table+" DROP COLUMN environment"); err != nil {
			t.Fatal(table, err)
		}
	}
	if err := s.ensureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	check("after migrating")
	s.environmentIndexes(ctx)
	if n := oneValue(t, s, ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name LIKE '%_environment_created'`); n != "18" {
		t.Fatalf("environment indexes: %s", n)
	}
}

// A rollup table keyed without the environment is dropped with its spans, and the job fills it again from raw rows
func TestRollupsRebuiltForEnvironment(t *testing.T) {
	if onSharedTestDatabase() {
		t.Skip("rewrites rollup tables")
	}
	s := envTestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for i, env := range []string{"stage", "stage", "production"} {
		if err := s.db.Exec(ctx, `INSERT INTO api_logs (request_id, created_at, method, path, route, status, duration_ms, service, environment) VALUES (?, ?, 'GET', '/pay', '/pay', 200, 20, 'api', ?)`,
			fmt.Sprint("r", i), now.Add(-3*time.Hour).Format(tsLayout), env); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.db.ExecScript(ctx, `DROP TABLE rollup_requests;
CREATE TABLE rollup_requests (bucket_s INTEGER NOT NULL, created_at TEXT NOT NULL, service TEXT NOT NULL, requests INTEGER, built_at TEXT NOT NULL, PRIMARY KEY (bucket_s, created_at, service));
INSERT INTO rollup_requests VALUES (60, '2020-01-01T00:00:00.000Z', 'api', 9, 'x');
INSERT INTO rollup_state (name, low_at, high_at, updated_at) VALUES ('requests:60', '1970-01-01T00:00:00.000Z', '2999-01-01T00:00:00.000Z', 'x');
INSERT INTO rollup_state (name, low_at, high_at, updated_at) VALUES ('requests:3600', '1970-01-01T00:00:00.000Z', '2999-01-01T00:00:00.000Z', 'x');
INSERT INTO rollup_state (name, low_at, high_at, updated_at) VALUES ('system:60', 'a', 'b', 'x')`); err != nil {
		t.Fatal(err)
	}
	if err := s.ensureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if _, has, _ := s.hasColumn(ctx, "rollup_requests", "environment"); !has {
		t.Fatal("rollup_requests was not rebuilt")
	}
	if n := oneValue(t, s, ctx, `SELECT COUNT(*) FROM rollup_state`); n != "1" {
		t.Fatalf("spans left: %s, want only the untouched system one", n)
	}
	rt := &rollupRuntime{s: s, spans: map[string]rollupSpan{}}
	if err := rt.loadSpans(ctx); err != nil {
		t.Fatal(err)
	}
	for _, k := range rt.kinds() {
		if k.name != "requests" {
			continue
		}
		if err := rt.forward(ctx, k, now); err != nil {
			t.Fatal(err)
		}
		if err := rt.backfill(ctx, k, now, time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	for env, want := range map[string]string{"stage": "2", "production": "1"} {
		for _, grain := range []string{"60", "3600"} {
			if n := oneValue(t, s, ctx, `SELECT COALESCE(SUM(requests), 0) FROM rollup_requests WHERE bucket_s = `+grain+` AND environment = ?`, env); n != want {
				t.Errorf("%s rows of %s s: %s requests, want %s", env, grain, n, want)
			}
		}
	}
}

func TestLogIngestEnvironment(t *testing.T) {
	s := envTestServer(t)
	ctx := context.Background()
	secret, _ := newKeySecret()
	if err := s.db.Exec(ctx, `INSERT INTO visionary_api_keys (name, scope, prefix, key_hash, created_by, created_at, environment) VALUES ('stage', 'server', ?, ?, 't', ?, 'stage')`,
		secret[:keyVisibleLen], hashKey(secret), nowTS()); err != nil {
		t.Fatal(err)
	}
	s.invalidateKeys()
	stageKey := map[string]string{"Authorization": "Bearer " + secret}
	post := func(path, body string, hdr map[string]string) {
		t.Helper()
		if w := ingestPost(t, s, path, "application/json", body, hdr); w.Code >= 300 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	// the line's own field, then the query, then the key, then nothing
	post("/api/ingest/logs?environment=qa", `[{"message":"own","env":"Production"}]`, stageKey)
	post("/api/ingest/logs?environment=qa", `[{"message":"query"}]`, stageKey)
	post("/api/ingest/logs", `[{"message":"key"}]`, stageKey)
	post("/api/ingest/logs", `[{"message":"none"}]`, withKey)
	l := *s.live()
	l.Config = map[string]string{"ingest_keys": "k1", settingDefaultEnv: "dev"}
	s.liveSet.p.Store(&l)
	post("/api/ingest/logs", `[{"message":"default"}]`, withKey)
	post("/api/ingest/logs", `[{"message":"bad name","environment":"not valid"}]`, withKey)
	ns := time.Now().UnixNano()
	post("/v1/logs", fmt.Sprintf(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"api"}},{"key":"deployment.environment","value":{"stringValue":"old"}},{"key":"deployment.environment.name","value":{"stringValue":"Canary"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"%d","severityNumber":9,"body":{"stringValue":"otlp"}}]}]}]}`, ns), withKey)
	got := map[string]string{}
	for _, row := range logRows(t, s) {
		got[toString(row["message"])] = toString(row["environment"])
	}
	want := map[string]string{"own": "production", "query": "qa", "key": "stage", "none": "", "default": "dev", "bad name": "dev", "otlp": "canary"}
	for msg, env := range want {
		if got[msg] != env {
			t.Errorf("%q stored with %q, want %q", msg, got[msg], env)
		}
	}
	// patterns of one template in two environments are two patterns
	if _, err := s.patternPass(ctx); err != nil {
		t.Fatal(err)
	}
	if n := oneValue(t, s, ctx, `SELECT COUNT(DISTINCT environment) FROM log_patterns`); n != "5" {
		t.Fatalf("pattern environments: %s", n)
	}
}

func TestOTLPResourceEnvironment(t *testing.T) {
	attr := func(k, v string) *commonpb.KeyValue {
		return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
	}
	if r := otlpResourceOf([]*commonpb.KeyValue{attr("deployment.environment", "Stage")}, "fallback"); r.environment != "stage" {
		t.Fatalf("deployment.environment: %q", r.environment)
	}
	if r := otlpResourceOf([]*commonpb.KeyValue{attr("service.name", "api")}, "fallback"); r.environment != "fallback" {
		t.Fatalf("fallback: %q", r.environment)
	}
	if r := otlpResourceOf(nil, ""); r.environment != "" {
		t.Fatalf("none: %q", r.environment)
	}
}

func TestAgentReportEnvironment(t *testing.T) {
	s := envTestServer(t)
	ctx := context.Background()
	at := time.Now().UTC().Format(time.RFC3339)
	storeReport(t, s, &agentapi.Report{Host: "web-1", Service: "shop", Environment: "stage", At: at,
		Samples: []agentapi.Sample{{At: at, Values: map[string]float64{"host_cpu_percent": 12.5}}},
		Events:  []agentapi.Event{{Kind: "sudo", Actor: "root"}}})
	for _, q := range []string{
		`SELECT environment FROM host_inventory WHERE host = 'web-1'`,
		`SELECT environment FROM system_metrics WHERE instance = 'web-1'`,
		`SELECT environment FROM security_events WHERE host = 'web-1'`,
	} {
		if got := oneValue(t, s, ctx, q); got != "stage" {
			t.Errorf("%s: %q", q, got)
		}
	}
}

func TestClientEnvironment(t *testing.T) {
	now := time.Now().UTC()
	rows, err := parseClientBatch([]byte(`{"app":"web","environment":"Stage","events":[{"kind":"custom","name":"x"}]}`), now, "")
	if err != nil || len(rows) != 1 || rows[0].Environment != "stage" {
		t.Fatalf("client batch: %+v %v", rows, err)
	}
	if got := rows[0].values(); len(got) != clientColumnCount || got[clientColumnCount-1] != "stage" {
		t.Fatalf("client row: %v", got)
	}
	q := url.Values{"sid": {"0123456789abcdef0123456789abcdef"}, "app": {"web"}, "environment": {"Production"}, "seq": {"0"}, "start": {"1"}, "end": {"2"}}
	c, _ := parseReplayChunk(q, nil, now)
	if c.env != "production" {
		t.Fatalf("replay chunk: %q", c.env)
	}
}

func TestRemoteWriteEnvironment(t *testing.T) {
	mi := &metricIngest{perName: map[string]map[string]bool{}, dropped: map[string]int64{}, prev: map[string]*metricBaseline{}, promTypes: map[string]string{}}
	pts := mi.promPoints([]promSeries{{labels: map[string]string{"__name__": "queue_depth", "job": "worker", "environment": "Stage", "region": "eu"},
		samples: []promSample{{v: 3, ms: time.Now().UnixMilli()}}}})
	if len(pts) != 1 || pts[0].env != "stage" || pts[0].labels["environment"] != "" || pts[0].labels["region"] != "eu" {
		t.Fatalf("points: %+v", pts)
	}
}

func TestAPIKeyEnvironment(t *testing.T) {
	s := envTestServer(t)
	create := func(body string) (int, map[string]any) {
		r := httptest.NewRequest("POST", "/api/keys", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, &session{UserID: "u", Name: "Ad", Role: "admin"}))
		w := httptest.NewRecorder()
		s.handleCreateKey(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	code, out := create(`{"name":"stage api","scope":"server","environment":" Stage "}`)
	if code != http.StatusCreated || out["key"].(map[string]any)["environment"] != "stage" {
		t.Fatalf("create: %d %v", code, out)
	}
	if k, ok := s.ingestKeyFor(toString(out["secret"]), "server"); !ok || k.Environment != "stage" {
		t.Fatalf("key lookup: %+v %v", k, ok)
	}
	if code, out := create(`{"name":"bad","scope":"server","environment":"not valid"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid name accepted: %d %v", code, out)
	}
	if code, out := create(`{"name":"reader","scope":"read","environment":"stage"}`); code != http.StatusBadRequest {
		t.Fatalf("environment on a read key accepted: %d %v", code, out)
	}
	if code, out := create(`{"name":"plain","scope":"server"}`); code != http.StatusCreated || out["key"].(map[string]any)["environment"] != nil {
		t.Fatalf("no environment: %d %v", code, out)
	}
}

func TestEnvironmentRewrite(t *testing.T) {
	f := rowFilter{env: "stage"}
	for in, want := range map[string]string{
		`SELECT COUNT(*) FROM api_logs WHERE status >= 500`:    `SELECT COUNT(*) FROM (SELECT * FROM api_logs WHERE environment = 'stage') api_logs WHERE status >= 500`,
		`SELECT * FROM host_processes p`:                       `SELECT * FROM (SELECT * FROM host_processes WHERE host IN (SELECT host FROM host_inventory WHERE environment = 'stage')) p`,
		`SELECT * FROM security_events`:                        `SELECT * FROM (SELECT * FROM security_events WHERE (environment = 'stage' OR environment IS NULL)) security_events`,
		`SELECT * FROM alert_rules`:                            `SELECT * FROM alert_rules`,
		`SELECT * FROM visionary_users`:                        `SELECT * FROM visionary_users`,
		`SELECT * FROM main.api_logs`:                          `SELECT * FROM main.api_logs`,
		`DELETE FROM api_logs WHERE id = ?`:                    `DELETE FROM api_logs WHERE id = ?`,
		`SELECT 1 FROM rollup_system WHERE bucket_s = 60`:      `SELECT 1 FROM (SELECT * FROM rollup_system WHERE environment = 'stage') rollup_system WHERE bucket_s = 60`,
		`SELECT 1 FROM replay_chunks WHERE session_id = 'abc'`: `SELECT 1 FROM (SELECT * FROM replay_chunks WHERE session_id IN (SELECT session_id FROM replay_sessions WHERE environment = 'stage')) replay_chunks WHERE session_id = 'abc'`,
	} {
		got, err := f.rewrite(in, false)
		if err != nil || got != want {
			t.Errorf("%s\n got %s (%v)\nwant %s", in, got, err, want)
		}
	}
	// an unrestricted person's own SQL may name any table: the environment never restricts
	if _, err := f.rewrite(`SELECT * FROM visionary_users`, true); err != nil {
		t.Fatalf("untrusted SQL refused by the environment filter: %v", err)
	}
	both := rowFilter{sc: &wsScope{d: sdk.SQLite, patterns: []string{"web"}}, env: "stage"}
	got, err := both.rewrite(`SELECT 1 FROM api_logs`, true)
	if want := `SELECT 1 FROM (SELECT * FROM api_logs WHERE ((service IN ('web'))) AND environment = 'stage') api_logs`; err != nil || got != want {
		t.Fatalf("workspace and environment:\n got %s (%v)\nwant %s", got, err, want)
	}
	if _, err := both.rewrite(`SELECT * FROM visionary_users`, true); err == nil {
		t.Fatal("the workspace must still refuse tables outside it")
	}
}

func TestEnvironmentFilterAndList(t *testing.T) {
	s := envTestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	add := func(at time.Time, env any, n int) {
		t.Helper()
		for range n {
			if err := s.db.Exec(ctx, `INSERT INTO api_logs (request_id, created_at, method, path, route, status, duration_ms, service, environment) VALUES ('r', ?, 'GET', '/pay', '/pay', 200, 20, 'api', ?)`,
				at.Format(tsLayout), env); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(now.Add(-time.Minute), "stage", 6)
	add(now.Add(-time.Minute), "production", 12)
	add(now.Add(-time.Minute), nil, 1)
	add(now.Add(-40*24*time.Hour), "retired", 1)
	at := now.Format(time.RFC3339)
	storeReport(t, s, &agentapi.Report{Host: "db-1", Environment: "infra", At: at, Processes: []agentapi.Process{{PID: 1, Name: "postgres"}}})
	storeReport(t, s, &agentapi.Report{Host: "web-1", Environment: "stage", At: at, Processes: []agentapi.Process{{PID: 2, Name: "nginx"}}})

	stage := withEnvironment(ctx, "stage")
	for q, want := range map[string][2]string{
		`SELECT COUNT(*) FROM api_logs`:                  {"20", "6"},
		`SELECT COUNT(*) FROM host_processes`:            {"2", "1"},
		`SELECT COUNT(*) FROM host_inventory`:            {"2", "1"},
		`SELECT COUNT(*) FROM api_logs a WHERE a.id > 0`: {"20", "6"},
	} {
		if all, one := oneValue(t, s, ctx, q), oneValue(t, s, stage, q); all != want[0] || one != want[1] {
			t.Errorf("%s: %s in all, %s in stage; want %s and %s", q, all, one, want[0], want[1])
		}
	}
	if scopeFrom(stage) != nil {
		t.Fatal("an environment must not look like a workspace restriction")
	}
	if !filtered(stage) || filtered(ctx) || filterKey(stage) == filterKey(ctx) || environmentFrom(unscoped(stage)) != "" {
		t.Fatal("cache keys and background work must tell an environment from none")
	}

	get := func(path, cookie string) map[string]any {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: environmentCookie, Value: cookie})
		}
		w := httptest.NewRecorder()
		h := s.handleEnvironments
		if path == "/api/alerts/meta" {
			h = s.handleAlertsMeta
		}
		s.serveAs(w, r, localSession, h)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, cookie := range []string{"", "stage", "not valid"} {
		out := get("/api/environments", cookie)
		want := ""
		if cookie == "stage" {
			want = cookie
		}
		if fmt.Sprint(out["environments"]) != "[infra production stage]" || out["selected"] != want || out["unset"] != true {
			t.Fatalf("cookie %q: %v", cookie, out)
		}
	}
	// the cookie reaches every query of a request
	if out := get("/api/alerts/meta", "stage"); fmt.Sprint(out["environments"]) != "[infra production stage]" {
		t.Fatalf("alerts meta: %v", out["environments"])
	}
	rule := func(env string) alertRule {
		return alertRule{ID: 1, Name: "5xx", Kind: "threshold", Spec: ruleSpec{Metric: "requests_per_min", Op: ">", Threshold: 0, Window: "5m", Scope: alertScope{Environment: env}}}
	}
	count := func(c context.Context, env string) float64 {
		t.Helper()
		obs, err := s.observe(c, rule(env), now)
		if err != nil || len(obs) != 1 || obs[0].Value == nil {
			t.Fatalf("observe %q: %+v %v", env, obs, err)
		}
		if (env != "") != strings.Contains(obs[0].Message, "Environment: "+env+".") {
			t.Fatalf("message of %q: %s", env, obs[0].Message)
		}
		return *obs[0].Value
	}
	all, prod := count(ctx, ""), count(ctx, "production")
	if all <= prod || prod <= 0 || count(ctx, "stage") >= prod {
		t.Fatalf("rule counts: all %v, production %v", all, prod)
	}
	// a rule reads its own environment, not the one the person previewing it has selected
	if got := count(stage, "production"); got != prod {
		t.Fatalf("previewed under stage: %v, want %v", got, prod)
	}
	if got := count(stage, ""); got != all {
		t.Fatalf("rule for every environment previewed under stage: %v, want %v", got, all)
	}
}

func TestEnvironmentScopes(t *testing.T) {
	s := envTestServer(t)
	if err := checkScope(alertScope{Environment: "stage"}); err != nil {
		t.Fatal(err)
	}
	if err := checkScope(alertScope{Environment: "Stage"}); err == nil {
		t.Fatal("an unnormalised environment was accepted")
	}
	if got := describeScope(alertScope{Service: "api", Environment: "stage"}, ""); got != " (service api, environment stage)" {
		t.Fatalf("scope text: %q", got)
	}
	sql, err := renderVariables(`SELECT 1 FROM api_logs WHERE 1 = 1{{filter.environment}}`, map[string]string{"environment": "stage"})
	if err != nil || sql != `SELECT 1 FROM api_logs WHERE 1 = 1 AND environment = 'stage'` {
		t.Fatalf("dashboard variable: %s %v", sql, err)
	}
	if _, err := renderVariables(`SELECT {{var.environment}}`, map[string]string{"environment": "x' OR 1"}); err == nil {
		t.Fatal("a quote passed the environment variable")
	}
	env, none := "stage", ""
	d := dataRequest{Environment: &env}
	if cond, args, ok := d.where(dataTable{"api_logs", true}); !ok || cond != "COALESCE(environment, '') = ?" || args[0] != "stage" {
		t.Fatalf("delete filter: %s %v %v", cond, args, ok)
	}
	if _, _, ok := d.where(dataTable{"uptime_results", false}); ok {
		t.Fatal("a table without the column must be left alone when an environment is chosen")
	}
	if cond, _, ok := (dataRequest{Environment: &none}).where(dataTable{"replay_chunks", false}); !ok || !strings.Contains(cond, "replay_sessions") {
		t.Fatalf("replay chunks go with their sessions: %s", cond)
	}
	fields := s.q.ruleSources()
	for _, src := range []string{"requests", "logs", "events"} {
		if fields[src].fields["environment"] == "" {
			t.Errorf("security rules on %s can't group by environment", src)
		}
	}
	var hasLabel bool
	for _, b := range s.promBuiltins() {
		for _, l := range b.labels {
			hasLabel = hasLabel || l[0] == "environment"
		}
	}
	if !hasLabel {
		t.Fatal("PromQL built-ins have no environment label")
	}
}

func TestDeleteOneEnvironment(t *testing.T) {
	s := envTestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for i, env := range []any{"stage", "stage", "production", nil} {
		if err := s.db.Exec(ctx, `INSERT INTO api_logs (request_id, created_at, method, path, route, status, duration_ms, environment) VALUES (?, ?, 'GET', '/pay', '/pay', 200, 20, ?)`,
			fmt.Sprint("r", i), now.Format(tsLayout), env); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest("POST", "/api/data/delete", strings.NewReader(`{"kinds":["requests","uptime"],"environment":"Stage"}`))
	r.Header.Set("Content-Type", "application/json")
	// the person's selected environment must not change what is deleted
	r = r.WithContext(withEnvironment(context.WithValue(r.Context(), sessionKey{}, &session{UserID: "u", Name: "Ad", Role: "admin"}), "production"))
	w := httptest.NewRecorder()
	s.handleDataDelete(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"rows":2`) || !strings.Contains(w.Body.String(), "not kept per environment") {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if left := oneValue(t, s, ctx, `SELECT COUNT(*) FROM api_logs`); left != "2" {
		t.Fatalf("rows left: %s", left)
	}
}
