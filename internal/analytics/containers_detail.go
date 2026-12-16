package analytics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
	sdk "github.com/styropyr0/visionary/sdks/go"
)

// How a container is set up, what runs in it and what its image holds.
// container_details and container_images keep one row per container and image,
// replaced when they change; container_processes is a snapshot per report.

const (
	hostMaxImages = 50
	// An unchanged container's details are written again this often, so a row
	// nobody refreshes is one whose container is gone
	detailsRefresh = time.Hour
)

var containerProcessTable = &otlpTable{"container_processes", []string{"created_at", "host", "container", "pid", "name", "username", "cpu_percent", "rss_mb", "cmdline"}}

// containerAddedColumns came after the tables' first release
var containerAddedColumns = map[string][]sdk.Column{
	"container_metrics": {
		{Name: "mem_anon_mb", Kind: "real"}, {Name: "mem_cache_mb", Kind: "real"},
		{Name: "net_errors", Kind: "real"}, {Name: "net_dropped", Kind: "real"},
	},
	"container_events": {{Name: "happened_at", Kind: "text"}},
}

func (q sqlDialect) containerDetailTables() string {
	id, key, ts, real, big, text := "INTEGER PRIMARY KEY AUTOINCREMENT", "TEXT", "TEXT", "REAL", "INTEGER", "TEXT"
	tail, index := "", "CREATE INDEX IF NOT EXISTS"
	switch q.d {
	case sdk.Postgres:
		id, real, big = "BIGSERIAL PRIMARY KEY", "DOUBLE PRECISION", "BIGINT"
	case sdk.MySQL:
		id, key, ts, real, big, text = "BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY", "VARCHAR(255)", "VARCHAR(32)", "DOUBLE", "BIGINT", "MEDIUMTEXT"
		tail, index = " CHARACTER SET utf8mb4", "CREATE INDEX"
	}
	return strings.NewReplacer("{id}", id, "{key}", key, "{ts}", ts, "{real}", real, "{big}", big, "{text}", text, "{tail}", tail, "{index}", index).Replace(
		`CREATE TABLE IF NOT EXISTS container_details (
    host       {key} NOT NULL,
    name       {key} NOT NULL,
    image_id   TEXT,
    detail     {text} NOT NULL,
    updated_at {ts} NOT NULL,
    PRIMARY KEY (host, name)
){tail};
CREATE TABLE IF NOT EXISTS container_processes (
    id          {id},
    created_at  {ts} NOT NULL,
    host        {key} NOT NULL,
    container   {key} NOT NULL,
    pid         INTEGER NOT NULL,
    name        TEXT NOT NULL,
    username    TEXT,
    cpu_percent {real},
    rss_mb      {real},
    cmdline     TEXT
){tail};
{index} idx_container_processes_created ON container_processes (created_at);
{index} idx_container_processes_container_created ON container_processes (container, created_at);
CREATE TABLE IF NOT EXISTS container_images (
    host           {key} NOT NULL,
    image_id       {key} NOT NULL,
    name           TEXT NOT NULL,
    bytes          {big},
    created        {ts},
    os             TEXT,
    arch           TEXT,
    update_status  TEXT,
    update_note    TEXT,
    ecosystem      TEXT,
    packages       {text},
    packages_count INTEGER,
    packages_hash  TEXT,
    packages_note  TEXT,
    checked_at     {ts} NOT NULL,
    vulns          {text},
    vuln_counts    TEXT,
    vulns_hash     TEXT,
    vulns_checked  {ts},
    PRIMARY KEY (host, image_id)
){tail}`)
}

// containerProcessRows adds the processes of the report's containers to rows
func containerProcessRows(rep *agentapi.Report, at string, rows *otlpRows, n map[string]int) {
	for _, c := range capped(rep.Containers, hostMaxContainers) {
		if !instanceName.MatchString(c.Name) {
			continue
		}
		for _, p := range capped(c.Processes, 20) {
			name := clip(p.Name, 256)
			if name == "" || p.PID <= 0 {
				continue
			}
			rows.add(containerProcessTable, []any{at, rep.Host, c.Name, int64(p.PID), name, otlpNullStr(clip(p.Username, 128)),
				finite(p.CPUPercent, 1), finite(p.RSSMB, 1), otlpNullStr(clip(p.Cmdline, 300))})
			n["container_processes"]++
		}
	}
}

