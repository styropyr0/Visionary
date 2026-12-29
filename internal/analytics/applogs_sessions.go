package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/styropyr0/visionary/sdks/go/logrules"
)

// Client SDKs send logs as events of kind "log" (name is the level); they go to
// app_logs. The X-Request-ID in api event attrs links a session to server requests.

func (s *Server) applogsSessionRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/rum/session-list", s.authed(s.handleSessionList))
	mux.Handle("GET /api/rum/session-summary", s.authed(s.handleSessionSummary))
	mux.Handle("GET /api/rum/session/{id}", s.authed(s.handleSessionTimeline))
}

func clientLogLines(rows []clientRow) (rest []clientRow, lines []*logLine) {
	for _, r := range rows {
		if r.Kind != "log" {
			rest = append(rest, r)
			continue
		}
		at, _ := time.Parse(tsLayout, r.CreatedAt)
		l := &logLine{
			at: at, service: r.App, env: r.Environment, version: fallback(r.Version, r.AppVersion), source: clientSource(r.App),
			sev: logrules.ParseLevel(r.Name), message: r.Message, sessionID: r.SessionID, userID: r.UserID,
			attrs: map[string]any{},
		}
		if r.Attrs != "" {
			var a map[string]any
			if json.Unmarshal([]byte(r.Attrs), &a) == nil {
				takeLogFields(l, clientOnlyFields(a))
			}
		}
		for k, v := range map[string]string{"url": r.URL, "device": r.Device, "os": r.OS, "country": r.Country, "app_version": r.AppVersion} {
			if v != "" {
				l.attrs[k] = v
			}
		}
		if l.message == "" {
			l.message = r.Name
		}
		lines = append(lines, l)
	}
	return rest, lines
}

var serverLogFields = map[string]bool{
	"host": true, "hostname": true, "host.name": true, "host.hostname": true,
	"container": true, "container.name": true, "container_name": true,
	"service": true, "service.name": true, "service_name": true, "app": true, "application": true, "job": true,
	"time": true, "ts": true, "timestamp": true, "@timestamp": true, "@t": true, "datetime": true, "time_unix_nano": true,
}

func clientOnlyFields(a map[string]any) map[string]any {
	for k, v := range a {
		if serverLogFields[strings.ToLower(k)] {
			delete(a, k)
			a["client."+k] = v
		}
	}
	return a
}

func clientSource(app string) string {
	switch app {
	case "android", "ios":
		return app
	}
	return "browser"
}

type sessionQuery struct {
	where  []string
	args   []any
	having []string
}

func (s *Server) sessionQueryOf(r *http.Request, tr timeRange) (*sessionQuery, error) {
	v := r.URL.Query()
	sq := &sessionQuery{
		where: []string{"created_at >= ?", "created_at < ?", "session_id IS NOT NULL"},
		args:  []any{tr.From.Format(tsLayout), tr.To.Format(tsLayout)},
	}
	for _, f := range []struct{ param, col string }{{"app", "app"}, {"device", "device"}, {"os", "os"}, {"country", "country"}, {"version", "app_version"}, {"user", "user_id"}} {
		if x := strings.TrimSpace(v.Get(f.param)); x != "" {
			sq.where = append(sq.where, f.col+" = ?")
			sq.args = append(sq.args, x)
		}
	}
	like := func(x string) string {
		return "%" + strings.NewReplacer(`!`, `!!`, `%`, `!%`, `_`, `!_`).Replace(strings.ToLower(x)) + "%"
	}
	if q := strings.TrimSpace(v.Get("q")); q != "" {
		sq.where = append(sq.where, "(LOWER(session_id) LIKE ? ESCAPE '!' OR LOWER(user_id) LIKE ? ESCAPE '!')")
		sq.args = append(sq.args, like(q), like(q))
	}
	if u := strings.TrimSpace(v.Get("url")); u != "" {
		sq.where = append(sq.where, "session_id IN (SELECT session_id FROM client_events WHERE created_at >= ? AND created_at < ? AND LOWER(url) LIKE ? ESCAPE '!')")
		sq.args = append(sq.args, tr.From.Format(tsLayout), tr.To.Format(tsLayout), like(u))
	}
	if v.Get("replay") == "1" {
		sq.where = append(sq.where, "session_id IN (SELECT session_id FROM replay_sessions)")
	}
	if v.Get("errors") == "1" {
		sq.having = append(sq.having, countIf("kind = 'error'")+" > 0")
	}
	if v.Get("failed") == "1" {
		sq.having = append(sq.having, countIf("kind = 'api' AND (status >= 500 OR status = 0)")+" > 0")
	}
	if m := v.Get("min_s"); m != "" {
		n, err := strconv.Atoi(m)
		if err != nil || n < 0 {
			return nil, errors.New("min_s must be a number of seconds")
		}
		sq.having = append(sq.having, s.sessionLength()+" >= "+strconv.Itoa(n))
	}
	return sq, nil
}

