package analytics

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// Databases added in the Databases page. They are stored here, with the
// connection URL sealed under the session key, and handed to the agent of the
// host they were assigned to, which connects to them like the ones named in
// VISIONARY_AGENT_DATABASES. The server itself never connects, so a database
// only the agent's network reaches works. Nothing here is returned to a
// browser with its password: lists show user@host/database.

const (
	dbConnMax   = 20
	dbConnPollS = 30
)

type dbConnection struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Engine    string `json:"engine"`
	Host      string `json:"host"`
	Shown     string `json:"url"` // without the password
	ErrorLog  string `json:"error_log"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"created_at"`
	CreatedBy string `json:"created_by"`
	PolledAt  string `json:"polled_at"`
	// Status is what the page says about it: waiting, starting, connected or problem.
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	LastSeen string `json:"last_seen,omitempty"`
	Version  string `json:"version,omitempty"`
}

var dbConnTableSQL = `CREATE TABLE IF NOT EXISTS db_connections (
    id         {id},
    name       {key} NOT NULL,
    engine     {key} NOT NULL,
    host       {key} NOT NULL,
    url        TEXT NOT NULL,
    shown      TEXT NOT NULL,
    error_log  TEXT,
    enabled    {big} NOT NULL,
    created_at {ts} NOT NULL,
    created_by TEXT,
    updated_at {ts} NOT NULL,
    polled_at  {ts}
){tail}`

// sealText and openText keep a connection URL out of the database in plain
// text, bound to this purpose.
func (s *Server) sealText(aad, plain string) (string, error) {
	aead := *s.auth.aead.Load()
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(plain), []byte(aad))), nil
}

func (s *Server) openText(aad, sealed string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	aead := *s.auth.aead.Load()
	if err != nil || len(raw) < aead.NonceSize() {
		return "", errors.New("unreadable connection")
	}
	b, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(aad))
	return string(b), err
}

const dbConnAAD = "visionary/db-connection"

var dbNameJunk = regexp.MustCompile(`[^A-Za-z0-9._:/@-]+`)

// parseDBConnURL checks a URL and returns its engine, a label for it and
// how to show it.
func parseDBConnURL(raw string) (engine, label, shown string, err error) {
	raw = strings.TrimSpace(raw)
	u, perr := url.Parse(raw)
	if perr != nil || u.Host == "" && u.Query().Get("host") == "" && u.Query().Get("socket") == "" {
		return "", "", "", errors.New("the connection must be a postgres:// or mysql:// URL, e.g. postgres://monitor:password@db.internal:5432/app")
	}
	switch u.Scheme {
	case "postgres", "postgresql":
		engine = "postgres"
	case "mysql", "mariadb":
		engine = "mysql"
	default:
		return "", "", "", errors.New("only postgres:// and mysql:// (or mariadb://) connections can be watched")
	}
	label = u.Host
	if label == "" {
		label = "localhost"
	}
	if db := strings.TrimPrefix(u.Path, "/"); db != "" {
		label += "/" + db
	}
	label = strings.Trim(dbNameJunk.ReplaceAllString(label, "-"), "-")
	shown = u.Host + u.Path
	if u.User != nil && u.User.Username() != "" {
		shown = u.User.Username() + "@" + shown
	}
	return engine, label, shown, nil
}

func (s *Server) dbConnRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/databases/connections", s.authed(s.handleDBConnList))
	mux.Handle("POST /api/databases/connections", s.authed(s.handleDBConnSave))
	mux.Handle("PUT /api/databases/connections/{id}", s.authed(s.handleDBConnSave))
	mux.Handle("DELETE /api/databases/connections/{id}", s.authed(s.handleDBConnDelete))
	mux.HandleFunc("POST "+agentapi.DatabasesPath, s.handleAgentDatabases)
}

