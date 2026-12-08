package main

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const stepGoal = 10000

var (
	healthRanges = []struct {
		label string
		days  int
	}{{"7D", 7}, {"30D", 30}, {"90D", 90}, {"1Y", 365}}

	weightColor = lipgloss.NewStyle().Foreground(lipgloss.Color("#6FA8DC"))
	hrvColor    = lipgloss.NewStyle().Foreground(lipgloss.Color("#B48EF7"))
	goodColor   = lipgloss.NewStyle().Foreground(lipgloss.Color("#7BD88F"))
	proteinCol  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF6188"))
	carbsCol    = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFD866"))
	fatCol      = lipgloss.NewStyle().Foreground(lipgloss.Color("#78DCE8"))
	bright      = lipgloss.NewStyle().Foreground(lipgloss.Color("#F2F2F2")).Bold(true)
	borderCol   = lipgloss.NewStyle().Foreground(lipgloss.Color("#525252"))
)

type healthModel struct {
	width, height int
	api           *client
	now           func() time.Time
	data          healthData
	loadedAt      time.Time
	rangeIdx      int
	pounds        bool
	busy          bool
	status        string

	// The Today page: the Air's day and its readiness score. newHealth opens on it.
	todayPage bool
	air       airData
	airAt     time.Time
	airBusy   bool
	airStatus string
	dayOffset int // 0 is today, -1 yesterday
	tickGen   int
}

func newHealth(c *client) *healthModel {
	return &healthModel{
		api: c, now: time.Now, rangeIdx: 1, busy: true, status: "Loading health metrics…",
		pounds:    !strings.EqualFold(os.Getenv("LAKE_WEIGHT_UNIT"), "kg"),
		todayPage: true, airBusy: true, airStatus: "Loading today from your Air…",
	}
}

func (m *healthModel) Init() tea.Cmd {
	m.tickGen++
	return tea.Batch(m.load(), m.tick())
}

// load reloads both pages; the home screen calls it when the view reopens.
func (m *healthModel) load() tea.Cmd { return tea.Batch(m.loadTrends(), m.loadAir()) }

func (m *healthModel) loadTrends() tea.Cmd {
	api, today := m.api, m.now()
	return func() tea.Msg { return api.loadHealth(today) }
}

func (m *healthModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case healthLoaded:
		m.busy = false
		if msg.err != nil {
			m.status = "Error · " + msg.err.Error()
			return m, nil
		}
		m.data, m.loadedAt, m.status = msg.data, msg.at, ""
	case healthTodayLoaded:
		m.airBusy = false
		if msg.err != nil {
			m.airStatus = "Error · " + msg.err.Error()
			return m, nil
		}
		m.air, m.airAt, m.airStatus = msg.data, msg.at, ""
	case healthTick:
		if msg.gen != m.tickGen {
			return m, nil
		}
		if m.airBusy {
			return m, m.tick()
		}
		m.airBusy = true
		return m, tea.Batch(m.loadAir(), m.tick())
	case tea.KeyMsg:
		key := msg.String()
		switch key {
		case "q", "ctrl+c", "ctrl+q", "esc":
			return m, tea.Quit
		case "tab", "shift+tab":
			m.todayPage = !m.todayPage
			return m, nil
		case "r":
			var cmds []tea.Cmd
			if !m.busy {
				m.busy, m.status = true, "Refreshing…"
				cmds = append(cmds, m.loadTrends())
			}
			if !m.airBusy {
				m.airBusy = true
				cmds = append(cmds, m.loadAir())
			}
			return m, tea.Batch(cmds...)
		}
		if m.todayPage {
			return m, m.todayKey(key)
		}
		switch key {
		case "1", "2", "3", "4":
			m.rangeIdx = int(key[0] - '1')
		case "right", "l":
			m.rangeIdx = (m.rangeIdx + 1) % len(healthRanges)
		case "left", "h":
			m.rangeIdx = (m.rangeIdx + len(healthRanges) - 1) % len(healthRanges)
		case "u":
			m.pounds = !m.pounds
		}
	}
	return m, nil
}

func (m *healthModel) days() int { return healthRanges[m.rangeIdx].days }

