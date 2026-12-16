package analytics

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// Where requests come from: addresses are looked up in the location database
// when a page is read, so a new database also places requests already stored

const (
	locationMaxGroups = 60000
	locationMaxCities = 400
	locationIPText    = 60000
	locationIPChunks  = 4
)

func (s *Server) locationsRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/locations", s.authed(s.handleLocations))
	mux.Handle("GET /api/locations/{country}", s.authed(s.handleLocationCountry))
}

type originKind string

const (
	originPublic  originKind = "public"
	originPrivate originKind = "private"
	originNone    originKind = "none"
)

type origin struct {
	IP      string     `json:"ip"`
	Kind    originKind `json:"kind"`
	Enabled bool       `json:"enabled"`
	Place   string     `json:"place,omitempty"`
	Country string     `json:"country,omitempty"`
	City    string     `json:"city,omitempty"`
	Network string     `json:"network,omitempty"`
	ASN     uint       `json:"asn,omitempty"`
}

func originKindOf(ip string) originKind {
	a, err := netip.ParseAddr(strings.TrimSpace(ip))
	switch {
	case err != nil || a.IsUnspecified():
		return originNone
	case !publicAddr(a):
		return originPrivate
	}
	return originPublic
}

func (s *Server) originOf(ip string) origin {
	g := s.lookupIP(ip)
	return origin{IP: ip, Kind: originKindOf(ip), Enabled: s.geoEnabled(), Place: g.place(), Country: g.Country, City: g.City, Network: g.Org, ASN: g.ASN}
}

func (s *Server) originsIn(res *Result) map[string]origin {
	out := map[string]origin{}
	i := slices.Index(res.Columns, "ip")
	if i < 0 {
		return out
	}
	for _, row := range res.Rows {
		ip := toString(row[i])
		if _, ok := out[ip]; !ok && ip != "" {
			out[ip] = s.originOf(ip)
		}
	}
	return out
}

func (s *Server) traceOrigin(reqs *Result) *origin {
	rows := rowMaps(reqs)
	if len(rows) == 0 {
		return nil
	}
	first := rows[0]
	for _, r := range rows {
		if toString(r["parent_span_id"]) == "" {
			first = r
			break
		}
	}
	o := s.originOf(toString(first["ip"]))
	return &o
}

type latencyStats struct {
	requests, errors4, errors5 int64
	sum, lo, hi                float64
	hist                       []float64
}

func (l *latencyStats) add(o *latencyStats) {
	if o.requests == 0 {
		return
	}
	if l.requests == 0 || o.lo < l.lo {
		l.lo = o.lo
	}
	l.hi = math.Max(l.hi, o.hi)
	l.requests += o.requests
	l.errors4 += o.errors4
	l.errors5 += o.errors5
	l.sum += o.sum
	if l.hist == nil {
		l.hist = make([]float64, len(rollupEdges)+1)
	}
	for i, n := range o.hist {
		l.hist[i] += n
	}
}

func (l *latencyStats) fields() map[string]any {
	out := map[string]any{"requests": l.requests, "errors_4xx": l.errors4, "errors_5xx": l.errors5, "avg_ms": nil, "p95_ms": nil, "error_rate": 0.0}
	if l.requests > 0 {
		out["avg_ms"] = l.sum / float64(l.requests)
		out["p95_ms"] = histQuantile(l.hist, l.lo, l.hi, 0.95)
		out["error_rate"] = 100 * float64(l.errors5) / float64(l.requests)
	}
	return out
}

type ipStats struct {
	ip  string
	geo geoInfo
	latencyStats
}

func locationFilter(r *http.Request, tr timeRange) (string, []any) {
	where := "created_at >= ? AND created_at < ?"
	args := []any{tr.From.Format(tsLayout), tr.To.Format(tsLayout)}
	if v := strings.TrimSpace(r.URL.Query().Get("service")); v != "" {
		where += " AND service = ?"
		args = append(args, v)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("route")); v != "" {
		where += " AND route = ?"
		args = append(args, v)
	}
	return where, args
}

