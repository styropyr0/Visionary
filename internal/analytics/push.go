package analytics

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"math"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	sdk "github.com/styropyr0/visionary/sdks/go"
)

// Data push: SDKs given a visionary:// URL send the rows they would have
// written to the database here instead (sdks/SPEC.md, "Pushing over HTTP").
// A push key can add rows to the SDK tables, read the settings SDKs follow
// and answer query-plan requests. It cannot read collected data or delete
// anything, and every row gets the key's environment.

const (
	pushMaxBody     = 16 << 20
	pushMaxInFlight = 16
	pushMaxRows     = 50000
	// pushRemember is how long a stored body is known, so its retry is not stored twice.
	pushRemember = 10 * time.Minute
)

type pushColumn struct {
	name     string
	kind     string // int, real or text
	required bool
	chars    int
	bytes    int
}

type pushTable struct {
	columns []pushColumn
	index   map[string]int
}

type pushState struct {
	inflight chan struct{}
	limiter  *rate.Limiter
	tables   map[string]*pushTable

	mu     sync.Mutex
	bodies map[[32]byte]time.Time // zero while the body is being stored
}

var pushStates sync.Map // *Server -> *pushState

func (s *Server) push() *pushState {
	v, ok := pushStates.Load(s)
	if !ok {
		v, _ = pushStates.LoadOrStore(s, &pushState{
			inflight: make(chan struct{}, pushMaxInFlight),
			limiter:  rate.NewLimiter(rate.Limit(s.confInt("push_rate")), 200),
			tables:   s.pushTables(),
			bodies:   map[[32]byte]time.Time{},
		})
	}
	return v.(*pushState)
}

func (s *Server) pushRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/ingest/push/rows", s.pushHandler(s.handlePushRows))
	mux.HandleFunc("GET /api/ingest/push/settings", s.pushHandler(s.handlePushSettings))
	mux.HandleFunc("GET /api/ingest/push/explain", s.pushHandler(s.handlePushExplainList))
	mux.HandleFunc("POST /api/ingest/push/explain/{id}/claim", s.pushHandler(s.handlePushExplainClaim))
	mux.HandleFunc("POST /api/ingest/push/explain/{id}/result", s.pushHandler(s.handlePushExplainResult))
}