func (s *Server) sessionLength() string {
	return "(MAX(" + s.q.epoch() + ") - MIN(" + s.q.epoch() + "))"
}

func (sq *sessionQuery) grouped(cols string) string {
	q := `SELECT ` + cols + ` FROM client_events WHERE ` + strings.Join(sq.where, " AND ") + ` GROUP BY session_id`
	if len(sq.having) > 0 {
		q += ` HAVING ` + strings.Join(sq.having, " AND ")
	}
	return q
}

const sessionsPage = 50

func (s *Server) handleSessionList(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	sq, err := s.sessionQueryOf(r, tr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	order := "last DESC"
	switch r.URL.Query().Get("sort") {
	case "longest":
		order = "duration_s DESC, last DESC"
	case "errors":
		order = "errors DESC, last DESC"
	case "events":
		order = "events DESC, last DESC"
	case "oldest":
		order = "started ASC"
	}
	limit := sessionsPage
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 200 {
		limit = n
	}
	offset := 0
	if n, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && n > 0 {
		offset = n
	}
	cols := `session_id, MIN(created_at) AS started, MAX(created_at) AS last, MAX(user_id) AS user_id, MAX(app) AS app,
  MAX(device) AS device, MAX(country) AS country, COUNT(*) AS events, ` + countIf("kind = 'error'") + ` AS errors, ` + countIf("kind = 'api'") + ` AS api_calls,
  ` + countIf("kind = 'api' AND status >= 500") + ` AS failed_calls, MAX(os) AS os, MAX(app_version) AS app_version,
  ` + countIf("kind IN ('page_load', 'screen')") + ` AS pages, ` + s.sessionLength() + ` AS duration_s`
	rows, err := s.db.Query(r.Context(), sq.grouped(cols)+` ORDER BY `+order+` LIMIT `+strconv.Itoa(limit+1)+` OFFSET `+strconv.Itoa(offset), sq.args...)
	if err != nil {
		if missingTable(err, "client_events") || missingTable(err, "replay_sessions") {
			writeJSON(w, http.StatusOK, &Result{Columns: []string{}, Rows: [][]any{}})
			return
		}
		s.fail(w, dbErr(err))
		return
	}
	res := newResult(rows, limit, "", tr)
	ids := make([]any, len(res.Rows))
	for i, row := range res.Rows {
		ids[i] = row[0]
	}
	replays := s.replaySessions(r.Context(), ids)
	res.Columns = append(res.Columns, "replay")
	for i, row := range res.Rows {
		res.Rows[i] = append(row, replays[toString(row[0])])
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSessionSummary(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	sq, err := s.sessionQueryOf(r, tr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	inner := sq.grouped(`session_id, MAX(user_id) AS user_id, ` + countIf("kind = 'error'") + ` AS errors, ` +
		countIf("kind = 'api' AND (status >= 500 OR status = 0)") + ` AS failed, ` + s.sessionLength() + ` AS duration_s`)
	tot, err := s.db.Query(ctx, `SELECT COUNT(*), COUNT(DISTINCT user_id), `+countIf("errors > 0")+`, `+countIf("failed > 0")+`, AVG(duration_s) FROM (`+inner+`) AS s`, sq.args...)
	if err != nil {
		if missingTable(err, "client_events") || missingTable(err, "replay_sessions") {
			writeJSON(w, http.StatusOK, map[string]any{"sessions": 0, "facets": map[string]any{}})
			return
		}
		s.fail(w, dbErr(err))
		return
	}
	out := map[string]any{"sessions": int64(0), "users": int64(0), "with_errors": int64(0), "with_failed": int64(0), "avg_s": 0.0}
	if len(tot.Rows) == 1 {
		row := tot.Rows[0]
		out["sessions"], out["users"], out["with_errors"], out["with_failed"] = toInt(row[0]), toInt(row[1]), toInt(row[2]), toInt(row[3])
		out["avg_s"] = toFloat(row[4])
	}
	facets := map[string][]string{}
	for _, col := range []string{"app", "device", "os", "country", "app_version"} {
		res, err := s.db.Query(ctx, `SELECT `+col+`, COUNT(DISTINCT session_id) AS n FROM client_events WHERE created_at >= ? AND created_at < ? AND session_id IS NOT NULL AND `+col+` IS NOT NULL AND `+col+` <> '' GROUP BY `+col+` ORDER BY n DESC LIMIT 30`,
			tr.From.Format(tsLayout), tr.To.Format(tsLayout))
		if err != nil {
			continue
		}
		vals := []string{}
		for _, row := range res.Rows {
			vals = append(vals, toString(row[0]))
		}
		facets[col] = vals
	}
	out["facets"] = facets
	writeJSON(w, http.StatusOK, out)
}

type timelineItem struct {
	At        string         `json:"at"`
	Kind      string         `json:"kind"` // page_load, screen, api, error, web_vital, custom, log, request, server_log
	Side      string         `json:"side"`
	Name      string         `json:"name,omitempty"`
	Message   string         `json:"message,omitempty"`
	Level     string         `json:"level,omitempty"`
	URL       string         `json:"url,omitempty"`
	Status    any            `json:"status,omitempty"`
	Duration  any            `json:"duration_ms,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
	LogID     any            `json:"log_id,omitempty"`
	Service   string         `json:"service,omitempty"`
	Attrs     map[string]any `json:"attrs,omitempty"`
}

func (s *Server) handleSessionTimeline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || len(id) > 128 {
		writeError(w, http.StatusBadRequest, "invalid session id")
		return
	}
	ctx := r.Context()
	since := time.Now().UTC().AddDate(0, 0, -s.maxRangeDays()).Format(tsLayout)
	events, err := s.db.Query(ctx, `SELECT created_at, kind, name, url, method, status, duration_ms, value, message, attrs, user_id, app, device, os
FROM client_events WHERE session_id = ? AND created_at >= ? ORDER BY created_at LIMIT 2000`, id, since)
	if err != nil && !missingTable(err, "client_events") {
		s.fail(w, dbErr(err))
		return
	}
	var items []timelineItem
	var requestIDs []any
	info := map[string]any{"session_id": id}
	if events != nil {
		for _, row := range events.Rows {
			it := timelineItem{At: toString(row[0]), Kind: toString(row[1]), Side: "client", Name: toString(row[2]), URL: toString(row[3]),
				Status: row[5], Duration: row[6], Message: toString(row[8])}
			if it.Kind == "web_vital" {
				it.Message = toString(row[7])
			}
			var a map[string]any
			if raw := toString(row[9]); raw != "" && json.Unmarshal([]byte(raw), &a) == nil {
				it.Attrs = a
				if rid, ok := a["request_id"].(string); ok && rid != "" {
					it.RequestID = rid
					requestIDs = append(requestIDs, rid)
				}
			}
			items = append(items, it)
			for i, k := range []string{"user_id", "app", "device", "os"} {
				if v := toString(row[10+i]); v != "" {
					info[k] = v
				}
			}
		}
	}
	logWhere := "session_id = ?"
	logArgs := []any{id}
	if len(requestIDs) > 0 {
		if len(requestIDs) > 500 {
			requestIDs = requestIDs[:500]
		}
		logWhere = "(session_id = ? OR request_id IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(requestIDs)), ", ") + "))"
		logArgs = append(logArgs, requestIDs...)
	}
	q := `SELECT id, created_at, level, message, source, service, request_id FROM app_logs WHERE ` + logWhere + ` AND created_at >= ?`
	logArgs = append(logArgs, since)
	if scope, sargs := s.logScope(r); scope != "" {
		q += " AND " + scope
		logArgs = append(logArgs, sargs...)
	}
	if lines, err := s.db.Query(ctx, q+` ORDER BY created_at, id LIMIT 2000`, logArgs...); err == nil {
		for _, row := range lines.Rows {
			side := "server"
			kind := "server_log"
			switch toString(row[4]) {
			case "browser", "android", "ios":
				side, kind = "client", "log"
			}
			items = append(items, timelineItem{At: toString(row[1]), Kind: kind, Side: side, Level: toString(row[2]), Message: toString(row[3]),
				Service: toString(row[5]), RequestID: toString(row[6]), LogID: row[0]})
		}
	}
	if len(requestIDs) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(requestIDs)), ", ")
		if reqs, err := s.db.Query(ctx, `SELECT id, created_at, method, route, path, status, duration_ms, request_id, service FROM api_logs WHERE request_id IN (`+marks+`)`, requestIDs...); err == nil {
			for _, row := range reqs.Rows {
				route := toString(row[3])
				if route == "" {
					route = toString(row[4])
				}
				items = append(items, timelineItem{At: toString(row[1]), Kind: "request", Side: "server", Name: toString(row[2]) + " " + route,
					Status: row[5], Duration: row[6], RequestID: toString(row[7]), LogID: row[0], Service: toString(row[8])})
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At < items[j].At })
	if len(items) == 0 {
		writeError(w, http.StatusNotFound, "no events for this session")
		return
	}
	info["started"], info["last"] = items[0].At, items[len(items)-1].At
	info["replay"] = s.replaySessions(ctx, []any{id})[id]
	writeJSON(w, http.StatusOK, map[string]any{"session": info, "items": items})
}

// ingestClientLogs runs in the background so the response isn't held up.
func (s *Server) ingestClientLogs(lines []*logLine) {
	if len(lines) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := s.ingestLogLines(ctx, lines); err != nil {
			s.logger.Warn("client logs write", "err", err)
		}
	}()
}
