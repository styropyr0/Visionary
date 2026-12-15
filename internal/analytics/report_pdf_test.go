package analytics

import (
	"bytes"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func sampleDigest() *digestData {
	p := func(v float64) *float64 { return &v }
	d := &digestData{
		From: "2026-10-20T00:00:00.000Z", To: "2026-10-27T00:00:00.000Z",
		This: digestWeek{Requests: 1284512, P95: p(412), ErrorRate: p(0.42), Incidents: 3},
		Last: digestWeek{Requests: 1190220, P95: p(356), ErrorRate: p(0.51), Incidents: 1},
		Slowest: []digestRoute{
			{Route: "POST /api/checkout/complete", Requests: 18211, P95: 1840, PrevP95: p(1320)},
			{Route: "GET /api/search?q=:q&page=:page&sort=relevance&filters=:filters", Requests: 402331, P95: 940},
		},
		Regressed: []digestChange{{Route: "POST /api/checkout/complete", Requests: 18211, P95: 1840, PrevP95: 1320, ChangePct: 39}},
		Improved:  []digestChange{{Route: "GET /api/menu", Requests: 90122, P95: 120, PrevP95: 180, ChangePct: -33}},
		Incidents: []digestIncident{{Rule: "Checkout p95 above 1.5 s", Severity: "critical", Count: 2}, {Rule: "5xx rate", Severity: "warning", Count: 1}},
		Releases:  []digestRelease{{Version: "v2.14.0", Service: "api", FirstSeen: "2026-10-22T09:12:00.000Z"}},
		Uptime:    []digestCheck{{Check: "Storefront", Availability: 99.82, Failures: 4, AvgMs: 231}},
	}
	for i := 0; i < 7; i++ {
		day := time.Date(2026, 10, 20+i, 0, 0, 0, 0, time.UTC)
		d.Days = append(d.Days, digestDay{Day: day.Format(tsLayout), Requests: int64(150000 + i*12000 + (i%3)*20000), Errors: int64(400 + i*90)})
	}
	return d
}

func TestReportPDF(t *testing.T) {
	v := digestEmailData("QShop", sampleDigest(), "Checkout got slower after v2.14.0.\n- Requests up 8%.\n- p95 up 16% to 412 ms, mostly POST /api/checkout/complete.")
	doc := reportDoc{App: "QShop", Kind: "Weekly digest", Title: "Performance and reliability", Period: v.Period, TimeZone: "Asia/Kolkata",
		Generated: time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC), Verdict: digestVerdict(v), Summary: v.Summary, Stats: v.Stats, Sections: v.Sections,
		Footnote: "This week is compared with the week before."}
	d := sampleDigest()
	doc.Chart = &reportChart{Title: "Requests per day", ValueName: "Requests", MarkName: "5xx responses"}
	for _, day := range d.Days {
		tm, _ := time.Parse(tsLayout, day.Day)
		doc.Chart.Labels = append(doc.Chart.Labels, tm.Format("Mon 2"))
		doc.Chart.Values = append(doc.Chart.Values, float64(day.Requests))
		doc.Chart.Marks = append(doc.Chart.Marks, float64(day.Errors))
	}
	pdf, err := renderReportPDF(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) || len(pdf) < 2000 {
		t.Fatalf("not a PDF: %d bytes", len(pdf))
	}
	if doc.Verdict == nil || doc.Verdict.Tone != "bad" {
		t.Errorf("verdict = %+v, want bad (a critical incident)", doc.Verdict)
	}
	if out := os.Getenv("VISIONARY_PDF_OUT"); out != "" {
		_ = os.WriteFile(out, pdf, 0o644)
	}
}

