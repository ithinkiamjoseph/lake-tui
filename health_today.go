package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// The Health view's Today page: one day from the Fitbit Air, which the
// sync-google-health function writes to core.daily_metrics as source
// google_health every 30 minutes, with the score from core.v_daily_readiness.

const (
	airSource       = "google_health"
	readinessView   = "core.v_daily_readiness"
	airHistoryDays  = 120 // how far back the page loads, and how far back h can step
	airBaselineDays = 30  // "usual" is the average of the 30 days before the day shown
	sleepTargetH    = 7.5 // matches the view's sleep_target_h
	zoneGoal        = 22  // Fitbit's default daily Active Zone Minutes goal (150 a week)
	healthRefresh   = 5 * time.Minute
)

// airMetrics are the keys sync-google-health writes.
var airMetrics = []string{
	"hrv_rmssd_ms", "resting_hr", "sleep_hours", "sleep_deep_min", "sleep_rem_min", "sleep_light_min", "sleep_awake_min",
	"spo2_pct", "respiratory_rate", "skin_temp_delta_c", "steps", "active_zone_minutes", "total_calories_kcal", "hr_avg_bpm",
}

var (
	readyColor  = goodColor
	steadyColor = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFD866"))
	easyColor   = accent
	deepColor   = lipgloss.NewStyle().Foreground(lipgloss.Color("#B48EF7"))
	remColor    = lipgloss.NewStyle().Foreground(lipgloss.Color("#78DCE8"))
	lightColor  = lipgloss.NewStyle().Foreground(lipgloss.Color("#6FA8DC"))
	awakeColor  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFD866"))
)

type airMeta struct {
	Start   string   `json:"start"`
	End     string   `json:"end"`
	FatBurn *float64 `json:"fat_burn_min"`
	Cardio  *float64 `json:"cardio_min"`
	Peak    *float64 `json:"peak_min"`
	MaxBPM  *float64 `json:"max_bpm"`
	MinBPM  *float64 `json:"min_bpm"`
	Lower   *float64 `json:"lower_pct"`
	Upper   *float64 `json:"upper_pct"`
}

