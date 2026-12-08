package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Today brings a day together: its events and tasks on top, and everything
// captured that day below, with a box to capture more.

type todayCapture struct {
	ID            string    `json:"id"`
	RawText       string    `json:"raw_text"`
	Source        string    `json:"source"`
	Status        string    `json:"status"`
	ProposedTable string    `json:"proposed_table"`
	CreatedAt     time.Time `json:"created_at"`
}

const captureColumns = "id,raw_text,source,status,proposed_table,created_at"

// todayDaily is the day's daily note, if it exists.
type todayDaily struct {
	ID        string    `json:"id"`
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
}

type todayLoaded struct {
	day       time.Time
	daily     *todayDaily
	health    map[string]float64
	readiness *readinessDay
	calendar  calendarLoaded
	tasks     []task
	projects  []project
	captures  []todayCapture
	err       error
}

type todayCaptured struct {
	result string
	err    error
}

type todayTaskSaved struct {
	id, status string
	err        error
}

// captureSources names where a capture came from.
var captureSources = map[string]string{"pebble_ring": "ring", "mobile_share": "phone", "api": "lake", "email_bouncer": "email"}

func (c *client) dayCaptures(day time.Time) ([]todayCapture, error) {
	query := url.Values{"select": {captureColumns}, "order": {"created_at.asc,id.asc"}, "limit": {"500"}}
	query.Add("created_at", "gte."+day.Format(time.RFC3339))
	query.Add("created_at", "lt."+day.AddDate(0, 0, 1).Format(time.RFC3339))
	var captures []todayCapture
	_, err := c.rest(http.MethodGet, "concierge.inbox_items", query, "", nil, &captures)
	return captures, err
}

