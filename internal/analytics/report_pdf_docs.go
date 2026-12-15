package analytics

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The weekly digest as a reportDoc for renderReportPDF, and the PDF
// handlers. The security report is in report_security.go.

// appLabel is the configured app name, or "" while it is the default.
func (s *Server) appLabel() string {
	if a := s.conf("app_name"); a != "the application" {
		return a
	}
	return ""
}

// digestPDF is the digest as a PDF: the email's summary, tiles and
// sections, plus a verdict and the requests per day.
func (s *Server) digestPDF(d *digestData, summary string) ([]byte, error) {
	app := s.appLabel()
	loc := s.digestTZ()
	v := digestEmailData(app, d, summary)
	doc := reportDoc{
		App: app, Kind: "Weekly digest", Title: "Performance and reliability", Period: v.Period,
		TimeZone: tzName(loc), Generated: time.Now().In(loc),
		Verdict: digestVerdict(v), Summary: v.Summary, Stats: v.Stats, Sections: v.Sections,
		Footnote: "This week is compared with the week before. Turn the digest off or change its day in Alerts → Digest.",
	}
	if len(d.Days) > 0 {
		c := &reportChart{Title: "Requests per day", ValueName: "Requests", MarkName: "5xx responses"}
		for _, day := range d.Days {
			t, _ := time.Parse(tsLayout, day.Day)
			c.Labels = append(c.Labels, t.In(loc).Format("Mon 2"))
			c.Values = append(c.Values, float64(day.Requests))
			c.Marks = append(c.Marks, float64(day.Errors))
		}
		doc.Chart = c
	}
	return renderReportPDF(doc)
}

// What a section's flagged rows mean, for the verdict.
var verdictPhrases = map[string][2]string{
	"Slower than last week": {"route got slower", "routes got slower"},
	"Incidents":             {"critical alert fired", "critical alerts fired"},
	"Errors":                {"new error issue", "new error issues"},
	"Uptime":                {"check fell below 99.9% uptime", "checks fell below 99.9% uptime"},
	"Machines":              {"machine peaked above 90% CPU or memory", "machines peaked above 90% CPU or memory"},
	"Containers":            {"container was killed for memory", "containers were killed for memory"},
	"Web Vitals (p75)":      {"Web Vital is rated poor", "Web Vitals are rated poor"},
	"Logs":                  {"new error message was logged", "new error messages were logged"},
}

// digestVerdict sums up what got worse, from the tones the email uses.
func digestVerdict(v emailView) *reportVerdict {
	var worse []string
	for _, st := range v.Stats {
		if st.Tone == "bad" {
			worse = append(worse, strings.ToLower(st.Label))
		}
	}
	var parts []string
	if len(worse) > 0 {
		parts = append(parts, joinAnd(worse)+" got worse than the week before")
	}
	critical := false
	for _, sec := range v.Sections {
		phrase, ok := verdictPhrases[sec.Title]
		if !ok {
			continue
		}
		bad := 0
		for _, r := range sec.Rows {
			if r.Tone == "bad" {
				bad++
			}
		}
		if bad == 0 {
			continue
		}
		critical = critical || sec.Title == "Incidents"
		parts = append(parts, counted(int64(bad), phrase[0], phrase[1]))
	}
	text := capitalize(strings.Join(parts, "; ")) + "."
	switch {
	case len(parts) == 0:
		return &reportVerdict{Tone: "good", Title: "A steady week", Text: "Nothing got worse than the week before."}
	case critical:
		return &reportVerdict{Tone: "bad", Title: "Needs attention", Text: text}
	}
	return &reportVerdict{Tone: "warn", Title: "Worth a look", Text: text}
}

// groupNum writes a count with thousands separators: 1,284,512.
func groupNum(x float64) string {
	s := strconv.FormatFloat(math.Round(x), 'f', 0, 64)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		return "-" + s
	}
	return s
}

func joinAnd(xs []string) string {
	if len(xs) < 2 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (s *Server) handleDigestPDF(w http.ResponseWriter, r *http.Request) {
	d, err := s.digestData(r.Context(), time.Now().UTC())
	if err != nil {
		s.fail(w, dbErr(err))
		return
	}
	pdf, err := s.digestPDF(d, "")
	if err != nil {
		s.fail(w, err)
		return
	}
	writePDF(w, "visionary-digest-"+time.Now().In(s.digestTZ()).Format("2006-01-02")+".pdf", pdf)
}

func writePDF(w http.ResponseWriter, name string, pdf []byte) {
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(pdf)
}

func (s *Server) handleSecurityReportPDF(w http.ResponseWriter, r *http.Request) {
	tr, err := parseRange(r.URL.Query(), s.maxRangeDays())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	loc := s.digestTZ()
	if tz := r.URL.Query().Get("tz"); tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	admin := s.can(r, "admin")
	pdf, err := s.securityReportPDF(r.Context(), tr, admin, loc)
	if err != nil {
		s.fail(w, err)
		return
	}
	writePDF(w, "visionary-security-report-"+tr.To.In(loc).Format("2006-01-02")+".pdf", pdf)
}