func sampleSecurityReport() securityReportData {
	loc, _ := time.LoadLocation("Asia/Kolkata")
	from := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	ts := func(day, hour int) string {
		return from.AddDate(0, 0, day).Add(time.Duration(hour) * time.Hour).Format(tsLayout)
	}
	in := securityReportData{
		App: "QShop", From: from, To: from.AddDate(0, 0, 7), Generated: from.AddDate(0, 0, 7).Add(9 * time.Hour), Loc: loc,
		Summary: map[string]any{"findings": 42, "critical": 2, "warning": 15, "info": 25, "failed_logins": 381, "scanner_ips": 9, "requests": 1284512, "blocked": 10276, "hosts": 2, "ssh_failures": 70},
		Prev:    map[string]any{"findings": 29, "critical": 0, "warning": 11, "info": 18, "failed_logins": 122, "scanner_ips": 12, "requests": 1190220, "blocked": 8110, "hosts": 2, "ssh_failures": 91},
		Kinds: []map[string]any{
			{"kind": "scanner", "source": "api", "findings": 20, "occurrences": 1204, "critical": 0, "warning": 6, "ips": 9, "last_seen": ts(6, 23)},
			{"kind": "credential_stuffing", "source": "api", "findings": 12, "occurrences": 340, "critical": 2, "warning": 5, "ips": 3, "last_seen": ts(6, 21)},
			{"kind": "ssh_bruteforce", "source": "host", "findings": 6, "occurrences": 70, "critical": 0, "warning": 4, "ips": 4, "last_seen": ts(5, 3)},
			{"kind": "new_login_device", "source": "api", "findings": 4, "occurrences": 4, "critical": 0, "warning": 0, "ips": 4, "last_seen": ts(4, 11)},
		},
		PrevKinds:  []map[string]any{{"kind": "scanner", "source": "api", "findings": 22}, {"kind": "ssh_bruteforce", "source": "host", "findings": 7}},
		FindingIPs: []map[string]any{{"ip": "203.0.113.42", "findings": 14, "critical": 2}, {"ip": "198.51.100.23", "findings": 8, "critical": 0}, {"ip": "192.0.2.77", "findings": 3, "critical": 0}},
		TopIPs: []map[string]any{
			{"ip": "203.0.113.42", "requests": 5120, "failed_logins": 210, "probes": 4},
			{"ip": "198.51.100.23", "requests": 1012, "failed_logins": 0, "probes": 880},
			{"ip": "192.0.2.77", "requests": 340, "failed_logins": 61, "probes": 0},
			{"ip": "192.0.2.9", "requests": 90, "failed_logins": 0, "probes": 0},
		},
		Paths: []map[string]any{
			{"path": "/.env", "hits": 412, "ips": 7, "answered_2xx": 0},
			{"path": "/wp-admin/admin-ajax.php?action=revslider_show_image&img=../wp-config.php", "hits": 96, "ips": 3, "answered_2xx": 4},
			{"path": "/.git/config", "hits": 71, "ips": 5, "answered_2xx": 0},
		},
		Hosts: []map[string]any{
			{"host": "web-1", "ssh_failures": 58, "ssh_logins": 3, "sudo": 4, "ports_opened": 1, "reboots": 0, "pending_updates": 6},
			{"host": "db-1", "ssh_failures": 12, "ssh_logins": 1, "sudo": 0, "ports_opened": 0, "reboots": 1, "pending_updates": 0},
		},
		Incidents: []*secIncident{
			{By: "ip", Value: "203.0.113.42", Outcome: "succeeded", Open: true, Severity: "critical", Kinds: []string{"credential_stuffing"}, Count: 214, Last: ts(6, 21),
				Why:   []string{"signed in as priya@example.com after the failed attempts"},
				Steps: []secStep{{Text: "End priya@example.com's sessions and reset the password"}, {Text: "Block 203.0.113.42"}}},
			{By: "ip", Value: "192.0.2.77", Outcome: "attempted", Open: true, Severity: "warning", Kinds: []string{"auth_bruteforce", "rate_limited"}, Count: 61, Accounts: []string{"a", "b", "c"}, Last: ts(5, 14)},
			{By: "host", Value: "web-1", Outcome: "attempted", Open: true, Severity: "warning", Kinds: []string{"ssh_bruteforce"}, Count: 58, Last: ts(5, 3)},
			{By: "ip", Value: "198.51.100.23", Outcome: "blocked", Severity: "warning", Kinds: []string{"injection_attempt", "rate_abuse", "scanner"}, Count: 880, Last: ts(3, 8)},
		},
		Noise: 37, PostureRead: true,
		Posture: []postureItem{
			{Kind: "exposed_path", Severity: "critical", Target: "/wp-admin/admin-ajax.php?action=revslider_show_image&img=../wp-config.php", Title: "/wp-admin/admin-ajax.php answers scanners with 200", Fix: "Stop serving it (deny dotfiles and admin paths at the proxy or router), then rotate any secret it held.", Since: ts(4, 2)},
			{Kind: "updates_pending", Severity: "warning", Target: "web-1", Title: "6 security update(s) waiting on web-1", Fix: "Install them (apt upgrade, dnf upgrade) and reboot if the kernel changed."},
			{Kind: "vulnerable_package", Severity: "warning", Target: "lodash@4.17.15", Title: "lodash 4.17.15 has 3 known vulnerabilities", Fix: "Upgrade to 4.17.21.", Since: ts(0, 6)},
			{Kind: "tls_expiry", Severity: "warning", Target: "https://shop.example.com", Title: "The certificate for https://shop.example.com expires in 11 day(s)", Fix: "Renew it, and check why automatic renewal didn't.", Since: ts(3, 6)},
			{Kind: "container_root", Severity: "info", Target: "worker", Title: "worker on web-1 runs as root", Fix: "Set a non-root USER in the image or run it with --user.", Since: ts(6, 1)},
		},
		Blocks: []block{{Address: "198.51.100.0/24", prefix: netip.MustParsePrefix("198.51.100.0/24")}},
		Sources: map[string]ipSource{
			"203.0.113.42":  {Place: "Amsterdam, Netherlands", Network: "Example Hosting BV", Listed: []string{"ipsum"}},
			"198.51.100.23": {Place: "Ashburn, United States", Network: "Example Cloud"},
			"192.0.2.77":    {Place: "Jakarta, Indonesia"},
		},
		Coverage: securityCoverage{Geo: true, Packages: true},
		Audit: &securityAudit{Counts: []auditCount{{Action: "api_key.create", Count: 1}, {Action: "security.finding_updated", Count: 1}}, Entries: []map[string]any{
			{"created_at": ts(5, 10), "action": "security.finding_updated", "target": "#1182", "user_name": "saurav", "ip": "198.51.100.7"},
			{"created_at": ts(3, 10), "action": "api_key.create", "target": "deploy bot", "user_name": "saurav", "ip": "198.51.100.7"}}},
	}
	for i, d := range [][4]int{{0, 1, 3, 12}, {0, 2, 4, 20}, {0, 1, 2, 18}, {0, 3, 5, 44}, {0, 2, 3, 31}, {1, 2, 4, 96}, {1, 4, 4, 160}} {
		t := from.AddDate(0, 0, i).Add(4 * time.Hour).Unix()
		in.Trend = append(in.Trend, map[string]any{"t": t, "series": "critical", "value": d[0]}, map[string]any{"t": t, "series": "warning", "value": d[1]}, map[string]any{"t": t, "series": "info", "value": d[2]})
		in.Logins = append(in.Logins, map[string]any{"t": t, "failed": d[3], "succeeded": 1700 + i*40})
	}
	// Rows from the database hold int64 and float64, not int.
	rows := [][]map[string]any{{in.Summary, in.Prev}, in.Kinds, in.PrevKinds, in.FindingIPs, in.TopIPs, in.Paths, in.Hosts, in.Trend, in.Logins}
	for _, list := range rows {
		for _, m := range list {
			for k, v := range m {
				if i, ok := v.(int); ok {
					m[k] = int64(i)
				}
			}
		}
	}
	return in
}

