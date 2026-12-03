package main

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const eventColumns = "id,title,description,location,start_time,end_time,all_day,visibility,source,metadata"

type event struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Location    string    `json:"location"`
	Start       time.Time `json:"start_time"`
	End         time.Time `json:"end_time"`
	AllDay      bool      `json:"all_day"`
	Visibility  string    `json:"visibility"`
	Source      string    `json:"source"`
	Metadata    metadata  `json:"metadata"`
}

// attendee is a core.links row: calendar_events --attendee--> people.
type attendee struct {
	ID     string `json:"id"`
	FromID string `json:"from_id"`
	ToID   string `json:"to_id"`
}

var eventVisibilities = []string{"parents", "private", "family"}

func dateOf(t time.Time) time.Time {
	t = t.In(time.Local)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// span is the first and last local date an event covers. All-day events run
// midnight to midnight with an exclusive end, as Google and Muse store them.
func (e event) span() (first, last time.Time) {
	if e.AllDay {
		// Noon of the first day is safe from time zone and DST offsets.
		first = dateOf(e.Start.Add(12 * time.Hour))
		days := max(1, int(math.Round(e.End.Sub(e.Start).Hours()/24)))
		return first, first.AddDate(0, 0, days-1)
	}
	first, last = dateOf(e.Start), dateOf(e.End.Add(-time.Nanosecond))
	if last.Before(first) {
		last = first
	}
	return first, last
}

func (e event) on(day time.Time) bool {
	first, last := e.span()
	return !day.Before(first) && !day.After(last)
}

// clock formats a time as 9am or 9:30pm.
func clock(t time.Time) string {
	t = t.In(time.Local)
	if t.Minute() == 0 {
		return t.Format("3pm")
	}
	return t.Format("3:04pm")
}

// when describes an event's time on a given day.
func (e event) when(day time.Time) string {
	first, last := e.span()
	if e.AllDay {
		if first.Equal(last) {
			return "all day"
		}
		return fmt.Sprintf("all day · %d of %d", int(day.Sub(first).Hours()/24+0.5)+1, int(last.Sub(first).Hours()/24+0.5)+1)
	}
	start, end := clock(e.Start), clock(e.End)
	if !dateOf(e.Start).Equal(day) {
		start = "…"
	}
	if !dateOf(e.End.Add(-time.Nanosecond)).Equal(day) {
		end = "…"
	}
	if start == end {
		return start
	}
	return start + "–" + end
}

// parseClock reads 9, 9am, 9:30pm, 14:00, noon or midnight.
func parseClock(input string) (hour, minute int, err error) {
	s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(input), " ", ""))
	switch s {
	case "noon":
		return 12, 0, nil
	case "midnight":
		return 0, 0, nil
	}
	bad := fmt.Errorf("%q isn't a time; try 9am, 2:30pm or 14:00", input)
	meridiem := ""
	for _, suffix := range []string{"am", "pm", "a", "p"} {
		if rest, ok := strings.CutSuffix(s, suffix); ok {
			s, meridiem = rest, suffix[:1]
			break
		}
	}
	h, m, hasMinutes := strings.Cut(s, ":")
	hour, err = strconv.Atoi(h)
	if err != nil {
		return 0, 0, bad
	}
	if hasMinutes {
		if minute, err = strconv.Atoi(m); err != nil || len(m) != 2 || minute > 59 {
			return 0, 0, bad
		}
	}
	switch {
	case meridiem != "" && (hour < 1 || hour > 12):
		return 0, 0, bad
	case meridiem == "p" && hour != 12:
		hour += 12
	case meridiem == "a" && hour == 12:
		hour = 0
	case hour > 23:
		return 0, 0, bad
	}
	return hour, minute, nil
}