func (m *healthModel) View() string {
	if m.width < 50 || m.height < 16 {
		return "Lake · enlarge terminal"
	}
	header, footer := m.header(), m.footer()
	bodyH := m.height - 2
	if m.todayPage {
		return header + "\n" + m.todayView(bodyH) + "\n" + footer
	}
	if m.data == nil {
		msg := muted.Render(m.status)
		return header + "\n" + lipgloss.Place(m.width, bodyH, lipgloss.Center, lipgloss.Center, msg) + "\n" + footer
	}
	var body string
	if m.width >= 96 {
		lw := m.width / 2
		rw := m.width - lw
		th := bodyH / 2
		bh := bodyH - th
		left := lipgloss.JoinVertical(lipgloss.Left, m.weightPanel(lw, th), m.hrvPanel(lw, bh))
		right := lipgloss.JoinVertical(lipgloss.Left, m.stepsPanel(rw, th), m.nutritionPanel(rw, bh))
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, right)
	} else {
		h := bodyH / 4
		body = lipgloss.JoinVertical(lipgloss.Left,
			m.weightPanel(m.width, h), m.stepsPanel(m.width, h),
			m.hrvPanel(m.width, h), m.nutritionPanel(m.width, bodyH-3*h))
	}
	return header + "\n" + body + "\n" + footer
}

func (m *healthModel) header() string {
	badge := lipgloss.NewStyle().Background(lipgloss.Color("#FE5000")).Foreground(lipgloss.Color("#000000")).
		Bold(true).Padding(0, 1).Render("LAKE ♥ HEALTH")
	var tabs []string
	if m.todayPage {
		tabs = append(tabs, accent.Bold(true).Render("[Today]"), muted.Render(" Trends "))
	} else {
		tabs = append(tabs, muted.Render(" Today "), muted.Render("│"))
		for i, r := range healthRanges {
			if i == m.rangeIdx {
				tabs = append(tabs, accent.Bold(true).Render("["+r.label+"]"))
			} else {
				tabs = append(tabs, muted.Render(" "+r.label+" "))
			}
		}
	}
	left := badge + "  " + strings.Join(tabs, "")
	right := m.status
	if right == "" && !m.loadedAt.IsZero() {
		right = "synced " + m.loadedAt.Format("Jan 2 15:04")
	}
	if m.todayPage {
		right = m.airStatus
		if m.airBusy && m.air.values != nil {
			right = "Refreshing…"
		} else if right == "" && !m.airAt.IsZero() {
			right = "updated " + m.airAt.Format("3:04 PM") + " · refreshes every 5 min"
		}
	}
	right = muted.Render(safeText(right))
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	return ansi.Truncate(left+strings.Repeat(" ", gap)+right, m.width, "")
}

func (m *healthModel) footer() string {
	unit := "lb"
	if !m.pounds {
		unit = "kg"
	}
	if m.todayPage {
		return muted.Render(clip("Tab trends · ←→ day · t today · 1-4 range · r refresh · "+exitHint("q"), m.width))
	}
	return muted.Render(clip("Tab today · 1-4 / ←→ range · u units ("+unit+") · r refresh · "+exitHint("q"), m.width))
}

// box draws a rounded panel of outer size w×h with a title in the top border.
func box(title, badge string, lines []string, w, h int, titleStyle lipgloss.Style) string {
	iw := max(1, w-4)
	t := " " + titleStyle.Bold(true).Render(title) + " "
	if badge != "" {
		t += muted.Render(badge) + " "
	}
	top := borderCol.Render("╭─") + t + borderCol.Render(strings.Repeat("─", max(0, w-3-lipgloss.Width(t)))+"╮")
	out := []string{ansi.Truncate(top, w, "")}
	for i := range max(0, h-2) {
		line := ""
		if i < len(lines) {
			line = ansi.Truncate(lines[i], iw, "…")
		}
		pad := strings.Repeat(" ", max(0, iw-lipgloss.Width(line)))
		out = append(out, borderCol.Render("│")+" "+line+pad+" "+borderCol.Render("│"))
	}
	out = append(out, borderCol.Render("╰"+strings.Repeat("─", max(0, w-2))+"╯"))
	return strings.Join(out, "\n")
}

const gutter = 7

// framed adds a y-axis gutter labelled at the top, middle and bottom, and a date axis below.
func framed(rows []string, hiLabel, midLabel, loLabel string, iw, days int, today time.Time) []string {
	var out []string
	for i, r := range rows {
		label := ""
		switch i {
		case 0:
			label = hiLabel
		case len(rows) / 2:
			label = midLabel
		case len(rows) - 1:
			label = loLabel
		}
		tick := "│"
		if label != "" {
			tick = "┤"
		}
		out = append(out, muted.Render(fmt.Sprintf("%*s ", gutter-1, label))+borderCol.Render(tick)+r)
	}
	start := today.AddDate(0, 0, 1-days).Format("Jan 2")
	end := "today"
	cw := iw - gutter - 1
	axis := start + strings.Repeat(" ", max(1, cw-len(start)-len(end))) + end
	return append(out, muted.Render(strings.Repeat(" ", gutter)+"╰"+axis))
}