func latencyBucketSQL() string {
	var b strings.Builder
	b.WriteString("CASE")
	for i, e := range rollupEdges {
		b.WriteString(" WHEN duration_ms < " + strconv.FormatFloat(e, 'f', -1, 64) + " THEN " + strconv.Itoa(i))
	}
	return b.String() + " ELSE " + strconv.Itoa(len(rollupEdges)) + " END"
}

func (s *Server) requestsByIP(ctx context.Context, where string, args []any) ([]*ipStats, bool, error) {
	res, err := s.db.Query(ctx, `SELECT COALESCE(ip, '') AS addr, `+latencyBucketSQL()+` AS band, COUNT(*) AS n, SUM(duration_ms) AS total_ms,
  MIN(duration_ms) AS min_ms, MAX(duration_ms) AS max_ms, `+countIf("status >= 400 AND status < 500")+` AS e4, `+countIf("status >= 500")+` AS e5
FROM api_logs WHERE `+where+`
GROUP BY 1, 2 ORDER BY 3 DESC LIMIT `+strconv.Itoa(locationMaxGroups+1), args...)
	if err != nil {
		return nil, false, dbErr(err)
	}
	rows := res.Rows
	cut := len(rows) > locationMaxGroups
	if cut {
		rows = rows[:locationMaxGroups]
	}
	byIP := map[string]*ipStats{}
	var out []*ipStats
	for _, row := range rows {
		ip := toString(row[0])
		st := byIP[ip]
		if st == nil {
			st = &ipStats{ip: ip, geo: s.lookupIP(ip)}
			byIP[ip] = st
			out = append(out, st)
		}
		one := latencyStats{requests: toInt(row[2]), sum: toFloat(row[3]), lo: toFloat(row[4]), hi: toFloat(row[5]), errors4: toInt(row[6]), errors5: toInt(row[7]), hist: make([]float64, len(rollupEdges)+1)}
		one.hist[min(max(int(toInt(row[1])), 0), len(rollupEdges))] = float64(one.requests)
		st.add(&one)
	}
	slices.SortStableFunc(out, func(a, b *ipStats) int { return cmp.Compare(b.requests, a.requests) })
	return out, cut, nil
}

type placeStats struct {
	latencyStats
	geo    geoInfo
	ips    int
	cities map[string]bool
}

func groupPlaces(ips []*ipStats, key func(*ipStats) string) []*placeStats {
	by := map[string]*placeStats{}
	var out []*placeStats
	for _, st := range ips {
		k := key(st)
		if k == "" {
			continue
		}
		p := by[k]
		if p == nil {
			p = &placeStats{geo: st.geo, cities: map[string]bool{}}
			by[k] = p
			out = append(out, p)
		}
		p.add(&st.latencyStats)
		p.ips++
		if st.geo.City != "" {
			p.cities[st.geo.City] = true
		}
	}
	slices.SortStableFunc(out, func(a, b *placeStats) int { return cmp.Compare(b.requests, a.requests) })
	return out
}

func cityKey(st *ipStats) string {
	if !st.geo.HasLoc || st.geo.Country == "" {
		return ""
	}
	if st.geo.City == "" {
		return st.geo.Country
	}
	return st.geo.Country + "\x00" + st.geo.City
}

func cityList(ips []*ipStats, limit int) []map[string]any {
	out := []map[string]any{}
	for _, p := range groupPlaces(ips, cityKey) {
		if len(out) == limit {
			break
		}
		m := p.fields()
		m["city"], m["country"], m["country_name"] = p.geo.City, p.geo.Country, p.geo.CountryName
		m["lat"], m["lon"], m["ips"] = p.geo.Lat, p.geo.Lon, p.ips
		out = append(out, m)
	}
	return out
}

func (s *Server) geoSource() string {
	in := s.intel()
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.city.r == nil {
		return ""
	}
	return in.city.r.Metadata.DatabaseType
}