// eventTimes turns the form's date, start and end into stored times.
// An empty start means all day; end may be a time, +duration or, all day, a date.
func eventTimes(dateText, startText, endText string, now time.Time) (start, end time.Time, allDay bool, err error) {
	date, err := parseDay(dateText, now)
	if err != nil || date == "" {
		return start, end, false, errors.New("enter a date: today, fri, 12-25 or YYYY-MM-DD")
	}
	day, _ := time.ParseInLocation(time.DateOnly, date, time.Local)
	startText, endText = strings.TrimSpace(startText), strings.TrimSpace(endText)
	if startText == "" {
		last := day
		if endText != "" {
			through, err := parseDay(endText, now)
			if err != nil {
				return start, end, true, errors.New("for an all-day event, end is the last date, such as fri or 12-28")
			}
			last, _ = time.ParseInLocation(time.DateOnly, through, time.Local)
		}
		if last.Before(day) {
			return start, end, true, errors.New("the end date is before the start date")
		}
		return day, last.AddDate(0, 0, 1), true, nil
	}
	h, m, err := parseClock(startText)
	if err != nil {
		return start, end, false, err
	}
	start = time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, time.Local)
	switch {
	case endText == "":
		end = start.Add(time.Hour)
	case strings.HasPrefix(endText, "+"):
		d, err := time.ParseDuration(strings.TrimPrefix(endText, "+"))
		if err != nil || d <= 0 {
			return start, end, false, errors.New("write a length like +30m, +90m or +1h30m")
		}
		end = start.Add(d)
	default:
		h, m, err := parseClock(endText)
		if err != nil {
			return start, end, false, err
		}
		end = time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, time.Local)
	}
	if !end.After(start) {
		return start, end, false, errors.New("the end is before the start")
	}
	return start, end, false, nil
}

// matchPeople resolves comma-separated names against full names, first names and aliases.
func matchPeople(text string, people []person) ([]string, error) {
	var ids, problems []string
	for _, name := range splitList(text, nil) {
		var exact, first []string
		for _, p := range people {
			names := append([]string{p.Name}, p.aliases()...)
			if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
				exact = append(exact, p.ID)
			} else if f, _, _ := strings.Cut(p.Name, " "); strings.EqualFold(f, name) {
				first = append(first, p.ID)
			}
		}
		match := exact
		if len(match) == 0 {
			match = first
		}
		switch len(match) {
		case 1:
			if !slices.Contains(ids, match[0]) {
				ids = append(ids, match[0])
			}
		case 0:
			problems = append(problems, fmt.Sprintf("no one named %q", name))
		default:
			problems = append(problems, fmt.Sprintf("%q matches %d people", name, len(match)))
		}
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "; "))
	}
	return ids, nil
}

type calendarLoaded struct {
	events    []event
	attendees []attendee
	people    []person
	err       error
}

type eventChanged struct {
	err           error
	action, id    string
	draft         string
	selectOnDay   time.Time
	selectByTitle string
}

type eventNotesClosed struct {
	event         event
	content, path string
	err           error
}

type calendarModel struct {
	frame
	api       *client
	events    []event
	attendees []attendee
	people    []person
	day       time.Time
	cursor    int
	modal     *form
	editing   *event
	weather   *weatherLoaded
	pending   *showRecord // an event to select once the calendar loads
}

func newCalendar(c *client) *calendarModel {
	return &calendarModel{frame: frame{busy: true, status: "Loading calendar…"}, api: c, day: dateOf(time.Now())}
}

func (m *calendarModel) load() tea.Cmd {
	api := m.api
	return func() tea.Msg { return loadCalendar(api) }
}

func loadCalendar(api *client) calendarLoaded {
	events, err := listRows[event](api, "calendar_events", eventColumns, "start_time.asc,id.asc", nil)
	if err != nil {
		return calendarLoaded{err: err}
	}
	links := url.Values{"from_table": {"eq.calendar_events"}, "relation": {"eq.attendee"}, "to_table": {"eq.people"}}
	attendees, err := listRowsWithSoftDelete[attendee](api, "links", "id,from_id,to_id", "created_at.asc,id.asc", links, false)
	if err != nil {
		return calendarLoaded{events: events, err: fmt.Errorf("attendees unavailable: %w", err)}
	}
	people, err := listRows[person](api, "people", "id,name,metadata", "name.asc,id.asc", nil)
	return calendarLoaded{events, attendees, people, err}
}

func (m *calendarModel) Init() tea.Cmd { return tea.Batch(m.load(), loadWeather(m.api, m.day)) }

// followWeather fetches the selected day's weather after the day changes.
func (m *calendarModel) followWeather(before time.Time, cmd tea.Cmd) tea.Cmd {
	if m.day.Equal(before) {
		return cmd
	}
	m.weather = nil
	return tea.Batch(cmd, loadWeather(m.api, m.day))
}

func (m *calendarModel) dayEvents(day time.Time) []event {
	var events []event
	for _, e := range m.events {
		if e.on(day) {
			events = append(events, e)
		}
	}
	slices.SortStableFunc(events, func(a, b event) int {
		if a.AllDay != b.AllDay {
			if a.AllDay {
				return -1
			}
			return 1
		}
		return a.Start.Compare(b.Start)
	})
	return events
}