func (m *healthModel) weightPanel(w, h int) string {
	today, days := m.now(), m.days()
	iw, ih := w-4, h-2
	raw := m.data.daily("weight_kg", today, days)
	conv, unit := 1.0, "kg"
	if m.pounds {
		conv, unit = 2.20462, "lb"
	}
	for i := range raw {
		raw[i] *= conv
	}
	trend := rollingMean(raw, 7)
	avg, first, last, n := stats(raw)
	var lines []string
	if n == 0 {
		return box("WEIGHT", "", []string{muted.Render("No weight logged in this range")}, w, h, weightColor)
	}
	lines = append(lines, bright.Render(fmt.Sprintf("%.1f %s", last, unit))+"  "+delta(last-first, unit, true)+
		muted.Render(fmt.Sprintf("  avg %.1f · 7d trend %.1f", avg, lastValid(trend))))
	cw, chH := iw-gutter-1, ih-2
	rows, lo, hi := lineChart(raw, trend, cw, chH, weightColor, accent)
	lines = append(lines, framed(rows, fmt.Sprintf("%.1f", hi), fmt.Sprintf("%.1f", (lo+hi)/2), fmt.Sprintf("%.1f", lo), iw, days, today)...)
	return box("WEIGHT", fmt.Sprintf("%d weigh-ins · ━ 7d avg", n), lines, w, h, weightColor)
}

func (m *healthModel) hrvPanel(w, h int) string {
	today, days := m.now(), m.days()
	iw, ih := w-4, h-2
	raw := m.data.daily("hrv_ms", today, days)
	trend := rollingMean(raw, 7)
	avg, _, last, n := stats(raw)
	if n == 0 {
		return box("HRV", "", []string{muted.Render("No HRV logged in this range")}, w, h, hrvColor)
	}
	head := bright.Render(fmt.Sprintf("%.0f ms", last)) + muted.Render(fmt.Sprintf("  7d %.0f · avg %.0f", lastValid(trend), avg))
	if trendNow := lastValid(trend); !math.IsNaN(trendNow) {
		if trendNow >= avg {
			head += "  " + goodColor.Render("▲ above baseline")
		} else {
			head += "  " + accent.Render("▼ below baseline")
		}
	}
	rhr, _, _, rn := stats(m.data.daily("resting_hr", today, min(days, 7)))
	if rn > 0 {
		head += muted.Render(fmt.Sprintf("  · RHR %.0f bpm", rhr))
	}
	cw, chH := iw-gutter-1, ih-2
	rows, lo, hi := lineChart(raw, trend, cw, chH, hrvColor, accent)
	lines := []string{head}
	lines = append(lines, framed(rows, fmt.Sprintf("%.0f", hi), fmt.Sprintf("%.0f", (lo+hi)/2), fmt.Sprintf("%.0f", lo), iw, days, today)...)
	return box("HRV", "heart rate variability · ━ 7d avg", lines, w, h, hrvColor)
}

func (m *healthModel) stepsPanel(w, h int) string {
	today, days := m.now(), m.days()
	iw, ih := w-4, h-2
	raw := m.data.daily("steps", today, days)
	avg, _, _, n := stats(raw)
	if n == 0 {
		return box("STEPS", "", []string{muted.Render("No steps logged in this range")}, w, h, goodColor)
	}
	hits := 0
	for _, v := range raw {
		if v >= stepGoal {
			hits++
		}
	}
	latest, date, _ := m.data.latest("steps", today)
	head := bright.Render(commas(latest)+" "+dayLabel(date, today)) + muted.Render("  avg "+commas(avg)+"/day  ") +
		goodColor.Render(fmt.Sprintf("%d/%d", hits, days)) + muted.Render(" days ≥ 10k")
	cw, chH := iw-gutter-1, ih-2
	rows, top := barChart(raw, cw, chH, stepGoal, goodColor, accent)
	lines := []string{head}
	lines = append(lines, framed(rows, kilo(top), "", "0", iw, days, today)...)
	badge := "╌ 10k goal"
	if days > cw {
		badge += " · bars are averages"
	}
	return box("STEPS", badge, lines, w, h, goodColor)
}

