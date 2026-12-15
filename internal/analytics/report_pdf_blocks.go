package analytics

import (
	"math"
	"strconv"
	"strings"
)

// reportPart is one titled block of a report: whichever of its contents are
// set are drawn in the order below.
type reportPart struct {
	Title, Note string
	Split       []reportShare
	Charts      []reportBars // side by side
	Actions     []reportAction
	Columns     []reportCol
	Rows        [][]reportCell
}

// reportShare is one labelled segment of a whole, drawn as a bar.
type reportShare struct {
	Label, Tone string
	N           int
}

type reportAction struct {
	Title, Detail, Tone string
}

// reportCol is as wide as its widest value, or takes Flex shares of what the
// other columns leave.
type reportCol struct {
	Title string
	Right bool
	Flex  float64
}

type reportCell struct {
	Text, Sub, Tone string
	Dot, Bold       bool
}

// reportBars is a stacked bar per label, the first series at the bottom.
type reportBars struct {
	Title, Note string
	Labels      []string
	Series      []reportSeries
}

type reportSeries struct {
	Name   string
	Color  rgb
	Values []float64
}

func (r *reportPDF) part(p reportPart) {
	keep := 14.0
	if len(p.Rows) > 0 {
		keep = 30 // the table's header and its first row
	}
	if len(p.Charts) > 0 {
		keep = 62
	}
	r.heading(p.Title, p.Note, keep)
	if len(p.Split) > 0 {
		r.shares(p.Split)
	}
	if len(p.Charts) > 0 {
		const gap = 10.0
		w := (r.width - gap*float64(len(p.Charts)-1)) / float64(len(p.Charts))
		y, bottom := r.f.GetY(), 0.0
		for i, c := range p.Charts {
			bottom = math.Max(bottom, r.bars(c, pdfMargin+float64(i)*(w+gap), y, w, 32))
		}
		r.f.SetY(bottom)
	}
	if len(p.Actions) > 0 {
		r.actions(p.Actions)
	}
	if len(p.Rows) > 0 {
		r.table(p.Columns, p.Rows)
	}
	r.f.SetY(r.f.GetY() + 9)
}

// heading keeps itself on the page of at least keep millimetres of content.
func (r *reportPDF) heading(title, note string, keep float64) {
	r.font("", 9)
	lines := 0
	if note != "" {
		lines = len(r.split(r.text(note), r.width))
	}
	r.need(8 + float64(lines)*4.5 + keep)
	y := r.f.GetY()
	r.font("B", 13)
	r.color(pdfInk)
	r.put(pdfMargin, y, r.width, 6, title, "L")
	y += 7.5
	if note != "" {
		r.font("", 9)
		r.color(pdfMuted)
		y = r.para(pdfMargin, y, r.width, 4.5, note) + 1.5
	}
	r.f.SetY(y + 1)
}

func (r *reportPDF) verdict(v reportVerdict) {
	const pad = 6.0
	r.font("", 10)
	lines := r.split(r.text(v.Text), r.width-2*pad)
	h := 2*pad + 6 + float64(len(lines))*5
	r.need(h + 7)
	y := r.f.GetY()
	r.fill(toneWash(v.Tone))
	r.f.RoundedRect(pdfMargin, y, r.width, h, 2, "1234", "F")
	r.font("B", 14)
	r.color(toneColor(v.Tone))
	r.put(pdfMargin+pad, y+pad-0.5, r.width-2*pad, 6, v.Title, "L")
	r.font("", 10)
	r.color(pdfInk)
	r.para(pdfMargin+pad, y+pad+7, r.width-2*pad, 5, v.Text)
	r.f.SetY(y + h + 7)
}

// summary is the headline and the points under it.
func (r *reportPDF) summary(lines []string) {
	r.heading("Summary", "", 12)
	for i, l := range lines {
		x, w := pdfMargin+5, r.width-5
		if i == 0 {
			x, w = pdfMargin, r.width
			r.font("B", 10)
		} else {
			r.font("", 9.5)
		}
		r.need(float64(len(r.split(r.text(l), w))) * 5)
		y := r.f.GetY()
		if i > 0 {
			r.fill(pdfFaint)
			r.f.Circle(pdfMargin+1.2, y+2.5, 0.55, "F")
		}
		r.color(pdfInk)
		r.f.SetY(r.para(x, y, w, 5, l) + 1.2)
	}
	r.f.SetY(r.f.GetY() + 7)
}

