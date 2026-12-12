package main

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
	"github.com/styropyr0/visionary/internal/sqlredact"
)

// The server's own error log. Whatever an application hides, the server
// writes down: a failed migration, a value of the wrong type, a violated
// constraint. The monitor reads the log from where the agent last left off
// (only what is written after it starts), keeps the ERROR, FATAL and PANIC
// entries with the statement that failed, and sends them with its report.
//
// The path is the one given when the database was added, else MySQL's
// log_error, else PostgreSQL's current log file when the monitoring user may
// ask for it. Nothing is read otherwise.

const (
	errLogReadMax   = 1 << 20
	errLogLineMax   = 8 << 10
	errLogPerReport = 400
)

type errLogTail struct {
	path    string
	engine  string
	started bool
	off     int64
	carry   string

	cur    *agentapi.DBError
	curPID string
}

var (
	reLogTime  = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2}:\d{2})(?:[.,](\d+))?\s*(Z|UTC|[A-Z]{3,4}|[+-]\d{2}(?::?\d{2})?)?`)
	reLogPID   = regexp.MustCompile(`\[(\d+)\]`)
	rePGLevel  = regexp.MustCompile(`\b(ERROR|FATAL|PANIC):\s+(.*)$`)
	rePGTag    = regexp.MustCompile(`\b(STATEMENT|DETAIL|HINT|CONTEXT|QUERY|LOCATION):\s+(.*)$`)
	rePGDB     = regexp.MustCompile(`\bdb=([^,\s]+)`)
	rePGUser   = regexp.MustCompile(`\buser=([^,\s@]+)`)
	reMyLevel  = regexp.MustCompile(`\[ERROR\](?:\s+\[(MY-\d+)\])?(?:\s+\[\w+\])?\s*(.*)$`)
	reScrubA   = regexp.MustCompile(`(?i)((?:invalid input syntax for|invalid input value for)[^:]*): ".*"`)
	reScrubB   = regexp.MustCompile(`(?i)duplicate entry '.*' for key`)
	reScrubC   = regexp.MustCompile(`\(([^()]*)\)=\(([^()]*)\)`)
	reScrubD   = regexp.MustCompile(`(?i)(incorrect \w+ value): '.*?'`)
	reLogStack = regexp.MustCompile(`^\s`)
)

// scrubErrValues drops the values an error message quotes, so what is sent
// names the problem and not the data.
func scrubErrValues(m string) string {
	m = reScrubA.ReplaceAllString(m, "$1: ?")
	m = reScrubB.ReplaceAllString(m, "duplicate entry ? for key")
	m = reScrubC.ReplaceAllString(m, "($1)=(?)")
	m = reScrubD.ReplaceAllString(m, "$1: ?")
	return m
}

func (t *errLogTail) stamp(line string, now time.Time) string {
	m := reLogTime.FindStringSubmatch(line)
	if m == nil {
		return now.UTC().Format(time.RFC3339Nano)
	}
	frac := ""
	if m[3] != "" {
		frac = "." + m[3]
	}
	zone := m[4]
	switch {
	case zone == "" || zone == "UTC":
		zone = "Z"
	case zone == "Z", strings.HasPrefix(zone, "+"), strings.HasPrefix(zone, "-"):
	default:
		// A zone name such as IST isn't a UTC offset; trust the clock instead.
		return now.UTC().Format(time.RFC3339Nano)
	}
	if ts, err := time.Parse(time.RFC3339Nano, m[1]+"T"+m[2]+frac+zone); err == nil {
		return ts.UTC().Format(time.RFC3339Nano)
	}
	return now.UTC().Format(time.RFC3339Nano)
}

// feed takes one complete line and returns an entry it finished.
func (t *errLogTail) feed(line string, now time.Time) *agentapi.DBError {
	line = strings.TrimRight(line, "\r")
	if line == "" {
		return nil
	}
	if len(line) > errLogLineMax {
		line = line[:errLogLineMax]
	}
	var done *agentapi.DBError
	flush := func() {
		if t.cur != nil {
			done, t.cur, t.curPID = t.cur, nil, ""
		}
	}
	top := reLogTime.MatchString(line) || reLogPID.MatchString(line)
	if t.engine == "mysql" {
		if m := reMyLevel.FindStringSubmatch(line); m != nil && top {
			flush()
			t.cur = &agentapi.DBError{At: t.stamp(line, now), Level: "ERROR", Code: m[1], Message: strings.TrimSpace(scrubErrValues(m[2]))}
			return done
		}
		if top {
			flush()
		}
		return done
	}
	if !top {
		// A continuation of the statement or message above.
		if t.cur != nil && reLogStack.MatchString(line) {
			if t.cur.Statement != "" {
				t.cur.Statement += " " + strings.TrimSpace(line)
			}
		}
		return nil
	}
	if m := rePGLevel.FindStringSubmatch(line); m != nil {
		flush()
		e := &agentapi.DBError{At: t.stamp(line, now), Level: m[1], Message: strings.TrimSpace(scrubErrValues(m[2]))}
		if d := rePGDB.FindStringSubmatch(line); d != nil && d[1] != "[unknown]" {
			e.Database = d[1]
		}
		if u := rePGUser.FindStringSubmatch(line); u != nil && u[1] != "[unknown]" {
			e.User = u[1]
		}
		if p := reLogPID.FindStringSubmatch(line); p != nil {
			t.curPID = p[1]
		}
		t.cur = e
		return done
	}
	if m := rePGTag.FindStringSubmatch(line); m != nil && t.cur != nil {
		pid := ""
		if p := reLogPID.FindStringSubmatch(line); p != nil {
			pid = p[1]
		}
		if m[1] == "STATEMENT" && (pid == "" || pid == t.curPID) {
			t.cur.Statement = strings.TrimSpace(m[2])
		}
		return nil
	}
	flush()
	return done
}

// read returns the entries written since the last read.
func (t *errLogTail) read(now time.Time) []agentapi.DBError {
	f, err := os.Open(t.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil
	}
	if !t.started {
		t.started, t.off = true, st.Size()
		return nil
	}
	if st.Size() < t.off {
		t.off, t.carry = 0, "" // rotated or truncated
	}
	var out []agentapi.DBError
	emit := func(e *agentapi.DBError) {
		if e != nil && e.Message != "" && len(out) < errLogPerReport {
			out = append(out, *e)
		}
	}
	if st.Size() == t.off {
		// Nothing new: an entry waiting for its statement is complete now.
		if t.cur != nil {
			emit(t.cur)
			t.cur = nil
		}
		return out
	}
	n := min(st.Size()-t.off, errLogReadMax)
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, t.off)
	if err != nil && err != io.EOF {
		return nil
	}
	t.off += int64(got)
	data := t.carry + string(buf[:got])
	lines := strings.Split(data, "\n")
	t.carry = lines[len(lines)-1]
	if len(t.carry) > errLogLineMax {
		t.carry = ""
	}
	for _, l := range lines[:len(lines)-1] {
		emit(t.feed(l, now))
	}
	return out
}

// readErrorLog finds the log on first use and returns what is new in it,
// statements redacted.
func (m *dbMonitor) readErrorLog(ctx context.Context, now time.Time) []agentapi.DBError {
	if m.elog == nil {
		if m.elogTried {
			return nil
		}
		m.elogTried = true
		path := m.t.errorLog
		if path == "" {
			path = discoverErrorLog(ctx, m.t.engine, m.db)
		}
		if path == "" {
			m.a.once("db-errlog-"+m.t.name, "the database's error log was not found, so its own errors are not read; set the error log path on the database", "database", m.t.name)
			return nil
		}
		m.elog = &errLogTail{path: path, engine: m.t.engine}
		m.a.once("db-errlog-found-"+m.t.name, "reading the database's error log", "database", m.t.name, "path", path)
	}
	errs := m.elog.read(now)
	for i := range errs {
		errs[i].Statement = sqlredact.Redact(m.t.engine, errs[i].Statement)
	}
	return errs
}

// discoverErrorLog asks the server where its error log is.
func discoverErrorLog(ctx context.Context, engine string, db *sql.DB) string {
	if db == nil {
		return ""
	}
	qctx, cancel := context.WithTimeout(ctx, dbQueryTimeout)
	defer cancel()
	switch engine {
	case "mysql":
		var p sql.NullString
		if db.QueryRowContext(qctx, `SELECT @@global.log_error`).Scan(&p) == nil && p.Valid && strings.HasPrefix(p.String, "/") {
			return p.String
		}
		return "" // "stderr" or a relative path the agent cannot place
	default:
		var rel sql.NullString
		if db.QueryRowContext(qctx, `SELECT pg_current_logfile()`).Scan(&rel) != nil || !rel.Valid || rel.String == "" {
			return ""
		}
		if filepath.IsAbs(rel.String) {
			return rel.String
		}
		var dir sql.NullString
		if db.QueryRowContext(qctx, `SELECT current_setting('data_directory')`).Scan(&dir) == nil && dir.Valid && dir.String != "" {
			return filepath.Join(dir.String, rel.String)
		}
	}
	return ""
}