var (
	pushTableNames = []string{"api_logs", "system_metrics", "spans", "errors", "releases", "app_packages", "app_logs", "metrics", "job_runs", "profiles", "rate_limit_events"}

	pushCreate = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS (\w+)\s*\((.*)\)`)
	pushColDef = regexp.MustCompile(`(?m)^\s*,?\s*([a-z]\w*)\s+([A-Z]+)(?:\((\d+)\))?([^\n]*)$`)
)

// pushTables reads the columns a push may fill, and what fits in them, from
// the schemas of the database in use.
func (s *Server) pushTables() map[string]*pushTable {
	d := s.q.d
	scripts := []string{d.RequestsSchema(), d.SystemSchema(), d.TelemetrySchema(), d.LogsSchema(), d.MetricsSchema(), d.JobsSchema(), s.q.insightsTables()}
	scripts = append(scripts, s.rateLimitSchema()...)
	out := map[string]*pushTable{}
	for _, script := range scripts {
		for _, st := range sdk.Statements(script) {
			m := pushCreate.FindStringSubmatch(st)
			if m == nil || !slices.Contains(pushTableNames, m[1]) {
				continue
			}
			t := &pushTable{index: map[string]int{}}
			for _, c := range pushColDef.FindAllStringSubmatch(m[2], -1) {
				if c[1] == "id" {
					continue
				}
				col := pushColumn{name: c[1], required: strings.Contains(c[4], "NOT NULL") && !strings.Contains(c[4], "DEFAULT")}
				switch c[2] {
				case "INTEGER", "INT", "BIGINT", "SMALLINT", "TINYINT":
					col.kind = "int"
				case "REAL", "DOUBLE":
					col.kind = "real"
				case "TEXT", "VARCHAR", "MEDIUMTEXT", "LONGTEXT":
					col.kind = "text"
					col.chars, _ = strconv.Atoi(c[3])
					if d == sdk.MySQL && c[2] == "TEXT" {
						col.bytes = 1<<16 - 1
					} else if c[2] == "MEDIUMTEXT" {
						col.bytes = 1<<24 - 1
					}
				}
				// INTEGER on SQLite, which also takes the UUIDs others use
				if col.name == "user_id" {
					col.kind = "text"
				}
				t.index[col.name] = len(t.columns)
				t.columns = append(t.columns, col)
			}
			// Columns added later that an SDK fills but the CREATE does not name
			for _, c := range pushAdded(m[1]) {
				if _, ok := t.index[c.Name]; !ok {
					col := pushColumn{name: c.Name, kind: c.Kind}
					if d == sdk.MySQL && c.Kind == "text" {
						col.chars = 255
					}
					t.index[c.Name] = len(t.columns)
					t.columns = append(t.columns, col)
				}
			}
			out[m[1]] = t
		}
	}
	return out
}

func pushAdded(table string) []sdk.Column {
	switch table {
	case "api_logs":
		return sdk.AddedRequestColumns
	case "spans":
		return sdk.AddedSpanColumns
	case "system_metrics":
		return sdk.AddedSystemColumns
	}
	return sdk.AddedColumns[table]
}

// value makes a decoded JSON value fit the column; ok is false when a
// required column would be empty.
func (c *pushColumn) value(v any) (out any, ok bool) {
	switch t := v.(type) {
	case bool:
		v = json.Number("0")
		if t {
			v = json.Number("1")
		}
	case map[string]any, []any:
		b, _ := json.Marshal(t)
		v = string(b)
	}
	text, isText := v.(string)
	num, isNum := v.(json.Number)
	switch c.kind {
	case "int", "real":
		if isText {
			num, isNum = json.Number(strings.TrimSpace(text)), true
		}
		if !isNum {
			break
		}
		if n, err := num.Int64(); err == nil && c.kind == "int" {
			return n, true
		}
		if f, err := num.Float64(); err == nil && !math.IsInf(f, 0) {
			if c.kind == "int" {
				return int64(f), true
			}
			return f, true
		}
	default:
		if isNum {
			text, isText = num.String(), true
		}
		if !isText {
			break
		}
		// PostgreSQL text cannot hold NUL bytes
		text = strings.ReplaceAll(text, "\x00", "")
		if c.chars > 0 && len(text) > c.chars {
			if r := []rune(text); len(r) > c.chars {
				text = string(r[:c.chars])
			}
		}
		if c.bytes > 0 && len(text) > c.bytes {
			text = strings.ToValidUTF8(text[:c.bytes], "")
		}
		return text, true
	}
	return nil, !c.required
}

type pushBody struct {
	Tables []struct {
		Table   string   `json:"table"`
		Columns []string `json:"columns"`
		Rows    [][]any  `json:"rows"`
	} `json:"tables"`
}

// rows checks a push and turns it into inserts. Unknown tables and columns
// come from an SDK newer than this server and are left out.
func (p *pushState) rows(body *pushBody, env string) (out *otlpRows, written, rejected int) {
	out = &otlpRows{}
	for _, in := range body.Tables {
		t := p.tables[in.Table]
		if t == nil {
			rejected += len(in.Rows)
			continue
		}
		cols := make([]string, 0, len(in.Columns)+1)
		from := make([]int, 0, len(in.Columns)+1)
		created, seen := -1, map[string]bool{}
		for i, name := range in.Columns {
			at, ok := t.index[name]
			if !ok || name == "environment" || seen[name] {
				continue
			}
			seen[name] = true
			if name == "created_at" {
				created = i
			}
			cols, from = append(cols, t.columns[at].name), append(from, i)
		}
		complete := created >= 0
		for _, c := range t.columns {
			complete = complete && (!c.required || seen[c.name])
		}
		if !complete {
			rejected += len(in.Rows)
			continue
		}
		table := &otlpTable{in.Table, append(cols, "environment")}
	rows:
		for _, row := range in.Rows {
			if len(row) != len(in.Columns) {
				rejected++
				continue
			}
			// Times are compared as text, so one in another format would break every filter
			at, _ := row[created].(string)
			if ts, err := time.Parse(tsLayout, at); err != nil || ts.Format(tsLayout) != at {
				rejected++
				continue
			}
			vals := make([]any, 0, len(cols)+1)
			for i, src := range from {
				v, ok := t.columns[t.index[cols[i]]].value(row[src])
				if !ok {
					rejected++
					continue rows
				}
				vals = append(vals, v)
			}
			out.add(table, append(vals, env))
			written++
		}
	}
	return out, written, rejected
}

// claim marks a body as being stored. stored means a push before this one
// already did it, busy that one is still at it.
func (p *pushState) claim(sum [32]byte, now time.Time) (stored, busy bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, at := range p.bodies {
		if !at.IsZero() && now.Sub(at) > pushRemember {
			delete(p.bodies, k)
		}
	}
	at, ok := p.bodies[sum]
	if !ok {
		p.bodies[sum] = time.Time{}
	}
	return ok && !at.IsZero(), ok && at.IsZero()
}

func (p *pushState) settle(sum [32]byte, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ok {
		p.bodies[sum] = time.Now()
	} else {
		delete(p.bodies, sum)
	}
}

func (s *Server) pushHandler(h func(http.ResponseWriter, *http.Request, cachedKey)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := s.lookupKey(r.Context(), otlpKey(r), "push")
		if !ok || key.env == "" {
			writeError(w, http.StatusUnauthorized, "missing, expired or revoked data push key")
			return
		}
		p := s.push()
		syncLimit(p.limiter, s.confInt("push_rate"))
		if !p.limiter.Allow() {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "push rate exceeded (Settings → Server → Ingest)")
			return
		}
		h(w, r, key)
	}
}

func (s *Server) handlePushRows(w http.ResponseWriter, r *http.Request, key cachedKey) {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}
	p := s.push()
	select {
	case p.inflight <- struct{}{}:
		defer func() { <-p.inflight }()
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "too many concurrent pushes")
		return
	}
	raw, status, err := readIngestBody(w, r, pushMaxBody)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	var body pushBody
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the body is not a valid push")
		return
	}
	n := 0
	for _, t := range body.Tables {
		n += len(t.Rows)
	}
	if n > pushMaxRows {
		writeError(w, http.StatusRequestEntityTooLarge, "more than "+strconv.Itoa(pushMaxRows)+" rows in one push")
		return
	}
	rows, written, rejected := p.rows(&body, key.env)
	answer := map[string]any{"written": written, "rejected": rejected}
	sum := sha256.Sum256(append([]byte(strconv.FormatInt(key.id, 10)+"\n"), raw...))
	stored, busy := p.claim(sum, time.Now())
	if stored {
		writeJSON(w, http.StatusOK, answer)
		return
	}
	if busy {
		w.Header().Set("Retry-After", "2")
		writeError(w, http.StatusServiceUnavailable, "this push is still being stored")
		return
	}
	done := false
	defer func() { p.settle(sum, done) }()
	// Finishing what was read is cheaper than a retry when the sender hangs up
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	if err := s.otlp().write(ctx, rows); err != nil {
		s.logger.Warn("push write", "key", key.name, "rows", written, "err", err)
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "the rows could not be stored; retry later")
		return
	}
	done = true
	writeJSON(w, http.StatusOK, answer)
}

var pushSettingPrefixes = []string{"requests.", "logs.", "profile.", "ratelimit."}

func pushSettingAllowed(name string) bool {
	if name == sdk.SystemSetting {
		return true
	}
	return slices.ContainsFunc(pushSettingPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

// GET settings?name=ratelimit.version or ?prefix=logs.
func (s *Server) handlePushSettings(w http.ResponseWriter, r *http.Request, _ cachedKey) {
	name, prefix := r.URL.Query().Get("name"), r.URL.Query().Get("prefix")
	q, arg := `SELECT name, value FROM visionary_settings WHERE name = ?`, name
	if name == "" {
		q, arg = `SELECT name, value FROM visionary_settings WHERE name LIKE ?`, prefix+"%"
	}
	if name != "" && !pushSettingAllowed(name) || name == "" && !slices.Contains(pushSettingPrefixes, prefix) {
		writeError(w, http.StatusForbidden, "a data push key cannot read this setting")
		return
	}
	res, err := s.db.Query(r.Context(), q, arg)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([][2]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		if len(row) == 2 && pushSettingAllowed(toString(row[0])) {
			out = append(out, [2]string{toString(row[0]), toString(row[1])})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": out})
}

func (s *Server) handlePushExplainList(w http.ResponseWriter, r *http.Request, _ cachedKey) {
	res, err := s.db.Query(r.Context(), `SELECT id, target, statement FROM explain_requests WHERE status = 'pending' ORDER BY id LIMIT 5`)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]map[string]any, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, map[string]any{"id": toInt(row[0]), "target": toString(row[1]), "statement": toString(row[2])})
	}
	writeJSON(w, http.StatusOK, map[string]any{"pending": out})
}

// pushClaimant names who holds a plan request: only that key and instance may answer it.
func pushClaimant(key cachedKey, instance string) string {
	return clip(instance, 200) + " (push key " + strconv.FormatInt(key.id, 10) + ")"
}

func (s *Server) handlePushExplainClaim(w http.ResponseWriter, r *http.Request, key cachedKey) {
	var body struct {
		Instance string `json:"instance"`
	}
	id, ok := pathID(r)
	if err := readJSON(r, &body); err != nil || !ok || body.Instance == "" {
		writeError(w, http.StatusBadRequest, "send a request id and {\"instance\": \"...\"}")
		return
	}
	who := pushClaimant(key, body.Instance)
	err := s.db.Exec(r.Context(), `UPDATE explain_requests SET status = 'running', claimed_by = ? WHERE id = ? AND status = 'pending'`, who, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	held, err := s.pushExplainHeld(r.Context(), id, who)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"claimed": held})
}

func (s *Server) pushExplainHeld(ctx context.Context, id int64, who string) (bool, error) {
	res, err := s.db.Query(ctx, `SELECT 1 FROM explain_requests WHERE id = ? AND status = 'running' AND claimed_by = ?`, id, who)
	return err == nil && len(res.Rows) == 1, err
}

func (s *Server) handlePushExplainResult(w http.ResponseWriter, r *http.Request, key cachedKey) {
	var body struct {
		Instance string `json:"instance"`
		Status   string `json:"status"`
		Plan     string `json:"plan"`
		Error    string `json:"error"`
	}
	id, ok := pathID(r)
	// Plans outgrow what readJSON takes
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body)
	if err != nil || !ok || body.Status != "done" && body.Status != "failed" {
		writeError(w, http.StatusBadRequest, "send a request id and its status (done or failed), plan and error")
		return
	}
	who := pushClaimant(key, body.Instance)
	held, err := s.pushExplainHeld(r.Context(), id, who)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !held {
		writeError(w, http.StatusConflict, "this plan request is not claimed by this instance")
		return
	}
	if err := s.db.Exec(r.Context(), `UPDATE explain_requests SET status = ?, plan = ?, error = ?, finished_at = ? WHERE id = ? AND claimed_by = ?`,
		body.Status, body.Plan, clip(body.Error, 500), time.Now().UTC().Format(tsLayout), id, who); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
