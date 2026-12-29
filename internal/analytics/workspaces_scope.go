package analytics

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	sdk "github.com/styropyr0/visionary/sdks/go"

	"github.com/styropyr0/visionary/internal/db"
)

// scopedDB rewrites every statement of a scoped request so service data is read
// through the allowed services' rows only. Rows without a service are left out

type scopeKey struct{}

type wsScope struct {
	patterns []string
	ids      []int64
	home     int64
	// roleNone keeps the person's own role
	role role
	d    sdk.Dialect

	once  sync.Once
	preds map[string]string
}

func scopeFrom(ctx context.Context) *wsScope {
	sc, _ := ctx.Value(scopeKey{}).(*wsScope)
	return sc
}

func withScope(ctx context.Context, sc *wsScope) context.Context {
	return context.WithValue(ctx, scopeKey{}, sc)
}

func (sc *wsScope) key() string {
	if sc == nil {
		return ""
	}
	return strings.Join(sc.patterns, "\n") + "\x00" + fmt.Sprint(sc.ids)
}

func unscoped(ctx context.Context) context.Context {
	return withEnvironment(context.WithValue(ctx, scopeKey{}, (*wsScope)(nil)), "")
}

type scopeBy int

const (
	byService scopeBy = iota
	byInstance
	byHost
	byIncident
	byRule
	byCheck
	byTarget
	byReplay
	ownedOnly
	ownedShared
	affected
	hidden
)

type scopeRule struct {
	by  scopeBy
	col string
}

// Any table not listed is shared metadata or admin-only
var scopedTables = map[string]scopeRule{
	"API_LOGS": {byService, "service"}, "SPANS": {byService, "service"}, "ERRORS": {byService, "service"},
	"RELEASES": {byService, "service"}, "SYSTEM_METRICS": {byService, "service"}, "APP_LOGS": {byService, "service"},
	"METRICS": {byService, "service"}, "PROFILES": {byService, "service"}, "LOG_PATTERNS": {byService, "service"},
	"CI_PIPELINES": {byService, "service"}, "CI_JOBS": {byService, "service"}, "CI_TESTS": {byService, "service"},
	"CI_FLAKY_TESTS": {byService, "service"}, "JOB_RUNS": {byService, "service"},
	"ROLLUP_REQUESTS": {byService, "service"}, "ROLLUP_EDGES": {byService, "src"}, "HOST_INVENTORY": {byService, "service"},
	"SECURITY_EVENTS": {byService, "service"}, "CLIENT_EVENTS": {byService, "app"}, "RATE_LIMIT_EVENTS": {byService, "service"}, "APP_PACKAGES": {byService, "service"},
	"REPLAY_SESSIONS": {byService, "app"}, "REPLAY_CHUNKS": {by: byReplay},
	"ROLLUP_SYSTEM":  {by: byInstance},
	"HOST_PROCESSES": {by: byHost}, "HOST_MOUNTS": {by: byHost}, "HOST_UNITS": {by: byHost},
	"HOST_CONTAINERS": {by: byHost}, "CONTAINER_METRICS": {by: byHost}, "CONTAINER_EVENTS": {by: byHost},
	"CONTAINER_DETAILS": {by: byHost}, "CONTAINER_PROCESSES": {by: byHost}, "CONTAINER_IMAGES": {by: byHost},
	"HOST_GPUS": {by: byHost}, "HOST_GPU_PROCESSES": {by: byHost}, "HOST_SENSORS": {by: byHost}, "HOST_STORAGE": {by: byHost},
	"DB_SERVERS": {by: byHost}, "DB_STATS": {by: byHost}, "DB_SESSIONS": {by: byHost}, "DB_STATEMENTS": {by: byHost}, "DB_ERRORS": {by: byHost}, "DB_CONNECTIONS": {by: byHost},
	"QUEUE_BROKERS": {by: byHost}, "QUEUE_STATS": {by: byHost}, "BROKER_STATS": {by: byHost},
	"INCIDENTS":      {by: affected},
	"INCIDENT_ROLES": {by: byIncident}, "INCIDENT_TIMELINE": {by: byIncident}, "INCIDENT_LINKS": {by: byIncident},
	"INCIDENT_ACTIONS": {by: byIncident},
	"ALERT_RULES":      {by: ownedOnly}, "UPTIME_CHECKS": {by: ownedOnly},
	"ALERT_STATE": {by: byRule}, "ALERT_EVENTS": {by: byRule}, "ALERT_INCIDENTS": {by: byRule},
	"ALERT_DELIVERIES": {by: byRule}, "ALERT_RULE_HISTORY": {by: byRule},
	"UPTIME_RESULTS": {by: byCheck}, "UPTIME_CHECK_LOCATIONS": {by: byCheck}, "UPTIME_BROWSER_CHECKS": {by: byCheck}, "UPTIME_BROWSER_RESULTS": {by: byCheck},
	"UPTIME_CHECK_SETTINGS": {by: byCheck}, "UPTIME_RUN_DETAILS": {by: byCheck}, "UPTIME_HEARTBEAT_PINGS": {by: byCheck},
	"DASHBOARDS": {by: ownedShared}, "LOG_VIEWS": {by: ownedShared},
	"EXPLAIN_REQUESTS": {by: byTarget},
	"LOG_ARCHIVES":     {by: hidden}, "SECURITY_KNOWN": {by: hidden},
	"SECURITY_RULES": {by: hidden},
}

