package analytics

import (
	"bytes"
	_ "embed"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-pdf/fpdf"
)

// Reports as PDF: the weekly digest (attached to digest emails) and the
// security report. Both are laid out from a reportDoc, which holds the same
// summary, stat tiles and sections as the digest email, so the email and the
// PDF never disagree. A4, set in Inter, one accent color; tables wrap long
// values instead of cutting them, and repeat their header on a new page.

type reportDoc struct {
	App       string
	Kind      string // the line above the title: "Weekly digest", "Security report"
	Title     string
	Period    string
	TimeZone  string
	Generated time.Time
	Verdict   *reportVerdict
	Summary   []string // the first line is the headline
	Stats     []emailStat
	Chart     *reportChart
	Sections  []emailSection
	Parts     []reportPart // richer blocks, after Sections
	Footnote  string
}

// reportVerdict is the box under the title. Tone is good, bad or warn.
type reportVerdict struct {
	Tone, Title, Text string
}

// reportChart is a bar per label; Marks (optional, same scale) are drawn
// over the bars from the bottom, like 5xx inside a day's requests.
type reportChart struct {
	Title, Note         string
	Labels              []string
	Values, Marks       []float64
	ValueName, MarkName string
}

type rgb struct{ r, g, b int }

var (
	pdfInk    = rgb{24, 30, 42}
	pdfMuted  = rgb{93, 101, 116}
	pdfFaint  = rgb{132, 140, 154}
	pdfLine   = rgb{221, 225, 231}
	pdfTile   = rgb{244, 246, 249}
	pdfAccent = rgb{31, 95, 174}  // the logo's eye
	pdfSun    = rgb{217, 119, 11} // the logo's sun
	pdfGood   = rgb{12, 122, 44}
	pdfBad    = rgb{190, 40, 40}
	pdfWarn   = rgb{150, 92, 0}
	pdfAmber  = rgb{232, 160, 46} // warnings in charts, where pdfWarn is too heavy
)

const (
	pdfMargin = 18.0
	pdfTop    = 16.0
	pdfBottom = 18.0
)

//go:embed assets/logo.svg
var logoSVG string

// Inter 4.1 cut down to Latin, Greek and Cyrillic, with its tabular figures
// in place of the default ones so columns of numbers line up.
var (
	//go:embed assets/fonts/Inter-Regular.ttf
	interRegular []byte
	//go:embed assets/fonts/Inter-SemiBold.ttf
	interSemiBold []byte
)

type reportPDF struct {
	f     *fpdf.Fpdf
	doc   reportDoc
	width float64 // usable width
}

func renderReportPDF(doc reportDoc) ([]byte, error) {
	f := fpdf.New("P", "mm", "A4", "")
	f.SetMargins(pdfMargin, pdfTop, pdfMargin)
	f.SetAutoPageBreak(false, pdfBottom)
	// Cloned: fpdf keeps and rewrites the slices it is given.
	f.AddUTF8FontFromBytes("Inter", "", bytes.Clone(interRegular))
	f.AddUTF8FontFromBytes("Inter", "B", bytes.Clone(interSemiBold))
	title := doc.Kind
	if doc.App != "" {
		title += " for " + doc.App
	}
	f.SetTitle(title, true)
	f.SetAuthor("Visionary", true)
	f.SetCreator("Visionary", true)
	f.SetProducer("Visionary", true)
	f.SetCreationDate(doc.Generated)
	f.AliasNbPages("{nb}")
	w, _ := f.GetPageSize()
	r := &reportPDF{f: f, doc: doc, width: w - 2*pdfMargin}
	f.SetHeaderFunc(r.runningHeader)
	f.SetFooterFunc(r.footer)
	f.AddPage()

	r.cover()
	if doc.Verdict != nil {
		r.verdict(*doc.Verdict)
	}
	if len(doc.Summary) > 0 {
		r.summary(doc.Summary)
	}
	if len(doc.Stats) > 0 {
		r.stats(doc.Stats)
	}
	if doc.Chart != nil && len(doc.Chart.Values) > 0 {
		r.chart(*doc.Chart)
	}
	for _, s := range doc.Sections {
		r.section(s)
	}
	for _, p := range doc.Parts {
		r.part(p)
	}
	if doc.Footnote != "" {
		r.footnote(doc.Footnote)
	}
	var b bytes.Buffer
	if err := f.Output(&b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// ---------- page furniture ----------

func (r *reportPDF) color(c rgb)                     { r.f.SetTextColor(c.r, c.g, c.b) }
func (r *reportPDF) fill(c rgb)                      { r.f.SetFillColor(c.r, c.g, c.b) }
func (r *reportPDF) draw(c rgb)                      { r.f.SetDrawColor(c.r, c.g, c.b) }
func (r *reportPDF) font(style string, size float64) { r.f.SetFont("Inter", style, size) }

// text replaces what the embedded font has no glyph for: other scripts and
// emoji become a question mark, invisible characters go.
func (r *reportPDF) text(s string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c == '\n':
			return c
		case c == '\t' || c == 0xA0:
			return ' '
		case c < 0x20 || c >= 0x7F && c < 0xA0 || c == 0xAD || c >= 0x200B && c <= 0x200F || c == 0xFEFF:
			return -1
		case c < 0x250 || c >= 0x370 && c < 0x530 || c >= 0x1E00 && c < 0x1F00:
			return c
		case c >= 0x2010 && c < 0x2028 || c >= 0x2030 && c < 0x2040 || c >= 0x20A0 && c < 0x20C0 || strings.ContainsRune("™←↑→↓−≈≠≤≥✓✗●", c):
			return c
		}
		return '?'
	}, s)
}

