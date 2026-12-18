package analytics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

func TestDBConnectionsAndAgentPoll(t *testing.T) {
	s := securityTestServer(t, map[string]string{"ingest_keys": "agent-key"})
	do := func(method, path, body string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1"
		r.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, &session{UserID: "u", Name: "Ed", Role: "admin"}))
		w := httptest.NewRecorder()
		switch {
		case path == agentapi.DatabasesPath:
			s.handleAgentDatabases(w, r)
		case method == "GET":
			s.handleDBConnList(w, r)
		case method == "DELETE":
			r.SetPathValue("id", path[strings.LastIndex(path, "/")+1:])
			s.handleDBConnDelete(w, r)
		case method == "PUT":
			r.SetPathValue("id", path[strings.LastIndex(path, "/")+1:])
			s.handleDBConnSave(w, r)
		default:
			s.handleDBConnSave(w, r)
		}
		return w
	}
	add := `{"name":"main","url":"postgres://mon:s3cret@localhost:5432/app","host":"db-box"}`
	if w := do("POST", "/api/databases/connections", add); w.Code != 200 {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	// A unix socket and a Docker service name work as well: the agent connects, not the server.
	if w := do("POST", "/api/databases/connections", `{"name":"sock","url":"mysql://mon:pw@/shop?socket=/var/run/mysqld/mysqld.sock","host":"db-box"}`); w.Code != 200 {
		t.Fatalf("socket: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/databases/connections", `{"name":"svc","url":"postgres://mon:pw@postgres:5432/app","host":"db-box"}`); w.Code != 200 {
		t.Fatalf("service name: %d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"name":"main","url":"postgres://m:p@h/db","host":"db-box"}`, 409},
		{`{"name":"x","url":"http://example.com","host":"db-box"}`, 400},
		{`{"name":"x","url":"postgres://m:p@h/db","host":""}`, 400},
		{`{"name":"bad name!","url":"postgres://m:p@h/db","host":"db-box"}`, 400},
	} {
		if w := do("POST", "/api/databases/connections", c.body); w.Code != c.code {
			t.Errorf("%s: %d %s", c.body, w.Code, w.Body)
		}
	}

	w := do("GET", "/api/databases/connections", "")
	if strings.Contains(w.Body.String(), "s3cret") || !strings.Contains(w.Body.String(), "mon@localhost:5432/app") || !strings.Contains(w.Body.String(), `"status":"waiting"`) {
		t.Fatalf("list must hide the password and say it is waiting: %s", w.Body)
	}
	res, err := s.db.Query(context.Background(), `SELECT url FROM db_connections WHERE name = 'main'`)
	if err != nil || strings.Contains(toString(res.Rows[0][0]), "s3cret") || strings.Contains(toString(res.Rows[0][0]), "postgres") {
		t.Fatalf("the URL must be stored sealed: %v %v", res, err)
	}

	if w := do("POST", agentapi.DatabasesPath, `{"host":"db-box"}`); w.Code != 401 {
		t.Fatalf("poll without a key: %d", w.Code)
	}
	w = do("POST", agentapi.DatabasesPath, `{"host":"db-box"}`, "Authorization", "Bearer agent-key")
	var got agentapi.Databases
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Databases) != 3 || got.Version == "" {
		t.Fatalf("poll: %d %s", w.Code, w.Body)
	}
	var main agentapi.DatabaseConn
	for _, d := range got.Databases {
		if d.Name == "main" {
			main = d
		}
	}
	if main.URL != "postgres://mon:s3cret@localhost:5432/app" {
		t.Fatalf("the agent gets the real URL: %+v", main)
	}
	w = do("POST", agentapi.DatabasesPath, `{"host":"other-box"}`, "Authorization", "Bearer agent-key")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Databases) != 0 {
		t.Fatalf("another host's agent must get nothing: %s", w.Body)
	}
	if w := do("GET", "/api/databases/connections", ""); !strings.Contains(w.Body.String(), `"status":"starting"`) {
		t.Fatalf("after the poll it is starting: %s", w.Body)
	}

	// Changing the URL keeps the name; leaving it empty keeps the stored one.
	if w := do("PUT", "/api/databases/connections/1", `{"name":"main","url":"","host":"db-box","error_log":"/var/log/postgresql/pg.log"}`); w.Code != 200 {
		t.Fatalf("edit: %d %s", w.Code, w.Body)
	}
	w = do("POST", agentapi.DatabasesPath, `{"host":"db-box"}`, "Authorization", "Bearer agent-key")
	if !strings.Contains(w.Body.String(), "s3cret") || !strings.Contains(w.Body.String(), "pg.log") {
		t.Fatalf("edit kept the URL: %s", w.Body)
	}
	if w := do("DELETE", "/api/databases/connections/1", ""); w.Code != 200 {
		t.Fatalf("delete: %d", w.Code)
	}
}

