package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func traceTestServer(t *testing.T) (*Server, time.Time) {
	t.Helper()
	s := newTestServer(t, "traces.db", nil)
	t.Cleanup(func() { _ = s.db.Close() })
	ctx := context.Background()
	old := `CREATE TABLE api_logs (id INTEGER PRIMARY KEY AUTOINCREMENT, request_id TEXT NOT NULL, created_at TEXT NOT NULL,
    method TEXT NOT NULL, path TEXT NOT NULL, route TEXT, query TEXT, status INTEGER NOT NULL, duration_ms REAL NOT NULL,
    ip TEXT, user_agent TEXT, user_id INTEGER, user_handle TEXT, user_role TEXT, request_headers TEXT,
    request_content_type TEXT, request_body TEXT, request_body_truncated INTEGER NOT NULL DEFAULT 0,
    request_size INTEGER NOT NULL DEFAULT 0, response_content_type TEXT, response_body TEXT,
    response_body_truncated INTEGER NOT NULL DEFAULT 0, response_size INTEGER NOT NULL DEFAULT 0, error_code TEXT, error_key TEXT);
CREATE TABLE spans (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT NOT NULL, request_id TEXT, service TEXT,
    instance TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL, target TEXT, detail TEXT, offset_ms REAL,
    duration_ms REAL NOT NULL, status TEXT NOT NULL, error TEXT, row_count INTEGER)`
	if onSharedTestDatabase() {
		old = ""
	}
	if err := s.db.ExecScript(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := s.Init(ctx); err != nil {
		t.Fatal(err)
	}

	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	ts := func(ms int) string { return at.Add(time.Duration(ms) * time.Millisecond).Format(tsLayout) }
	const tid = "4bf92f3577b34da6a3ce929d0e0e4736"
	exec := func(q string, args ...any) {
		t.Helper()
		if err := s.db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	req := `INSERT INTO api_logs (request_id, created_at, method, path, route, status, duration_ms, service, trace_id, span_id, parent_span_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	span := `INSERT INTO spans (created_at, request_id, service, instance, kind, name, target, offset_ms, duration_ms, status, trace_id, span_id, parent_span_id)
VALUES (?, ?, ?, 'i', ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	exec(req, "r1", ts(0), "POST", "/checkout", "/checkout", 200, 120.0, "shop", tid, "a000000000000001", nil)
	exec(span, ts(10), "r1", "shop", "http", "GET stock:8080", "stock:8080", 10.0, 60.0, "ok", tid, "a000000000000002", "a000000000000001")
	exec(span, ts(80), "r1", "shop", "http", "POST api.stripe.com", "api.stripe.com", 80.0, 30.0, "error", tid, "a000000000000003", "a000000000000001")
	exec(req, "r2", ts(15), "GET", "/stock/1", "/stock/{id}", 503, 50.0, "stock", tid, "b000000000000001", "a000000000000002")
	exec(span, ts(20), "r2", "stock", "db", "SELECT items", "postgresql/stock", 5.0, 20.0, "ok", tid, "b000000000000002", "b000000000000001")
	exec(`INSERT INTO errors (created_at, service, instance, request_id, type, message, fingerprint, handled) VALUES (?, 'stock', 'i', 'r2', 'Timeout', 'db slow', 'fp1', 0)`, ts(60))
	exec(`INSERT INTO api_logs (request_id, created_at, method, path, status, duration_ms) VALUES ('old', ?, 'GET', '/', 200, 5)`, ts(1))
	return s, at
}

func TestTraceViews(t *testing.T) {
	s, at := traceTestServer(t)
	rng := "?from=" + at.Add(-time.Hour).Format(time.RFC3339) + "&to=" + at.Add(time.Hour).Format(time.RFC3339)

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/traces/4bf92f3577b34da6a3ce929d0e0e4736", nil)
	r.SetPathValue("trace_id", "4bf92f3577b34da6a3ce929d0e0e4736")
	s.handleTrace(w, r)
	var tr struct {
		Requests, Spans, Errors Result
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(tr.Requests.Rows) != 2 || len(tr.Spans.Rows) != 3 || len(tr.Errors.Rows) != 1 {
		t.Fatalf("trace: %d requests, %d spans, %d errors", len(tr.Requests.Rows), len(tr.Spans.Rows), len(tr.Errors.Rows))
	}

	w = httptest.NewRecorder()
	s.handleTraceSearch(w, httptest.NewRequest("GET", "/api/traces"+rng+"&service=stock&errors=1", nil))
	var found Result
	if err := json.Unmarshal(w.Body.Bytes(), &found); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(found.Rows) != 1 {
		t.Fatalf("search: %v", found.Rows)
	}
	row := map[string]any{}
	for i, c := range found.Columns {
		row[c] = found.Rows[0][i]
	}
	if row["route"] != "/checkout" || row["service"] != "shop" || toInt(row["requests"]) != 2 || toInt(row["spans"]) != 3 || toInt(row["errors"]) != 2 || toFloat(row["duration_ms"]) != 120 {
		t.Fatalf("summary %v", row)
	}
	if svcs, _ := row["services"].([]any); len(svcs) != 2 {
		t.Fatalf("services %v", row["services"])
	}
	w = httptest.NewRecorder()
	s.handleTraceSearch(w, httptest.NewRequest("GET", "/api/traces"+rng+"&min_ms=500", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &found); err != nil || len(found.Rows) != 0 {
		t.Fatalf("min_ms: %s", w.Body)
	}

	w = httptest.NewRecorder()
	s.handleServiceMap(w, httptest.NewRequest("GET", "/api/traces/map"+rng, nil))
	var m struct {
		Nodes []mapNode
		Edges []mapEdge
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	edges := map[string]mapEdge{}
	for _, e := range m.Edges {
		edges[e.Source+">"+e.Target] = e
	}
	if e := edges["service:shop>service:stock"]; e.Calls != 1 || e.Errors != 1 || e.P95 == nil || *e.P95 != 60 {
		t.Fatalf("shop>stock %+v in %v", e, m.Edges)
	}
	if e := edges["service:shop>http:api.stripe.com"]; e.Calls != 1 || e.ErrorRate != 100 {
		t.Fatalf("stripe %+v", e)
	}
	if e := edges["service:stock>db:postgresql/stock"]; e.Calls != 1 {
		t.Fatalf("db %+v", e)
	}
	if _, ok := edges["service:shop>http:stock:8080"]; ok || len(m.Edges) != 3 {
		t.Fatalf("a call a traced service answered is not external: %v", m.Edges)
	}
}

func TestTraceSearchPages(t *testing.T) {
	s, at := traceTestServer(t)
	// Two requests a trace, minutes apart, so traces straddle the search windows
	for i := range 119 {
		for _, ago := range []time.Duration{time.Duration(i) * time.Minute, time.Duration(i+9) * time.Minute} {
			if err := s.db.Exec(context.Background(), `INSERT INTO api_logs (request_id, created_at, method, path, status, duration_ms, trace_id)
VALUES (?, ?, 'GET', '/p', 200, 5, ?)`, fmt.Sprintf("p%d-%s", i, ago), at.Add(-ago).Format(tsLayout), fmt.Sprintf("%032x", i+1)); err != nil {
				t.Fatal(err)
			}
		}
	}
	rng := "?from=" + at.Add(-6*time.Hour).Format(time.RFC3339) + "&to=" + at.Add(time.Hour).Format(time.RFC3339)
	seen := map[string]bool{}
	for page, want := range []int{50, 50, 20} {
		w := httptest.NewRecorder()
		s.handleTraceSearch(w, httptest.NewRequest("GET", fmt.Sprintf("/api/traces%s&page=%d", rng, page), nil))
		var got Result
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if len(got.Rows) != want || got.Truncated != (page < 2) {
			t.Fatalf("page %d: %d rows, truncated %v", page, len(got.Rows), got.Truncated)
		}
		for _, row := range got.Rows {
			id := toString(row[0])
			if seen[id] {
				t.Fatalf("page %d repeats %s", page, id)
			}
			seen[id] = true
		}
	}
}

func TestTraceCacheSharesNearbyAsks(t *testing.T) {
	s := &Server{}
	runs := 0
	h := s.traceCached(func(w http.ResponseWriter, r *http.Request) {
		runs++
		writeJSON(w, http.StatusOK, map[string]string{"to": r.URL.Query().Get("to")})
	})
	ask := func(to string) string {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("GET", "/api/traces/map?from=2026-11-18T09:00:01Z&to="+to, nil))
		return w.Body.String()
	}
	a, b := ask("2026-11-18T10:00:02Z"), ask("2026-11-18T10:00:09Z")
	if runs != 1 || a != b || !strings.Contains(a, "10:00:00Z") {
		t.Fatalf("runs %d, answers %q %q", runs, a, b)
	}
	ask("2026-11-18T10:00:31Z")
	if runs != 2 {
		t.Fatalf("a later range reused the answer: runs %d", runs)
	}
}

func TestServiceMapFromRollups(t *testing.T) {
	s, at := traceTestServer(t)
	ctx := context.Background()
	rt := &rollupRuntime{s: s, spans: map[string]rollupSpan{}}
	rollupRuntimes.Store(s, rt)
	t.Cleanup(func() { rollupRuntimes.Delete(s) })
	low, high := at.Truncate(time.Minute).Add(-time.Hour), at.Truncate(time.Minute).Add(time.Minute)
	for kind, tbl := range map[string]rollupTable{"requests": requestsTable(s.apdex(), nil), "edges": edgesTable(nil)} {
		if err := rt.build(ctx, tbl, 60, 0, low, high); err != nil {
			t.Fatal(kind, err)
		}
		rt.spans[spanName(kind, 60)] = rollupSpan{low.Format(tsLayout), high.Format(tsLayout)}
	}
	tr := timeRange{From: low, To: low.Add(2 * time.Hour), Bucket: 300}

	sv, in, ex, ok := s.serviceMapRollup(ctx, tr)
	if !ok {
		t.Fatal("rollups not used")
	}
	rsv, rin, rex, err := s.serviceMapRaw(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(buildServiceMap(tr, sv, in, ex))
	want, _ := json.Marshal(buildServiceMap(tr, rsv, rin, rex))
	if string(got) != string(want) || !strings.Contains(string(got), `"source":"service:shop","target":"service:stock"`) {
		t.Fatalf("rollup map\n%s\nraw map\n%s", got, want)
	}
}

func TestServiceMapExtras(t *testing.T) {
	s, at := traceTestServer(t)
	ctx := context.Background()
	rng := "from=" + at.Add(-time.Hour).Format(time.RFC3339) + "&to=" + at.Add(time.Hour).Format(time.RFC3339)
	get := func(h http.HandlerFunc, path string, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}

	var m struct {
		Edges    []mapEdge `json:"edges"`
		Previous struct {
			Edges []mapEdge `json:"edges"`
		} `json:"previous"`
	}
	get(s.handleServiceMap, "/api/traces/map?compare=1&"+rng, &m)
	if len(m.Edges) == 0 || len(m.Previous.Edges) != 0 {
		t.Fatalf("compare: %+v", m)
	}

	var edge struct {
		Series, Routes Result
	}
	get(s.handleMapEdge, "/api/traces/map/edge?src=shop&kind=service&dst=stock&"+rng, &edge)
	if len(edge.Series.Rows) != 1 || toInt(edge.Series.Rows[0][1]) != 1 || toInt(edge.Series.Rows[0][2]) != 1 ||
		len(edge.Routes.Rows) != 1 || edge.Routes.Rows[0][0] != "/stock/{id}" {
		t.Fatalf("edge: %+v", edge)
	}

	var series struct {
		Edges map[string][][3]float64 `json:"edges"`
	}
	get(s.handleMapSeries, "/api/traces/map/series?"+rng, &series)
	if pts := series.Edges["service:shop>service:stock"]; len(pts) != 1 || pts[0][1] != 1 || pts[0][2] != 1 {
		t.Fatalf("series: %+v", series.Edges)
	}

	var svc struct {
		Trend, Routes, Errors Result
	}
	get(s.handleMapService, "/api/traces/map/service?name=stock&"+rng, &svc)
	if len(svc.Trend.Rows) != 1 || len(svc.Routes.Rows) != 1 || len(svc.Errors.Rows) != 1 {
		t.Fatalf("service: %+v", svc)
	}

	if err := s.db.Exec(ctx, `INSERT INTO releases (created_at, service, instance, version) VALUES (?, 'stock', 'i', 'v2')`, at.Format(tsLayout)); err != nil {
		t.Fatal(err)
	}
	var ov struct {
		Services map[string]mapHealth `json:"services"`
	}
	get(s.handleMapOverlay, "/api/traces/map/overlay?services=stock,shop&"+rng, &ov)
	if d := ov.Services["stock"].Deploys; len(d) != 1 || d[0].Version != "v2" {
		t.Fatalf("overlay: %+v", ov)
	}

	m5, _ := s.metricByID("edge_error_rate")
	q, args := s.valueSQL(m5, alertScope{Service: "shop", Callee: "stock"}, timeSpan{at.Add(-time.Minute), at.Add(time.Minute)}, false)
	res, err := s.db.Query(ctx, q, args...)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 || toFloat(res.Rows[0][1]) != 100 {
		t.Fatalf("edge error rate: %v", res.Rows)
	}
}
