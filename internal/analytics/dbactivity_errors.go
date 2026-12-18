package analytics

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Database errors, found in three places and grouped by what went wrong:
//
//   - app queries: spans of kind db that ended in error, from the SDKs and
//     OpenTelemetry, with the failing statement and the service that sent it;
//   - app logs: error lines that read like a database error (SQLSTATE codes,
//     "relation does not exist", ORA-, constraint violations...);
//   - the server's own log: what the host agent read from the PostgreSQL or
//     MySQL error log (db_errors).
//
// The same mistake repeated a thousand times is one group, so a bad
// migration or a type mismatch shows up once, with how often and where.

type dbErrKind struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
}

var dbErrKinds = []dbErrKind{
	{"migration", "Migration", "A schema change failed. Look at which migration ran last (its history table), fix the script and run it again. Scripts that use IF [NOT] EXISTS can be re-run safely; a half-applied migration may need its leftovers dropped first."},
	{"missing_object", "Missing table or column", "The query names a table, column or function this database doesn't have. Usually a migration hasn't run on this database, or the app points at the wrong database or schema (check search_path or the database name)."},
	{"type", "Type or value", "A value doesn't fit the column or operator. Check what the app sends (text for a number, text longer than the column, a number out of range, a bad date) against the column's type, or cast it in the query."},
	{"constraint", "Constraint violation", "The data broke a rule: a duplicate unique value, a row whose parent is missing, or a required value left empty. Fix the caller, or handle the conflict on purpose (upsert, ON CONFLICT, check first)."},
	{"syntax", "SQL syntax", "The server could not parse the statement. Run it on its own to see where; common causes are a dialect difference (quoting, LIMIT, reserved words) or a query built from strings."},
	{"permission", "Access denied", "The database user lacks a privilege, the password is wrong, or the connection is read-only. Grant what the statement needs, or point the app at a user that has it."},
	{"lock", "Deadlock or lock wait", "Statements are blocking each other. Keep transactions short, touch tables and rows in the same order everywhere, and look at the long-running section for what holds the lock."},
	{"timeout", "Timeout or cancelled", "A statement ran past its time limit or was cancelled. Look for a missing index or a very large scan; the slowest statements are listed under Statements."},
	{"connection", "Connection", "The app could not get or keep a connection: the server is down or restarting, the connection limit is reached, or the network dropped it. Check max_connections against connections in use, and the pool size of each service."},
	{"resource", "Out of disk or memory", "The server ran out of disk space or memory. Free space or grow the volume, and check what is growing (logs, WAL, temp files, bloated tables)."},
	{"other", "Other", "Not recognised as a common kind; read the message."},
}

func dbErrKindOf(kind string) dbErrKind {
	for _, k := range dbErrKinds {
		if k.Kind == kind {
			return k
		}
	}
	return dbErrKinds[len(dbErrKinds)-1]
}

func rx(p string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + p) }