func (s *Server) handleLocations(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	if !s.geoEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "can_admin": s.can(r, "admin")})
		return
	}
	where, args := locationFilter(r, tr)
	var ips []*ipStats
	var cut bool
	var total, previous map[string]any
	services := []string{}
	g, ctx := errgroup.WithContext(r.Context())
	g.Go(func() (err error) {
		ips, cut, err = s.requestsByIP(ctx, where, args)
		return
	})
	totals := func(where string, args []any) (map[string]any, error) {
		res, err := s.db.Query(ctx, `SELECT COUNT(*), AVG(duration_ms), `+countIf("status >= 500")+` FROM api_logs WHERE `+where, args...)
		if err != nil {
			return nil, dbErr(err)
		}
		out := map[string]any{"requests": int64(0), "avg_ms": nil, "error_rate": nil}
		if len(res.Rows) == 1 && toInt(res.Rows[0][0]) > 0 {
			row := res.Rows[0]
			out["requests"], out["avg_ms"] = toInt(row[0]), toFloat(row[1])
			out["error_rate"] = 100 * toFloat(row[2]) / toFloat(row[0])
		}
		return out, nil
	}
	g.Go(func() (err error) {
		total, err = totals(where, args)
		return
	})
	g.Go(func() (err error) {
		pw, pa := locationFilter(r, tr.previous())
		previous, err = totals(pw, pa)
		return
	})
	g.Go(func() error {
		res, err := s.db.Query(ctx, `SELECT service, COUNT(*) AS n FROM api_logs WHERE created_at >= ? AND created_at < ? AND service IS NOT NULL AND service <> ''
GROUP BY service ORDER BY n DESC LIMIT 200`, args[0], args[1])
		if err != nil {
			return dbErr(err)
		}
		for _, row := range res.Rows {
			services = append(services, toString(row[0]))
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		s.fail(w, err)
		return
	}

	var all latencyStats
	unknown := map[string]int64{"none": 0, "private": 0, "unlisted": 0}
	var located int64
	for _, st := range ips {
		all.add(&st.latencyStats)
		switch kind := originKindOf(st.ip); {
		case st.geo.Country != "":
			located += st.requests
		case kind == originPublic:
			unknown["unlisted"] += st.requests
		default:
			unknown[string(kind)] += st.requests
		}
	}
	countries := []map[string]any{}
	for _, p := range groupPlaces(ips, func(st *ipStats) string { return st.geo.Country }) {
		m := p.fields()
		m["code"], m["name"], m["ips"], m["cities"] = p.geo.Country, fallback(p.geo.CountryName, p.geo.Country), p.ips, len(p.cities)
		countries = append(countries, m)
	}
	total["p95_ms"] = all.fields()["p95_ms"]
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true, "can_admin": s.can(r, "admin"), "source": s.geoSource(), "total": total, "previous": previous, "located": located,
		"covered": all.requests, "cut": cut, "unknown": unknown, "countries": countries, "cities": cityList(ips, locationMaxCities), "services": services,
	})
}