// replaceRow inserts a row or updates the one with the same key columns,
// which come first in cols
func (s *Server) replaceRow(ctx context.Context, table string, keys int, cols []string, args []any) error {
	ph := "?"
	if s.cfg.DatabaseURL == "" || strings.HasPrefix(strings.ToLower(s.cfg.DatabaseURL), "d1:") {
		ph = "NULLIF(?, '')" // D1 sends every parameter as a string
	}
	set := make([]string, 0, len(cols))
	for _, c := range cols[keys:] {
		if s.q.d == sdk.MySQL {
			set = append(set, c+" = VALUES("+c+")")
		} else {
			set = append(set, c+" = excluded."+c)
		}
	}
	stmt := "INSERT INTO " + table + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.TrimSuffix(strings.Repeat(ph+", ", len(cols)), ", ") + ")"
	if s.q.d == sdk.MySQL {
		stmt += " ON DUPLICATE KEY UPDATE " + strings.Join(set, ", ")
	} else {
		stmt += " ON CONFLICT (" + strings.Join(cols[:keys], ", ") + ") DO UPDATE SET " + strings.Join(set, ", ")
	}
	return s.db.Exec(ctx, stmt, args...)
}

type storedDetail struct {
	hash string
	at   time.Time
}

// saveContainerDetails writes the details that changed since the last report
func (s *Server) saveContainerDetails(ctx context.Context, rep *agentapi.Report, at string) error {
	h, now := s.hosts(), time.Now()
	for _, c := range capped(rep.Containers, hostMaxContainers) {
		if c.Details == nil || !instanceName.MatchString(c.Name) {
			continue
		}
		d := *c.Details
		d.Command, d.Env, d.Mounts, d.Networks, d.Risks = clip(d.Command, 600), capped(d.Env, 300), capped(d.Mounts, 100), capped(d.Networks, 50), capped(d.Risks, 20)
		if d.Health != nil {
			health := *d.Health
			health.Output = clip(health.Output, 500)
			d.Health = &health
		}
		raw, err := json.Marshal(d)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(append(raw, c.ImageID...))
		key, hash := rep.Host+"\x00"+c.Name, hex.EncodeToString(sum[:8])
		h.mu.Lock()
		was, ok := h.details[key]
		h.mu.Unlock()
		if ok && was.hash == hash && now.Sub(was.at) < detailsRefresh {
			continue
		}
		if err := s.replaceRow(ctx, "container_details", 2, []string{"host", "name", "image_id", "detail", "updated_at"},
			[]any{rep.Host, c.Name, otlpNullStr(clip(c.ImageID, 128)), string(raw), at}); err != nil {
			return err
		}
		h.mu.Lock()
		if h.details == nil || len(h.details) > 20000 {
			h.details = map[string]storedDetail{}
		}
		h.details[key] = storedDetail{hash, now}
		h.mu.Unlock()
	}
	return nil
}

var imageUpdates = []string{"current", "newer", "pinned", "local", "off", "unknown"}