func (r *reportPDF) pageBottom() float64 {
	_, h := r.f.GetPageSize()
	return h - pdfBottom
}

// need starts a new page unless h millimetres still fit.
func (r *reportPDF) need(h float64) {
	if r.f.GetY()+h > r.pageBottom() {
		r.f.AddPage()
	}
}

// runningHeader is on every page but the first, which has the cover.
func (r *reportPDF) runningHeader() {
	if r.f.PageNo() == 1 {
		return
	}
	y := 9.0
	r.logo(pdfMargin, y-0.6, 5)
	r.font("B", 8)
	r.color(pdfInk)
	r.put(pdfMargin+7, y, r.width/2, 4, r.doc.Title, "L")
	r.font("", 8)
	r.color(pdfMuted)
	r.put(pdfMargin, y, r.width, 4, r.doc.Period, "R")
	r.rule(y + 6.5)
	r.f.SetY(pdfTop + 6)
}

func (r *reportPDF) footer() {
	_, h := r.f.GetPageSize()
	y := h - 12
	r.rule(y - 2)
	r.font("", 7.5)
	r.color(pdfFaint)
	left := "Generated by Visionary"
	if r.doc.App != "" {
		left += " for " + r.doc.App
	}
	r.put(pdfMargin, y, r.width, 4, left+" on "+r.doc.Generated.Format("2 Jan 2006, 15:04 MST"), "L")
	// Right-aligned by hand: {nb} is wider than the number that replaces it.
	page := "Page " + strconv.Itoa(r.f.PageNo()) + " of "
	r.put(pdfMargin+r.width-r.f.GetStringWidth(page+"9"), y, 0, 4, page+"{nb}", "L")
}

// put writes one line in a box at x, y without cell padding.
func (r *reportPDF) put(x, y, w, h float64, s, align string) {
	m := r.f.GetCellMargin()
	r.f.SetCellMargin(0)
	r.f.SetXY(x, y)
	r.f.CellFormat(w, h, r.text(s), "", 0, align, false, 0, "")
	r.f.SetCellMargin(m)
}

// para writes wrapped text at x and returns the y below it.
func (r *reportPDF) para(x, y, w, lh float64, s string) float64 {
	for _, l := range r.split(r.text(s), w) {
		r.put(x, y, w, lh, l, "L")
		y += lh
	}
	return y
}

func (r *reportPDF) rule(y float64) {
	r.draw(pdfLine)
	r.f.SetLineWidth(0.2)
	r.f.Line(pdfMargin, y, pdfMargin+r.width, y)
}

func (r *reportPDF) cover() {
	y := pdfTop
	r.logo(pdfMargin, y, 9)
	r.font("B", 12)
	r.color(pdfInk)
	r.put(pdfMargin+11.5, y+2, 60, 5, "Visionary", "L")
	r.font("", 9)
	r.color(pdfMuted)
	r.put(pdfMargin, y+2.2, r.width, 5, r.doc.Kind, "R")
	y += 19
	r.font("B", 24)
	r.color(pdfInk)
	title := r.doc.Title
	if r.doc.App != "" {
		title = r.doc.App + " " + strings.ToLower(title[:1]) + title[1:]
	}
	y = r.para(pdfMargin, y, r.width, 10.5, title) + 1.5
	r.font("", 9.5)
	r.color(pdfMuted)
	when := r.doc.Period
	if r.doc.TimeZone != "" {
		when += ", " + r.doc.TimeZone
	}
	y = r.para(pdfMargin, y, r.width, 5, when)
	r.f.SetY(y + 6)
}

