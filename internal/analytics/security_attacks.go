package analytics

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
)

// handleAttacks answers GET /api/security/attacks: a Sankey of attacking
// countries -> OWASP category -> target API route, plus the same
// attack-origin city dots Locations draws for ordinary traffic, but built
// from security_events (every source: rules, hardcoded detectors, the host
// agent) rather than api_logs. A finding's own kind carries the OWASP tag,
// resolved at query time via resolveOWASP, so this works over events written
// before the tag existed.
func (s *Server) handleAttacks(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.rangeOf(w, r)
	if !ok {
		return
	}
	if !s.geoEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "can_admin": s.can(r, "admin")})
		return
	}
	ctx := r.Context()
	owaspFilter := strings.TrimSpace(r.URL.Query().Get("owasp"))
	from, to := tr.From.Format(tsLayout), tr.To.Format(tsLayout)

	type eventRow struct {
		ip, kind, target string
		n                int64
	}
	res, err := s.db.Query(ctx, `SELECT COALESCE(ip,''), kind, COALESCE(target,''), COUNT(*) AS n
FROM security_events WHERE created_at >= ? AND created_at < ? AND ip IS NOT NULL AND ip <> ''
GROUP BY ip, kind, target`, from, to)
	if err != nil {
		s.fail(w, dbErr(err))
		return
	}
	rows := make([]eventRow, 0, len(res.Rows))
	kindSet := map[string]bool{}
	for _, row := range res.Rows {
		rows = append(rows, eventRow{ip: toString(row[0]), kind: toString(row[1]), target: toString(row[2]), n: toInt(row[3])})
		kindSet[toString(row[1])] = true
	}
	kinds := make([]string, 0, len(kindSet))
	for k := range kindSet {
		kinds = append(kinds, k)
	}
	tags, err := s.resolveOWASP(ctx, kinds)
	if err != nil {
		s.fail(w, err)
		return
	}

	// Drop rows whose kind carries no OWASP tag, and apply the owasp
	// filter if given; a row here always has a non-empty tag, so
	// untagged/unrecognized kinds never show up as a blank or "Other"
	// OWASP node further down.
	type attack struct {
		ip, owasp, target string
		n                 int64
	}
	var attacks []attack
	needsRoute := map[string]bool{}
	for _, row := range rows {
		tag, ok := tags[row.kind]
		if !ok || (owaspFilter != "" && tag.OWASP != owaspFilter) {
			continue
		}
		attacks = append(attacks, attack{ip: row.ip, owasp: tag.OWASP, target: row.target, n: row.n})
		if row.target == row.ip || row.target == "" {
			needsRoute[row.ip] = true
		}
	}

	// Recover a route for every ip whose finding's target is just the ip
	// itself (or empty): the top route it actually hit in api_logs, over
	// the same range, via the IN-list pattern handleLocationCountry uses.
	var toRecover []*ipStats
	for ip := range needsRoute {
		toRecover = append(toRecover, &ipStats{ip: ip, geo: s.lookupIP(ip)})
	}
	routeOf := map[string]string{}
	if len(toRecover) > 0 {
		type best struct {
			route string
			n     int64
		}
		bestByIP := map[string]best{}
		lists, _ := ipLists(toRecover)
		for _, list := range lists {
			res, err := s.db.Query(ctx, `SELECT ip, COALESCE(route, path) AS r, COUNT(*) AS n FROM api_logs
WHERE created_at >= ? AND created_at < ? AND ip IN (`+list+`) GROUP BY ip, COALESCE(route, path)`, from, to)
			if err != nil {
				s.fail(w, dbErr(err))
				return
			}
			for _, row := range res.Rows {
				ip, route, n := toString(row[0]), toString(row[1]), toInt(row[2])
				if cur, ok := bestByIP[ip]; !ok || n > cur.n {
					bestByIP[ip] = best{route, n}
				}
			}
		}
		for ip, b := range bestByIP {
			routeOf[ip] = b.route
		}
	}

	// Aggregate into (source_country, owasp, target_route) triples. The
	// OWASP column is never capped; source_country and target_route fold
	// to "Other" below once every row is counted.
	type sankeyKey struct{ country, owasp, route string }
	agg := map[sankeyKey]int64{}
	ipCounts := map[string]int64{}
	for _, a := range attacks {
		route := a.target
		if a.target == a.ip || a.target == "" {
			if r, ok := routeOf[a.ip]; ok && r != "" {
				route = r
			} else {
				route = "Other"
			}
		}
		country := s.lookupIP(a.ip).Country
		if country == "" {
			country = "Other"
		}
		agg[sankeyKey{country, a.owasp, route}] += a.n
		ipCounts[a.ip] += a.n
	}

	// Cap at the top 8 countries and top 10 routes by total count,
	// folding every other one into "Other"; colliding post-fold keys
	// merge into one row instead of staying separate.
	countryTotal, routeTotal := map[string]int64{}, map[string]int64{}
	for k, n := range agg {
		countryTotal[k.country] += n
		routeTotal[k.route] += n
	}
	topCountries := topKeysByCount(countryTotal, 8)
	topRoutes := topKeysByCount(routeTotal, 10)
	folded := map[sankeyKey]int64{}
	for k, n := range agg {
		country, route := k.country, k.route
		if !topCountries[country] {
			country = "Other"
		}
		if !topRoutes[route] {
			route = "Other"
		}
		folded[sankeyKey{country, k.owasp, route}] += n
	}
	sankey := make([]map[string]any, 0, len(folded))
	for k, n := range folded {
		sankey = append(sankey, map[string]any{"source_country": k.country, "owasp": k.owasp, "target_route": k.route, "count": n})
	}
	slices.SortFunc(sankey, func(a, b map[string]any) int {
		return cmp.Or(
			cmp.Compare(b["count"].(int64), a["count"].(int64)),
			cmp.Compare(a["source_country"].(string), b["source_country"].(string)),
			cmp.Compare(a["owasp"].(string), b["owasp"].(string)),
			cmp.Compare(a["target_route"].(string), b["target_route"].(string)),
		)
	})

	// The map of attack origins isn't capped by the Sankey's top-8/10: it
	// shows up to locationMaxCities cities, same ceiling Locations uses.
	cityIPs := make([]*ipStats, 0, len(ipCounts))
	for ip, n := range ipCounts {
		cityIPs = append(cityIPs, &ipStats{ip: ip, geo: s.lookupIP(ip), latencyStats: latencyStats{requests: n}})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true, "can_admin": s.can(r, "admin"), "source": s.geoSource(),
		"sankey": sankey, "cities": cityList(cityIPs, locationMaxCities),
	})
}

// topKeysByCount is the set of the n keys with the highest counts, ties
// broken by key so the result is deterministic.
func topKeysByCount(counts map[string]int64, n int) map[string]bool {
	type entry struct {
		key string
		n   int64
	}
	entries := make([]entry, 0, len(counts))
	for k, c := range counts {
		entries = append(entries, entry{k, c})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(cmp.Compare(b.n, a.n), cmp.Compare(a.key, b.key))
	})
	out := make(map[string]bool, min(n, len(entries)))
	for _, e := range entries[:min(n, len(entries))] {
		out[e.key] = true
	}
	return out
}