// saveContainerImages keeps each image's latest scan. What osv.dev said about
// its packages stays until the packages change.
func (s *Server) saveContainerImages(ctx context.Context, rep *agentapi.Report, at string) error {
	for _, im := range capped(rep.Images, hostMaxImages) {
		id, name := clip(im.ID, 128), clip(im.Name, 300)
		if id == "" || name == "" {
			continue
		}
		if !slices.Contains(imageUpdates, im.Update) {
			im.Update = "unknown"
		}
		var packages, hash any
		pkgs := capped(im.Packages, 5000)
		if len(pkgs) > 0 && im.Ecosystem != "" {
			raw, err := json.Marshal(pkgs)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(append([]byte(im.Ecosystem+"\n"), raw...))
			packages, hash = string(raw), hex.EncodeToString(sum[:16])
		}
		if err := s.replaceRow(ctx, "container_images", 2,
			[]string{"host", "image_id", "name", "bytes", "created", "os", "arch", "update_status", "update_note", "ecosystem",
				"packages", "packages_count", "packages_hash", "packages_note", "checked_at"},
			[]any{rep.Host, id, name, max(im.Bytes, 0), containerTime(im.Created), otlpNullStr(clip(im.OS, 128)), otlpNullStr(clip(im.Arch, 32)),
				im.Update, otlpNullStr(clip(im.UpdateNote, 400)), otlpNullStr(clip(im.Ecosystem, 64)),
				packages, int64(len(pkgs)), hash, otlpNullStr(clip(im.PackagesNote, 300)), at}); err != nil {
			return err
		}
	}
	return nil
}

// containerExtras adds each agent container's risks, image update and
// vulnerability counts to its list row, as the last three columns
func (s *Server) containerExtras(ctx context.Context, rows [][]any) {
	details := s.containerLookup(ctx, `SELECT host, name, detail, image_id FROM container_details`)
	images := s.containerLookup(ctx, `SELECT host, image_id, update_status, CASE WHEN vulns_hash = packages_hash THEN vuln_counts END FROM container_images`)
	for i, row := range rows {
		extra := []any{nil, nil, nil}
		if d := details[toString(row[0])+"\x00"+toString(row[1])]; d != nil {
			var det agentapi.ContainerDetails
			if json.Unmarshal([]byte(toString(d[0])), &det) == nil && !det.RisksOff {
				extra[0] = append([]string{}, det.Risks...)
			}
			if im := images[toString(row[0])+"\x00"+toString(d[1])]; im != nil {
				extra[1] = im[0]
				if raw := toString(im[1]); raw != "" {
					extra[2] = json.RawMessage(raw)
				}
			}
		}
		rows[i] = append(row, extra...)
	}
}

type containerImageInfo struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Bytes         int64           `json:"bytes"`
	Created       string          `json:"created,omitempty"`
	OS            string          `json:"os,omitempty"`
	Arch          string          `json:"arch,omitempty"`
	Update        string          `json:"update"`
	UpdateNote    string          `json:"update_note,omitempty"`
	Ecosystem     string          `json:"ecosystem,omitempty"`
	Packages      int64           `json:"packages"`
	PackagesNote  string          `json:"packages_note,omitempty"`
	CheckedAt     string          `json:"checked_at"`
	VulnCounts    json.RawMessage `json:"vuln_counts,omitempty"`
	Vulns         json.RawMessage `json:"vulns,omitempty"`
	VulnsChecked  string          `json:"vulns_checked,omitempty"`
	LookupEnabled bool            `json:"lookup_enabled"`
}