func TestDBErrorsEndpoint(t *testing.T) {
	s := securityTestServer(t, nil)
	ctx := context.Background()
	if err := s.db.ExecScript(ctx, `CREATE TABLE IF NOT EXISTS spans (
    id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT NOT NULL, request_id TEXT, service TEXT, instance TEXT NOT NULL,
    kind TEXT NOT NULL, name TEXT NOT NULL, target TEXT, detail TEXT, offset_ms REAL, duration_ms REAL NOT NULL,
    status TEXT NOT NULL, error TEXT, row_count INTEGER)`); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-5 * time.Minute).Format(tsLayout)
	for _, v := range []struct{ detail, errMsg string }{
		{"SELECT * FROM orders WHERE id = ?", `relation "orders" does not exist`},
		{"SELECT * FROM orders WHERE id = ?", `relation "orders" does not exist`},
		{"INSERT INTO users (email) VALUES (?)", `duplicate key value violates unique constraint "users_email_key"`},
		{"ALTER TABLE orders ADD COLUMN note text", `column "note" of relation "orders" already exists`},
	} {
		if err := s.db.Exec(ctx, `INSERT INTO spans (created_at, service, instance, kind, name, target, detail, duration_ms, status, error) VALUES (?, 'shop', 'i', 'db', 'q', 'postgres/app', ?, 3, 'error', ?)`, at, v.detail, v.errMsg); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.db.Exec(ctx, `INSERT INTO app_logs (created_at, service, source, level, severity, message, size) VALUES (?, 'billing', 'sdk', 'error', 17, 'pq: invalid input syntax for type integer: "abc"', 10)`, at); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec(ctx, `INSERT INTO app_logs (created_at, service, source, level, severity, message, size) VALUES (?, 'billing', 'sdk', 'error', 17, 'payment declined', 10)`, at); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec(ctx, `INSERT INTO db_errors (created_at, host, server, engine, level, message, statement) VALUES (?, 'db-box', 'main', 'postgres', 'ERROR', 'deadlock detected', 'UPDATE t SET a = ?')`, at); err != nil {
		t.Fatal(err)
	}

	q := url.Values{"from": {time.Now().Add(-time.Hour).Format(time.RFC3339)}, "to": {time.Now().Add(time.Hour).Format(time.RFC3339)}}
	w := httptest.NewRecorder()
	s.handleDBErrors(w, httptest.NewRequest("GET", "/api/databases/errors?"+q.Encode(), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var out struct {
		Groups []dbErrGroup     `json:"groups"`
		Kinds  []map[string]any `json:"kinds"`
		Total  int              `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	by := map[string]dbErrGroup{}
	for _, g := range out.Groups {
		by[g.Kind+":"+g.Object] = g
	}
	if g := by["missing_object:orders"]; g.Count != 2 || g.Statement == "" || len(g.Services) != 1 || g.Services[0] != "shop" {
		t.Fatalf("the repeated missing table is one group of two: %+v", out.Groups)
	}
	if g := by["missing_object:orders"]; len(g.Timeline) != dbErrBuckets || g.Timeline[13] != 2 || len(g.ByService) != 1 || g.ByService[0] != (dbErrCount{"shop", 2}) {
		t.Fatalf("when and where the group happened: %+v", g)
	}
	if g, ok := by["migration:orders"]; !ok || !strings.Contains(g.Statement, "ALTER TABLE") {
		t.Fatalf("a failed ALTER is a migration problem: %+v", out.Groups)
	}
	if _, ok := by["constraint:users_email_key"]; !ok {
		t.Fatalf("constraint: %+v", out.Groups)
	}
	if _, ok := by["lock:"]; !ok {
		t.Fatalf("the server log's deadlock: %+v", out.Groups)
	}
	typeErr := false
	for _, g := range out.Groups {
		typeErr = typeErr || g.Kind == "type" && g.Sources[0] == "app_log"
		if strings.Contains(g.Title, "payment declined") {
			t.Fatal("a log line that is not a database error must not appear")
		}
	}
	if !typeErr || out.Total != 6 {
		t.Fatalf("type error from the app log; total %d: %+v", out.Total, out.Groups)
	}
	w = httptest.NewRecorder()
	s.handleDBErrors(w, httptest.NewRequest("GET", "/api/databases/errors?kind=lock&"+q.Encode(), nil))
	if !strings.Contains(w.Body.String(), "deadlock") || strings.Contains(w.Body.String(), `"relation`) {
		t.Fatalf("kind filter: %s", w.Body)
	}
}