var (
	reErrConnection = rx(`too many connections|remaining connection slots|connection refused|could not connect|can'?t connect to|connection reset|server closed the connection|connection (?:timed out|lost|closed)|the database system is (?:starting up|shutting down|in recovery)|no pg_hba\.conf entry|broken pipe|i/o timeout|dial tcp|terminating connection|too many clients|gone away|lost connection`)
	reErrLock       = rx(`deadlock|lock wait timeout|could not obtain lock|lock timeout|could not serialize access`)
	reErrTimeout    = rx(`statement timeout|query execution was interrupted|max_execution_time|canceling statement due to|read timeout|query timed out`)
	reErrResource   = rx(`no space left|out of memory|disk full|could not extend file|too many open files|could not resize shared memory|out of shared memory|the table .* is full`)
	reErrPermission = rx(`permission denied|access denied|must be owner|insufficient privilege|password authentication failed|not authorized|read-only transaction|read only|authentication failed`)
	reErrMigration  = rx(`migration|schema_migrations|flyway|alembic|liquibase|knex_migrations|__efmigrationshistory|django_migrations|prisma_migrations|goose_db_version`)
	reErrExists     = rx(`(?:relation|table|column|index|type|schema|constraint|function|sequence|view|database) .{0,120}already exists|duplicate column name|duplicate key name|table .* already exists`)
	reErrDropDepend = rx(`cannot drop .* because other objects depend|cannot alter type of a column used|contains null values|cannot be cast automatically|column .* cannot be cast`)
	reErrMissing    = rx(`does not exist|doesn'?t exist|unknown (?:column|table|database)|no such (?:table|column)|undefined (?:table|column|function)|ora-00942|invalid column name|invalid object name|could not find (?:table|column)`)
	reErrOperator   = rx(`operator does not exist|function .* does not exist.*(?:explicit|add)`)
	reErrType       = rx(`invalid input syntax for|cannot cast|operator does not exist|datatype mismatch|incorrect (?:integer|decimal|double|string|date|datetime|time) value|data truncated|value too long|out of range|invalid byte sequence|invalid input value for enum|is of type .* but expression is of type|could not convert|division by zero|numeric field overflow|data too long|truncated incorrect|invalid text representation|invalid datetime format|conversion failed|string data, right truncation|function .* does not exist.*explicit type casts`)
	reErrConstraint = rx(`duplicate key|violates (?:unique|foreign key|not-null|check|exclusion)|duplicate entry|cannot be null|foreign key constraint|null value in column|constraint failed|unique constraint|integrity constraint|cannot add or update a child row|cannot delete or update a parent row`)
	reErrSyntax     = rx(`syntax error|error in your sql syntax|unterminated|unexpected token|parse error|must appear in the group by|ambiguous column|ambiguous reference`)
	reErrDDL        = rx(`^\s*(?:create|alter|drop|truncate|rename|comment on)\b`)
	reErrDDLInText  = rx(`\b(?:alter table|create table|create index|create unique index|drop table|drop index|drop column|add column|add constraint|rename column|create extension)\b`)

	reErrCode = rx(`(?:sqlstate[\s:=\[(]*|\bcode[\s:=]+|\b)([0-9A-Z]{5})\b|\b(?:error|errno)[\s:]+(\d{4})\b|\b(ORA-\d{5}|MY-\d{6})\b`)
)

// dbErrClassify names the kind of an error from its message and, when the
// caller has it, the statement that failed.
func dbErrClassify(message, statement string) string {
	m := message
	ddl := reErrDDL.MatchString(statement) || (statement == "" && reErrDDLInText.MatchString(message))
	switch {
	case reErrConnection.MatchString(m):
		return "connection"
	case reErrLock.MatchString(m):
		return "lock"
	case reErrTimeout.MatchString(m):
		return "timeout"
	case reErrResource.MatchString(m):
		return "resource"
	case reErrPermission.MatchString(m) && !ddl:
		return "permission"
	case reErrMigration.MatchString(m) || reErrDropDepend.MatchString(m):
		return "migration"
	case reErrExists.MatchString(m):
		// "already exists" is only ever a schema change colliding.
		return "migration"
	case ddl && (reErrMissing.MatchString(m) || reErrType.MatchString(m) || reErrConstraint.MatchString(m) || reErrSyntax.MatchString(m) || reErrPermission.MatchString(m)):
		return "migration"
	case reErrOperator.MatchString(m):
		return "type" // "operator does not exist" is a type mismatch, not a missing object
	case reErrMissing.MatchString(m):
		return "missing_object"
	case reErrType.MatchString(m):
		return "type"
	case reErrConstraint.MatchString(m):
		return "constraint"
	case reErrSyntax.MatchString(m):
		return "syntax"
	case reErrPermission.MatchString(m):
		return "permission"
	}
	return "other"
}

var (
	reNormQuotedAfterType = regexp.MustCompile(`(?i)((?:invalid input syntax for|invalid input value for)[^:]*): ".*"`)
	reNormDuplicate       = regexp.MustCompile(`(?i)duplicate entry '.*' for key`)
	reNormKeyValues       = regexp.MustCompile(`\(([^()]*)\)=\(([^()]*)\)`)
	reNormUUID            = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reNormNumber          = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
	reNormSpace           = regexp.MustCompile(`\s+`)
)

