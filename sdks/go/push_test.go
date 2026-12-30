package visionary

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPushURL(t *testing.T) {
	for raw, want := range map[string]string{
		"visionary://vis_k@vis.example.com":                                  "https://vis.example.com/api/ingest/push",
		"visionary://vis_k@vis.example.com:8443/base/":                       "https://vis.example.com:8443/base/api/ingest/push",
		"visionary://vis_k@localhost:8090?environment=stage":                 "http://localhost:8090/api/ingest/push",
		"visionary://vis_k@127.0.0.1:8090":                                   "http://127.0.0.1:8090/api/ingest/push",
		"visionary://vis_k@[::1]:8090":                                       "http://[::1]:8090/api/ingest/push",
		"visionary://vis_k@visionary:8090?tls=off":                           "http://visionary:8090/api/ingest/push",
		"visionary://vis_k@localhost:8090?tls=on":                            "https://localhost:8090/api/ingest/push",
		"VISIONARY://vis_k@localhost.example.com?environment=eu&unknown=yes": "https://localhost.example.com/api/ingest/push",
	} {
		p, err := newPushStore(raw, nil)
		if err != nil || p.base != want || p.key != "vis_k" {
			t.Errorf("%s: %+v %v, want %s", raw, p, err, want)
		}
	}
	for _, raw := range []string{"visionary://", "visionary://host", "visionary://vis_secret@", "visionary://vis_secret@h:port", "visionary://vis_secret@h?tls=maybe", "visionary://vis_secret@h?environment=pre%20prod"} {
		if _, err := newPushStore(raw, nil); err == nil || strings.Contains(err.Error(), "vis_secret") {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

type pushServer struct {
	mu     sync.Mutex
	bodies []string
	paths  []string
	fail   []int
	auth   string
}

func (s *pushServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auth = r.Header.Get("Authorization")
	s.paths = append(s.paths, r.Method+" "+strings.TrimPrefix(r.URL.RequestURI(), pushPath))
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		b, _ := io.ReadAll(zr)
		s.bodies = append(s.bodies, string(b))
	}
	if len(s.fail) > 0 {
		code := s.fail[0]
		s.fail = s.fail[1:]
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"error":"No"}`))
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/claim"):
		_, _ = w.Write([]byte(`{"claimed":true}`))
	case strings.HasSuffix(r.URL.Path, "/explain"):
		_, _ = w.Write([]byte(`{"pending":[{"id":7,"target":"postgres/app","statement":"SELECT 1"}]}`))
	case strings.HasSuffix(r.URL.Path, "/settings"):
		_, _ = w.Write([]byte(`{"settings":[["requests.skip","[\"/health\"]"]]}`))
	default:
		_, _ = w.Write([]byte(`{"written":1,"rejected":0}`))
	}
}

func (s *pushServer) seen() (paths, bodies []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.paths...), append([]string{}, s.bodies...)
}

func pushTo(t *testing.T, h http.Handler) *pushStore {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	p, err := newPushStore("visionary://vis_k@"+strings.TrimPrefix(ts.URL, "http://"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPushBatch(t *testing.T) {
	s := &pushServer{}
	p := pushTo(t, s)
	err := p.batch(context.Background(), []stmt{
		{sql: insertRowsSQL("spans", []string{"a", "b"}, 2), args: []any{"x", 1, nil, 2.5}},
		{sql: insertSQL("errors", []string{"a"}, false), args: []any{"e"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"tables":[{"table":"spans","columns":["a","b"],"rows":[["x",1],[null,2.5]]},{"table":"errors","columns":["a"],"rows":[["e"]]}]}`
	if _, b := s.seen(); len(b) != 1 || b[0] != want || s.auth != "Bearer vis_k" {
		t.Fatalf("%q %q", s.auth, b)
	}
}

func TestPushSplitsLargeBatches(t *testing.T) {
	s := &pushServer{}
	p := pushTo(t, s)
	big := strings.Repeat("a", 1500<<10)
	if err := p.batch(context.Background(), []stmt{{sql: insertRowsSQL("app_logs", []string{"m"}, 5), args: []any{big, big, big, big, big}}}); err != nil {
		t.Fatal(err)
	}
	_, bodies := s.seen()
	rows := 0
	for _, b := range bodies {
		var got struct{ Tables []pushTableRows }
		if err := json.Unmarshal([]byte(b), &got); err != nil || len(b) > pushMaxJSON+1000 {
			t.Fatal(len(b), err)
		}
		rows += len(got.Tables[0].Rows)
	}
	if len(bodies) != 3 || rows != 5 {
		t.Fatalf("%d requests, %d rows", len(bodies), rows)
	}
}

func TestPushReads(t *testing.T) {
	s := &pushServer{}
	p := pushTo(t, s)
	ctx := context.Background()
	rows, err := p.rows(ctx, "SELECT name, value FROM visionary_settings WHERE name LIKE 'requests.%'")
	if err != nil || len(rows) != 1 || rows[0][0] != "requests.skip" {
		t.Fatal(rows, err)
	}
	rows, err = p.rows(ctx, "SELECT value FROM visionary_settings WHERE name = 'ratelimit.version'")
	if err != nil || len(rows) != 1 || len(rows[0]) != 1 {
		t.Fatal(rows, err)
	}
	rows, err = p.rows(ctx, "SELECT id, target, statement FROM explain_requests WHERE status = 'pending' ORDER BY id LIMIT 5")
	if err != nil || strings.Join(rows[0], "|") != "7|postgres/app|SELECT 1" {
		t.Fatal(rows, err)
	}
	n, err := p.execChanges(ctx, `UPDATE explain_requests SET status = 'running', claimed_by = ? WHERE id = ? AND status = 'pending'`, "me", int64(7))
	if n != 1 || err != nil {
		t.Fatal(n, err)
	}
	_, _ = p.execChanges(ctx, `UPDATE explain_requests SET status = ?, plan = ?, error = ?, finished_at = ? WHERE id = ?`, "done", "P", "", "t", int64(7))
	if n, err := p.execChanges(ctx, dialectPush.purgeSQL("spans"), "x"); n != 0 || err != nil {
		t.Fatal("a delete must do nothing", n, err)
	}
	paths, bodies := s.seen()
	if got := strings.Join(paths, "\n"); got != "GET /settings?prefix=requests.\nGET /settings?name=ratelimit.version\nGET /explain\nPOST /explain/7/claim\nPOST /explain/7/result" {
		t.Fatal(got)
	}
	if bodies[1] != `{"error":"","instance":"me","plan":"P","status":"done"}` {
		t.Fatal(bodies[1])
	}
}

func TestPushRetry(t *testing.T) {
	for status, again := range map[int]bool{400: false, 401: false, 413: false, 301: false, 404: false, 429: true, 503: true, 502: true} {
		if _, got := pushRetry(&pushError{status: status}, 1); got != again {
			t.Errorf("%d: retry %v", status, got)
		}
	}
	if d, ok := pushRetry(errors.New("connection refused"), 9); !ok || d != 10*time.Second {
		t.Error(d, ok)
	}
	if d, _ := pushRetry(&pushError{status: 429, retryAfter: 5 * time.Second}, 1); d != 5*time.Second {
		t.Error(d)
	}
}

func TestPushAgent(t *testing.T) {
	s := &pushServer{fail: []int{503}}
	ts := httptest.NewServer(s)
	defer ts.Close()
	t.Setenv("VISIONARY_ENVIRONMENT", "production")
	t.Setenv("VISIONARY_DATABASE_URL", "visionary://vis_k@"+strings.TrimPrefix(ts.URL, "http://")+"?environment=stage")
	cfg := FromEnv()
	cfg.Logger = slog.New(slog.DiscardHandler)
	cfg.System.Enabled, cfg.ProfileOff, cfg.PackagesOff, cfg.Release = false, true, true, ""
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if a.cfg.Environment != "stage" {
		t.Fatalf("the URL's environment must win: %s", a.cfg.Environment)
	}
	s.mu.Lock()
	s.fail = nil
	s.mu.Unlock()
	a.Start(context.Background())
	h := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/things", nil))
	s.mu.Lock()
	s.fail = []int{503} // whatever comes next, a retry must bring the row through
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a.Close(ctx)
	if st := a.WriterStats(); st.Written != 1 || st.Dropped != 0 {
		t.Fatalf("%+v", st)
	}
	_, bodies := s.seen()
	if all := strings.Join(bodies, "\n"); !strings.Contains(all, `"/things"`) || !strings.Contains(all, `"stage"`) {
		t.Fatal(all)
	}
}