func (s *Server) listDBConns(r *http.Request) ([]dbConnection, error) {
	ctx := r.Context()
	res, err := s.db.Query(ctx, `SELECT id, name, engine, host, shown, error_log, enabled, created_at, created_by, polled_at FROM db_connections ORDER BY name, host`)
	if err != nil {
		if missingTable(err, "db_connections") {
			return []dbConnection{}, nil
		}
		return nil, dbErr(err)
	}
	seen := map[string][]any{}
	if sr, err := s.db.Query(ctx, `SELECT host, server, version, notes, last_seen FROM db_servers`); err == nil {
		for _, row := range sr.Rows {
			if len(row) == 5 {
				seen[toString(row[0])+"\x00"+toString(row[1])] = row
			}
		}
	}
	now := time.Now().UTC()
	out := make([]dbConnection, 0, len(res.Rows))
	for _, row := range res.Rows {
		if len(row) != 10 {
			continue
		}
		c := dbConnection{ID: toInt(row[0]), Name: toString(row[1]), Engine: toString(row[2]), Host: toString(row[3]), Shown: toString(row[4]),
			ErrorLog: toString(row[5]), Enabled: toInt(row[6]) == 1, CreatedAt: toString(row[7]), CreatedBy: toString(row[8]), PolledAt: toString(row[9])}
		sr := seen[c.Host+"\x00"+c.Name]
		if sr != nil {
			c.Version, c.LastSeen = toString(sr[2]), toString(sr[4])
		}
		switch {
		case !c.Enabled:
			c.Status = "off"
		case c.PolledAt == "":
			c.Status, c.Detail = "waiting", "Waiting for the agent on "+c.Host+" to pick it up (it asks every "+strconv.Itoa(dbConnPollS)+" seconds). The agent must be running and able to reach Visionary."
		case sr == nil:
			c.Status, c.Detail = "starting", "The agent has it and hasn't reported yet."
		default:
			c.Status = "connected"
			if notes := strings.TrimSpace(toString(sr[3])); notes != "" {
				c.Status, c.Detail = "problem", notes
			} else if t, err := time.Parse(tsLayout, c.LastSeen); err == nil && now.Sub(t) > 5*time.Minute {
				c.Status, c.Detail = "problem", "No report for "+now.Sub(t).Round(time.Minute).String()+"."
			}
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *Server) handleDBConnList(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	list, err := s.listDBConns(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": list, "max": dbConnMax})
}

// handleDBConnSave adds a connection, or with an id changes one. An empty
// URL on a change keeps the stored one.
func (s *Server) handleDBConnSave(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	var body struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Host     string `json:"host"`
		ErrorLog string `json:"error_log"`
		Enabled  *bool  `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	editing := r.PathValue("id") != ""
	body.Host, body.Name, body.URL = strings.TrimSpace(body.Host), strings.TrimSpace(body.Name), strings.TrimSpace(body.URL)
	body.ErrorLog = strings.TrimSpace(body.ErrorLog)
	if !instanceName.MatchString(body.Host) {
		writeError(w, http.StatusBadRequest, "choose the host whose agent will connect to it")
		return
	}
	if len(body.ErrorLog) > 500 || strings.ContainsAny(body.ErrorLog, "\x00\n\r") {
		writeError(w, http.StatusBadRequest, "the error log path is not valid")
		return
	}
	enabled := body.Enabled == nil || *body.Enabled

	var sealed, shown, engine, label string
	if body.URL != "" {
		var err error
		if engine, label, shown, err = parseDBConnURL(body.URL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if sealed, err = s.sealText(dbConnAAD, body.URL); err != nil {
			s.fail(w, err)
			return
		}
	} else if !editing {
		writeError(w, http.StatusBadRequest, "the connection URL is required")
		return
	}
	name := body.Name
	if name == "" {
		name = label
	}
	if !dbServerName.MatchString(name) {
		writeError(w, http.StatusBadRequest, "the name is 1 to 128 letters, digits and . _ : / @ -")
		return
	}
	list, err := s.listDBConns(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, c := range list {
		if c.ID != id && c.Name == name {
			writeError(w, http.StatusConflict, "another database is already named "+name)
			return
		}
	}
	now := nowTS()
	if !editing {
		if len(list) >= dbConnMax {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d databases can be added here", dbConnMax))
			return
		}
		if err := s.db.Exec(ctx, `INSERT INTO db_connections (name, engine, host, url, shown, error_log, enabled, created_at, created_by, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			name, engine, body.Host, sealed, shown, nullable(body.ErrorLog), boolInt(enabled), now, sessionName(r), now); err != nil {
			s.fail(w, err)
			return
		}
		s.audit(r, "database.added", name, map[string]any{"host": body.Host, "engine": engine})
	} else {
		found := false
		for _, c := range list {
			found = found || c.ID == id
		}
		if !found {
			writeError(w, http.StatusNotFound, "no such database")
			return
		}
		if sealed != "" {
			err = s.db.Exec(ctx, `UPDATE db_connections SET name = ?, engine = ?, host = ?, url = ?, shown = ?, error_log = ?, enabled = ?, updated_at = ?, polled_at = NULL WHERE id = ?`,
				name, engine, body.Host, sealed, shown, nullable(body.ErrorLog), boolInt(enabled), now, id)
		} else {
			err = s.db.Exec(ctx, `UPDATE db_connections SET name = ?, host = ?, error_log = ?, enabled = ?, updated_at = ?, polled_at = NULL WHERE id = ?`,
				name, body.Host, nullable(body.ErrorLog), boolInt(enabled), now, id)
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		s.audit(r, "database.changed", name, map[string]any{"host": body.Host})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDBConnDelete(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	name := ""
	if res, err := s.db.Query(r.Context(), `SELECT name FROM db_connections WHERE id = ?`, id); err == nil && len(res.Rows) == 1 {
		name = toString(res.Rows[0][0])
	}
	if name == "" {
		writeError(w, http.StatusNotFound, "no such database")
		return
	}
	if err := s.db.Exec(r.Context(), `DELETE FROM db_connections WHERE id = ?`, id); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, "database.removed", name, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAgentDatabases answers an agent's poll with the databases assigned
// to its host.
func (s *Server) handleAgentDatabases(w http.ResponseWriter, r *http.Request) {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}
	if !s.ingestKeyValid(otlpKey(r), "server") {
		writeError(w, http.StatusUnauthorized, "missing or invalid ingest key")
		return
	}
	var poll agentapi.DatabasesPoll
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&poll); err != nil {
		writeError(w, http.StatusBadRequest, "the body is not a valid databases poll")
		return
	}
	poll.Host = strings.TrimSpace(poll.Host)
	if !instanceName.MatchString(poll.Host) {
		writeError(w, http.StatusBadRequest, "host must be 1-128 letters, digits, '.', '_', ':' or '-'")
		return
	}
	ctx := r.Context()
	res, err := s.db.Query(ctx, `SELECT id, name, url, error_log FROM db_connections WHERE host = ? AND enabled = 1 ORDER BY name`, poll.Host)
	if err != nil {
		if missingTable(err, "db_connections") {
			writeJSON(w, http.StatusOK, agentapi.Databases{Databases: []agentapi.DatabaseConn{}, PollS: dbConnPollS})
			return
		}
		s.fail(w, err)
		return
	}
	out := agentapi.Databases{Databases: []agentapi.DatabaseConn{}, PollS: dbConnPollS}
	h := sha256.New()
	var ids []any
	for _, row := range res.Rows {
		if len(row) != 4 {
			continue
		}
		raw, err := s.openText(dbConnAAD, toString(row[2]))
		if err != nil {
			s.logger.Warn("databases: a stored connection can't be read", "name", toString(row[1]))
			continue
		}
		c := agentapi.DatabaseConn{Name: toString(row[1]), URL: raw, ErrorLog: toString(row[3])}
		out.Databases = append(out.Databases, c)
		h.Write([]byte(c.Name + "\x00" + c.URL + "\x00" + c.ErrorLog + "\x00"))
		ids = append(ids, toInt(row[0]))
	}
	out.Version = hex.EncodeToString(h.Sum(nil))[:16]
	if len(ids) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")
		_ = s.db.Exec(ctx, `UPDATE db_connections SET polled_at = ? WHERE id IN (`+marks+`)`, append([]any{nowTS()}, ids...)...)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