// GET /api/containers/detail?host=&container=: the container's setup, its
// image and its processes at the latest report. details and image are null
// for an agent that does not send them.
func (s *Server) handleContainerDetail(w http.ResponseWriter, r *http.Request) {
	host, name := r.URL.Query().Get("host"), r.URL.Query().Get("container")
	if !instanceName.MatchString(host) || !instanceName.MatchString(name) {
		writeError(w, http.StatusBadRequest, "host and container are required")
		return
	}
	ctx := r.Context()
	out := struct {
		Details     json.RawMessage     `json:"details"`
		Image       *containerImageInfo `json:"image"`
		Processes   *Result             `json:"processes"`
		ProcessesAt string              `json:"processes_at,omitempty"`
	}{Details: json.RawMessage("null"), Processes: emptyResult([]string{"pid", "name", "username", "cpu_percent", "rss_mb", "cmdline"})}
	res, err := s.db.Query(ctx, `SELECT detail, image_id FROM container_details WHERE host = ? AND name = ?`, host, name)
	if err != nil {
		if missingTable(err, "container_details") {
			writeJSON(w, http.StatusOK, out)
			return
		}
		s.fail(w, dbErr(err))
		return
	}
	if len(res.Rows) > 0 {
		out.Details = json.RawMessage(toString(res.Rows[0][0]))
		im, err := s.db.Query(ctx, `SELECT image_id, name, bytes, created, os, arch, update_status, update_note, ecosystem, packages_count, packages_note, checked_at,
  CASE WHEN vulns_hash = packages_hash THEN vuln_counts END, CASE WHEN vulns_hash = packages_hash THEN vulns END, CASE WHEN vulns_hash = packages_hash THEN vulns_checked END
FROM container_images WHERE host = ? AND image_id = ?`, host, toString(res.Rows[0][1]))
		if err != nil {
			s.fail(w, dbErr(err))
			return
		}
		if len(im.Rows) > 0 {
			v := im.Rows[0]
			out.Image = &containerImageInfo{ID: toString(v[0]), Name: toString(v[1]), Bytes: toInt(v[2]), Created: toString(v[3]), OS: toString(v[4]), Arch: toString(v[5]),
				Update: toString(v[6]), UpdateNote: toString(v[7]), Ecosystem: toString(v[8]), Packages: toInt(v[9]), PackagesNote: toString(v[10]), CheckedAt: toString(v[11]),
				VulnCounts: json.RawMessage(toString(v[12])), Vulns: json.RawMessage(toString(v[13])), VulnsChecked: toString(v[14]), LookupEnabled: s.confBool("security_osv")}
		}
	}
	// Only a recent snapshot: an old one is not what runs now
	since := time.Now().UTC().Add(-10 * time.Minute).Format(tsLayout)
	procs, err := s.db.Query(ctx, `SELECT pid, name, username, cpu_percent, rss_mb, cmdline, created_at FROM container_processes
WHERE container = ? AND host = ? AND created_at = (SELECT MAX(created_at) FROM container_processes WHERE container = ? AND host = ? AND created_at >= ?)
ORDER BY cpu_percent DESC, rss_mb DESC LIMIT 20`, name, host, name, host, since)
	if err != nil {
		s.fail(w, dbErr(err))
		return
	}
	for _, row := range procs.Rows {
		out.Processes.Rows = append(out.Processes.Rows, row[:6])
		out.ProcessesAt = toString(row[6])
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/containers/events/logs?host=&container=&at=&source=: the last
// lines a container logged up to a moment, oldest first
func (s *Server) handleContainerEventLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	host, name := q.Get("host"), q.Get("container")
	at, err := time.Parse(time.RFC3339Nano, q.Get("at"))
	if err != nil || !instanceName.MatchString(host) || name == "" {
		writeError(w, http.StatusBadRequest, "host, container and at are required")
		return
	}
	// The engine's clock and the log line's can differ a little
	until := at.UTC().Add(time.Second)
	where, args := "container = ? AND (host = ? OR host IS NULL)", []any{name, host}
	if q.Get("source") == "sdk" {
		where, args = "instance = ?", []any{host}
	}
	sql := `SELECT id, created_at, level, message FROM app_logs WHERE created_at >= ? AND created_at < ? AND ` + where
	args = append([]any{until.Add(-time.Hour).Format(tsLayout), until.Format(tsLayout)}, args...)
	if scope, sargs := s.logScope(r); scope != "" {
		sql, args = sql+" AND "+scope, append(args, sargs...)
	}
	sql += " ORDER BY created_at DESC, id DESC LIMIT 20"
	out := emptyResult([]string{"id", "created_at", "level", "message"})
	res, err := s.db.Query(r.Context(), sql, args...)
	switch {
	case err == nil:
		slices.Reverse(res.Rows)
		if len(res.Rows) > 0 {
			out.Rows = res.Rows
		}
	case !missingTable(err, "app_logs"):
		s.fail(w, dbErr(err))
		return
	}
	writeJSON(w, http.StatusOK, out)
}