// dbErrNormalize drops what varies between two occurrences of one mistake:
// the values, ids and positions, so they group together.
func dbErrNormalize(message string) string {
	m, _, _ := strings.Cut(message, "\n")
	m = reNormQuotedAfterType.ReplaceAllString(m, "$1: ?")
	m = reNormDuplicate.ReplaceAllString(m, "duplicate entry ? for key")
	m = reNormKeyValues.ReplaceAllString(m, "($1)=(?)")
	m = reNormUUID.ReplaceAllString(m, "?")
	m = reNormNumber.ReplaceAllString(m, "?")
	return strings.TrimSpace(reNormSpace.ReplaceAllString(m, " "))
}

var (
	reScrubTyped = regexp.MustCompile(`(?i)((?:invalid input syntax for|invalid input value for)[^:]*): ".*"`)
	reScrubDup   = regexp.MustCompile(`(?i)duplicate entry '.*' for key`)
	reScrubKey   = regexp.MustCompile(`\(([^()]*)\)=\(([^()]*)\)`)
	reScrubBad   = regexp.MustCompile(`(?i)(incorrect \w+ value): '.*?'`)
)

// dbErrScrub drops the values a server's error message quotes; the agent does
// this too, and the server never trusts that it did.
func dbErrScrub(m string) string {
	m = reScrubTyped.ReplaceAllString(m, "$1: ?")
	m = reScrubDup.ReplaceAllString(m, "duplicate entry ? for key")
	m = reScrubKey.ReplaceAllString(m, "($1)=(?)")
	return reScrubBad.ReplaceAllString(m, "$1: ?")
}

var reErrObject = []*regexp.Regexp{
	rx(`(?:relation|table|view|sequence|index|type|function|schema) "([^"]+)"`),
	rx(`column "([^"]+)"`),
	rx(`constraint "([^"]+)"`),
	rx(`table '([^']+)'`),
	rx(`unknown column '([^']+)'`),
	rx(`for key '([^']+)'`),
	rx(`column '([^']+)'`),
	rx("`([^`]+)`"),
}

// dbErrObject is the table, column or constraint the message names.
func dbErrObject(message string) string {
	for _, re := range reErrObject {
		if m := re.FindStringSubmatch(message); m != nil {
			return m[1]
		}
	}
	return ""
}

// dbErrCode is the SQLSTATE or server error number in a message, if any.
func dbErrCode(message string) string {
	for _, m := range reErrCode.FindAllStringSubmatch(message, -1) {
		for _, g := range m[1:] {
			if g == "" {
				continue
			}
			// A five-character word is only a SQLSTATE when it has a digit and starts like one.
			if len(g) == 5 && !strings.ContainsAny(g, "0123456789") {
				continue
			}
			return g
		}
	}
	return ""
}

type dbErrItem struct {
	at, source, service, server, database, message, statement, code string
}

type dbErrExample struct {
	At        string `json:"at"`
	Source    string `json:"source"`
	Service   string `json:"service,omitempty"`
	Server    string `json:"server,omitempty"`
	Database  string `json:"database,omitempty"`
	Message   string `json:"message"`
	Statement string `json:"statement,omitempty"`
}

type dbErrGroup struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Label     string         `json:"label"`
	Hint      string         `json:"hint"`
	Title     string         `json:"title"`
	Object    string         `json:"object,omitempty"`
	Code      string         `json:"code,omitempty"`
	Count     int            `json:"count"`
	First     string         `json:"first"`
	Last      string         `json:"last"`
	Sources   []string       `json:"sources"`
	Services  []string       `json:"services"`
	Servers   []string       `json:"servers"`
	Databases []string       `json:"databases"`
	Statement string         `json:"statement,omitempty"`
	Examples  []dbErrExample `json:"examples"`
	// Timeline counts the group's errors in dbErrBuckets equal slices of the range.
	Timeline  []int        `json:"timeline"`
	BySource  []dbErrCount `json:"by_source"`
	ByService []dbErrCount `json:"by_service"`
	ByServer  []dbErrCount `json:"by_server"`

	src, svc, srv map[string]int
	dbn           map[string]bool
}