var ownedTables = map[string]bool{"ALERT_RULES": true, "UPTIME_CHECKS": true, "DASHBOARDS": true, "LOG_VIEWS": true}

var sharedInScope = map[string]bool{"ANALYTICS_PANELS": true}

func (sc *wsScope) pred(table string) (string, bool) {
	sc.once.Do(sc.buildPreds)
	p, ok := sc.preds[table]
	return p, ok
}

func (sc *wsScope) buildPreds() {
	sc.preds = make(map[string]string, len(scopedTables))
	owned := "1 = 0"
	shared := "workspace_id IS NULL"
	if len(sc.ids) > 0 {
		list := make([]string, len(sc.ids))
		for i, id := range sc.ids {
			list[i] = strconv.FormatInt(id, 10)
		}
		owned = "workspace_id IN (" + strings.Join(list, ", ") + ")"
		shared = "(workspace_id IS NULL OR " + owned + ")"
	}
	for table, r := range scopedTables {
		var p string
		switch r.by {
		case byService:
			p = sc.serviceMatch(r.col)
		case byInstance:
			p = "instance IN (SELECT instance FROM system_metrics WHERE " + sc.serviceMatch("service") + ")"
		case byHost:
			p = "host IN (SELECT host FROM host_inventory WHERE " + sc.serviceMatch("service") + ")"
		case affected:
			p = sc.affectedMatch()
		case byIncident:
			p = "incident_id IN (SELECT id FROM incidents WHERE " + sc.affectedMatch() + ")"
		case ownedOnly:
			p = owned
		case ownedShared:
			p = shared
		case byRule:
			p = "rule_id IN (SELECT id FROM alert_rules WHERE " + owned + ")"
		case byCheck:
			p = "check_id IN (SELECT id FROM uptime_checks WHERE " + owned + ")"
		case byReplay:
			p = "session_id IN (SELECT session_id FROM replay_sessions WHERE " + sc.serviceMatch("app") + ")"
		case byTarget:
			p = "target IN (SELECT target FROM spans WHERE " + sc.serviceMatch("service") + ")"
		default:
			p = "1 = 0"
		}
		sc.preds[table] = p
	}
}

func (sc *wsScope) binary(col string) string {
	if sc.d == sdk.MySQL {
		return col + " COLLATE utf8mb4_bin"
	}
	return col
}

func (sc *wsScope) like(col, glob string) string {
	if sc.d == sdk.SQLite {
		return col + " GLOB '" + glob + "'"
	}
	pat := strings.NewReplacer("_", "!_", "*", "%").Replace(glob)
	return sc.binary(col) + " LIKE '" + pat + "' ESCAPE '!'"
}