func (m *calendarModel) selected() (event, bool) {
	events := m.dayEvents(m.day)
	if m.cursor < len(events) {
		return events[m.cursor], true
	}
	return event{}, false
}

func (m *calendarModel) attendeesOf(id string) (names []string, links []attendee) {
	for _, a := range m.attendees {
		if a.FromID != id {
			continue
		}
		links = append(links, a)
		if i := slices.IndexFunc(m.people, func(p person) bool { return p.ID == a.ToID }); i >= 0 {
			names = append(names, m.people[i].Name)
		}
	}
	return names, links
}

// show selects an event on its first day, as a link opens it.
func (m *calendarModel) show(r showRecord) tea.Cmd {
	i := slices.IndexFunc(m.events, func(e event) bool { return e.ID == r.id })
	if i < 0 {
		return r.missing()
	}
	before := m.day
	first, _ := m.events[i].span()
	m.moveDay(first)
	m.cursor = max(0, slices.IndexFunc(m.dayEvents(m.day), func(e event) bool { return e.ID == r.id }))
	return m.followWeather(before, nil)
}

func (m *calendarModel) moveDay(day time.Time) {
	m.day, m.cursor = dateOf(day), 0
}

func (m *calendarModel) openForm(e *event) tea.Cmd {
	m.editing = e
	m.modal = newForm("event", "New event", eventVisibilities, "Title", "Date", "Start", "End", "Location", "With")
	values := []string{"", m.day.Format(time.DateOnly), "", "", "", ""}
	if e != nil {
		m.modal.title = "Edit " + safeText(e.Title)
		first, last := e.span()
		values = []string{e.Title, first.Format(time.DateOnly), "", "", e.Location, ""}
		if e.AllDay {
			if !last.Equal(first) {
				values[3] = last.Format(time.DateOnly)
			}
		} else {
			values[2], values[3] = clock(e.Start), clock(e.End)
			if !dateOf(e.Start).Equal(dateOf(e.End)) {
				values[3] = "+" + strings.TrimSuffix(strings.TrimSuffix(e.End.Sub(e.Start).String(), "0s"), "0m")
			}
		}
		names, _ := m.attendeesOf(e.ID)
		values[5] = strings.Join(names, ", ")
		m.modal.choice = max(0, slices.Index(eventVisibilities, e.Visibility))
	}
	for i, v := range values {
		m.modal.fields[i].SetValue(v)
		m.modal.fields[i].CursorEnd()
	}
	m.modal.choiceLabel = "Visible to"
	m.modal.hint = "Start empty = all day · End: 3pm, +90m, or last date · With: names, commas · Enter save"
	return textBlink()
}

func (m *calendarModel) submit() tea.Cmd {
	f := m.modal
	value := func(i int) string { return strings.TrimSpace(f.fields[i].Value()) }
	if f.kind == "delete-event" {
		e := *m.editing
		m.modal, m.busy, m.status = nil, true, "Deleting…"
		api := m.api
		return func() tea.Msg {
			return eventChanged{err: api.change("calendar_events", e.ID, map[string]any{"deleted_at": time.Now().UTC()}), action: "Deleted " + e.Title}
		}
	}
	title := value(0)
	if title == "" {
		f.message = "Enter a title."
		return nil
	}
	start, end, allDay, err := eventTimes(value(1), value(2), value(3), time.Now())
	if err != nil {
		f.message = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
		return nil
	}
	people, err := matchPeople(value(5), m.people)
	if err != nil {
		f.message = "With: " + err.Error() + "."
		return nil
	}
	visibility := eventVisibilities[f.choice]
	body := map[string]any{
		"title": title, "start_time": start, "end_time": end, "all_day": allDay,
		"location": optional(value(4)), "visibility": visibility,
	}
	var current event
	var links []attendee
	if m.editing != nil {
		current = *m.editing
		_, links = m.attendeesOf(current.ID)
	}
	m.modal, m.busy, m.status = nil, true, "Saving…"
	api := m.api
	return func() tea.Msg {
		id := current.ID
		if id == "" {
			var rows []struct{ ID string }
			if _, err := api.rest(http.MethodPost, "calendar_events", url.Values{"select": {"id"}}, "return=representation", body, &rows); err != nil {
				return eventChanged{err: err}
			}
			if len(rows) != 1 {
				return eventChanged{err: errors.New("Supabase did not return the new event")}
			}
			id = rows[0].ID
		} else if err := api.change("calendar_events", id, body); err != nil {
			return eventChanged{err: err}
		}
		for _, l := range links {
			if !slices.Contains(people, l.ToID) {
				if err := api.unlink(l.ID); err != nil {
					return eventChanged{err: err, id: id}
				}
			}
		}
		for _, p := range people {
			if slices.ContainsFunc(links, func(l attendee) bool { return l.ToID == p }) {
				continue
			}
			link := map[string]any{"from_table": "calendar_events", "from_id": id, "relation": "attendee", "to_table": "people", "to_id": p, "visibility": visibility}
			if _, err := api.rest(http.MethodPost, "links", url.Values{}, "return=minimal", link, nil); err != nil {
				return eventChanged{err: err, id: id}
			}
		}
		action := "Saved " + title
		if current.ID == "" {
			action = "Added " + title
		}
		return eventChanged{action: action, id: id, selectOnDay: dateOf(start)}
	}
}

