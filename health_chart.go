package main

import (
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Braille cells are 2 dots wide and 4 dots tall; bits are indexed [x][y].
var brailleBits = [2][4]rune{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

var eighths = []rune(" ▁▂▃▄▅▆▇█")

// dotLayer is a braille-resolution bitmap.
type dotLayer struct {
	w, h int
	dots []bool
}

func newDotLayer(w, h int) *dotLayer { return &dotLayer{w, h, make([]bool, w*h)} }

func (l *dotLayer) set(x, y int) {
	if x >= 0 && y >= 0 && x < l.w && y < l.h {
		l.dots[y*l.w+x] = true
	}
}

func (l *dotLayer) line(x0, y0, x1, y1 int) {
	dx, dy := abs(x1-x0), -abs(y1-y0)
	sx, sy := sign(x1-x0), sign(y1-y0)
	err := dx + dy
	for {
		l.set(x0, y0)
		if x0 == x1 && y0 == y1 {
			return
		}
		if e2 := 2 * err; e2 >= dy {
			err += dy
			x0 += sx
		} else {
			err += dx
			y0 += sy
		}
	}
}

func (l *dotLayer) cell(cx, cy int) rune {
	var r rune
	for x := range 2 {
		for y := range 4 {
			if l.dots[(cy*4+y)*l.w+cx*2+x] {
				r |= brailleBits[x][y]
			}
		}
	}
	return r
}

func abs(v int) int { return max(v, -v) }

func sign(v int) int {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

// bounds returns the padded min and max of every non-NaN value.
func bounds(series ...[]float64) (lo, hi float64, ok bool) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, s := range series {
		for _, v := range s {
			if !math.IsNaN(v) {
				lo, hi = math.Min(lo, v), math.Max(hi, v)
			}
		}
	}
	if math.IsInf(lo, 1) {
		return 0, 0, false
	}
	pad := (hi - lo) * 0.08
	if pad == 0 {
		pad = math.Max(1, math.Abs(hi)*0.02)
	}
	return lo - pad, hi + pad, true
}

// plot draws a series onto a layer, joining logged points across gaps.
func plot(l *dotLayer, values []float64, lo, hi float64) {
	n := len(values)
	px, py, has := 0, 0, false
	for i, v := range values {
		if math.IsNaN(v) {
			continue
		}
		x := 0
		if n > 1 {
			x = int(math.Round(float64(i) * float64(l.w-1) / float64(n-1)))
		}
		y := l.h - 1 - int(math.Round((v-lo)/(hi-lo)*float64(l.h-1)))
		if has {
			l.line(px, py, x, y)
		} else {
			l.set(x, y)
		}
		px, py, has = x, y, true
	}
}

// lineChart renders raw values and a trend as braille, w×h cells, with the trend on top.
func lineChart(raw, trend []float64, w, h int, rawStyle, trendStyle lipgloss.Style) (rows []string, lo, hi float64) {
	lo, hi, ok := bounds(raw, trend)
	if !ok || w < 1 || h < 1 {
		return emptyRows(w, h), 0, 0
	}
	r, t := newDotLayer(w*2, h*4), newDotLayer(w*2, h*4)
	plot(r, raw, lo, hi)
	plot(t, trend, lo, hi)
	grid := muted.Faint(true)
	for cy := range h {
		var b strings.Builder
		for cx := range w {
			switch tc, rc := t.cell(cx, cy), r.cell(cx, cy); {
			case tc != 0:
				b.WriteString(trendStyle.Render(string(0x2800 | tc | rc)))
			case rc != 0:
				b.WriteString(rawStyle.Render(string(0x2800 | rc)))
			case cy == h/2 && cx%2 == 0:
				b.WriteString(grid.Render("·"))
			default:
				b.WriteByte(' ')
			}
		}
		rows = append(rows, b.String())
	}
	return rows, lo, hi
}

// barChart renders one vertical bar per value with eighth-block tops and a dashed goal line.
func barChart(values []float64, w, h int, goal float64, hit, miss lipgloss.Style) (rows []string, top float64) {
	if w < 1 || h < 1 {
		return nil, 0
	}
	values = resample(values, w)
	n := len(values)
	top = goal * 1.15
	for _, v := range values {
		if !math.IsNaN(v) {
			top = math.Max(top, v)
		}
	}
	if top <= 0 || n == 0 {
		return emptyRows(w, h), 0
	}
	barW, gap := max(1, w/n), 0
	if barW >= 2 {
		gap = 1
	}
	goalRow := h - 1 - int(goal/top*float64(h))
	dash := muted.Faint(true)
	for r := range h {
		var b strings.Builder
		used := 0
		for _, v := range values {
			fill := 0.0
			if !math.IsNaN(v) {
				fill = math.Min(1, math.Max(0, v/top*float64(h)-float64(h-1-r)))
			}
			ch := eighths[int(math.Round(fill*8))]
			style := miss
			if v >= goal {
				style = hit
			}
			for i := range barW {
				switch {
				case i >= barW-gap:
					b.WriteString(goalCell(r == goalRow, dash))
				case ch == ' ':
					b.WriteString(goalCell(r == goalRow, dash))
				default:
					b.WriteString(style.Render(string(ch)))
				}
			}
			used += barW
		}
		for ; used < w; used++ {
			b.WriteString(goalCell(r == goalRow, dash))
		}
		rows = append(rows, b.String())
	}
	return rows, top
}

func goalCell(onGoal bool, style lipgloss.Style) string {
	if onGoal {
		return style.Render("╌")
	}
	return " "
}

// sparkline renders values in eighth blocks, scaled to their own range.
func sparkline(values []float64, w int, style lipgloss.Style) string {
	values = stretch(resample(values, w), w)
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, v := range values {
		if !math.IsNaN(v) {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	var b strings.Builder
	for _, v := range values {
		if math.IsNaN(v) {
			b.WriteString(muted.Faint(true).Render("·"))
			continue
		}
		i := 8
		if hi > lo {
			i = 1 + int(math.Round((v-lo)/(hi-lo)*7))
		}
		b.WriteString(style.Render(string(eighths[i])))
	}
	return b.String()
}

// meter is a horizontal bar of width w filled to value/scale with a tick at mark/scale.
func meter(value, scale, mark float64, w int, style lipgloss.Style) string {
	if w < 1 {
		return ""
	}
	filled := 0.0
	if scale > 0 && !math.IsNaN(value) {
		filled = math.Min(1, value/scale) * float64(w)
	}
	tick := -1
	if scale > 0 && !math.IsNaN(mark) {
		tick = min(w-1, int(mark/scale*float64(w)))
	}
	partial := []rune(" ▏▎▍▌▋▊▉")
	var b strings.Builder
	for i := range w {
		part := filled - float64(i)
		switch {
		case part >= 1:
			b.WriteString(style.Render("█"))
		case part > 0 && int(part*8) > 0:
			b.WriteString(style.Render(string(partial[int(part*8)])))
		case i == tick:
			b.WriteString(muted.Render("│"))
		default:
			b.WriteString(muted.Faint(true).Render("─"))
		}
	}
	return b.String()
}

// stretch repeats values so a short series spans w cells.
func stretch(values []float64, w int) []float64 {
	if len(values) == 0 || len(values) >= w {
		return values
	}
	out := make([]float64, w)
	for i := range out {
		out[i] = values[i*len(values)/w]
	}
	return out
}

func emptyRows(w, h int) []string {
	rows := make([]string, max(0, h))
	for i := range rows {
		rows[i] = strings.Repeat(" ", max(0, w))
	}
	return rows
}
