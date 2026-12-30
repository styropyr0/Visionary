package analytics

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/styropyr0/visionary/sdks/go"
)

func pushKey(t *testing.T, s *Server, scope, env string) string {
	t.Helper()
	secret, err := newKeySecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec(context.Background(), `INSERT INTO visionary_api_keys (name, scope, prefix, key_hash, created_by, created_at, environment) VALUES (?, ?, ?, ?, 'test', ?, NULLIF(?, ''))`,
		scope+env, scope, secret[:keyVisibleLen], hashKey(secret), nowTS(), env); err != nil {
		t.Fatal(err)
	}
	s.invalidateKeys()
	return secret
}

func pushCall(s *Server, method, path, key, body string, zip bool) (int, map[string]any) {
	var b bytes.Buffer
	if zip {
		zw := gzip.NewWriter(&b)
		_, _ = zw.Write([]byte(body))
		_ = zw.Close()
	} else {
		b.WriteString(body)
	}
	r := httptest.NewRequest(method, "/api/ingest/push"+path, &b)
	r.Header.Set("Content-Type", "application/json")
	if zip {
		r.Header.Set("Content-Encoding", "gzip")
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func pushServer(t *testing.T) *Server {
	t.Helper()
	s := envTestServer(t)
	return s
}

func pushCount(t *testing.T, s *Server, q string, args ...any) int64 {
	t.Helper()
	res, err := s.db.Query(context.Background(), q, args...)
	if err != nil {
		t.Fatal(err)
	}
	return toInt(res.Rows[0][0])
}

const pushSpans = `{"tables":[{"table":"spans","columns":["created_at","request_id","service","environment","instance","kind","name","offset_ms","duration_ms","status","row_count","from_the_future"],
"rows":[["2026-12-30T10:00:00.000Z","r1","api","production","i","db","SELECT a",0,1.5,"ok",3,"x"],
["2026-12-30 10:00:00","r2","api","production","i","db","bad time",0,1,"ok",1,"x"],
["2026-12-30T10:00:00.000Z","r3","api","production","i","db",null,0,1,"ok",1,"x"]]},
{"table":"visionary_users","columns":["created_at"],"rows":[["2026-12-30T10:00:00.000Z"]]}]}`

func TestPushRows(t *testing.T) {
	s := pushServer(t)
	key := pushKey(t, s, "push", "stage")
	for i, zip := range []bool{true, false} { // the second is a retry of the same body
		code, out := pushCall(s, "POST", "/rows", key, pushSpans, zip)
		if code != 200 || out["written"] != 1.0 || out["rejected"] != 3.0 {
			t.Fatalf("push %d: %d %v", i, code, out)
		}
	}
	if n := pushCount(t, s, `SELECT COUNT(*) FROM spans`); n != 1 {
		t.Fatalf("a retried push was stored %d times", n)
	}
	if n := pushCount(t, s, `SELECT COUNT(*) FROM spans WHERE environment = 'stage' AND service = 'api' AND row_count = 3 AND name = 'SELECT a'`); n != 1 {
		t.Fatal("the row must be stored under the key's environment")
	}
	// The same rows from another key are other rows
	if code, _ := pushCall(s, "POST", "/rows", pushKey(t, s, "push", "production"), pushSpans, false); code != 200 {
		t.Fatal(code)
	}
	if n := pushCount(t, s, `SELECT COUNT(*) FROM spans WHERE environment = 'production'`); n != 1 {
		t.Fatal(n)
	}
}

func TestPushUserIDs(t *testing.T) {
	s := pushServer(t)
	key := pushKey(t, s, "push", "stage")
	body := `{"tables":[{"table":"api_logs","columns":["request_id","created_at","method","path","status","duration_ms","user_id","request_body"],"rows":[
["a","2026-12-30T10:00:00.000Z","GET","/",200,1,"42","x\u0000y"],["b","2026-12-30T10:00:00.000Z","GET","/",200,1,"3f2a-uuid",null]]}]}`
	if code, out := pushCall(s, "POST", "/rows", key, body, false); code != 200 || out["written"] != 2.0 {
		t.Fatalf("%d %v", code, out)
	}
	if n := pushCount(t, s, `SELECT COUNT(*) FROM api_logs WHERE user_id = '3f2a-uuid' OR request_body = 'xy'`); n != 2 {
		t.Fatal(n)
	}
}

func TestPushKeyLimits(t *testing.T) {
	s := pushServer(t)
	key := pushKey(t, s, "push", "stage")
	for _, bad := range []string{"", "vis_wrong", pushKey(t, s, "server", "stage"), pushKey(t, s, "read", ""), pushKey(t, s, "push", "")} {
		if code, _ := pushCall(s, "POST", "/rows", bad, pushSpans, false); code != http.StatusUnauthorized {
			t.Errorf("key %q: %d", bad, code)
		}
	}
	// A push key is no way into the rest
	r := httptest.NewRequest("GET", "/api/team/keys", nil)
	r.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	s.keyAuthed(w, r, key, func(http.ResponseWriter, *http.Request) { t.Error("the API answered a push key") })
	if w.Code != http.StatusUnauthorized {
		t.Errorf("the API with a push key: %d", w.Code)
	}
	if code, _ := pushCall(s, "POST", "/rows", key, "{", false); code != http.StatusBadRequest {
		t.Errorf("broken body: %d", code)
	}
}

func TestPushSettings(t *testing.T) {
	s := pushServer(t)
	key := pushKey(t, s, "push", "stage")
	for name, value := range map[string]string{"logs.level": "warn", "ratelimit.version": "7", sdk.SystemSetting: "false", "config.smtp_password": "secret"} {
		if err := s.db.Exec(context.Background(), s.q.upsertSetting(), name, value, nowTS()); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		"?prefix=logs.": `[["logs.level","warn"]]`, "?name=ratelimit.version": `[["ratelimit.version","7"]]`,
		"?name=" + sdk.SystemSetting: `[["` + sdk.SystemSetting + `","false"]]`, "?prefix=profile.": `[]`,
	} {
		code, out := pushCall(s, "GET", "/settings"+path, key, "", false)
		got, _ := json.Marshal(out["settings"])
		if code != 200 || string(got) != want {
			t.Errorf("%s: %d %s, want %s", path, code, got, want)
		}
	}
	for _, path := range []string{"", "?prefix=", "?prefix=config.", "?prefix=%25", "?name=config.smtp_password"} {
		if code, out := pushCall(s, "GET", "/settings"+path, key, "", false); code != http.StatusForbidden {
			t.Errorf("%q: %d %v", path, code, out)
		}
	}
}

func TestPushExplain(t *testing.T) {
	s := pushServer(t)
	key, other := pushKey(t, s, "push", "stage"), pushKey(t, s, "push", "production")
	id, err := s.db.InsertID(context.Background(), `INSERT INTO explain_requests (created_at, target, statement, status) VALUES (?, 'postgres/app', 'SELECT 1', 'pending')`, nowTS())
	if err != nil {
		t.Fatal(err)
	}
	_, out := pushCall(s, "GET", "/explain", key, "", false)
	if got, _ := json.Marshal(out["pending"]); !strings.Contains(string(got), `"statement":"SELECT 1"`) {
		t.Fatalf("pending: %s", got)
	}
	at := "/explain/" + strconv.FormatInt(id, 10)
	if _, out := pushCall(s, "POST", at+"/claim", key, `{"instance":"a"}`, false); out["claimed"] != true {
		t.Fatal(out)
	}
	if _, out := pushCall(s, "POST", at+"/claim", other, `{"instance":"a"}`, false); out["claimed"] != false {
		t.Fatal("claimed twice")
	}
	result := `{"instance":"a","status":"done","plan":"Seq Scan","error":""}`
	if code, _ := pushCall(s, "POST", at+"/result", other, result, false); code != http.StatusConflict {
		t.Fatalf("another key answered: %d", code)
	}
	if code, _ := pushCall(s, "POST", at+"/result", key, result, false); code != 200 {
		t.Fatal(code)
	}
	if n := pushCount(t, s, `SELECT COUNT(*) FROM explain_requests WHERE status = 'done' AND plan = 'Seq Scan'`); n != 1 {
		t.Fatal(n)
	}
}

func TestPushKeyNeedsEnvironment(t *testing.T) {
	s := pushServer(t)
	for body, want := range map[string]int{`{"name":"a","scope":"push"}`: 400, `{"name":"a","scope":"push","environment":"stage"}`: 201} {
		r := httptest.NewRequest("POST", "/api/team/keys", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, &session{UserID: "u", Role: "admin"}))
		w := httptest.NewRecorder()
		if s.handleCreateKey(w, r); w.Code != want {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}

// Every dialect's schema must yield every table, and types a push can fill.
func TestPushTables(t *testing.T) {
	for _, d := range []sdk.Dialect{sdk.SQLite, sdk.Postgres, sdk.MySQL} {
		s := &Server{q: sqlDialect{d: d}}
		tables := s.pushTables()
		for _, name := range pushTableNames {
			tb := tables[name]
			if tb == nil {
				t.Fatalf("%s: no %s", d, name)
			}
			for _, must := range []string{"created_at", "environment", "instance"} {
				if _, ok := tb.index[must]; !ok && !(name == "api_logs" && must == "instance") {
					t.Errorf("%s %s: no %s", d, name, must)
				}
			}
			for _, c := range tb.columns {
				if c.kind == "" {
					t.Errorf("%s %s.%s: unknown type", d, name, c.name)
				}
			}
		}
		if i, ok := tables["app_logs"].index["message"]; !ok || !tables["app_logs"].columns[i].required {
			t.Errorf("%s: app_logs.message must be required", d)
		}
	}
	my := (&Server{q: sqlDialect{d: sdk.MySQL}}).pushTables()["api_logs"]
	if v, _ := my.columns[my.index["method"]].value(strings.Repeat("é", 20)); v != strings.Repeat("é", 16) {
		t.Errorf("VARCHAR(16): %v", v)
	}
}

// D1 binds 100 values a statement, so a wide row is an INSERT and an UPDATE.
func TestPushWideD1Rows(t *testing.T) {
	cols, row := []string{}, []any{}
	for i := range 130 {
		cols, row = append(cols, "c"+strconv.Itoa(i)), append(row, i)
	}
	st := otlpInserts(&otlpTable{"system_metrics", cols}, [][]any{row, row}, otlpD1MaxParams, true)
	if len(st) != 4 || st[0].follows || !st[1].follows || len(st[0].Params) != 100 || len(st[1].Params) != 30 || strings.Count(st[1].SQL, "NULLIF") != 30 {
		t.Fatalf("%d statements: %+v", len(st), st)
	}
	if !strings.HasPrefix(st[1].SQL, "UPDATE system_metrics SET c100 = NULLIF(?, ''), c101") || !strings.HasSuffix(st[1].SQL, "WHERE id = last_insert_rowid()") {
		t.Fatal(st[1].SQL)
	}
}

// The real Go SDK against the real server: every row it sends must be taken.
func TestPushFromGoSDK(t *testing.T) {
	s := pushServer(t)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	var logged bytes.Buffer
	cfg := sdk.FromEnv()
	cfg.DatabaseURL = "visionary://" + pushKey(t, s, "push", "stage") + "@" + strings.TrimPrefix(ts.URL, "http://") + "?environment=stage"
	cfg.Service, cfg.Instance, cfg.Release, cfg.PackagesOff = "api", "one", "v1", true
	cfg.System.Interval = 200 * time.Millisecond
	cfg.Logger = slog.New(slog.NewTextHandler(&logged, nil))
	a, err := sdk.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.Start(context.Background())
	a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sdk.SetUser(r.Context(), sdk.User{ID: "u-1"})
		sdk.StartSpan(r.Context(), sdk.KindCache, "GET session")(nil)
		sdk.CaptureError(r.Context(), errors.New("boom"))
		slog.New(sdk.LogHandler(nil)).ErrorContext(r.Context(), "a line")
		w.WriteHeader(500)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/things", nil))
	_ = a.Job(context.Background(), "nightly", func(context.Context) error { return nil })
	sdk.Counter("orders").Add(1)
	time.Sleep(1200 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a.Close(ctx)
	for _, table := range []string{"api_logs", "spans", "errors", "releases", "app_logs", "job_runs", "metrics", "system_metrics"} {
		if n := pushCount(t, s, `SELECT COUNT(*) FROM `+table+` WHERE environment = 'stage' AND service = 'api'`); n == 0 {
			t.Errorf("no rows in %s", table)
		}
	}
	if strings.Contains(logged.String(), "level=WARN") || strings.Contains(logged.String(), "level=ERROR") {
		t.Error(logged.String())
	}
}