func (m *calendarModel) editNotes(e event) tea.Cmd {
	cmd, err := editMarkdown(e.Description, func(content, path string, err error) tea.Msg {
		return eventNotesClosed{e, content, path, err}
	})
	if err != nil {
		m.status = resultStatus(err, "")
		return nil
	}
	m.busy = true
	return cmd
}

type calendarReloaded struct {
	calendarLoaded
	changed eventChanged
}

func (m *calendarModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case agendaChanged:
		for i := range m.events {
			msg.apply("calendar_events", m.events[i].ID, &m.events[i].Metadata)
		}
		if status := msg.status(m); status != "" {
			m.status = status
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case calendarLoaded:
		m.busy = false
		if msg.events == nil && msg.err != nil {
			m.status = resultStatus(msg.err, "")
			return m, nil
		}
		m.events, m.attendees, m.people = msg.events, msg.attendees, msg.people
		m.cursor = moveCursor(m.cursor, 0, len(m.dayEvents(m.day)))
		m.status = resultStatus(msg.err, "")
		if pending := m.pending; pending != nil {
			m.pending = nil
			return m, m.show(*pending)
		}
		return m, nil
	case showRecord:
		if m.events == nil {
			m.pending = &msg
			return m, nil
		}
		return m, m.show(msg)
	case eventChanged:
		m.busy = false
		m.status = resultStatus(msg.err, msg.action)
		if msg.err != nil && msg.draft != "" {
			m.status = "Draft kept at " + msg.draft + " · " + m.status
		} else if msg.draft != "" {
			_ = os.Remove(msg.draft)
		}
		m.busy = true
		api := m.api
		return m, func() tea.Msg { return calendarReloaded{loadCalendar(api), msg} }
	case weatherLoaded:
		if msg.day.Equal(m.day) {
			m.weather = &msg
		}
		return m, nil
	case calendarReloaded:
		before := m.day
		m.Update(msg.calendarLoaded)
		if msg.changed.err != nil {
			m.status = resultStatus(msg.changed.err, "")
		} else {
			m.status = msg.changed.action
		}
		// Follow the saved event to its day and select it.
		if !msg.changed.selectOnDay.IsZero() {
			m.day = msg.changed.selectOnDay
		}
		for i, e := range m.dayEvents(m.day) {
			if e.ID == msg.changed.id {
				m.cursor = i
			}
		}
		m.cursor = moveCursor(m.cursor, 0, len(m.dayEvents(m.day)))
		return m, m.followWeather(before, nil)
	case eventNotesClosed:
		m.busy = false
		if msg.err != nil {
			m.status = "Draft kept at " + msg.path + " · " + resultStatus(msg.err, "")
			return m, nil
		}
		if msg.content == msg.event.Description {
			_ = os.Remove(msg.path)
			return m, nil
		}
		m.busy, m.status = true, "Saving…"
		api, e := m.api, msg.event
		return m, func() tea.Msg {
			err := api.change("calendar_events", e.ID, map[string]any{"description": optional(strings.TrimRight(msg.content, "\n"))})
			return eventChanged{err: err, action: "Notes saved", id: e.ID, draft: msg.path}
		}
	case tea.KeyMsg:
		before := m.day
		cmd := m.key(msg)
		return m, m.followWeather(before, cmd)
	}
	if m.modal != nil {
		return m, m.modal.update(msg)
	}
	return m, nil
}