func (m *healthModel) nutritionPanel(w, h int) string {
	today, days := m.now(), m.days()
	iw := w - 4
	day := m.data.latestNutritionDay(today)
	if day == "" {
		return box("NUTRITION", "", []string{muted.Render("No food logged in the last year")}, w, h, proteinCol)
	}
	get := func(metric string) float64 {
		if v, ok := m.data[metric][day]; ok {
			return v
		}
		return math.NaN()
	}
	avgOf := func(metric string) float64 {
		a, _, _, _ := stats(m.data.daily(metric, today, days))
		return a
	}
	p, c, f := nz(get("protein_g")), nz(get("carbs_g")), nz(get("fat_g"))
	kcal := estimatedKcal(p, c, f)
	lines := []string{bright.Render(fmt.Sprintf("≈ %s kcal", commas(kcal))) + muted.Render("  "+dayLabel(day, today)+" · from macros")}

	// Macro split as one stacked bar of calories.
	if kcal > 0 {
		sw := iw
		pw := int(math.Round(p * 4 / kcal * float64(sw)))
		fw := int(math.Round(f * 9 / kcal * float64(sw)))
		cwid := max(0, sw-pw-fw)
		lines = append(lines,
			proteinCol.Render(strings.Repeat("█", pw))+carbsCol.Render(strings.Repeat("█", cwid))+fatCol.Render(strings.Repeat("█", fw)),
			proteinCol.Render(fmt.Sprintf("■ protein %.0f%%", p*4/kcal*100))+"  "+
				carbsCol.Render(fmt.Sprintf("■ carbs %.0f%%", c*4/kcal*100))+"  "+
				fatCol.Render(fmt.Sprintf("■ fat %.0f%%", f*9/kcal*100)), "")
	}

	rows := []struct {
		name, metric, unit string
		style              lipgloss.Style
	}{
		{"Protein", "protein_g", "g", proteinCol},
		{"Carbs", "carbs_g", "g", carbsCol},
		{"Fat", "fat_g", "g", fatCol},
		{"Fiber", "fiber_g", "g", goodColor},
		{"Sugar", "sugar_g", "g", accent},
		{"Sodium", "sodium_mg", "mg", muted},
		{"Water", "water_ml", "ml", weightColor},
	}
	valueW := 20
	barW := max(4, iw-8-valueW)
	for _, r := range rows {
		v, a := get(r.metric), avgOf(r.metric)
		scale := math.Max(nz(v), 2*nz(a))
		value := "—"
		if !math.IsNaN(v) {
			value = commas(v) + r.unit
		}
		avgText := ""
		if !math.IsNaN(a) {
			avgText = "avg " + commas(a)
		}
		lines = append(lines, fmt.Sprintf("%-7s ", r.name)+meter(v, scale, a, barW, r.style)+
			bright.Render(fmt.Sprintf(" %8s", value))+muted.Render(fmt.Sprintf(" %-10s", avgText)))
	}

	// Calories across the range, for logged days only.
	pd, cd, fd := m.data.daily("protein_g", today, days), m.data.daily("carbs_g", today, days), m.data.daily("fat_g", today, days)
	series := make([]float64, days)
	logged := 0
	for i := range series {
		if math.IsNaN(pd[i]) && math.IsNaN(cd[i]) && math.IsNaN(fd[i]) {
			series[i] = math.NaN()
			continue
		}
		series[i] = estimatedKcal(nz(pd[i]), nz(cd[i]), nz(fd[i]))
		logged++
	}
	kcalAvg, _, _, _ := stats(series)
	lines = append(lines, "", muted.Render(fmt.Sprintf("kcal · %d of %d days logged · avg %s", logged, days, commas(kcalAvg))))
	// Fill whatever height is left with a calorie bar chart; fall back to a sparkline.
	if spare := h - 2 - len(lines); spare >= 3 && logged > 0 {
		bars, _ := barChart(series, iw, spare, kcalAvg, carbsCol, accent)
		lines = append(lines, bars...)
	} else {
		lines = append(lines, sparkline(series, iw, accent))
	}
	return box("NUTRITION", "│ = range avg", lines, w, h, proteinCol)
}

// dayLabel names a YYYY-MM-DD date relative to today.
func dayLabel(date string, today time.Time) string {
	switch date {
	case today.Format(time.DateOnly):
		return "today"
	case today.AddDate(0, 0, -1).Format(time.DateOnly):
		return "yesterday"
	}
	when, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return when.Format("Mon Jan 2")
}

func delta(d float64, unit string, lowerIsGood bool) string {
	if math.IsNaN(d) {
		return ""
	}
	arrow, style := "▲", accent
	if d < 0 {
		arrow = "▼"
	}
	if (d < 0) == lowerIsGood || math.Abs(d) < 0.05 {
		style = goodColor
	}
	return style.Render(fmt.Sprintf("%s %.1f %s", arrow, math.Abs(d), unit))
}

func lastValid(values []float64) float64 {
	for i := len(values) - 1; i >= 0; i-- {
		if !math.IsNaN(values[i]) {
			return values[i]
		}
	}
	return math.NaN()
}

func nz(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return v
}

func commas(v float64) string {
	if math.IsNaN(v) {
		return "—"
	}
	s := fmt.Sprintf("%d", int64(math.Round(v)))
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

func kilo(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.0fk", v/1000)
	}
	return fmt.Sprintf("%.0f", v)
}