type airReading struct {
	Date      string          `json:"metric_date"`
	Metric    string          `json:"metric"`
	Value     float64         `json:"value"`
	Metadata  json.RawMessage `json:"metadata"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// readinessDay is one row of core.v_daily_readiness. Scores are null until
// there are 7 nights of baseline.
type readinessDay struct {
	Date      string   `json:"metric_date"`
	Readiness *float64 `json:"readiness"`
	Label     *string  `json:"label"`
	HRV       *float64 `json:"hrv_score"`
	RHR       *float64 `json:"rhr_score"`
	Sleep     *float64 `json:"sleep_score"`
	Temp      *float64 `json:"temp_score"`
	Baseline  *float64 `json:"baseline_days"`
}

const readinessColumns = "metric_date,readiness,label,hrv_score,rhr_score,sleep_score,temp_score,baseline_days"

type airData struct {
	values       healthData                    // metric -> date -> value
	meta         map[string]map[string]airMeta // metric -> date -> metadata
	readiness    map[string]readinessDay       // date -> score
	readinessErr string                        // the score couldn't load; the rest still shows
	lastNew      time.Time                     // newest updated_at: when the Air last sent something new
}

type healthTodayLoaded struct {
	data airData
	at   time.Time
	err  error
}

type healthTick struct{ gen int }

func (c *client) loadHealthToday(today time.Time) healthTodayLoaded {
	since := today.AddDate(0, 0, -(airHistoryDays - 1)).Format(time.DateOnly)
	filters := url.Values{
		"person_id":   {"is.null"},
		"source":      {"eq." + airSource},
		"metric":      {"in.(" + strings.Join(airMetrics, ",") + ")"},
		"metric_date": {"gte." + since},
	}
	rows, err := listRows[airReading](c, dailyMetricsTable, "metric_date,metric,value,metadata,updated_at", "metric_date.asc,metric.asc,id.asc", filters)
	if err != nil {
		return healthTodayLoaded{err: err}
	}
	data := airData{values: healthData{}, meta: map[string]map[string]airMeta{}, readiness: map[string]readinessDay{}}
	for _, r := range rows {
		if data.values[r.Metric] == nil {
			data.values[r.Metric], data.meta[r.Metric] = map[string]float64{}, map[string]airMeta{}
		}
		data.values[r.Metric][r.Date] = r.Value
		var meta airMeta
		if len(r.Metadata) > 0 && json.Unmarshal(r.Metadata, &meta) == nil {
			data.meta[r.Metric][r.Date] = meta
		}
		if r.UpdatedAt.After(data.lastNew) {
			data.lastNew = r.UpdatedAt
		}
	}
	scores, err := listRowsWithSoftDelete[readinessDay](c, readinessView, readinessColumns, "metric_date.asc",
		url.Values{"person_id": {"is.null"}, "metric_date": {"gte." + since}}, false)
	if err != nil {
		data.readinessErr = err.Error()
	}
	for _, s := range scores {
		data.readiness[s.Date] = s
	}
	return healthTodayLoaded{data: data, at: time.Now()}
}

// latestReadiness is the newest day with a score, for the home screen.
func (c *client) latestReadiness() (readinessDay, bool, error) {
	var rows []readinessDay
	query := url.Values{"select": {readinessColumns}, "person_id": {"is.null"}, "readiness": {"not.is.null"},
		"order": {"metric_date.desc"}, "limit": {"1"}}
	if _, err := c.rest(http.MethodGet, readinessView, query, "", nil, &rows); err != nil || len(rows) == 0 {
		return readinessDay{}, false, err
	}
	return rows[0], true, nil
}

// readinessText is "51 Steady", or "" without a score.
func readinessText(r *readinessDay) string {
	if r == nil || r.Readiness == nil {
		return ""
	}
	text := fmt.Sprintf("%.0f", *r.Readiness)
	if r.Label != nil {
		text += " " + *r.Label
	}
	return text
}

func readinessStyle(label string) lipgloss.Style {
	switch label {
	case "Ready":
		return readyColor
	case "Steady":
		return steadyColor
	}
	return easyColor
}

// readinessWhy says in a sentence what moved the score.
func readinessWhy(r readinessDay) string {
	var down, up []string
	if s := r.HRV; s != nil {
		if *s < 45 {
			down = append(down, "low HRV")
		} else if *s >= 65 {
			up = append(up, "strong HRV")
		}
	}
	if s := r.RHR; s != nil {
		if *s < 45 {
			down = append(down, "a high resting HR")
		} else if *s >= 65 {
			up = append(up, "a low resting HR")
		}
	}
	if s := r.Sleep; s != nil {
		if *s < 80 {
			down = append(down, "short sleep")
		} else if *s >= 95 {
			up = append(up, "a full night's sleep")
		}
	}
	if s := r.Temp; s != nil && *s < 60 {
		down = append(down, "skin temp off your baseline")
	}
	var parts []string
	if len(down) > 0 {
		parts = append(parts, "Held back by "+joinAnd(down)+".")
	}
	if len(up) > 0 {
		parts = append(parts, "Helped by "+joinAnd(up)+".")
	}
	if len(parts) == 0 {
		return "Everything is near your usual."
	}
	return strings.Join(parts, " ")
}

func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// usual is a metric's average over the 30 days before date, NaN with fewer
// than 3 days. HRV uses the geometric mean, like the readiness view.
func (d airData) usual(metric, date string) float64 {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return math.NaN()
	}
	sum, n := 0.0, 0
	for i := 1; i <= airBaselineDays; i++ {
		v, ok := d.values[metric][day.AddDate(0, 0, -i).Format(time.DateOnly)]
		if !ok || (metric == "hrv_rmssd_ms" && v <= 0) {
			continue
		}
		if metric == "hrv_rmssd_ms" {
			v = math.Log(v)
		}
		sum += v
		n++
	}
	if n < 3 {
		return math.NaN()
	}
	if metric == "hrv_rmssd_ms" {
		return math.Exp(sum / float64(n))
	}
	return sum / float64(n)
}

func (d airData) value(metric, date string) float64 {
	if v, ok := d.values[metric][date]; ok {
		return v
	}
	return math.NaN()
}

// series is the n days ending at date, NaN where nothing was logged.
func (d airData) series(metric, date string, n int) []float64 {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil
	}
	return d.values.daily(metric, day, n)
}

func (d airData) readinessSeries(date string, n int) []float64 {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil
	}
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
		if r, ok := d.readiness[day.AddDate(0, 0, i-n+1).Format(time.DateOnly)]; ok && r.Readiness != nil {
			out[i] = *r.Readiness
		}
	}
	return out
}

// hoursMinutes formats hours as "5h 29m".
func hoursMinutes(h float64) string {
	if math.IsNaN(h) {
		return "—"
	}
	total := int(math.Round(h * 60))
	if total < 60 {
		return fmt.Sprintf("%dm", total)
	}
	return fmt.Sprintf("%dh %02dm", total/60, total%60)
}

func sleepClock(stamp string) string {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return ""
	}
	return t.Local().Format("3:04 PM")
}

// bigDigits draws a number three rows tall.
func bigDigits(n int) [3]string {
	glyphs := map[rune][3]string{
		'0': {"█▀█", "█ █", "▀▀▀"}, '1': {"▀█ ", " █ ", "▀▀▀"}, '2': {"▀▀█", "█▀▀", "▀▀▀"},
		'3': {"▀▀█", " ▀█", "▀▀▀"}, '4': {"█ █", "▀▀█", "  ▀"}, '5': {"█▀▀", "▀▀█", "▀▀▀"},
		'6': {"█▀▀", "█▀█", "▀▀▀"}, '7': {"▀▀█", "  █", "  ▀"}, '8': {"█▀█", "█▀█", "▀▀▀"},
		'9': {"█▀█", "▀▀█", "▀▀▀"},
	}
	var rows [3]string
	for i, r := range fmt.Sprint(n) {
		for j := range rows {
			if i > 0 {
				rows[j] += " "
			}
			rows[j] += glyphs[r][j]
		}
	}
	return rows
}

// Model plumbing for the Today page.

func (m *healthModel) day() string { return m.now().AddDate(0, 0, m.dayOffset).Format(time.DateOnly) }

func (m *healthModel) loadAir() tea.Cmd {
	api, today := m.api, m.now()
	return func() tea.Msg { return api.loadHealthToday(today) }
}

// tick reloads the Today page every few minutes, so it follows the 30-minute sync.
func (m *healthModel) tick() tea.Cmd {
	gen := m.tickGen
	return tea.Tick(healthRefresh, func(time.Time) tea.Msg { return healthTick{gen} })
}

func (m *healthModel) todayKey(key string) tea.Cmd {
	switch key {
	case "left", "h":
		if m.dayOffset > -(airHistoryDays - 1) {
			m.dayOffset--
		}
	case "right", "l":
		if m.dayOffset < 0 {
			m.dayOffset++
		}
	case "t":
		m.dayOffset = 0
	case "1", "2", "3", "4":
		m.todayPage, m.rangeIdx = false, int(key[0]-'1')
	}
	return nil
}

func (m *healthModel) todayView(bodyH int) string {
	if m.air.values == nil {
		msg := muted.Render(safeText(m.airStatus))
		return lipgloss.Place(m.width, bodyH, lipgloss.Center, lipgloss.Center, msg)
	}
	if m.width >= 96 {
		lw := m.width / 2
		rw := m.width - lw
		// Score and vitals on top, sized to the score; sleep and activity below
		// fill the rest with their last two weeks.
		th := max(min(bodyH-8, 17), bodyH*2/5)
		top := lipgloss.JoinHorizontal(lipgloss.Top, m.readinessPanel(lw, th), m.vitalsPanel(rw, th))
		bottom := lipgloss.JoinHorizontal(lipgloss.Top, m.sleepPanel(lw, bodyH-th), m.activityPanel(rw, bodyH-th))
		return lipgloss.JoinVertical(lipgloss.Left, top, bottom)
	}
	// Stacked: each panel gets about what it needs and sleep, which can
	// grow a chart, takes the rest. Short screens share out what's there.
	rh := min(14, bodyH*35/100)
	vh := min(7, bodyH/5)
	ah := min(9, bodyH/4)
	sh := bodyH - rh - vh - ah
	return lipgloss.JoinVertical(lipgloss.Left,
		m.readinessPanel(m.width, rh), m.sleepPanel(m.width, sh),
		m.vitalsPanel(m.width, vh), m.activityPanel(m.width, ah))
}

// panel draws a box, or nothing when there's no room for one.
func panel(title, badge string, lines []string, w, h int, style lipgloss.Style) string {
	if h < 2 {
		return strings.TrimRight(strings.Repeat(strings.Repeat(" ", w)+"\n", max(0, h)), "\n")
	}
	return box(title, badge, lines, w, h, style)
}

func (m *healthModel) readinessPanel(w, h int) string {
	date, today := m.day(), m.now()
	iw, ih := w-4, h-2
	badge := dayLabel(date, today)
	r, ok := m.air.readiness[date]
	if !ok || r.Readiness == nil {
		var lines []string
		say := func(text string) {
			for _, l := range wrapText(text, iw) {
				lines = append(lines, muted.Render(l))
			}
		}
		switch {
		case m.air.readinessErr != "":
			say("The score didn't load: " + m.air.readinessErr)
		case ok && r.Baseline != nil && *r.Baseline < 7:
			nights := int(*r.Baseline)
			lines = append(lines, bright.Render("Learning your usual"),
				meter(float64(nights), 7, math.NaN(), max(4, iw-14), steadyColor)+muted.Render(fmt.Sprintf(" %d of 7 nights", nights)))
			say("Your score starts once HRV and resting HR have a week to compare against.")
		case date == today.Format(time.DateOnly):
			lines = append(lines, bright.Render("No score yet today"))
			say("It comes in once last night's sleep syncs from your Air.")
		default:
			say("No score for this day.")
		}
		if prev, ok := m.latestScoreBefore(date); ok {
			lines = append(lines, "", muted.Render(dayLabel(prev.Date, today)+": ")+
				readinessStyle(deref(prev.Label)).Render(readinessText(&prev)))
		}
		return panel("READINESS", badge, lines, w, h, accent)
	}
	score, label := *r.Readiness, deref(r.Label)
	style := readinessStyle(label)
	var lines []string
	if ih >= 9 {
		digits := bigDigits(int(score))
		lines = append(lines,
			style.Bold(true).Render(digits[0]),
			style.Bold(true).Render(digits[1])+"   "+style.Bold(true).Render(strings.ToUpper(label)),
			style.Bold(true).Render(digits[2])+"   "+muted.Render("out of 100"))
	} else {
		lines = append(lines, style.Bold(true).Render(fmt.Sprintf("%.0f", score))+"  "+style.Bold(true).Render(strings.ToUpper(label)))
	}
	lines = append(lines, meter(score, 100, math.NaN(), iw, style))
	for _, l := range wrapText(readinessWhy(r), iw) {
		lines = append(lines, muted.Render(l))
	}
	lines = append(lines, "")

	hrv, rhr := m.air.value("hrv_rmssd_ms", date), m.air.value("resting_hr", date)
	sleep, temp := m.air.value("sleep_hours", date), m.air.value("skin_temp_delta_c", date)
	withUsual := func(text string, usual float64, unit string) string {
		if math.IsNaN(usual) {
			return text
		}
		return text + fmt.Sprintf(" · usual %.0f%s", usual, unit)
	}
	parts := []struct {
		name   string
		score  *float64
		detail string
	}{
		{"HRV", r.HRV, withUsual(fmt.Sprintf("%.0f ms", hrv), m.air.usual("hrv_rmssd_ms", date), "")},
		{"Resting HR", r.RHR, withUsual(fmt.Sprintf("%.0f bpm", rhr), m.air.usual("resting_hr", date), "")},
		{"Sleep", r.Sleep, hoursMinutes(sleep) + " of " + hoursMinutes(sleepTargetH)},
		{"Skin temp", r.Temp, fmt.Sprintf("%+.1f°F from baseline", temp*1.8)},
	}
	barW := max(4, min(18, iw-11-5-24))
	for _, p := range parts {
		if p.score == nil {
			lines = append(lines, fmt.Sprintf("%-10s ", p.name)+muted.Render("— not enough data yet"))
			continue
		}
		lines = append(lines, fmt.Sprintf("%-10s ", p.name)+meter(*p.score, 100, math.NaN(), barW, style)+
			bright.Render(fmt.Sprintf(" %3.0f ", *p.score))+muted.Render(" "+p.detail))
	}
	trend := m.air.readinessSeries(date, 14)
	if avg, _, _, n := stats(trend); n > 1 {
		lines = append(lines, "", muted.Render("14 days ")+recent(trend, len(trend), style)+muted.Render(fmt.Sprintf("  avg %.0f", avg)))
	}
	return panel("READINESS", badge, lines, w, h, accent)
}

func (m *healthModel) latestScoreBefore(date string) (readinessDay, bool) {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return readinessDay{}, false
	}
	for i := 1; i < airHistoryDays; i++ {
		if r, ok := m.air.readiness[day.AddDate(0, 0, -i).Format(time.DateOnly)]; ok && r.Readiness != nil {
			return r, true
		}
	}
	return readinessDay{}, false
}

func (m *healthModel) sleepPanel(w, h int) string {
	date := m.day()
	iw := w - 4
	hours := m.air.value("sleep_hours", date)
	if math.IsNaN(hours) {
		return panel("SLEEP", "last night", []string{muted.Render("No sleep from the Air for this night.")}, w, h, deepColor)
	}
	head := bright.Render(hoursMinutes(hours)+" asleep") + muted.Render(" of "+hoursMinutes(sleepTargetH))
	if meta, ok := m.air.meta["sleep_hours"][date]; ok && sleepClock(meta.Start) != "" && sleepClock(meta.End) != "" {
		head += muted.Render("  ·  " + sleepClock(meta.Start) + " → " + sleepClock(meta.End))
	}
	lines := []string{head}
	stages := []struct {
		name, metric string
		style        lipgloss.Style
	}{
		{"deep", "sleep_deep_min", deepColor}, {"REM", "sleep_rem_min", remColor},
		{"light", "sleep_light_min", lightColor}, {"awake", "sleep_awake_min", awakeColor},
	}
	total := 0.0
	for _, s := range stages {
		total += nz(m.air.value(s.metric, date))
	}
	if total > 0 {
		var bar strings.Builder
		var legend []string
		used := 0
		for i, s := range stages {
			mins := nz(m.air.value(s.metric, date))
			cells := int(math.Round(mins / total * float64(iw)))
			if i == len(stages)-1 {
				cells = iw - used
			}
			cells = max(0, min(cells, iw-used))
			used += cells
			bar.WriteString(s.style.Render(strings.Repeat("█", cells)))
			legend = append(legend, s.style.Render("■ "+s.name+" "+hoursMinutes(mins/60)))
		}
		lines = append(append(lines, bar.String()), flow(legend, "  ", iw)...)
	}
	nights := m.air.series("sleep_hours", date, 14)
	if avg, _, _, n := stats(nights); n > 1 {
		lines = append(lines, history(fmt.Sprintf("14 nights · avg %s · ╌ %s target", hoursMinutes(avg), hoursMinutes(sleepTargetH)),
			nights, h-2-len(lines), iw, sleepTargetH, date, m.now(), deepColor, func(v float64) string { return fmt.Sprintf("%.0fh", v) })...)
	}
	badge := "last night"
	if date != m.now().Format(time.DateOnly) {
		badge = "woke " + dayLabel(date, m.now())
	}
	return panel("SLEEP", badge, lines, w, h, deepColor)
}

// history is the 14 days ending at date under a panel's lines: a bar chart
// against goal when there are avail rows for one, else a one-line sparkline.
func history(title string, values []float64, avail, iw int, goal float64, date string, today time.Time, style lipgloss.Style, label func(float64) string) []string {
	day, err := time.Parse(time.DateOnly, date)
	switch {
	case err != nil || avail < 2:
		return nil
	case avail >= 7 && iw-gutter-1 >= 14:
		// Whole cells per day, so the axis ends under the last bar.
		cw := (iw - gutter - 1) / len(values) * len(values)
		rows, top := barChart(values, cw, avail-3, goal, style, accent)
		chart := framed(rows, label(top), "", "0", cw+gutter+1, len(values), day)
		if date != today.Format(time.DateOnly) {
			// framed ends its axis at "today"; this one ends on the day shown.
			start, end := day.AddDate(0, 0, 1-len(values)).Format("Jan 2"), day.Format("Jan 2")
			chart[len(chart)-1] = muted.Render(strings.Repeat(" ", gutter) + "╰" + start +
				strings.Repeat(" ", max(1, cw-len(start)-len(end))) + end)
		}
		return append([]string{"", muted.Render(title)}, chart...)
	}
	spark := recent(values, len(values), style) + "  "
	if short, _, cut := strings.Cut(title, " · ╌"); cut && lipgloss.Width(spark+title) > iw {
		title = short
	}
	return []string{"", clip(spark+muted.Render(title), iw)}
}

// recent is a sparkline of the last w values that leaves out the days before
// there was any data, padded on the left so the last day stays at the end.
func recent(values []float64, w int, style lipgloss.Style) string {
	if len(values) > w {
		values = values[len(values)-w:]
	}
	skip := 0
	for skip < len(values) && math.IsNaN(values[skip]) {
		skip++
	}
	if skip == len(values) {
		return strings.Repeat(" ", len(values))
	}
	return strings.Repeat(" ", skip) + sparkline(values[skip:], len(values)-skip, style)
}

// flow packs items into lines no wider than w.
func flow(items []string, sep string, w int) []string {
	var lines []string
	line := ""
	for _, it := range items {
		switch {
		case line == "":
			line = it
		case lipgloss.Width(line+sep+it) <= w:
			line += sep + it
		default:
			lines = append(lines, line)
			line = it
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func (m *healthModel) vitalsPanel(w, h int) string {
	date := m.day()
	iw := w - 4
	type vital struct {
		name, metric string
		show         func(float64) string
		lowerIsGood  bool
		compare      bool
		style        lipgloss.Style
	}
	vitals := []vital{
		{"HRV", "hrv_rmssd_ms", func(v float64) string { return fmt.Sprintf("%.0f ms", v) }, false, true, hrvColor},
		{"Resting HR", "resting_hr", func(v float64) string { return fmt.Sprintf("%.0f bpm", v) }, true, true, proteinCol},
		{"SpO2", "spo2_pct", func(v float64) string { return fmt.Sprintf("%.0f%%", v) }, false, false, remColor},
		{"Breathing", "respiratory_rate", func(v float64) string { return fmt.Sprintf("%.1f/min", v) }, false, true, lightColor},
		{"Skin temp", "skin_temp_delta_c", func(v float64) string { return fmt.Sprintf("%+.1f°F", v*1.8) }, false, false, carbsCol},
	}
	var lines, notes []string
	noteW := 0
	for _, v := range vitals {
		value := m.air.value(v.metric, date)
		if math.IsNaN(value) {
			lines, notes = append(lines, fmt.Sprintf("%-11s", v.name)+muted.Render("—")), append(notes, "")
			continue
		}
		left := fmt.Sprintf("%-11s", v.name) + bright.Render(fmt.Sprintf("%-9s", v.show(value)))
		note := ""
		switch {
		case v.compare:
			if usual := m.air.usual(v.metric, date); !math.IsNaN(usual) {
				diff := value - usual
				arrow, style := "▲", goodColor
				if diff < 0 {
					arrow = "▼"
				}
				if (diff > 0) == v.lowerIsGood && math.Abs(diff) >= 0.05*usual {
					style = accent
				} else if math.Abs(diff) < 0.05*usual {
					style = muted
				}
				note = style.Render(arrow) + muted.Render(fmt.Sprintf(" usual %.*f", decimals(usual), usual))
			}
		case v.metric == "spo2_pct":
			if meta := m.air.meta[v.metric][date]; meta.Lower != nil && meta.Upper != nil {
				note = muted.Render(fmt.Sprintf("range %.0f–%.0f%%", *meta.Lower, *meta.Upper))
			}
		case v.metric == "skin_temp_delta_c":
			style := muted
			if math.Abs(value) >= 0.5 {
				style = accent
			}
			note = style.Render("vs baseline")
		}
		lines, notes = append(lines, left+" "), append(notes, note)
		noteW = max(noteW, lipgloss.Width(note))
	}
	// Line the sparklines up, each ending at this night.
	sparkW := min(14, iw-20-1-noteW-2)
	for i, v := range vitals {
		if notes[i] == "" && strings.HasSuffix(lines[i], "—") {
			continue
		}
		lines[i] += notes[i]
		if sparkW >= 7 {
			lines[i] += strings.Repeat(" ", noteW-lipgloss.Width(notes[i])+2) + recent(m.air.series(v.metric, date, 14), sparkW, v.style)
		}
	}
	nights := m.air.series("hrv_rmssd_ms", date, 14)
	if usual := m.air.usual("hrv_rmssd_ms", date); !math.IsNaN(usual) && h-2-len(lines) >= 7 {
		lines = append(lines, history(fmt.Sprintf("14 nights of HRV · ╌ your usual %.0f ms", usual),
			nights, h-2-len(lines), iw, usual, date, m.now(), hrvColor, func(v float64) string { return fmt.Sprintf("%.0fms", v) })...)
	}
	return panel("VITALS", "overnight · ▲▼ vs your 30-day usual", lines, w, h, hrvColor)
}

func decimals(v float64) int {
	if v < 20 {
		return 1
	}
	return 0
}

func (m *healthModel) activityPanel(w, h int) string {
	date, now := m.day(), m.now()
	iw := w - 4
	barW := max(4, min(24, iw-34))
	steps, zone := m.air.value("steps", date), m.air.value("active_zone_minutes", date)
	kcal, hr := m.air.value("total_calories_kcal", date), m.air.value("hr_avg_bpm", date)
	if math.IsNaN(steps) && math.IsNaN(zone) && math.IsNaN(kcal) && math.IsNaN(hr) {
		return panel("ACTIVITY", dayLabel(date, now), []string{muted.Render("Nothing from the Air for this day yet.")}, w, h, goodColor)
	}
	var lines []string
	if !math.IsNaN(steps) {
		style := accent
		if steps >= stepGoal {
			style = goodColor
		}
		lines = append(lines, fmt.Sprintf("%-11s", "Steps")+bright.Render(fmt.Sprintf("%-8s", commas(steps)))+
			meter(steps, stepGoal, math.NaN(), barW, style)+muted.Render(fmt.Sprintf(" %.0f%% of 10k", steps/stepGoal*100)))
	}
	if !math.IsNaN(zone) {
		style := accent
		if zone >= zoneGoal {
			style = goodColor
		}
		line := fmt.Sprintf("%-11s", "Zone min") + bright.Render(fmt.Sprintf("%-8.0f", zone)) +
			meter(zone, zoneGoal, math.NaN(), barW, style) + muted.Render(fmt.Sprintf(" of %d", zoneGoal))
		lines = append(lines, line)
		if meta := m.air.meta["active_zone_minutes"][date]; meta.FatBurn != nil {
			lines = append(lines, strings.Repeat(" ", 11)+muted.Render(fmt.Sprintf("fat burn %.0f · cardio %.0f · peak %.0f",
				nz(ptr(meta.FatBurn)), nz(ptr(meta.Cardio)), nz(ptr(meta.Peak)))))
		}
	}
	if !math.IsNaN(kcal) {
		lines = append(lines, fmt.Sprintf("%-11s", "Calories")+bright.Render(commas(kcal))+muted.Render(" kcal burned"))
	}
	if !math.IsNaN(hr) {
		line := fmt.Sprintf("%-11s", "Heart rate") + bright.Render(fmt.Sprintf("%.0f bpm", hr)) + muted.Render(" avg")
		if meta := m.air.meta["hr_avg_bpm"][date]; meta.MinBPM != nil && meta.MaxBPM != nil {
			line += muted.Render(fmt.Sprintf(" · %.0f–%.0f", *meta.MinBPM, *meta.MaxBPM))
		}
		lines = append(lines, line)
	}
	if date == now.Format(time.DateOnly) && !m.air.lastNew.IsZero() {
		lines = append(append(lines, ""), m.freshness(now, iw)...)
	}
	steps14 := m.air.series("steps", date, 14)
	if avg, _, _, n := stats(steps14); n > 1 {
		lines = append(lines, history("14 days of steps · avg "+commas(avg)+" · ╌ 10k", steps14, h-2-len(lines), iw, stepGoal, date, now, goodColor, kilo)...)
	}
	badge := dayLabel(date, now)
	if date == now.Format(time.DateOnly) {
		badge = "today so far"
	}
	return panel("ACTIVITY", badge, lines, w, h, goodColor)
}

// freshness says when the Air last sent something new. Hours of quiet in
// the daytime usually mean the Google sign-in ran out.
func (m *healthModel) freshness(now time.Time, w int) []string {
	last := m.air.lastNew.Local()
	text, style := "Air data last changed "+last.Format("3:04 PM")+" · syncs every 30 min", muted
	if now.Sub(last) > 3*time.Hour && now.Hour() >= 10 && now.Hour() < 22 {
		text, style = fmt.Sprintf("No new Air data since %s. If it stays quiet, the Google sign-in may need renewing.",
			last.Format("Mon 3:04 PM")), accent
	}
	lines := wrapText(text, w)
	for i, l := range lines {
		lines[i] = style.Render(l)
	}
	return lines
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func ptr(v *float64) float64 {
	if v == nil {
		return math.NaN()
	}
	return *v
}