func partNamed(doc reportDoc, title string) *reportPart {
	for i := range doc.Parts {
		if doc.Parts[i].Title == title {
			return &doc.Parts[i]
		}
	}
	return nil
}

func TestSecurityReportDoc(t *testing.T) {
	doc := securityReportDoc(sampleSecurityReport())
	if doc.Verdict == nil || doc.Verdict.Tone != "bad" || !strings.Contains(doc.Verdict.Text, "1 incident got through") {
		t.Fatalf("verdict = %+v, want bad, naming the incident", doc.Verdict)
	}
	act := partNamed(doc, "What to do first")
	if act == nil || !strings.Contains(act.Actions[0].Title, "203.0.113.42") {
		t.Fatalf("actions = %+v, want the incident that got through first", act)
	}
	for _, a := range act.Actions {
		if strings.HasPrefix(a.Title, "Block") && strings.Contains(a.Title, "198.51.100.23") {
			t.Errorf("suggests blocking an address that is blocked: %q", a.Title)
		}
	}
	if src := partNamed(doc, "Where attacks came from"); src == nil || len(src.Rows) != 3 {
		t.Errorf("sources = %+v, want 3 rows without the ordinary visitor", src)
	}
	// 04:00 UTC is 09:30 in Kolkata, so every count stays on its own day.
	when := partNamed(doc, "When it happened")
	if when == nil || len(when.Charts) != 2 {
		t.Fatal("want both charts")
	}
	if got := when.Charts[1].Series[0].Values; got[0] != 12 || got[6] != 160 {
		t.Errorf("failed sign-ins per day = %v", got)
	}
	pdf, err := renderReportPDF(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdf, []byte("utf8inter")) || bytes.Contains(pdf, []byte("Helvetica")) {
		t.Error("the PDF is not set in Inter alone")
	}
	if out := os.Getenv("VISIONARY_SEC_PDF_OUT"); out != "" {
		_ = os.WriteFile(out, pdf, 0o644)
	}
}

// A new install has nothing to report; text outside the font must not break it.
func TestSecurityReportEmpty(t *testing.T) {
	now := time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)
	in := securityReportData{App: "店 🛒", From: now.Add(-time.Hour), To: now, Generated: now, Loc: time.UTC, Summary: map[string]any{}}
	doc := securityReportDoc(in)
	if doc.Verdict.Tone != "good" {
		t.Errorf("verdict = %+v, want good", doc.Verdict)
	}
	if _, err := renderReportPDF(doc); err != nil {
		t.Fatal(err)
	}
}

func TestLogoParses(t *testing.T) {
	paths := logoPaths()
	if len(paths) != 2 {
		t.Fatalf("got %d paths, want 2", len(paths))
	}
	for _, p := range paths {
		if len(p) == 0 || p[0].op != 'M' {
			t.Fatal("path must start with M")
		}
		for _, c := range p {
			if want := map[byte]int{'M': 2, 'L': 2, 'C': 6}[c.op]; len(c.v) != want {
				t.Fatalf("%c has %d numbers", c.op, len(c.v))
			}
		}
	}
}

func TestEmailAttachment(t *testing.T) {
	msg := string(buildMessage("Visionary <v@example.com>", []string{"a@example.com"}, "Digest", "text", "<p>html</p>", attachment{Name: "d.pdf", Type: "application/pdf", Data: []byte("%PDF-1.4")}))
	for _, want := range []string{"multipart/mixed", "multipart/alternative", `filename="d.pdf"`, "JVBERi0xLjQ="} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q", want)
		}
	}
}