func (m *calendarModel) key(key tea.KeyMsg) tea.Cmd {
	name := key.String()
	if name == "ctrl+c" {
		return tea.Quit
	}
	if m.modal != nil {
		switch name {
		case "esc":
			m.modal = nil
			return nil
		case "enter":
			if m.modal.kind == "goto" {
				date, err := parseDay(m.modal.fields[0].Value(), time.Now())
				if err != nil || date == "" {
					m.modal.message = "Try today, fri, +7, 3-14 or YYYY-MM-DD."
					return nil
				}
				day, _ := time.ParseInLocation(time.DateOnly, date, time.Local)
				m.moveDay(day)
				m.modal = nil
				return nil
			}
			return m.submit()
		}
		return m.modal.update(key)
	}
	events := m.dayEvents(m.day)
	switch name {
	case "q":
		return tea.Quit
	case "tab":
		m.right = !m.right
		return nil
	case "t":
		m.moveDay(time.Now())
		return nil
	case "[", "]":
		step := 1
		if name == "[" {
			step = -1
		}
		// Keep the day of month, clamped to the target month's length.
		target := time.Date(m.day.Year(), m.day.Month()+time.Month(step), 1, 0, 0, 0, 0, time.Local)
		last := target.AddDate(0, 1, -1).Day()
		m.moveDay(time.Date(target.Year(), target.Month(), min(m.day.Day(), last), 0, 0, 0, 0, time.Local))
		return nil
	case "g":
		m.modal = newForm("goto", "Go to date", nil, "Date")
		m.modal.hint = "today · fri · +7 · 3-14 · YYYY-MM-DD · Enter go"
		return textBlink()
	}
	if m.right {
		switch name {
		case "j", "down":
			m.cursor = moveCursor(m.cursor, 1, len(events))
			return nil
		case "k", "up":
			m.cursor = moveCursor(m.cursor, -1, len(events))
			return nil
		case "h", "left", "esc":
			m.right = false
			return nil
		}
	} else {
		switch name {
		case "h", "left":
			m.moveDay(m.day.AddDate(0, 0, -1))
		case "l", "right":
			m.moveDay(m.day.AddDate(0, 0, 1))
		case "k", "up":
			m.moveDay(m.day.AddDate(0, 0, -7))
		case "j", "down":
			m.moveDay(m.day.AddDate(0, 0, 7))
		case "enter":
			if len(events) > 0 {
				m.right = true
			}
			return nil
		}
	}
	if m.busy {
		return nil
	}
	e, ok := m.selected()
	switch name {
	case "r":
		m.busy, m.status = true, "Refreshing…"
		return m.load()
	case "a":
		return m.openForm(nil)
	case "e", "enter":
		if ok && m.right {
			return m.openForm(&e)
		}
	case "n":
		if ok && m.right {
			return m.editNotes(e)
		}
	case agendaKey:
		if ok && m.right {
			m.status = "Saving…"
			return toggleAgenda(m.api, m, "calendar_events", e.ID, e.Metadata)
		}
	case "x":
		if ok && m.right {
			m.editing = &e
			m.modal = newForm("delete-event", fmt.Sprintf("Delete %q?", safeText(e.Title)), nil)
			m.modal.message = e.when(m.day) + " · " + m.day.Format("Mon Jan 2")
			m.modal.hint = "Enter delete · Esc cancel"
		}
	}
	return nil
}

// monthGrid draws the selected month with Sunday first.
func (m *calendarModel) monthGrid() []string {
	first := time.Date(m.day.Year(), m.day.Month(), 1, 0, 0, 0, 0, time.Local)
	today := dateOf(time.Now())
	lines := []string{accent.Bold(true).Render(first.Format("January 2006")), muted.Render("Su Mo Tu We Th Fr Sa")}
	busy := map[int]bool{}
	for _, e := range m.events {
		start, last := e.span()
		for d := start; !d.After(last); d = d.AddDate(0, 0, 1) {
			if d.Year() == first.Year() && d.Month() == first.Month() {
				busy[d.Day()] = true
			}
		}
	}
	cells := strings.Repeat("   ", int(first.Weekday()))
	for d := first; d.Month() == first.Month(); d = d.AddDate(0, 0, 1) {
		label := fmt.Sprintf("%2d", d.Day())
		switch {
		case d.Equal(m.day):
			label = accent.Reverse(true).Bold(true).Render(label)
		case d.Equal(today):
			label = accent.Bold(true).Render(label)
		case busy[d.Day()]:
			label = area.Bold(true).Render(label)
		}
		cells += label
		if d.Weekday() == time.Saturday {
			lines = append(lines, strings.TrimRight(cells, " "))
			cells = ""
		} else {
			cells += " "
		}
	}
	if strings.TrimSpace(cells) != "" {
		lines = append(lines, strings.TrimRight(cells, " "))
	}
	return lines
}