// Patterns are checked against servicePattern when saved, so they quote safely
func (sc *wsScope) serviceMatch(col string) string {
	var exact, parts []string
	for _, p := range sc.patterns {
		switch {
		case p == "*":
			parts = append(parts, "("+col+" IS NOT NULL AND "+col+" <> '')")
		case strings.Contains(p, "*"):
			parts = append(parts, sc.like(col, p))
		default:
			exact = append(exact, "'"+p+"'")
		}
	}
	if len(exact) > 0 {
		parts = append(parts, sc.binary(col)+" IN ("+strings.Join(exact, ", ")+")")
	}
	if len(parts) == 0 {
		return "1 = 0"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// services is a JSON list of names, which can't hold quotes,
// so a quote marks where each name starts and ends
func (sc *wsScope) affectedMatch() string {
	var parts []string
	for _, p := range sc.patterns {
		if p == "*" {
			parts = append(parts, "services <> '[]'")
			continue
		}
		core := strings.Trim(p, "*")
		glob := "*" + core + "*"
		if !strings.HasPrefix(p, "*") {
			glob = "*\"" + strings.TrimPrefix(glob, "*")
		}
		if !strings.HasSuffix(p, "*") {
			glob = strings.TrimSuffix(glob, "*") + "\"*"
		}
		parts = append(parts, sc.like("services", glob))
	}
	if len(parts) == 0 {
		return "1 = 0"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func (sc *wsScope) rewrite(sql string, untrusted bool) (string, error) {
	return rowFilter{sc: sc}.rewrite(sql, untrusted)
}

// rowFilter is what a request reads through: its workspace's services, its
// environment, or both. Only the workspace restricts what SQL may name.
type rowFilter struct {
	sc  *wsScope
	env string
}

func filterFrom(ctx context.Context) (rowFilter, bool) {
	f := rowFilter{scopeFrom(ctx), environmentFrom(ctx)}
	return f, f.sc != nil || f.env != ""
}

func (f rowFilter) pred(table string) (string, bool) {
	var p string
	var ok bool
	if f.sc != nil {
		p, ok = f.sc.pred(table)
	}
	if f.env != "" {
		if e, has := envPred(table, f.env); has {
			if ok {
				return "(" + p + ") AND " + e, true
			}
			return e, true
		}
	}
	return p, ok
}

// untrusted SQL may name only scoped tables, the shared ones and its own CTEs
func (f rowFilter) rewrite(sql string, untrusted bool) (string, error) {
	sc := f.sc
	toks, err := scanTokens(sql, !untrusted)
	if err != nil {
		return "", err
	}
	refs, err := tableRefs(toks)
	if err != nil {
		return "", err
	}
	// Only a workspace limits which tables may be named
	untrusted = untrusted && sc != nil
	var ctes map[string]bool
	if untrusted {
		ctes = cteNames(toks)
	}
	var b strings.Builder
	last := 0
	for _, i := range refs {
		t := toks[i]
		next := ""
		if i+1 < len(toks) {
			next = toks[i+1].text
		}
		switch {
		case next == "(":
			continue
		case next == ".":
			if sc != nil && i+2 < len(toks) {
				if _, ok := scopedTables[toks[i+2].text]; ok || untrusted {
					return "", fmt.Errorf("%s can't be read with a schema name inside a workspace", strings.ToLower(toks[i+2].text))
				}
			}
			continue
		case i >= 2 && toks[i-2].text == "DELETE":
			continue
		}
		p, ok := f.pred(t.text)
		if !ok {
			if untrusted && !ctes[t.text] && !sharedInScope[t.text] {
				return "", fmt.Errorf("%s can't be read inside a workspace", strings.ToLower(t.text))
			}
			continue
		}
		name := sql[t.pos:t.end]
		b.WriteString(sql[last:t.pos])
		b.WriteString("(SELECT * FROM " + name + " WHERE " + p + ")")
		if !hasAlias(toks, i) {
			b.WriteString(" " + name)
		}
		last = t.end
	}
	b.WriteString(sql[last:])
	return b.String(), nil
}

var aliasStops = map[string]bool{
	"WHERE": true, "GROUP": true, "ORDER": true, "LIMIT": true, "OFFSET": true, "HAVING": true, "WINDOW": true,
	"UNION": true, "EXCEPT": true, "INTERSECT": true, "JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true,
	"FULL": true, "CROSS": true, "NATURAL": true, "OUTER": true, "ON": true, "USING": true, "FOR": true,
	"FETCH": true, "SET": true, "VALUES": true, "RETURNING": true, "LATERAL": true,
}

func hasAlias(toks []token, i int) bool {
	if i+1 >= len(toks) {
		return false
	}
	t := toks[i+1]
	return t.kind == tokName || t.kind == tokWord && !aliasStops[t.text]
}

func cteNames(toks []token) map[string]bool {
	out := map[string]bool{}
	for i := range toks {
		if toks[i].kind != tokWord || toks[i].text != "WITH" {
			continue
		}
		j := i + 1
		if j < len(toks) && toks[j].text == "RECURSIVE" {
			j++
		}
		for j < len(toks) && isIdent(toks[j]) {
			name := toks[j].text
			j++
			if j < len(toks) && toks[j].text == "(" {
				j = closeParen(toks, j) + 1
			}
			if j >= len(toks) || toks[j].text != "AS" {
				break
			}
			j++
			for j < len(toks) && (toks[j].text == "NOT" || toks[j].text == "MATERIALIZED") {
				j++
			}
			if j >= len(toks) || toks[j].text != "(" {
				break
			}
			out[name] = true
			j = closeParen(toks, j) + 1
			if j >= len(toks) || toks[j].text != "," {
				break
			}
			j++
		}
	}
	return out
}

func closeParen(toks []token, open int) int {
	depth := 0
	for k := open; k < len(toks); k++ {
		switch toks[k].text {
		case "(":
			depth++
		case ")":
			if depth--; depth == 0 {
				return k
			}
		}
	}
	return len(toks)
}

func (sc *wsScope) restrictWrite(sql string) (string, error) {
	toks, err := scanTokens(sql, true)
	if err != nil {
		return "", err
	}
	target := -1
	switch {
	case len(toks) > 1 && toks[0].text == "UPDATE":
		target = 1
	case len(toks) > 2 && toks[0].text == "DELETE" && toks[1].text == "FROM":
		target = 2
	}
	if target < 0 {
		return sql, nil
	}
	p, ok := sc.pred(toks[target].text)
	if !ok {
		return sql, nil
	}
	depth, where, cut := 0, -1, len(sql)
loop:
	for i := target + 1; i < len(toks); i++ {
		switch t := toks[i]; {
		case t.text == "(":
			depth++
		case t.text == ")":
			depth--
		case depth > 0 || t.kind != tokWord:
		case t.text == "WHERE" && where < 0:
			where = i
		case t.text == "ORDER" || t.text == "LIMIT" || t.text == "RETURNING":
			cut = t.pos
			break loop
		}
	}
	if where < 0 {
		return strings.TrimRight(sql[:cut], " \n\t") + " WHERE " + p + " " + sql[cut:], nil
	}
	cond := strings.TrimSpace(sql[toks[where].end:cut])
	return sql[:toks[where].end] + " (" + cond + ") AND " + p + " " + sql[cut:], nil
}

func ownedInsert(sql string) string {
	toks, err := scanTokens(sql, true)
	if err != nil || len(toks) < 3 || toks[0].text != "INSERT" || toks[1].text != "INTO" || !ownedTables[toks[2].text] {
		return ""
	}
	return strings.ToLower(toks[2].text)
}

type scopedDB struct{ db.DB }

func scopeFailed(err error) error {
	return &db.QueryError{Err: fmt.Errorf("workspace filter: %w", err)}
}

func (f rowFilter) failed(err error) error {
	if f.sc == nil {
		return &db.QueryError{Err: fmt.Errorf("environment filter: %w", err)}
	}
	return scopeFailed(err)
}

func (d scopedDB) Query(ctx context.Context, query string, args ...any) (*db.Rows, error) {
	if f, ok := filterFrom(ctx); ok {
		q, err := f.rewrite(query, false)
		if err != nil {
			return nil, f.failed(err)
		}
		query = q
	}
	return d.DB.Query(ctx, query, args...)
}

func (d scopedDB) QueryUntrusted(ctx context.Context, query string) (*db.Rows, error) {
	if f, ok := filterFrom(ctx); ok {
		q, err := f.rewrite(query, true)
		if err != nil {
			return nil, f.failed(err)
		}
		query = q
	}
	return d.DB.QueryUntrusted(ctx, query)
}

func (d scopedDB) Exec(ctx context.Context, query string, args ...any) error {
	if sc := scopeFrom(ctx); sc != nil {
		q, err := sc.restrictWrite(query)
		if err != nil {
			return scopeFailed(err)
		}
		query = q
	}
	return d.DB.Exec(ctx, query, args...)
}

func (d scopedDB) InsertID(ctx context.Context, query string, args ...any) (int64, error) {
	id, err := d.DB.InsertID(ctx, query, args...)
	if sc := scopeFrom(ctx); err == nil && sc != nil && sc.home > 0 {
		if table := ownedInsert(query); table != "" {
			err = d.DB.Exec(ctx, `UPDATE `+table+` SET workspace_id = ? WHERE id = ?`, sc.home, id)
		}
	}
	return id, err
}