// stats sets the figures in a ruled grid, at most four to a row.
func (r *reportPDF) stats(stats []emailStat) {
	const h = 20.0
	perRow := min(4, len(stats))
	w := r.width / float64(perRow)
	rows := (len(stats) + perRow - 1) / perRow
	r.need(float64(rows)*h + 4)
	top := r.f.GetY()
	for i, s := range stats {
		x, y := pdfMargin+float64(i%perRow)*w, top+float64(i/perRow)*h
		if i%perRow == 0 {
			r.rule(y)
		}
		r.font("", 8.5)
		r.color(pdfMuted)
		r.put(x, y+3, w-3, 4, fit(r.f, r.text(s.Label), w-3), "L")
		r.font("B", 16)
		r.color(pdfInk)
		r.put(x, y+7.5, w-3, 6.5, s.Value, "L")
		if s.Change != "" {
			r.font("", 7.5)
			r.color(toneColor(s.Tone))
			r.put(x, y+14.3, w-3, 3.5, fit(r.f, r.text(s.Change), w-3), "L")
		}
	}
	r.f.SetY(top + float64(rows)*h)
	r.rule(r.f.GetY())
	r.f.SetY(r.f.GetY() + 9)
}

// shares is a count per segment over a bar split in the same proportions.
func (r *reportPDF) shares(parts []reportShare) {
	total := 0
	for _, p := range parts {
		total += p.N
	}
	y := r.f.GetY()
	w := r.width / float64(len(parts))
	for i, p := range parts {
		x := pdfMargin + float64(i)*w
		num := strconv.Itoa(p.N)
		r.font("B", 20)
		r.color(toneColor(p.Tone))
		if p.N == 0 {
			r.color(pdfFaint)
		}
		r.put(x, y, w, 8, num, "L")
		nw := r.f.GetStringWidth(num)
		r.font("", 9.5)
		r.color(pdfInk)
		r.put(x+nw+2, y+2, w-nw-2, 5, p.Label, "L")
	}
	y += 11
	if total > 0 {
		x, gap := pdfMargin, 0.8
		live := 0
		for _, p := range parts {
			if p.N > 0 {
				live++
			}
		}
		room := r.width - gap*float64(live-1)
		for _, p := range parts {
			if p.N == 0 {
				continue
			}
			sw := room * float64(p.N) / float64(total)
			r.fill(toneColor(p.Tone))
			if p.Tone == "warn" {
				r.fill(pdfAmber)
			}
			r.f.Rect(x, y, sw, 3, "F")
			x += sw + gap
		}
		y += 3
	}
	r.f.SetY(y + 5)
}

// actions is a numbered list: the order is the order to do them in.
func (r *reportPDF) actions(list []reportAction) {
	const x, d = pdfMargin + 9, 5.6
	w := r.width - 9
	for i, a := range list {
		r.font("B", 9.5)
		title := r.split(r.text(a.Title), w)
		r.font("", 9)
		h := float64(len(title)) * 4.8
		if a.Detail != "" {
			h += float64(len(r.split(r.text(a.Detail), w)))*4.5 + 0.6
		}
		r.need(h + 3)
		y := r.f.GetY()
		tone := a.Tone
		r.fill(toneWash(tone))
		r.f.Circle(pdfMargin+d/2, y+2.4, d/2, "F")
		r.font("B", 8)
		r.color(toneColor(tone))
		r.put(pdfMargin, y+0.4, d, 4, strconv.Itoa(i+1), "C")
		r.font("B", 9.5)
		r.color(pdfInk)
		y = r.para(x, y, w, 4.8, a.Title)
		if a.Detail != "" {
			r.font("", 9)
			r.color(pdfMuted)
			y = r.para(x, y+0.6, w, 4.5, a.Detail)
		}
		r.f.SetY(y + 3.4)
	}
	r.f.SetY(r.f.GetY() - 3)
}

// chart draws Marks as part of each bar, at its foot.
func (r *reportPDF) chart(c reportChart) {
	r.heading(c.Title, c.Note, 58)
	b := reportBars{Labels: c.Labels}
	rest := append([]float64(nil), c.Values...)
	if len(c.Marks) > 0 {
		for i := range rest {
			if i < len(c.Marks) {
				rest[i] = math.Max(0, rest[i]-c.Marks[i])
			}
		}
		b.Series = append(b.Series, reportSeries{c.MarkName, pdfBad, c.Marks})
	}
	b.Series = append(b.Series, reportSeries{c.ValueName, pdfAccent, rest})
	r.f.SetY(r.bars(b, pdfMargin, r.f.GetY(), r.width, 38) + 9)
}