func (m *calendarModel) upcoming(width, count int) []string {
	today := dateOf(time.Now())
	lines := []string{"", muted.Render("NEXT 14 DAYS")}
	shown := 0
	for d := today; d.Before(today.AddDate(0, 0, 14)) && shown < count; d = d.AddDate(0, 0, 1) {
		for _, e := range m.dayEvents(d) {
			if first, _ := e.span(); first.Before(d) && !d.Equal(today) {
				continue // a multi-day event is listed once, on its first day
			}
			label := d.Format("Mon 2")
			if d.Equal(today) {
				label = "Today"
			}
			text := muted.Render(fmt.Sprintf("%-6s", label)) + " " + agendaPrefix(e.Metadata) + safeText(e.Title)
			lines = append(lines, clip(text, width))
			if shown++; shown >= count {
				break
			}
		}
	}
	if shown == 0 {
		lines = append(lines, muted.Render("Nothing scheduled"))
	}
	return lines
}

func (m *calendarModel) View() string {
	lw, rw, rows := m.sizes()
	left := m.monthGrid()
	left = append(left, m.upcoming(lw-2, max(0, rows-len(left)-2))...)
	if len(left) > rows+1 {
		left = left[:rows+1]
	}

	cw := rw - 2
	right := []string{accent.Bold(true).Render(m.day.Format("Monday, January 2"))}
	if dateOf(time.Now()).Equal(m.day) {
		right[0] += muted.Render("  today")
	}
	if weather := weatherLine(m.weather); weather != "" {
		right = append(right, clip(weather, cw))
	}
	events := m.dayEvents(m.day)
	if len(events) == 0 {
		right = append(right, "", muted.Render("No events · a to add one"))
	}
	// The time column fits the widest time that day.
	col := 0
	for _, e := range events {
		col = max(col, lipWidth(e.when(m.day))+2)
	}
	for i, e := range events {
		when := fmt.Sprintf("%-*s", col, e.when(m.day))
		line := muted.Render(when) + agendaPrefix(e.Metadata) + safeText(e.Title)
		selected := -1
		if m.right {
			selected = m.cursor
		}
		right = append(right, row(line, i, selected, cw))
		var details []string
		if e.Location != "" {
			details = append(details, e.Location)
		}
		if names, _ := m.attendeesOf(e.ID); len(names) > 0 {
			details = append(details, "with "+strings.Join(names, ", "))
		}
		if len(details) > 0 {
			right = append(right, "  "+strings.Repeat(" ", col)+muted.Render(clip(safeText(strings.Join(details, " · ")), max(1, cw-2-col))))
		}
	}
	if e, ok := m.selected(); ok && m.right {
		right = append(right, "", muted.Render(strings.Repeat("─", cw)))
		first, last := e.span()
		dates := first.Format("Mon Jan 2")
		if !last.Equal(first) {
			dates += " – " + last.Format("Mon Jan 2")
		}
		right = append(right, area.Render("When      ")+dates+" · "+e.when(m.day))
		if names, _ := m.attendeesOf(e.ID); len(names) > 0 {
			right = append(right, clip(area.Render("With      ")+safeText(strings.Join(names, ", ")), cw))
		}
		if e.Location != "" {
			right = append(right, clip(area.Render("Where     ")+safeText(e.Location), cw))
		}
		right = append(right, area.Render("Visible   ")+e.Visibility+muted.Render(" · from "+e.Source))
		if strings.TrimSpace(e.Description) != "" {
			right = append(right, "")
			for _, line := range strings.Split(strings.TrimRight(e.Description, "\n"), "\n") {
				right = append(right, renderMarkdownLine(line, cw, false)...)
			}
		}
	}
	if len(right) > rows+1 {
		right = right[:rows+1]
	}
	content := strings.Join(right, "\n")
	if m.modal != nil {
		content = m.modal.view(cw)
	}
	footer := "h/l day · j/k week · [ ] month · t today · g go to · a add · Tab events · r refresh · " + exitHint("q")
	if m.right {
		footer = "j/k event · e edit · n notes · * agenda · x delete · a add · Tab calendar · " + exitHint("q")
	}
	return m.draw(strings.Join(left, "\n"), content, footer)
}