func loadToday(api *client, day time.Time) todayLoaded {
	loaded := todayLoaded{day: day, calendar: loadCalendar(api)}
	var errs []string
	if loaded.calendar.err != nil {
		errs = append(errs, loaded.calendar.err.Error())
	}
	var err error
	if loaded.tasks, err = listRows[task](api, "tasks", "id,title,project_id,do_date,due_date,status,priority,areas,updated_at,metadata", "due_date.asc.nullslast,id.asc", nil); err != nil {
		errs = append(errs, "tasks: "+err.Error())
	}
	if loaded.projects, err = listRows[project](api, "projects", "id,name,status", "name.asc,id.asc", nil); err != nil {
		errs = append(errs, "projects: "+err.Error())
	}
	if loaded.captures, err = api.dayCaptures(day); err != nil {
		errs = append(errs, "captures: "+err.Error())
	}
	date := day.Format(time.DateOnly)
	var daily []todayDaily
	query := url.Values{"metadata->>daily_date": {"eq." + date}, "deleted_at": {"is.null"}, "select": {"id,content,updated_at"}, "order": {"updated_at.desc"}, "limit": {"1"}}
	if _, err := api.rest(http.MethodGet, "notes", query, "", nil, &daily); err != nil {
		errs = append(errs, "daily note: "+err.Error())
	} else if len(daily) > 0 {
		loaded.daily = &daily[0]
	}
	metrics := url.Values{"person_id": {"is.null"}, "metric": {"in.(" + strings.Join(healthMetrics, ",") + ")"}, "metric_date": {"eq." + date}}
	if rows, err := listRows[dailyMetric](api, dailyMetricsTable, "metric_date,metric,value,source", "metric.asc,id.asc", metrics); err != nil {
		errs = append(errs, "health: "+err.Error())
	} else {
		best, sources := healthData{}, map[string]string{}
		for _, r := range rows {
			r.Date = date // the query is for this one day
			best.put(sources, r)
		}
		loaded.health = map[string]float64{}
		for metric, values := range best {
			loaded.health[metric] = values[date]
		}
	}
	scores, err := listRowsWithSoftDelete[readinessDay](api, readinessView, readinessColumns, "metric_date.asc",
		url.Values{"person_id": {"is.null"}, "metric_date": {"eq." + date}}, false)
	if err != nil {
		errs = append(errs, "readiness: "+err.Error())
	} else if len(scores) > 0 && scores[0].Readiness != nil {
		loaded.readiness = &scores[0]
	}
	if len(errs) > 0 {
		loaded.err = fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return loaded
}

// todayRow is a selectable line: the daily note, a task or a capture.
type todayRow struct {
	daily   bool
	task    *task
	capture *todayCapture
}

type todayDailyNote struct {
	note note
	err  error
}

type todayDailyClosed struct {
	note          note
	content, path string
	err           error
}

// healthLine summarizes a day's metrics like the Health view, or "" when none were logged.
func healthLine(metrics map[string]float64, pounds bool) string {
	var parts []string
	if kg, ok := metrics["weight_kg"]; ok {
		if pounds {
			parts = append(parts, fmt.Sprintf("%.1f lb", kg*2.20462))
		} else {
			parts = append(parts, fmt.Sprintf("%.1f kg", kg))
		}
	}
	if v, ok := metrics["steps"]; ok {
		parts = append(parts, commas(v)+" steps")
	}
	if v, ok := metrics["hrv_ms"]; ok {
		parts = append(parts, fmt.Sprintf("HRV %.0f ms", v))
	}
	if v, ok := metrics["resting_hr"]; ok {
		parts = append(parts, fmt.Sprintf("resting %.0f bpm", v))
	}
	p, hasP := metrics["protein_g"]
	c, hasC := metrics["carbs_g"]
	f, hasF := metrics["fat_g"]
	if hasP || hasC || hasF {
		parts = append(parts, fmt.Sprintf("≈ %s kcal · P %.0fg C %.0fg F %.0fg", commas(estimatedKcal(p, c, f)), p, c, f))
	}
	return strings.Join(parts, " · ")
}

type todayModel struct {
	frame
	api       *client
	day       time.Time
	calendar  calendarModel // reuses the calendar's event helpers
	tasks     []task
	projects  []project
	captures  []todayCapture
	daily     *todayDaily
	health    map[string]float64
	readiness *readinessDay
	weather   *weatherLoaded
	pounds    bool
	checked   map[string]bool // tasks completed here stay listed until the day changes
	cursor    int
	input     textarea.Model
	capturing bool
	sending   bool
	loaded    bool
}

func newToday(c *client) *todayModel {
	input := textarea.New()
	input.Placeholder = "Capture anything. Concierge files it."
	input.ShowLineNumbers = false
	input.Prompt = "│ "
	input.SetHeight(3)
	input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	input.Cursor.Style = accent
	day := dateOf(time.Now())
	return &todayModel{frame: frame{busy: true, status: "Loading today…"}, api: c, day: day, input: input, checked: map[string]bool{},
		pounds: !strings.EqualFold(os.Getenv("LAKE_WEIGHT_UNIT"), "kg")}
}

func (m *todayModel) load() tea.Cmd {
	api, day := m.api, m.day
	return tea.Batch(func() tea.Msg { return loadToday(api, day) }, loadWeather(api, day))
}

func (m *todayModel) Init() tea.Cmd { return m.load() }

func (m *todayModel) isToday() bool { return m.day.Equal(dateOf(time.Now())) }

// dayTasks are the tasks for the day: on today, everything due or scheduled up
// to now (as in Tasks' Today); on other days, what's due or scheduled that day.
func (m *todayModel) dayTasks() []task {
	date := m.day.Format(time.DateOnly)
	view := &tasksModel{tasks: m.tasks}
	var out []task
	for _, t := range m.tasks {
		switch {
		case m.checked[t.ID]:
		case m.isToday() && view.inView(t, todayView, date):
		case !m.isToday() && t.Status != "done" && (t.DoDate == date || t.DueDate == date):
		default:
			continue
		}
		out = append(out, t)
	}
	slices.SortStableFunc(out, func(a, b task) int {
		ka, kb := a.DueDate+"~", b.DueDate+"~" // undated after dated
		if ka != kb {
			return strings.Compare(ka, kb)
		}
		return strings.Compare(a.DoDate, b.DoDate)
	})
	return out
}

func (m *todayModel) rows() []todayRow {
	rows := []todayRow{{daily: true}}
	tasks := m.dayTasks()
	for i := range tasks {
		rows = append(rows, todayRow{task: &tasks[i]})
	}
	for i := len(m.captures) - 1; i >= 0; i-- { // newest capture first
		rows = append(rows, todayRow{capture: &m.captures[i]})
	}
	return rows
}

func (m *todayModel) setDay(day time.Time) tea.Cmd {
	m.day, m.cursor, m.checked = dateOf(day), 0, map[string]bool{}
	m.captures, m.daily, m.health, m.readiness, m.weather = nil, nil, nil, nil, nil
	m.busy = true
	return m.load()
}

func (m *todayModel) send() tea.Cmd {
	text := strings.TrimSpace(m.input.Value())
	if text == "" || m.sending {
		return nil
	}
	m.sending, m.status = true, "Capturing…"
	api := m.api
	return func() tea.Msg {
		result, err := api.capture(text)
		return todayCaptured{result, err}
	}
}

func (m *todayModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case agendaChanged:
		for i := range m.tasks {
			msg.apply("tasks", m.tasks[i].ID, &m.tasks[i].Metadata)
		}
		if status := msg.status(m); status != "" {
			m.status = status
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(10, m.width-6))
		return m, nil
	case todayLoaded:
		if !msg.day.Equal(m.day) {
			return m, nil // a slower load for a day we've left
		}
		m.busy, m.loaded = false, true
		m.calendar.events, m.calendar.attendees, m.calendar.people = msg.calendar.events, msg.calendar.attendees, msg.calendar.people
		m.tasks, m.projects, m.captures = msg.tasks, msg.projects, msg.captures
		m.daily, m.health, m.readiness = msg.daily, msg.health, msg.readiness
		m.cursor = moveCursor(m.cursor, 0, len(m.rows()))
		if msg.err != nil {
			m.status = resultStatus(msg.err, "")
		} else if strings.HasPrefix(m.status, "Loading") || m.status == "Refreshing…" {
			m.status = ""
		}
		return m, nil
	case weatherLoaded:
		if msg.day.Equal(m.day) {
			m.weather = &msg
		}
		return m, nil
	case todayCaptured:
		m.sending = false
		if msg.err != nil {
			m.status = resultStatus(msg.err, "")
			return m, nil
		}
		m.status = "Lake → " + msg.result
		m.input.Reset()
		m.capturing = false
		m.input.Blur()
		// Captures land today; show them there.
		if !m.isToday() {
			return m, m.setDay(time.Now())
		}
		return m, m.load()
	case openDailyNote:
		// Inside the Lake app the home screen opens Notes instead; on its own,
		// Today edits the daily note in $EDITOR.
		m.busy, m.status = true, "Opening daily note…"
		api := m.api
		return m, func() tea.Msg {
			n, err := api.dailyNote(msg.date)
			return todayDailyNote{n, err}
		}
	case todayDailyNote:
		if msg.err != nil {
			m.busy, m.status = false, resultStatus(msg.err, "")
			return m, nil
		}
		cmd, err := editMarkdown(msg.note.Content, func(content, path string, err error) tea.Msg {
			return todayDailyClosed{msg.note, content, path, err}
		})
		if err != nil {
			m.busy, m.status = false, resultStatus(err, "")
			return m, nil
		}
		m.status = ""
		return m, cmd
	case todayDailyClosed:
		m.busy = false
		if msg.err != nil {
			m.status = "Draft kept at " + msg.path + " · " + resultStatus(msg.err, "")
			return m, nil
		}
		if msg.content == msg.note.Content {
			_ = os.Remove(msg.path)
			return m, m.load()
		}
		m.busy, m.status = true, "Saving daily note…"
		api, n := m.api, msg.note
		return m, func() tea.Msg {
			err := api.change("notes", n.ID, map[string]any{"content": msg.content, "updated_at": time.Now().UTC()})
			if err == nil {
				_ = os.Remove(msg.path)
				return loadToday(api, m.day)
			}
			return todayCaptured{err: fmt.Errorf("daily note not saved, draft kept at %s: %w", msg.path, err)}
		}
	case todayTaskSaved:
		if msg.err != nil {
			m.status = resultStatus(msg.err, "")
			if i := slices.IndexFunc(m.tasks, func(t task) bool { return t.ID == msg.id }); i >= 0 {
				m.tasks[i].Status = map[string]string{"done": "todo", "todo": "done"}[msg.status]
			}
			return m, nil
		}
		m.status = map[string]string{"done": "Task completed", "todo": "Task reopened"}[msg.status]
		return m, nil
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	if m.capturing {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *todayModel) key(msg tea.KeyMsg) tea.Cmd {
	name := msg.String()
	if name == "ctrl+c" {
		return tea.Quit
	}
	if m.capturing {
		switch name {
		case "esc":
			m.capturing = false
			m.input.Blur()
			return nil
		case "enter":
			return m.send()
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return cmd
	}
	rows := m.rows()
	switch name {
	case "q", "esc":
		return tea.Quit
	case "c", "i":
		m.capturing = true
		return m.input.Focus()
	case "n":
		return m.openDaily()
	case "enter":
		if m.cursor < len(rows) && rows[m.cursor].daily {
			return m.openDaily()
		}
	case "j", "down":
		m.cursor = moveCursor(m.cursor, 1, len(rows))
	case "k", "up":
		m.cursor = moveCursor(m.cursor, -1, len(rows))
	case "h", "left", "[":
		return m.setDay(m.day.AddDate(0, 0, -1))
	case "l", "right", "]":
		return m.setDay(m.day.AddDate(0, 0, 1))
	case "t":
		if !m.isToday() {
			return m.setDay(time.Now())
		}
	case "r":
		m.busy, m.status = true, "Refreshing…"
		return m.load()
	case agendaKey:
		if m.cursor < len(rows) && rows[m.cursor].task != nil {
			t := rows[m.cursor].task
			m.status = "Saving…"
			return toggleAgenda(m.api, m, "tasks", t.ID, t.Metadata)
		}
	case " ", "x":
		if m.cursor >= len(rows) || rows[m.cursor].task == nil {
			return nil
		}
		id := rows[m.cursor].task.ID
		i := slices.IndexFunc(m.tasks, func(t task) bool { return t.ID == id })
		status := "done"
		if m.tasks[i].Status == "done" {
			status = "todo"
		}
		m.tasks[i].Status = status
		m.checked[id] = true
		api := m.api
		return func() tea.Msg {
			return todayTaskSaved{id, status, api.change("tasks", id, map[string]any{"status": status})}
		}
	}
	return nil
}

func (m *todayModel) openDaily() tea.Cmd {
	date := m.day.Format(time.DateOnly)
	return func() tea.Msg { return openDailyNote{date} }
}

func (m *todayModel) dailyLine() string {
	label := accent.Render("≡ Daily note")
	if m.daily == nil {
		return label + muted.Render("  not started · Enter to write")
	}
	words := len(strings.Fields(m.daily.Content))
	detail := fmt.Sprintf("  %d words", words)
	if words == 1 {
		detail = "  1 word"
	}
	if !m.daily.UpdatedAt.IsZero() {
		detail += " · edited " + clock(m.daily.UpdatedAt)
		if !dateOf(m.daily.UpdatedAt).Equal(m.day) {
			detail = fmt.Sprintf("  %d words · edited %s", words, m.daily.UpdatedAt.In(time.Local).Format("Jan 2"))
		}
	}
	return label + muted.Render(detail)
}

func (m *todayModel) taskLine(t task, width int, names map[string]string) string {
	today := dateOf(time.Now()).Format(time.DateOnly)
	box := "[ ] "
	if t.Status == "done" {
		box = muted.Render("[x] ")
	}
	var details []string
	if t.DueDate != "" {
		style, label := muted, "due "+t.DueDate[5:]
		if t.DueDate < today {
			style, label = accent, "overdue "+t.DueDate[5:]
		} else if t.DueDate == today {
			label = "due today"
		}
		details = append(details, style.Render(label))
	}
	if name := names[t.ProjectID]; name != "" {
		details = append(details, muted.Render("["+clip(safeText(name), max(1, width/4))+"]"))
	}
	suffix := ""
	if len(details) > 0 {
		suffix = "  " + strings.Join(details, "  ")
	}
	title := safeText(t.Title)
	if t.Status == "done" {
		title = muted.Render(title)
	}
	title = t.titlePrefix() + title
	return box + clip(title, max(1, width-4-lipWidth(suffix))) + suffix
}

func (m *todayModel) captureLine(c todayCapture, width int) string {
	kind := captureCategory("", c.ProposedTable)
	if kind == "Uncategorized" {
		kind = "—"
	}
	first, _, _ := strings.Cut(strings.TrimSpace(c.RawText), "\n")
	label := muted.Render(fmt.Sprintf("%-8s", clock(c.CreatedAt))) + area.Render(fmt.Sprintf("%-9s", kind))
	flag := ""
	if c.Status == "needs_review" {
		flag = "  " + accent.Render("needs review")
	}
	return label + clip(safeText(first), max(1, width-lipWidth(label)-lipWidth(flag))) + flag
}

func (m *todayModel) captureDetail(c todayCapture, width int) []string {
	indent := strings.Repeat(" ", 19)
	var lines []string
	text := safeText(strings.TrimSpace(c.RawText))
	// The list line already shows short single-line captures in full.
	if strings.Contains(strings.TrimSpace(c.RawText), "\n") || lipWidth(text) > width-19-14 {
		for _, line := range strings.Split(ansi.Wrap(text, max(10, width-19), ""), "\n") {
			lines = append(lines, indent+line)
		}
	}
	where := "not filed"
	if c.ProposedTable != "" {
		where = "→ " + c.ProposedTable
	}
	status := strings.ReplaceAll(c.Status, "_", " ")
	source := captureSources[c.Source]
	if source == "" {
		source = c.Source
	}
	return append(lines, indent+muted.Render(where+" · "+status+" · from "+source))
}

func (m *todayModel) View() string {
	if m.width < 36 || m.height < 11 {
		return "Lake · enlarge terminal"
	}
	width := m.width - 4
	title := accent.Bold(true).Render(m.day.Format("Monday, January 2"))
	if m.isToday() {
		title = accent.Bold(true).Render("Today") + muted.Render("  "+m.day.Format("Monday, January 2"))
	}
	lines := []string{title}
	if weather := weatherLine(m.weather); weather != "" {
		lines = append(lines, clip(weather, width))
	}
	health := healthLine(m.health, m.pounds)
	if score := readinessText(m.readiness); score != "" {
		health = strings.TrimSuffix("readiness "+score+" · "+health, " · ")
	}
	if health != "" {
		lines = append(lines, area.Render("♥ ")+muted.Render(clip(health, width-2)))
	}
	cursorLine := 0

	section := func(name string, count int) {
		lines = append(lines, "", muted.Render(fmt.Sprintf("%s · %d", name, count)))
	}

	lines = append(lines, "")
	dailyAt := len(lines) // filled in with the rows below
	events := m.calendar.dayEvents(m.day)
	section("EVENTS", len(events))
	if len(events) == 0 {
		lines = append(lines, "  "+muted.Render("Nothing scheduled"))
	}
	col := 0
	for _, e := range events {
		col = max(col, lipWidth(e.when(m.day))+2)
	}
	for _, e := range events {
		line := muted.Render(fmt.Sprintf("%-*s", col, e.when(m.day))) + safeText(e.Title)
		var details []string
		if e.Location != "" {
			details = append(details, e.Location)
		}
		if names, _ := m.calendar.attendeesOf(e.ID); len(names) > 0 {
			details = append(details, "with "+strings.Join(names, ", "))
		}
		if len(details) > 0 {
			line += muted.Render("  " + safeText(strings.Join(details, " · ")))
		}
		lines = append(lines, "  "+clip(line, width-2))
	}

	names := map[string]string{}
	for _, p := range m.projects {
		names[p.ID] = p.Name
	}
	rows := m.rows()
	tasks := m.dayTasks()
	section("TASKS", len(tasks))
	if len(tasks) == 0 {
		lines = append(lines, "  "+muted.Render("Nothing due"))
	}
	for i, r := range rows {
		if r.daily {
			// The daily note link sits right under the date, above events.
			lines = slices.Insert(lines, dailyAt, row(m.dailyLine(), i, m.cursor, width))
			if i == m.cursor {
				cursorLine = dailyAt
			}
			continue
		}
		if r.capture != nil && (i == 0 || rows[i-1].capture == nil) {
			section("CAPTURED", len(m.captures))
		}
		if i == m.cursor {
			cursorLine = len(lines)
		}
		if r.task != nil {
			lines = append(lines, row(m.taskLine(*r.task, width-2, names), i, m.cursor, width))
			continue
		}
		lines = append(lines, row(m.captureLine(*r.capture, width-2), i, m.cursor, width))
		if i == m.cursor {
			lines = append(lines, m.captureDetail(*r.capture, width)...)
		}
	}
	if len(m.captures) == 0 {
		section("CAPTURED", 0)
		lines = append(lines, "  "+muted.Render("Nothing captured yet · c to capture"))
	}

	// The capture box sits at the bottom of the pane.
	var box []string
	if m.capturing {
		box = append([]string{""}, strings.Split(m.input.View(), "\n")...)
	}
	room := max(1, m.height-4-len(box))
	start := startRow(cursorLine+2, room) // keep a capture's detail in view
	if start > 0 && cursorLine < start {
		start = cursorLine
	}
	start = min(start, max(0, len(lines)-room))
	body := lines[start:min(len(lines), start+room)]
	for len(body) < room {
		body = append(body, "")
	}
	border := lipgloss.Color("#525252")
	if m.capturing {
		border = lipgloss.Color("#FE5000")
	}
	pane := lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(border).Padding(0, 1).Width(m.width - 2).
		Render(strings.Join(append(body, box...), "\n"))

	footer := "c capture · n daily note · j/k move · ␣ check task · * agenda · h/l day · t today · r refresh · " + exitHint("q")
	if m.capturing {
		footer = "Enter send to Concierge · Alt+Enter new line · Esc close"
	}
	return pane + "\n" + muted.Render(clip(safeText(m.status), m.width)) + "\n" + muted.Render(clip(footer, m.width))
}