// bars draws the chart with its plot plotH tall and returns the y below it.
func (r *reportPDF) bars(c reportBars, x, y, w, plotH float64) float64 {
	f := r.f
	if c.Title != "" {
		r.font("B", 9.5)
		r.color(pdfInk)
		r.put(x, y, w, 4.5, c.Title, "L")
		y += 5
	}
	if c.Note != "" {
		r.font("", 8.5)
		r.color(pdfMuted)
		y = r.para(x, y, w, 4.2, c.Note) + 0.5
	}
	lx := x
	for _, s := range c.Series {
		r.fill(s.Color)
		f.Rect(lx, y+1, 2.4, 2.4, "F")
		r.font("", 7.5)
		r.color(pdfMuted)
		r.put(lx+3.6, y+0.2, 40, 4, s.Name, "L")
		lx += 3.6 + f.GetStringWidth(r.text(s.Name)) + 5
	}
	top := y + 10
	base := top + plotH
	n := len(c.Labels)
	if n == 0 {
		return base
	}
	totals, peak := make([]float64, n), 0.0
	for i := range totals {
		for _, s := range c.Series {
			if i < len(s.Values) {
				totals[i] += s.Values[i]
			}
		}
		peak = math.Max(peak, totals[i])
	}
	scale := niceMax(peak)
	const axis = 9.0
	r.font("", 7)
	f.SetLineWidth(0.15)
	r.draw(pdfLine)
	for _, q := range []float64{0.5, 1} {
		gy := base - plotH*q
		f.Line(x+axis, gy, x+w, gy)
		r.color(pdfFaint)
		r.put(x, gy-1.6, axis-2, 3.2, compactNum(scale*q), "R")
	}
	slot := (w - axis) / float64(n)
	bw := math.Min(slot*0.66, 16)
	// Label every bar that has room, else every second, third…
	every := 1
	for _, l := range c.Labels {
		every = max(every, int(math.Ceil((f.GetStringWidth(r.text(l))+2)/slot)))
	}
	for i := range totals {
		bx := x + axis + float64(i)*slot + (slot-bw)/2
		at := base
		for _, s := range c.Series {
			if i >= len(s.Values) || s.Values[i] <= 0 {
				continue
			}
			h := math.Max(plotH*s.Values[i]/scale, 0.5)
			r.fill(s.Color)
			f.Rect(bx, at-h, bw, h, "F")
			at -= h
		}
		if v := compactNum(totals[i]); totals[i] > 0 {
			r.font("B", 7)
			if f.GetStringWidth(v) < slot-0.5 {
				r.color(pdfInk)
				r.put(bx-5, at-3.8, bw+10, 3.2, v, "C")
			}
		}
		if i%every == 0 {
			r.font("", 7)
			r.color(pdfMuted)
			r.put(bx-10, base+1.4, bw+20, 3.5, c.Labels[i], "C")
		}
	}
	f.SetLineWidth(0.25)
	r.draw(pdfFaint)
	f.Line(x+axis, base, x+w, base)
	return base + 5
}

// niceMax is the next 1, 2 or 5 step at or over v, and even so half is whole.
func niceMax(v float64) float64 {
	if v <= 2 {
		return 2
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 1.2, 1.6, 2, 3, 4, 5, 6, 8, 10} {
		if s := m * p; s >= v && math.Mod(s, 2) == 0 {
			return s
		}
	}
	return 10 * p
}

// section draws one of the digest email's sections: the first column wraps,
// the others are right-aligned, the last takes the row's tone.
func (r *reportPDF) section(s emailSection) {
	r.heading(s.Title, s.Note, 14)
	if len(s.Rows) > 0 {
		n := len(s.Columns)
		for _, row := range s.Rows {
			n = max(n, len(row.Cells))
		}
		cols := make([]reportCol, n)
		for i := range cols {
			cols[i].Right = i > 0
			if i < len(s.Columns) {
				cols[i].Title = s.Columns[i]
			}
		}
		if n > 0 {
			cols[0].Flex = 1
		}
		rows := make([][]reportCell, len(s.Rows))
		for i, row := range s.Rows {
			for j, v := range row.Cells {
				c := reportCell{Text: v}
				if j == len(row.Cells)-1 && row.Tone != "" {
					c.Tone, c.Bold = row.Tone, true
				}
				rows[i] = append(rows[i], c)
			}
		}
		r.table(cols, rows)
	}
	r.f.SetY(r.f.GetY() + 9)
}

const (
	cellGap  = 5.0
	cellLine = 4.4
	subLine  = 4.0
)

func (r *reportPDF) cellFont(c reportCell) {
	if c.Bold {
		r.font("B", 8.8)
	} else {
		r.font("", 8.8)
	}
}