// logo draws the sun-and-eye mark, size millimetres square, from the SVG.
func (r *reportPDF) logo(x, y, size float64) {
	paths := logoPaths()
	if len(paths) == 0 {
		return
	}
	const vx, vy, vw = 321.0, 320.0, 1407.0
	k := size / vw
	pt := func(px, py float64) (float64, float64) { return x + (px-vx)*k, y + (py-vy)*k }
	for i, p := range paths {
		if i == 0 {
			r.fill(pdfSun)
		} else {
			r.fill(pdfAccent)
		}
		for _, c := range p {
			switch c.op {
			case 'M':
				r.f.MoveTo(pt(c.v[0], c.v[1]))
			case 'L':
				r.f.LineTo(pt(c.v[0], c.v[1]))
			case 'C':
				x0, y0 := pt(c.v[0], c.v[1])
				x1, y1 := pt(c.v[2], c.v[3])
				x2, y2 := pt(c.v[4], c.v[5])
				r.f.CurveBezierCubicTo(x0, y0, x1, y1, x2, y2)
			}
		}
		r.f.DrawPath("F*")
	}
}

type pathCmd struct {
	op byte
	v  []float64
}

var (
	svgPathAttr = regexp.MustCompile(`\sd="([^"]+)"`)
	svgToken    = regexp.MustCompile(`[MLCmlc]|-?\d*\.?\d+(?:e-?\d+)?`)
	// logoPaths parses the logo's paths once: absolute M, L and C only,
	// which is all the traced logo uses.
	logoPaths = sync.OnceValue(parseLogo)
)

func parseLogo() [][]pathCmd {
	var out [][]pathCmd
	for _, m := range svgPathAttr.FindAllStringSubmatch(logoSVG, -1) {
		var cmds []pathCmd
		var cur *pathCmd
		for _, t := range svgToken.FindAllString(m[1], -1) {
			switch t {
			case "M", "L", "C":
				cmds = append(cmds, pathCmd{op: t[0]})
				cur = &cmds[len(cmds)-1]
			case "m", "l", "c":
				return nil
			default:
				if cur == nil {
					return nil
				}
				n, err := strconv.ParseFloat(t, 64)
				if err != nil {
					return nil
				}
				want := map[byte]int{'M': 2, 'L': 2, 'C': 6}[cur.op]
				// Repeated coordinates continue the same command (M then implicit L).
				if len(cur.v) == want {
					op := cur.op
					if op == 'M' {
						op = 'L'
					}
					cmds = append(cmds, pathCmd{op: op})
					cur = &cmds[len(cmds)-1]
				}
				cur.v = append(cur.v, n)
			}
		}
		out = append(out, cmds)
	}
	return out
}

// ---------- blocks ----------

func toneColor(t string) rgb {
	switch t {
	case "good":
		return pdfGood
	case "bad":
		return pdfBad
	case "warn":
		return pdfWarn
	}
	return pdfMuted
}

func toneWash(t string) rgb {
	switch t {
	case "good":
		return rgb{232, 245, 236}
	case "bad":
		return rgb{252, 235, 235}
	case "warn":
		return rgb{253, 243, 224}
	}
	return pdfTile
}

// fit shortens s with an ellipsis so it is at most w wide in the current font.
func fit(f *fpdf.Fpdf, s string, w float64) string {
	if f.GetStringWidth(s) <= w {
		return s
	}
	c := []rune(s)
	for len(c) > 1 && f.GetStringWidth(string(c)+"…") > w {
		c = c[:len(c)-1]
	}
	return strings.TrimSpace(string(c)) + "…"
}

// compactNum is 950, 12.4k or 3.1M.
func compactNum(v float64) string {
	a := math.Abs(v)
	switch {
	case a >= 1e6:
		return strconv.FormatFloat(v/1e6, 'f', 1, 64) + "M"
	case a >= 1e4:
		return strconv.FormatFloat(v/1e3, 'f', 0, 64) + "k"
	case a >= 1e3:
		return strconv.FormatFloat(v/1e3, 'f', 1, 64) + "k"
	}
	return strconv.FormatFloat(math.Round(v), 'f', 0, 64)
}