// dbErrCount is how many of a group's errors one service, server or source had.
type dbErrCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

const (
	dbErrScan      = 4000
	dbErrGroupsMax = 200
	dbErrExamples  = 5
	dbErrBuckets   = 30
)

var dbErrLogLike = []string{"sqlstate", "does not exist", "doesn't exist", "violates", "syntax error", "duplicate key", "duplicate entry", "deadlock",
	"invalid input syntax", "foreign key", "unknown column", "constraint", "ora-0", "psycopg", "sqlalchemy", "operationalerror", "integrityerror",
	"programmingerror", "pq:", "pgx", "mysql", "postgres", "sqlite", "migration", "relation \"", "already exists", "too many connections", "lock wait timeout",
	"data truncated", "value too long", "out of range", "cannot be null", "database error", "sql error", "query failed"}

func dbSortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dbErrCounts lists m with the largest count first.
func dbErrCounts(m map[string]int) []dbErrCount {
	out := make([]dbErrCount, 0, len(m))
	for _, k := range dbSortedKeys(m) {
		out = append(out, dbErrCount{k, m[k]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

// GET /api/databases/errors?from=&to=&kind=&source=&q=&host=&server=
func (s *Server) handleDBErrors(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	from, to := tr.From.Format(tsLayout), tr.To.Format(tsLayout)
	wantSource := r.URL.Query().Get("source")
	var items []dbErrItem
	counts := map[string]int{"app_query": 0, "app_log": 0, "server_log": 0}

	if wantSource == "" || wantSource == "app_query" {
		res, err := s.db.Query(ctx, `SELECT created_at, service, target, detail, error FROM spans
WHERE kind = 'db' AND status = 'error' AND created_at >= ? AND created_at < ? ORDER BY id DESC LIMIT `+strconv.Itoa(dbErrScan), from, to)
		if err != nil && !missingTable(err, "spans") {
			s.fail(w, err)
			return
		}
		if res != nil {
			for _, row := range res.Rows {
				if len(row) != 5 || strings.TrimSpace(toString(row[4])) == "" {
					continue
				}
				_, dbn, _ := strings.Cut(toString(row[2]), "/")
				items = append(items, dbErrItem{at: toString(row[0]), source: "app_query", service: toString(row[1]), server: toString(row[2]), database: dbn,
					statement: toString(row[3]), message: toString(row[4])})
				counts["app_query"]++
			}
		}
	}
	if wantSource == "" || wantSource == "app_log" {
		likes := make([]string, len(dbErrLogLike))
		args := []any{from, to}
		for i, p := range dbErrLogLike {
			likes[i] = "LOWER(message) LIKE ?"
			args = append(args, "%"+p+"%")
		}
		res, err := s.db.Query(ctx, `SELECT created_at, service, message FROM app_logs
WHERE created_at >= ? AND created_at < ? AND severity >= 17 AND (`+strings.Join(likes, " OR ")+`) ORDER BY id DESC LIMIT `+strconv.Itoa(dbErrScan), args...)
		if err != nil && !missingTable(err, "app_logs") {
			s.fail(w, err)
			return
		}
		if res != nil {
			for _, row := range res.Rows {
				if len(row) != 3 {
					continue
				}
				msg := toString(row[2])
				if dbErrClassify(msg, "") == "other" {
					continue
				}
				items = append(items, dbErrItem{at: toString(row[0]), source: "app_log", service: toString(row[1]), message: msg})
				counts["app_log"]++
			}
		}
	}
	if wantSource == "" || wantSource == "server_log" {
		filter, err := dbFilter(r, "")
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		res, err := s.db.Query(ctx, `SELECT created_at, server, db_name, code, message, statement FROM db_errors
WHERE created_at >= ? AND created_at < ?`+filter+` ORDER BY id DESC LIMIT `+strconv.Itoa(dbErrScan), from, to)
		if err != nil && !missingTable(err, "db_errors") {
			s.fail(w, err)
			return
		}
		if res != nil {
			for _, row := range res.Rows {
				if len(row) != 6 {
					continue
				}
				items = append(items, dbErrItem{at: toString(row[0]), source: "server_log", server: toString(row[1]), database: toString(row[2]), code: toString(row[3]),
					message: toString(row[4]), statement: toString(row[5])})
				counts["server_log"]++
			}
		}
	}

	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	wantKind := r.URL.Query().Get("kind")
	groups := map[string]*dbErrGroup{}
	kindCounts := map[string]int{}
	span := tr.To.Sub(tr.From)
	bucketOf := func(at string) int {
		t, err := time.Parse(tsLayout, at)
		if err != nil || span <= 0 {
			return -1
		}
		return min(max(int(t.Sub(tr.From)*dbErrBuckets/span), 0), dbErrBuckets-1)
	}
	for _, it := range items {
		msg := strings.TrimSpace(it.message)
		kind := dbErrClassify(msg, it.statement)
		if q != "" && !strings.Contains(strings.ToLower(msg+" "+it.statement+" "+it.service+" "+it.server+" "+it.database), q) {
			continue
		}
		kindCounts[kind]++
		if wantKind != "" && kind != wantKind {
			continue
		}
		norm := dbErrNormalize(msg)
		sum := sha1.Sum([]byte(kind + "\x00" + norm))
		id := hex.EncodeToString(sum[:6])
		g := groups[id]
		if g == nil {
			k := dbErrKindOf(kind)
			g = &dbErrGroup{ID: id, Kind: kind, Label: k.Label, Hint: k.Hint, Title: clip(norm, 300), Object: dbErrObject(msg), Code: it.code,
				First: it.at, Last: it.at, Timeline: make([]int, dbErrBuckets), src: map[string]int{}, svc: map[string]int{}, srv: map[string]int{}, dbn: map[string]bool{}}
			if g.Code == "" {
				g.Code = dbErrCode(msg)
			}
			groups[id] = g
		}
		g.Count++
		if it.at < g.First {
			g.First = it.at
		}
		if it.at > g.Last {
			g.Last = it.at
		}
		if b := bucketOf(it.at); b >= 0 {
			g.Timeline[b]++
		}
		g.src[it.source]++
		if it.service != "" {
			g.svc[it.service]++
		}
		if it.server != "" {
			g.srv[it.server]++
		}
		if it.database != "" {
			g.dbn[it.database] = true
		}
		if g.Statement == "" && it.statement != "" {
			g.Statement = clip(it.statement, 4000)
		}
		// Items arrive newest first, so the first few are the latest examples.
		if len(g.Examples) < dbErrExamples {
			g.Examples = append(g.Examples, dbErrExample{At: it.at, Source: it.source, Service: it.service, Server: it.server, Database: it.database,
				Message: clip(msg, 1500), Statement: clip(it.statement, 4000)})
		}
	}
	out := make([]*dbErrGroup, 0, len(groups))
	for _, g := range groups {
		g.Sources, g.Services, g.Servers, g.Databases = dbSortedKeys(g.src), dbSortedKeys(g.svc), dbSortedKeys(g.srv), dbSortedKeys(g.dbn)
		g.BySource, g.ByService, g.ByServer = dbErrCounts(g.src), dbErrCounts(g.svc), dbErrCounts(g.srv)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Last != out[j].Last {
			return out[i].Last > out[j].Last
		}
		return out[i].Count > out[j].Count
	})
	if len(out) > dbErrGroupsMax {
		out = out[:dbErrGroupsMax]
	}
	kinds := make([]map[string]any, 0, len(dbErrKinds))
	for _, k := range dbErrKinds {
		kinds = append(kinds, map[string]any{"kind": k.Kind, "label": k.Label, "count": kindCounts[k.Kind]})
	}
	total := 0
	for _, n := range kindCounts {
		total += n
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": out, "kinds": kinds, "sources": counts, "total": total, "scanned": len(items),
		"from": tr.From.Format(time.RFC3339), "to": tr.To.Format(time.RFC3339)})
}