func (r *reportPDF) columnWidths(cols []reportCol, rows [][]reportCell) []float64 {
	widths := make([]float64, len(cols))
	rest, flex := r.width, 0.0
	for i, c := range cols {
		if c.Flex > 0 {
			flex += c.Flex
			continue
		}
		r.font("", 8)
		w := r.f.GetStringWidth(r.text(c.Title))
		for _, row := range rows {
			if i < len(row) {
				r.cellFont(row[i])
				cw := r.f.GetStringWidth(r.text(row[i].Text))
				if row[i].Dot {
					cw += 3.6
				}
				r.font("", 8)
				w = math.Max(w, math.Max(cw, r.f.GetStringWidth(r.text(row[i].Sub))))
			}
		}
		if i < len(cols)-1 {
			w += cellGap
		}
		widths[i] = math.Min(w+0.5, r.width*0.3)
		rest -= widths[i]
	}
	if least := r.width * 0.3; flex > 0 && rest < least {
		// Narrow the sized columns evenly; their values wrap if they must.
		k := (r.width - least) / (r.width - rest)
		for i := range widths {
			widths[i] *= k
		}
		rest = least
	}
	for i, c := range cols {
		if c.Flex > 0 {
			widths[i] = rest * c.Flex / flex
		}
	}
	return widths
}

func (r *reportPDF) table(cols []reportCol, rows [][]reportCell) {
	f := r.f
	widths := r.columnWidths(cols, rows)
	inner := func(i int) float64 {
		if i == len(cols)-1 {
			return widths[i]
		}
		return widths[i] - cellGap
	}
	align := func(i int) string {
		if cols[i].Right {
			return "R"
		}
		return "L"
	}
	header := func() {
		y := f.GetY()
		r.font("", 8)
		r.color(pdfMuted)
		x := pdfMargin
		for i, c := range cols {
			r.put(x, y, inner(i), 5, c.Title, align(i))
			x += widths[i]
		}
		r.draw(pdfFaint)
		f.SetLineWidth(0.25)
		f.Line(pdfMargin, y+6, pdfMargin+r.width, y+6)
		f.SetY(y + 6)
	}
	type laid struct{ text, sub []string }
	const pad = 1.9
	for ri, row := range rows {
		cells, h := make([]laid, len(cols)), 0.0
		for i := range cols {
			if i >= len(row) {
				continue
			}
			w := inner(i)
			if row[i].Dot {
				w -= 3.6
			}
			r.cellFont(row[i])
			cells[i].text = r.split(r.text(row[i].Text), w)
			ch := float64(len(cells[i].text)) * cellLine
			if row[i].Sub != "" {
				r.font("", 8)
				cells[i].sub = r.split(r.text(row[i].Sub), w)
				ch += float64(len(cells[i].sub)) * subLine
			}
			h = math.Max(h, ch)
		}
		h += 2 * pad
		switch {
		case ri == 0:
			r.need(6 + h)
			header()
		case f.GetY()+h > r.pageBottom():
			f.AddPage()
			header()
		}
		top := f.GetY()
		x := pdfMargin
		for i := range cols {
			if i >= len(row) {
				break
			}
			c, w, cx, y := row[i], inner(i), x, top+pad
			if c.Dot {
				r.fill(toneColor(c.Tone))
				f.Circle(cx+1.1, y+cellLine/2, 1, "F")
				cx, w = cx+3.6, w-3.6
			}
			r.cellFont(c)
			r.color(pdfInk)
			if c.Tone != "" {
				r.color(toneColor(c.Tone))
			}
			for _, l := range cells[i].text {
				r.put(cx, y, w, cellLine, l, align(i))
				y += cellLine
			}
			r.font("", 8)
			r.color(pdfMuted)
			for _, l := range cells[i].sub {
				r.put(cx, y, w, subLine, l, align(i))
				y += subLine
			}
			x += widths[i]
		}
		f.SetY(top + h)
		r.rule(top + h)
	}
}

func (r *reportPDF) footnote(text string) {
	r.font("", 8)
	r.need(float64(len(r.split(r.text(text), r.width)))*4 + 2)
	r.color(pdfMuted)
	r.f.SetY(r.para(pdfMargin, r.f.GetY(), r.width, 4, text))
}

// split wraps text to lines at most w wide in the current font, at spaces
// where it can and mid-word where it must (long routes and paths).
func (r *reportPDF) split(s string, w float64) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			try := word
			if line != "" {
				try = line + " " + word
			}
			if r.f.GetStringWidth(try) <= w {
				line = try
				continue
			}
			if line != "" {
				lines = append(lines, line)
			}
			rest := []rune(word)
			for len(rest) > 1 && r.f.GetStringWidth(string(rest)) > w {
				cut := len(rest) - 1
				for cut > 1 && r.f.GetStringWidth(string(rest[:cut])) > w {
					cut--
				}
				// Paths read better broken after a separator near the edge.
				for i := cut; i > cut*2/3; i-- {
					if strings.ContainsRune("/?&=-_.,:@", rest[i-1]) {
						cut = i
						break
					}
				}
				lines = append(lines, string(rest[:cut]))
				rest = rest[cut:]
			}
			line = string(rest)
		}
		lines = append(lines, line)
	}
	return lines
}