func ipLists(ips []*ipStats) (lists []string, covered int) {
	var b strings.Builder
	for _, st := range ips {
		if a, err := netip.ParseAddr(st.ip); err != nil || a.Zone() != "" {
			continue
		}
		if b.Len()+len(st.ip)+3 > locationIPText {
			lists = append(lists, b.String())
			b.Reset()
			if len(lists) == locationIPChunks {
				return lists, covered
			}
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString("'" + st.ip + "'")
		covered++
	}
	if b.Len() > 0 {
		lists = append(lists, b.String())
	}
	return lists, covered
}

func (s *Server) handleLocationCountry(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	code := strings.ToUpper(r.PathValue("country"))
	if len(code) != 2 {
		writeError(w, http.StatusBadRequest, "country must be a two-letter code")
		return
	}
	if !s.geoEnabled() {
		writeError(w, http.StatusConflict, "no location database is set")
		return
	}
	where, args := locationFilter(r, tr)
	all, _, err := s.requestsByIP(r.Context(), where, args)
	if err != nil {
		s.fail(w, err)
		return
	}
	var ips []*ipStats
	var total latencyStats
	name := code
	for _, st := range all {
		if st.geo.Country == code {
			ips = append(ips, st)
			total.add(&st.latencyStats)
			name = fallback(st.geo.CountryName, name)
		}
	}

	type point struct{ requests, errors, ms float64 }
	series := map[int64]*point{}
	routes := map[[2]string]*point{}
	statuses := map[int64]int64{}
	lists, covered := ipLists(ips)
	for _, list := range lists {
		scoped := where + " AND ip IN (" + list + ")"
		res, err := s.db.Query(r.Context(), tr.render(`SELECT {{t}} AS t, COUNT(*) AS n, `+countIf("status >= 500")+` AS e5, SUM(duration_ms) AS total_ms
FROM api_logs WHERE `+scoped+` GROUP BY 1`, s.q), args...)
		if err != nil {
			s.fail(w, dbErr(err))
			return
		}
		for _, row := range res.Rows {
			p := series[toInt(row[0])]
			if p == nil {
				p = &point{}
				series[toInt(row[0])] = p
			}
			p.requests, p.errors, p.ms = p.requests+toFloat(row[1]), p.errors+toFloat(row[2]), p.ms+toFloat(row[3])
		}
		res, err = s.db.Query(r.Context(), `SELECT method, COALESCE(route, path) AS r, status, COUNT(*) AS n, SUM(duration_ms) AS total_ms
FROM api_logs WHERE `+scoped+` GROUP BY method, COALESCE(route, path), status ORDER BY n DESC LIMIT 5000`, args...)
		if err != nil {
			s.fail(w, dbErr(err))
			return
		}
		for _, row := range res.Rows {
			k, status, n := [2]string{toString(row[0]), toString(row[1])}, toInt(row[2]), toInt(row[3])
			p := routes[k]
			if p == nil {
				p = &point{}
				routes[k] = p
			}
			p.requests += float64(n)
			p.ms += toFloat(row[4])
			if status >= 500 {
				p.errors += float64(n)
			}
			statuses[status/100] += n
		}
	}

	points := [][]any{}
	for t := tr.From.Unix() / tr.Bucket * tr.Bucket; t < tr.To.Unix(); t += tr.Bucket {
		p := series[t]
		if p == nil || p.requests == 0 {
			points = append(points, []any{t, 0, 0, nil})
			continue
		}
		points = append(points, []any{t, p.requests, p.errors, p.ms / p.requests})
	}
	routeRows := [][]any{}
	for k, p := range routes {
		routeRows = append(routeRows, []any{k[0], k[1], int64(p.requests), p.ms / p.requests, 100 * p.errors / p.requests})
	}
	slices.SortFunc(routeRows, func(a, b []any) int {
		return cmp.Or(cmp.Compare(b[2].(int64), a[2].(int64)), cmp.Compare(a[1].(string), b[1].(string)))
	})
	classes := map[string]int64{}
	for c, n := range statuses {
		classes[strconv.FormatInt(c, 10)+"xx"] = n
	}
	networks := []map[string]any{}
	for _, p := range groupPlaces(ips, func(st *ipStats) string { return st.geo.Org }) {
		if len(networks) == 15 {
			break
		}
		m := p.fields()
		m["network"], m["asn"], m["ips"] = p.geo.Org, p.geo.ASN, p.ips
		networks = append(networks, m)
	}
	addresses := []map[string]any{}
	for _, st := range ips[:min(len(ips), 25)] {
		m := st.fields()
		m["ip"], m["city"], m["network"] = st.ip, st.geo.City, st.geo.Org
		addresses = append(addresses, m)
	}
	result := func(cols []string, rows [][]any) *Result {
		return &Result{Columns: cols, Rows: rows, Bucket: tr.Bucket, From: tr.From.Format(time.RFC3339Nano), To: tr.To.Format(time.RFC3339Nano)}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code": code, "name": name, "total": total.fields(), "ips": len(ips), "ips_covered": covered, "statuses": classes,
		"series":    result([]string{"t", "requests", "errors", "avg_ms"}, points),
		"routes":    result([]string{"method", "route", "requests", "avg_ms", "error_rate"}, routeRows[:min(len(routeRows), 25)]),
		"cities":    cityList(ips, 25),
		"networks":  networks,
		"addresses": addresses,
	})
}
