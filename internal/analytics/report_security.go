package analytics

import (
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// securityReportData is what the security report reads. Prev and PrevKinds
// cover the window of the same length before; Incidents is nil when they
// could not be read, and Audit is nil for people who are not admins.
type securityReportData struct {
	App                              string
	From, To, Generated              time.Time
	Loc                              *time.Location
	Summary, Prev                    map[string]any
	Kinds, PrevKinds                 []map[string]any
	FindingIPs, TopIPs, Paths, Hosts []map[string]any
	Trend, Logins                    []map[string]any
	Incidents                        []*secIncident
	Noise                            int // addresses left out of Incidents as background scanning
	Posture                          []postureItem
	PostureRead                      bool
	Blocks                           []block
	Sources                          map[string]ipSource
	Coverage                         securityCoverage
	Audit                            *securityAudit
}

// ipSource is what is known about an address besides what it did.
type ipSource struct {
	Place, Network string
	Listed         []string
}

type securityCoverage struct {
	Geo, Packages bool
	Blocklists    int
}

type securityAudit struct {
	Entries []map[string]any
	Counts  []auditCount
	Err     error
}

// securityReportPDF is the security report over tr. The audit section is
// only there for admins, as on the page. A part that can't be read is left
// out rather than failing the report.
func (s *Server) securityReportPDF(ctx context.Context, tr timeRange, admin bool, loc *time.Location) ([]byte, error) {
	panels := s.security().panels
	skipped := func(part string, err error) {
		s.logger.Info("security report: part skipped", "part", part, "err", userMessage(err))
	}
	run := func(name string, tr timeRange) []map[string]any {
		sql, ok := panels[name]
		if !ok {
			return nil
		}
		res, err := s.runTemplate(ctx, sql, tr, true)
		if err != nil {
			skipped(name, err)
			return nil
		}
		return rowMaps(res)
	}
	first := func(rows []map[string]any) map[string]any {
		if len(rows) == 0 {
			return map[string]any{}
		}
		return rows[0]
	}
	// Small buckets, added up into local days or hours by trend.
	fine := tr
	switch span := tr.To.Sub(tr.From); {
	case span <= 8*24*time.Hour:
		fine.Bucket = 3600
	case span <= 32*24*time.Hour:
		fine.Bucket = 3 * 3600
	default:
		fine.Bucket = 24 * 3600
	}
	prev := tr.previous()
	in := securityReportData{
		App: s.appLabel(), From: tr.From, To: tr.To, Loc: loc, Generated: time.Now(),
		Summary: first(run("summary", tr)), Prev: first(run("summary", prev)),
		Kinds: run("findings_by_kind", tr), PrevKinds: run("findings_by_kind", prev),
		FindingIPs: run("finding_ips", tr), TopIPs: run("top_ips", tr), Paths: run("probed_paths", tr), Hosts: run("host_status", tr),
		Trend: run("findings_over_time", fine), Logins: run("failed_logins", fine),
		Sources: map[string]ipSource{},
	}
	if list, noise, err := s.incidents(ctx, tr); err != nil {
		skipped("incidents", err)
	} else {
		in.Incidents = list
		in.Noise, _ = noise["addresses"].(int)
	}
	if items, err := s.posture(ctx); err != nil {
		skipped("posture", err)
	} else {
		in.Posture, in.PostureRead = items, true
	}
	if blocks, err := s.activeBlocks(ctx); err != nil {
		skipped("blocks", err)
	} else {
		in.Blocks = blocks
	}
	source := func(ip string) {
		if _, ok := in.Sources[ip]; !ok {
			g := s.lookupIP(ip)
			in.Sources[ip] = ipSource{Place: g.place(), Network: g.Org, Listed: s.listedIn(ip)}
		}
	}
	for _, rows := range [][]map[string]any{in.FindingIPs, in.TopIPs} {
		for _, row := range rows {
			source(toString(row["ip"]))
		}
	}
	for _, inc := range head(in.Incidents, incidentRows) {
		if inc.By == "ip" {
			source(inc.Value)
		}
	}
	in.Coverage = securityCoverage{Geo: s.geoEnabled(), Packages: s.confBool("security_osv")}
	it := s.intel()
	it.mu.Lock()
	in.Coverage.Blocklists = len(it.lists)
	it.mu.Unlock()
	if admin {
		a := &securityAudit{}
		a.Entries, a.Counts, a.Err = s.sensitiveAudit(ctx, tr.From, tr.To, auditRows)
		in.Audit = a
	}
	return renderReportPDF(securityReportDoc(in))
}

const (
	incidentRows = 12
	weaknessRows = 20
	auditRows    = 20
)

// securityReport builds the document from its data.
type securityReport struct {
	in       securityReportData
	through  []*secIncident // got somewhere, worst first
	tried    []*secIncident
	blocked  []*secIncident
	answered []map[string]any // probed paths that answered 2xx
	pending  []string         // hosts with security updates waiting
	ssh      int64
	loginsOK int64
	earlier  bool // the window before has data to compare with
}

func securityReportDoc(in securityReportData) reportDoc {
	r := &securityReport{in: in}
	for _, inc := range in.Incidents {
		switch inc.Outcome {
		case "succeeded":
			r.through = append(r.through, inc)
		case "blocked":
			r.blocked = append(r.blocked, inc)
		default:
			r.tried = append(r.tried, inc)
		}
	}
	for _, p := range in.Paths {
		if toInt(p["answered_2xx"]) > 0 {
			r.answered = append(r.answered, p)
		}
	}
	for _, h := range in.Hosts {
		if toInt(h["pending_updates"]) > 0 {
			r.pending = append(r.pending, toString(h["host"]))
		}
		r.ssh += toInt(h["ssh_failures"])
	}
	for _, l := range in.Logins {
		r.loginsOK += toInt(l["succeeded"])
	}
	r.earlier = toInt(in.Prev["requests"]) > 0 || toInt(in.Prev["findings"]) > 0

	day := func(t time.Time) string { return t.In(in.Loc).Format("2 Jan 2006, 15:04") }
	doc := reportDoc{
		App: in.App, Kind: "Security report", Title: "Security posture", TimeZone: tzName(in.Loc), Generated: in.Generated.In(in.Loc),
		Period:  day(in.From) + " to " + day(in.To),
		Verdict: r.verdict(), Summary: r.summary(), Stats: r.stats(),
		Footnote: "This report contains IP addresses and account names. Share it only with people who need it. Tables show the top rows; the Security page has the rest.",
	}
	for _, p := range []reportPart{r.actions(), r.outcomes(), r.trend(), r.weaknesses(), r.kinds(), r.sources(), r.paths(), r.hosts(), r.audit(), r.coverage()} {
		if p.Title != "" {
			doc.Parts = append(doc.Parts, p)
		}
	}
	return doc
}

func (r *securityReport) n(k string) int64 { return toInt(r.in.Summary[k]) }

// hostCount includes hosts that sent events but are not in the inventory.
func (r *securityReport) hostCount() int64 { return max(r.n("hosts"), int64(len(r.in.Hosts))) }

func (r *securityReport) when(v any) string {
	t, err := time.Parse(tsLayout, toString(v))
	if err != nil {
		return "Unknown"
	}
	return t.In(r.in.Loc).Format("2 Jan, 15:04")
}

func (r *securityReport) weak(severity string) (out []postureItem) {
	for _, it := range r.in.Posture {
		if it.Severity == severity {
			out = append(out, it)
		}
	}
	return out
}

// counted is "1 finding" or "1,204 findings".
func counted(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return groupNum(float64(n)) + " " + many
}

// tidy drops the "(s)" from titles written for any number.
func tidy(s string) string {
	if strings.HasPrefix(s, "1 ") || strings.Contains(s, " 1 day(s)") {
		return strings.ReplaceAll(s, "(s)", "")
	}
	return strings.ReplaceAll(s, "(s)", "s")
}

func openIncidents(list []*secIncident) (out []*secIncident) {
	for _, inc := range list {
		if inc.Open {
			out = append(out, inc)
		}
	}
	return out
}

func (r *securityReport) verdict() *reportVerdict {
	open, critical := int64(len(openIncidents(r.through))), int64(len(r.weak("critical")))
	var parts []string
	if open > 0 {
		parts = append(parts, counted(open, "incident got through and is still open", "incidents got through and are still open"))
	}
	if critical > 0 {
		parts = append(parts, counted(critical, "critical weakness is exposed right now", "critical weaknesses are exposed right now"))
	} else if len(r.answered) > 0 {
		parts = append(parts, counted(int64(len(r.answered)), "path that scanners look for answered them", "paths that scanners look for answered them"))
	}
	if len(parts) == 0 && r.n("critical") > 0 {
		parts = append(parts, counted(r.n("critical"), "critical finding was recorded", "critical findings were recorded"))
	}
	if len(parts) > 0 {
		return &reportVerdict{Tone: "bad", Title: "Action needed", Text: joinAnd(parts) + ". Start with the list under What to do first."}
	}
	if n := int64(len(r.weak("warning"))); n > 0 {
		parts = append(parts, counted(n, "weakness to fix", "weaknesses to fix"))
	} else if len(r.pending) > 0 {
		parts = append(parts, counted(int64(len(r.pending)), "host with security updates waiting", "hosts with security updates waiting"))
	}
	if n := r.n("warning"); n > 0 {
		parts = append(parts, counted(n, "warning", "warnings"))
	}
	if len(parts) > 0 {
		return &reportVerdict{Tone: "warn", Title: "Worth a look", Text: "No critical findings in this period. There is still something to review: " + joinAnd(parts) + "."}
	}
	text := "No critical findings and no warnings in this period."
	if r.hostCount() == 0 {
		text += " Servers are not covered, because no host agent reported."
	}
	return &reportVerdict{Tone: "good", Title: "All clear", Text: text}
}

// against words a count next to the one for the window before.
func (r *securityReport) against(now, before int64) string {
	switch {
	case !r.earlier:
		return ""
	case now == before:
		return "same as the period before"
	case now > before:
		return "up from " + groupNum(float64(before))
	}
	return "down from " + groupNum(float64(before))
}

func (r *securityReport) summary() []string {
	comma := func(s string) string {
		if s == "" {
			return ""
		}
		return ", " + s
	}
	total, before := r.n("findings"), toInt(r.in.Prev["findings"])
	headline := "No security findings in this period" + comma(r.against(0, before)) + "."
	if total > 0 {
		headline = fmt.Sprintf("%s%s: %s critical, %s and %s for information.", counted(total, "finding", "findings"), comma(r.against(total, before)),
			groupNum(float64(r.n("critical"))), counted(r.n("warning"), "warning", "warnings"), groupNum(float64(r.n("info"))))
	}
	out := []string{headline}
	if failed := r.n("failed_logins"); failed+r.loginsOK > 0 && len(r.in.Logins) > 0 {
		all := failed + r.loginsOK
		out = append(out, fmt.Sprintf("%s of %s failed (%s)%s.", groupNum(float64(failed)), counted(all, "sign-in", "sign-ins"),
			formatShare(failed, all), comma(r.against(failed, toInt(r.in.Prev["failed_logins"])))))
	}
	if len(r.in.FindingIPs) > 0 {
		top := slices.MaxFunc(r.in.FindingIPs, func(a, b map[string]any) int { return cmp.Compare(toInt(a["findings"]), toInt(b["findings"])) })
		if n := toInt(top["findings"]); n > 1 {
			ip := toString(top["ip"])
			if p := r.in.Sources[ip].Place; p != "" {
				ip += " (" + p + ")"
			}
			out = append(out, fmt.Sprintf("The busiest address, %s, is behind %s of the %s findings (%s).", ip, groupNum(float64(n)), groupNum(float64(total)), formatShare(n, total)))
		}
	}
	if fresh := r.newKinds(); len(fresh) > 0 {
		out = append(out, "Not seen in the period before: "+joinAnd(head(fresh, 4))+".")
	}
	out = append(out, fmt.Sprintf("%s of %s were refused with 401, 403 or 429.", formatShare(r.n("blocked"), r.n("requests")), counted(r.n("requests"), "request", "requests")))
	if r.hostCount() > 0 {
		out = append(out, fmt.Sprintf("%s reporting, with %s and %s.", counted(r.hostCount(), "host", "hosts"), counted(r.ssh, "failed SSH login", "failed SSH logins"),
			counted(int64(len(r.pending)), "host waiting for security updates", "hosts waiting for security updates")))
	}
	return out
}

func formatShare(part, whole int64) string {
	if whole == 0 || part == 0 {
		return "0%"
	}
	p := 100 * float64(part) / float64(whole)
	switch {
	case p < 0.1:
		return "under 0.1%"
	case p < 10:
		return fmt.Sprintf("%.1f%%", p)
	}
	return fmt.Sprintf("%.0f%%", p)
}

// newKinds are the kinds of finding the window before did not have.
func (r *securityReport) newKinds() (out []string) {
	if !r.earlier {
		return nil
	}
	for _, k := range r.in.Kinds {
		if r.prevFindings(k) == 0 && toInt(k["critical"])+toInt(k["warning"]) > 0 {
			out = append(out, lowerFirst(kindName(toString(k["kind"]))))
		}
	}
	return out
}

func (r *securityReport) prevFindings(k map[string]any) (n int64) {
	for _, p := range r.in.PrevKinds {
		if p["kind"] == k["kind"] && p["source"] == k["source"] {
			n += toInt(p["findings"])
		}
	}
	return n
}

func (r *securityReport) stats() []emailStat {
	stat := func(label, key string, judged bool) emailStat {
		now, before := r.n(key), toInt(r.in.Prev[key])
		st := emailStat{Label: label, Value: groupNum(float64(now)), Change: r.against(now, before)}
		switch {
		case !r.earlier || !judged:
		case now > before:
			st.Tone = "bad"
		case now < before:
			st.Tone = "good"
		}
		return st
	}
	out := []emailStat{stat("Critical findings", "critical", true), stat("Warnings", "warning", true), stat("Failed sign-ins", "failed_logins", true), stat("Scanning addresses", "scanner_ips", true)}
	if r.in.PostureRead {
		st := emailStat{Label: "Open weaknesses", Value: groupNum(float64(len(r.in.Posture))), Change: "none critical"}
		if n := len(r.weak("critical")); n > 0 {
			st.Change, st.Tone = fmt.Sprintf("%d critical", n), "bad"
		}
		out = append(out, st)
	}
	// More refusals can be the defences working, so a change has no tone.
	out = append(out, stat("Refused requests", "blocked", false))
	if r.hostCount() > 0 {
		out = append(out, stat("Failed SSH logins", "ssh_failures", true))
	}
	return append(out, emailStat{Label: "Addresses blocked now", Value: groupNum(float64(len(r.in.Blocks)))})
}

func (r *securityReport) blockedAddr(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(r.in.Blocks, func(b block) bool { return b.covers(a) })
}

// actions are what to do, most urgent first.
func (r *securityReport) actions() reportPart {
	var list []reportAction
	add := func(tone, title, detail string) {
		list = append(list, reportAction{Title: title, Detail: detail, Tone: tone})
	}
	open := openIncidents(r.through)
	for _, inc := range head(open, 3) {
		var steps []string
		for _, st := range head(inc.Steps, 3) {
			steps = append(steps, st.Text+".")
		}
		add("bad", "Deal with "+inc.Value+": "+joinAnd(head(inc.Why, 2)), strings.Join(steps, " "))
	}
	if n := len(open) - 3; n > 0 {
		add("bad", "Go through the other "+counted(int64(n), "incident", "incidents")+" that got through", "Open Security and look under Incidents.")
	}
	critical := r.weak("critical")
	for _, it := range head(critical, 3) {
		add("bad", tidy(it.Title), it.Fix)
	}
	if n := len(critical) - 3; n > 0 {
		add("bad", "Fix the other "+counted(int64(n), "critical weakness", "critical weaknesses"), "See Open weaknesses in this report.")
	}
	var paths []string
	for _, p := range r.answered {
		path := toString(p["path"])
		if !slices.ContainsFunc(critical, func(it postureItem) bool { return it.Target == path }) {
			paths = append(paths, path)
		}
	}
	if len(paths) > 0 {
		add("bad", "Check the probed paths that answered: "+strings.Join(head(paths, 3), ", "), "Make sure none of them exposes files, admin pages or configuration.")
	}
	if n := r.n("critical"); n > 0 && len(open) == 0 {
		add("bad", "Review the "+counted(n, "critical finding", "critical findings"), "Open Security, then Findings, and mark each one handled or a false positive.")
	}
	var loose []string
	for _, row := range r.sourceRows() {
		a, err := netip.ParseAddr(row.ip)
		if err == nil && publicAddr(a) && !r.blockedAddr(row.ip) && row.probes+row.logins >= 20 &&
			!slices.ContainsFunc(open, func(inc *secIncident) bool { return inc.Value == row.ip }) {
			loose = append(loose, row.ip)
		}
	}
	if len(loose) > 0 {
		add("warn", "Block "+joinAnd(head(loose, 3)), "Busy attackers that nothing is blocking yet. Check first that none is a shared or company address.")
	}
	if len(r.pending) > 0 {
		add("warn", "Install security updates on "+joinAnd(head(r.pending, 4)), "Reboot afterwards if the kernel changed.")
	}
	var packages []string
	for _, it := range r.weak("warning") {
		if it.Kind == "vulnerable_package" {
			packages = append(packages, it.Target)
		}
	}
	if len(packages) > 0 {
		add("warn", "Upgrade "+counted(int64(len(packages)), "vulnerable package", "vulnerable packages"), strings.Join(head(packages, 5), ", "))
	}
	if n := r.n("failed_logins"); n > 50 {
		add("warn", "Check that sign-in routes are rate limited", counted(n, "sign-in", "sign-ins")+" failed in this period.")
	}
	if r.ssh > 0 {
		add("warn", "Allow SSH with keys only, and limit who can reach port 22", counted(r.ssh, "SSH login", "SSH logins")+" failed in this period.")
	}
	if r.hostCount() == 0 {
		add("", "Install the host agent on your servers", "Without it, this report can't see SSH logins, open ports or missing updates.")
	}
	if len(list) == 0 {
		return reportPart{}
	}
	return reportPart{Title: "What to do first", Actions: head(list, 9)}
}

func severityCell(sev string) reportCell {
	tone := map[string]string{"critical": "bad", "warning": "warn"}[sev]
	return reportCell{Text: capitalize(sev), Tone: tone, Dot: true}
}

// outcomes is what came of the incidents: the findings joined by who did it.
func (r *securityReport) outcomes() reportPart {
	if r.in.Incidents == nil {
		return reportPart{}
	}
	p := reportPart{Title: "What got through", Note: "Findings from the same address, account or host are joined into one incident, then checked for signs that it worked."}
	if r.in.Noise > 0 {
		p.Note += " Left out: " + counted(int64(r.in.Noise), "address that only scanned and got nothing.", "addresses that only scanned and got nothing.")
	}
	p.Split = []reportShare{{"got through", "bad", len(r.through)}, {"no sign of success", "warn", len(r.tried)}, {"blocked", "good", len(r.blocked)}}
	p.Columns = []reportCol{{Title: "Who", Flex: 2}, {Title: "What happened", Flex: 3.2}, {Title: "Outcome"}, {Title: "Last seen", Right: true}}
	outcome := map[string]reportCell{
		"succeeded": {Text: "Got through", Tone: "bad", Dot: true}, "attempted": {Text: "Tried", Tone: "warn", Dot: true}, "blocked": {Text: "Blocked", Tone: "good", Dot: true},
	}
	for _, inc := range head(r.in.Incidents, incidentRows) {
		var kinds []string
		for _, k := range inc.Kinds {
			kinds = append(kinds, lowerFirst(kindName(k)))
		}
		who := reportCell{Text: inc.Value, Bold: true, Sub: capitalize(inc.By)}
		if inc.By == "ip" {
			who.Sub = fallback(r.in.Sources[inc.Value].Place, "IP address")
		}
		what := reportCell{Text: capitalize(joinAnd(head(kinds, 3)))}
		if len(inc.Why) > 0 {
			what.Sub = capitalize(joinAnd(head(inc.Why, 3))) + "."
		} else {
			what.Sub = counted(inc.Count, "event", "events")
			if len(inc.Accounts) > 0 {
				what.Sub += " against " + counted(int64(len(inc.Accounts)), "account", "accounts")
			}
			what.Sub += "."
		}
		state := outcome[inc.Outcome]
		if inc.Outcome == "succeeded" && !inc.Open {
			state.Sub = "Handled"
		}
		p.Rows = append(p.Rows, []reportCell{who, what, state, {Text: r.when(inc.Last)}})
	}
	return p
}

// trend adds the fine buckets up into local hours, days or weeks.
func (r *securityReport) trend() reportPart {
	days, layout := 1, "2 Jan"
	switch span := r.in.To.Sub(r.in.From); {
	case span <= 36*time.Hour:
		days, layout = 0, "15:04"
	case span > 45*24*time.Hour:
		days = 7
	}
	local := r.in.From.In(r.in.Loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, r.in.Loc)
	if days == 0 {
		start = start.Add(time.Duration(local.Hour()) * time.Hour)
	}
	var edges []time.Time
	var labels []string
	for t := start; t.Before(r.in.To); {
		edges, labels = append(edges, t), append(labels, t.Format(layout))
		if days == 0 {
			t = t.Add(time.Hour)
		} else {
			t = t.AddDate(0, 0, days)
		}
	}
	slot := func(v any) int {
		t := time.Unix(toInt(v), 0)
		if len(edges) == 0 || t.Before(edges[0].Add(-24*time.Hour)) {
			return -1
		}
		i, exact := slices.BinarySearchFunc(edges, t, func(e, t time.Time) int { return e.Compare(t) })
		if !exact {
			i--
		}
		return max(i, 0)
	}
	sev := map[string][]float64{}
	for _, k := range []string{"critical", "warning", "info"} {
		sev[k] = make([]float64, len(edges))
	}
	failed := make([]float64, len(edges))
	found, bad := 0.0, 0.0
	for _, row := range r.in.Trend {
		if vals, i := sev[toString(row["series"])], slot(row["t"]); vals != nil && i >= 0 {
			vals[i] += toFloat(row["value"])
			found += toFloat(row["value"])
		}
	}
	for _, row := range r.in.Logins {
		if i := slot(row["t"]); i >= 0 {
			failed[i] += toFloat(row["failed"])
			bad += toFloat(row["failed"])
		}
	}
	p := reportPart{Title: "When it happened"}
	if found > 0 {
		p.Charts = append(p.Charts, reportBars{Title: "Findings", Labels: labels, Series: []reportSeries{
			{"Critical", pdfBad, sev["critical"]}, {"Warning", pdfAmber, sev["warning"]}, {"Information", rgb{164, 178, 199}, sev["info"]}}})
	}
	if bad > 0 {
		p.Charts = append(p.Charts, reportBars{Title: "Failed sign-ins", Labels: labels, Series: []reportSeries{{"Failed", pdfAccent, failed}}})
	}
	if len(p.Charts) == 0 {
		return reportPart{}
	}
	return p
}

func (r *securityReport) weaknesses() reportPart {
	if !r.in.PostureRead {
		return reportPart{}
	}
	p := reportPart{Title: "Open weaknesses", Note: "What was exposed or out of date when this report was made, whatever period it covers."}
	if len(r.in.Posture) == 0 {
		p.Note = "Visionary knows of nothing exposed or out of date right now."
		return p
	}
	p.Columns = []reportCol{{Title: "Severity"}, {Title: "Weakness and how to fix it", Flex: 1}, {Title: "First seen", Right: true}}
	for _, it := range head(r.in.Posture, weaknessRows) {
		seen := reportCell{}
		if it.Since != "" {
			seen.Text = r.when(it.Since)
		}
		switch it.Kind {
		case "exposed_path", "debug_endpoint", "anonymous_change":
			// Read from the last week only, so it may be older than that.
			if t, err := time.Parse(tsLayout, it.Since); err == nil && r.in.Generated.Sub(t) > postureLookback-24*time.Hour {
				seen.Text = "Over 6 days ago"
			}
		}
		p.Rows = append(p.Rows, []reportCell{severityCell(it.Severity), {Text: tidy(it.Title), Sub: it.Fix, Bold: it.Severity == "critical"}, seen})
	}
	if n := len(r.in.Posture) - weaknessRows; n > 0 {
		p.Note += fmt.Sprintf(" The worst %d are shown; the Security page has %d more.", weaknessRows, n)
	}
	return p
}

func (r *securityReport) kinds() reportPart {
	if len(r.in.Kinds) == 0 {
		return reportPart{}
	}
	p := reportPart{Title: "Findings by kind", Columns: []reportCol{{Title: "Kind", Flex: 1}, {Title: "Findings", Right: true}}}
	if r.earlier {
		p.Columns = append(p.Columns, reportCol{Title: "Before", Right: true})
	}
	p.Columns = append(p.Columns, reportCol{Title: "Critical", Right: true}, reportCol{Title: "Events", Right: true}, reportCol{Title: "Addresses", Right: true}, reportCol{Title: "Last seen", Right: true})
	list := slices.Clone(r.in.Kinds)
	slices.SortStableFunc(list, func(a, b map[string]any) int {
		return cmp.Or(cmp.Compare(toInt(b["critical"]), toInt(a["critical"])), cmp.Compare(toInt(b["findings"]), toInt(a["findings"])))
	})
	for _, k := range head(list, 20) {
		kind := toString(k["kind"])
		row := []reportCell{{Text: kindName(kind), Sub: kindMeaning[kind]}, numCell(k["findings"])}
		if r.earlier {
			row = append(row, numCell(r.prevFindings(k)))
		}
		crit := numCell(k["critical"])
		if toInt(k["critical"]) > 0 {
			crit.Tone, crit.Bold = "bad", true
		}
		p.Rows = append(p.Rows, append(row, crit, numCell(k["occurrences"]), numCell(k["ips"]), reportCell{Text: r.when(k["last_seen"])}))
	}
	return p
}

func numCell(v any) reportCell { return reportCell{Text: groupNum(float64(toInt(v)))} }

type sourceRow struct {
	ip                                 string
	findings, critical, logins, probes int64
}

// sourceRows joins the addresses behind findings with those behind failed
// sign-ins and probes, worst first.
func (r *securityReport) sourceRows() []sourceRow {
	at := map[string]int{}
	var rows []sourceRow
	get := func(m map[string]any) *sourceRow {
		ip := toString(m["ip"])
		i, ok := at[ip]
		if !ok {
			i = len(rows)
			at[ip] = i
			rows = append(rows, sourceRow{ip: ip})
		}
		return &rows[i]
	}
	for _, m := range r.in.FindingIPs {
		row := get(m)
		row.findings, row.critical = toInt(m["findings"]), toInt(m["critical"])
	}
	for _, m := range r.in.TopIPs {
		// Ordinary visitors with a few 404s are in the panel too.
		if toInt(m["failed_logins"])+toInt(m["probes"]) == 0 {
			continue
		}
		row := get(m)
		row.logins, row.probes = toInt(m["failed_logins"]), toInt(m["probes"])
	}
	slices.SortStableFunc(rows, func(a, b sourceRow) int {
		return cmp.Or(cmp.Compare(b.critical, a.critical), cmp.Compare(b.logins+b.probes, a.logins+a.probes), cmp.Compare(b.findings, a.findings))
	})
	return rows
}

func (r *securityReport) sources() reportPart {
	rows := head(r.sourceRows(), 15)
	if len(rows) == 0 {
		return reportPart{}
	}
	p := reportPart{Title: "Where attacks came from", Columns: []reportCol{{Title: "Address", Flex: 1}, {Title: "Findings", Right: true}, {Title: "Failed sign-ins", Right: true}, {Title: "Probes", Right: true}, {Title: "Now", Right: true}}}
	if !r.in.Coverage.Geo {
		p.Note = "To see countries here, set a location database in Settings, Server, Threat intelligence."
	}
	for _, row := range rows {
		src := r.in.Sources[row.ip]
		var about []string
		for _, s := range []string{src.Place, src.Network} {
			if s != "" {
				about = append(about, s)
			}
		}
		if len(src.Listed) > 0 {
			about = append(about, "on blocklist "+joinAnd(head(src.Listed, 2)))
		}
		state := reportCell{Text: "Not blocked"}
		if r.blockedAddr(row.ip) {
			state = reportCell{Text: "Blocked", Tone: "good"}
		}
		p.Rows = append(p.Rows, []reportCell{{Text: row.ip, Sub: strings.Join(about, ", "), Bold: row.critical > 0}, numCell(row.findings), numCell(row.logins), numCell(row.probes), state})
	}
	return p
}

func (r *securityReport) paths() reportPart {
	if len(r.in.Paths) == 0 {
		return reportPart{}
	}
	p := reportPart{Title: "Paths scanners tried", Note: "A path that answered is one your app or proxy served with a success response.",
		Columns: []reportCol{{Title: "Path", Flex: 1}, {Title: "Requests", Right: true}, {Title: "Addresses", Right: true}, {Title: "Answered", Right: true}}}
	list := append(slices.Clone(r.answered), slices.DeleteFunc(slices.Clone(r.in.Paths), func(m map[string]any) bool { return toInt(m["answered_2xx"]) > 0 })...)
	for _, m := range head(list, 12) {
		ans := reportCell{Text: "No"}
		if n := toInt(m["answered_2xx"]); n > 0 {
			ans = reportCell{Text: counted(n, "time", "times"), Tone: "bad", Bold: true}
		}
		p.Rows = append(p.Rows, []reportCell{{Text: toString(m["path"])}, numCell(m["hits"]), numCell(m["ips"]), ans})
	}
	return p
}

func (r *securityReport) hosts() reportPart {
	if len(r.in.Hosts) == 0 {
		return reportPart{}
	}
	p := reportPart{Title: "Servers", Columns: []reportCol{{Title: "Host", Flex: 1}, {Title: "Failed SSH", Right: true}, {Title: "SSH logins", Right: true}, {Title: "sudo", Right: true}, {Title: "Ports opened", Right: true}, {Title: "Reboots", Right: true}, {Title: "Updates waiting", Right: true}}}
	for _, h := range head(r.in.Hosts, 25) {
		up := numCell(h["pending_updates"])
		if h["pending_updates"] == nil {
			up.Text = "Unknown"
		} else if toInt(h["pending_updates"]) > 0 {
			up.Tone, up.Bold = "warn", true
		}
		p.Rows = append(p.Rows, []reportCell{{Text: toString(h["host"])}, numCell(h["ssh_failures"]), numCell(h["ssh_logins"]), numCell(h["sudo"]), numCell(h["ports_opened"]), numCell(h["reboots"]), up})
	}
	return p
}

func (r *securityReport) audit() reportPart {
	a := r.in.Audit
	if a == nil {
		return reportPart{}
	}
	p := reportPart{Title: "Sensitive changes in Visionary"}
	switch {
	case a.Err != nil:
		p.Note = "The audit log could not be read."
		return p
	case len(a.Entries) == 0:
		p.Note = "No sensitive actions in this period."
		return p
	}
	total := int64(0)
	for _, c := range a.Counts {
		total += c.Count
	}
	if total > auditRows {
		p.Note = fmt.Sprintf("The latest %d of %s. The audit log has the rest.", auditRows, groupNum(float64(total)))
	}
	p.Columns = []reportCol{{Title: "Action", Flex: 1}, {Title: "Who"}, {Title: "From"}, {Title: "When", Right: true}}
	for _, e := range head(a.Entries, auditRows) {
		p.Rows = append(p.Rows, []reportCell{{Text: auditName(toString(e["action"])), Sub: toString(e["target"])},
			{Text: fallback(toString(e["user_name"]), toString(e["user_id"]))}, {Text: toString(e["ip"])}, {Text: r.when(e["created_at"])}})
	}
	return p
}

// coverage says what was watched, so a quiet report can be trusted or not.
func (r *securityReport) coverage() reportPart {
	p := reportPart{Title: "What this report can see", Note: "A quiet section means little if nothing was watching it.",
		Columns: []reportCol{{Title: "Area", Flex: 1}, {Title: "State"}}}
	add := func(on bool, area, about, state string) {
		c := reportCell{Text: state, Tone: "good", Dot: true}
		if !on {
			c.Text, c.Tone = "Not set up", "warn"
		}
		p.Rows = append(p.Rows, []reportCell{{Text: area, Sub: about}, c})
	}
	req, hosts, lists := r.n("requests"), r.hostCount(), int64(r.in.Coverage.Blocklists)
	add(req > 0, "Requests", "Sign-in attacks, scanning, injection and access probing.", counted(req, "request", "requests"))
	add(hosts > 0, "Servers", "SSH logins, open ports, processes, containers and updates, from the host agent.", counted(hosts, "host", "hosts"))
	add(r.in.Coverage.Packages, "Package vulnerabilities", "Checks your apps' packages against the OSV database.", "On")
	add(r.in.Coverage.Geo, "Locations", "Sign-ins from new countries and impossible travel.", "On")
	add(lists > 0, "Blocklists", "Raises findings from addresses already known to be hostile.", counted(lists, "list", "lists"))
	return p
}

// lowerFirst leaves names that start with an initialism, like SSH, alone.
func lowerFirst(s string) string {
	if len(s) < 2 || s[1] >= 'A' && s[1] <= 'Z' || strings.HasPrefix(s, "Visionary") {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func kindName(kind string) string {
	if n, ok := kindNames[kind]; ok {
		return n
	}
	return capitalize(strings.ReplaceAll(kind, "_", " "))
}

// The names the Security page uses, from web/src/lib/security.ts, where they
// are not just the kind's own words.
var kindNames = map[string]string{
	"auth_bruteforce": "Brute force", "auth_bruteforce_slow": "Slow brute force", "account_targeted_slow": "Slow account targeting",
	"distributed_login_attack": "Distributed attack", "login_as_other": "Signing in as someone else", "new_login_location": "New sign-in location",
	"new_login_device": "New device", "listed_ip_login": "Sign-in from a listed IP", "session_spread": "Session used from many places",
	"risky_account_change": "Change after risky sign-in", "idor_probe": "Access probing", "route_rate_limit": "Route limit",
	"signup_abuse": "Sign-up flood", "otp_abuse": "Code flood", "ssh_bruteforce": "SSH brute force", "ssh_key_added": "SSH key added",
	"ssh_key_removed": "SSH key removed", "ssh_failed": "SSH failed logins", "ssh_login": "SSH login", "container_privileged": "Privileged container",
	"container_root": "Container as root", "container_new_image": "New container image", "portal_bruteforce": "Visionary brute force",
	"portal_account_targeted": "Visionary account targeted", "portal_secret_viewed": "Secret shown", "portal_account_created": "Account added",
	"portal_account_changed": "Account changed", "portal_account_deleted": "Account deleted", "portal_roles_changed": "Roles changed",
	"portal_signin_changed": "Sign-in changed", "portal_api_key_created": "API key created", "portal_data_deleted": "Data deleted",
	"portal_password_changed": "Password changed", "portal_ip_blocked": "Address refused", "portal_two_step_reset": "Two-step reset",
}

var kindMeaning = map[string]string{
	"secret_in_logs":           "A credential or card number reached the logs. Rotate it if it is real.",
	"auth_bruteforce":          "Many failed sign-ins from one address.",
	"credential_stuffing":      "One address failing to sign in as many accounts.",
	"account_targeted":         "Many addresses failing to sign in as one account.",
	"scanner":                  "Requests for paths such as /.env or /wp-admin.",
	"rate_abuse":               "An address or user far above its usual request rate.",
	"forbidden_spike":          "A jump in refusals for one user or role.",
	"login_as_other":           "A signed-in browser trying another account.",
	"auth_bruteforce_slow":     "Failed sign-ins paced to stay under the limit.",
	"account_targeted_slow":    "Many addresses failing on one account over time.",
	"distributed_login_attack": "Many addresses each failing a few sign-ins.",
	"new_login_location":       "A sign-in from a country new to the account.",
	"new_login_device":         "A sign-in from a device new to the account.",
	"impossible_travel":        "Two sign-ins too far apart for the time between.",
	"listed_ip_login":          "A sign-in from an address on a blocklist.",
	"session_spread":           "One account used from many places at once.",
	"risky_account_change":     "A password, email or MFA change after a risky sign-in.",
	"enumeration":              "Many records read through one route.",
	"idor_probe":               "Many records refused through one route.",
	"injection_attempt":        "SQL, script or command patterns in a request.",
	"route_rate_limit":         "A route called more often than its limit.",
	"rate_limited":             "An address the SDKs refused many times.",
	"signup_abuse":             "Many sign-ups from one address.",
	"otp_abuse":                "Many codes sent from one address or to one account.",
	"portal_bruteforce":        "Many failed sign-ins to Visionary from one address.",
	"ssh_bruteforce":           "Many failed SSH logins from one address.",
	"ssh_failed":               "Failed SSH logins on a host.",
	"ssh_login":                "A successful SSH login.",
	"ssh_key_added":            "A new key in an authorized_keys file.",
	"file_changed":             "A watched system file changed.",
	"suspicious_process":       "A miner, or a process from /tmp or a deleted file.",
	"container_privileged":     "A container that can control its host.",
	"container_root":           "A container running as root.",
	"port_opened":              "A new listening port on a host.",
	"updates_pending":          "Security updates waiting to be installed.",
}

var auditNames = map[string]string{
	"auth.sign_in_failed": "Sign-in failed", "auth.sign_in_refused": "Sign-in refused", "auth.ip_blocked": "Refused, not on the allow list",
	"auth.two_step_enabled": "Two-step sign-in turned on", "auth.two_step_disabled": "Two-step sign-in turned off", "auth.two_step_reset": "Two-step sign-in reset by an admin",
	"api_key.create": "API key created", "api_key.revoke": "API key revoked", "team.role_mapping": "Sign-in mode or role mapping changed",
	"settings.secret_viewed": "Secret shown", "security.finding_updated": "Finding triaged", "security.action": "Security action sent",
	"security.suppression_created": "Suppression added", "security.suppression_deleted": "Suppression removed", "security.audit_exported": "Audit log exported",
	"security.rule_created": "Detection rule added", "security.rule_updated": "Detection rule changed", "security.rule_deleted": "Detection rule deleted",
	"security.rule_suppressed": "Detection rule suppression added",
}

// auditName falls back to the action's own words: "user.delete" is "User delete".
func auditName(action string) string {
	if n, ok := auditNames[action]; ok {
		return n
	}
	return capitalize(strings.NewReplacer(".", " ", "_", " ").Replace(action))
}
