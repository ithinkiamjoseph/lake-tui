package main

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// launched is set when Lake runs as one app from the home screen. Views then
// return home where they would have quit, and their footers say so.
var launched bool

// exitHint labels a view's quit key: "q quit" on its own, "q home" in the app.
func exitHint(key string) string {
	if launched {
		return key + " home"
	}
	return key + " quit"
}

type homeView struct {
	name string
	open func(*client) tea.Model
}

var homeViews = []homeView{
	{"Today", func(c *client) tea.Model { return newToday(c) }},
	{"Tasks", func(c *client) tea.Model { return newTasks(c) }},
	{"Notes", func(c *client) tea.Model { return newNotes(c) }},
	{"People", func(c *client) tea.Model { return newPeople(c) }},
	{"Stream", func(c *client) tea.Model { return newStream(c) }},
	{"Health", func(c *client) tea.Model { return newHealth(c) }},
	{"Bible", func(c *client) tea.Model { return newBible(c, "") }},
	{"Ask", func(c *client) tea.Model { return newAsk(c) }},
	{"Calendar", func(c *client) tea.Model { return newCalendar(c) }},
	{"Library", func(c *client) tea.Model { return newLibrary(c) }},
}

// homeKey is a view's number key: 1–9, then 0 for the tenth.
func homeKey(i int) string { return strconv.Itoa((i + 1) % 10) }

// backHome replaces a view's quit, after the view has finished saving.
type backHome struct{ view int }

type homeSummary struct {
	lines map[string]string
	err   error
}

// reloader is implemented by views that refresh cheaply when reopened.
type reloader interface{ load() tea.Cmd }

type homeModel struct {
	api           *client
	width, height int
	cursor        int
	active        int // index into homeViews, or -1 on the home screen
	views         []tea.Model
	summary       map[string]string
	status        string
}

func newHome(c *client) *homeModel {
	launched = true
	return &homeModel{api: c, active: -1, views: make([]tea.Model, len(homeViews)), summary: map[string]string{}}
}

func (m *homeModel) Init() tea.Cmd { return m.loadSummary() }

// count asks PostgREST for a row total without fetching the rows, skipping soft-deleted rows.
func (c *client) count(table string, filters url.Values) (int, error) {
	if filters == nil {
		filters = url.Values{}
	}
	filters.Set("deleted_at", "is.null")
	return c.countAll(table, filters)
}

// countAll counts rows in a table that has no deleted_at column.
func (c *client) countAll(table string, filters url.Values) (int, error) {
	if filters == nil {
		filters = url.Values{}
	}
	filters.Set("select", "id")
	filters.Set("limit", "1")
	header, err := c.rest(http.MethodGet, table, filters, "count=exact", nil, nil)
	if err != nil {
		return 0, err
	}
	_, total, _ := strings.Cut(header.Get("Content-Range"), "/")
	return strconv.Atoi(total)
}

func (m *homeModel) loadSummary() tea.Cmd {
	api := m.api
	return func() tea.Msg {
		lines := map[string]string{}
		tasks, err := listRows[task](api, "tasks", "id,project_id,do_date,due_date,status,metadata", "id.asc", url.Values{"status": {"neq.done"}})
		if err != nil {
			return homeSummary{lines, err}
		}
		today := len((&tasksModel{tasks: tasks}).visibleIn(todayView))
		lines["Tasks"] = fmt.Sprintf("%d today", today)
		if n, err := api.count("notes", nil); err == nil {
			lines["Notes"] = fmt.Sprintf("%d notes", n)
		}
		if n, err := api.count("people", nil); err == nil {
			lines["People"] = fmt.Sprintf("%d people", n)
		}
		if n, err := api.count("library", libraryTypeFilter()); err == nil {
			lines["Library"] = fmt.Sprintf("%d items", n)
		}
		day := dateOf(time.Now())
		captured := url.Values{}
		captured.Add("created_at", "gte."+day.Format(time.RFC3339))
		if n, err := api.countAll("concierge.inbox_items", captured); err == nil {
			lines["Today"] = fmt.Sprintf("%d captured", n)
		}
		events := url.Values{"start_time": {"lt." + day.AddDate(0, 0, 1).Format(time.RFC3339)}, "end_time": {"gt." + day.Format(time.RFC3339)}}
		if n, err := api.count("calendar_events", events); err == nil {
			lines["Calendar"] = fmt.Sprintf("%d today", n)
		}
		return homeSummary{lines, nil}
	}
}

// toHome turns a view's quit into a return to the home screen.
func toHome(view int, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case tea.QuitMsg:
			return backHome{view}
		case tea.BatchMsg:
			wrapped := make(tea.BatchMsg, len(msg))
			for i, c := range msg {
				wrapped[i] = toHome(view, c)
			}
			return wrapped
		default:
			return msg
		}
	}
}

func (m *homeModel) update(view int, msg tea.Msg) tea.Cmd {
	next, cmd := m.views[view].Update(msg)
	m.views[view] = next
	return toHome(view, cmd)
}

func (m *homeModel) open(view int) tea.Cmd {
	m.active, m.cursor = view, view
	if m.views[view] == nil {
		m.views[view] = homeViews[view].open(m.api)
		size := m.update(view, tea.WindowSizeMsg{Width: m.width, Height: m.height})
		return tea.Batch(toHome(view, m.views[view].Init()), size)
	}
	if r, ok := m.views[view].(reloader); ok {
		return toHome(view, r.load())
	}
	return nil
}

func (m *homeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case homeSummary:
		m.summary = msg.lines
		m.status = resultStatus(msg.err, "")
		return m, nil
	case openDailyNote:
		// Today's daily note link: switch to Notes on that day's note.
		notes := slices.IndexFunc(homeViews, func(v homeView) bool { return v.name == "Notes" })
		open := m.open(notes)
		return m, tea.Batch(open, m.update(notes, msg))
	case backHome:
		if msg.view == m.active {
			m.active = -1
			return m, m.loadSummary()
		}
		return m, nil
	case tea.KeyMsg:
		if m.active >= 0 {
			return m, m.update(m.active, msg)
		}
		return m, m.key(msg)
	}
	// Everything else (loads, saves, ticks, resizes) goes to every open view;
	// each view only acts on its own message types.
	var cmds []tea.Cmd
	for i, v := range m.views {
		if v != nil {
			cmds = append(cmds, m.update(i, msg))
		}
	}
	return m, tea.Batch(cmds...)
}

func (m *homeModel) key(key tea.KeyMsg) tea.Cmd {
	name := key.String()
	switch name {
	case "q", "ctrl+c", "ctrl+q":
		return tea.Quit
	case "up", "down", "j", "k":
		m.cursor = moveCursor(m.cursor, direction(name), len(homeViews))
	case "enter", "l", "right":
		return m.open(m.cursor)
	case "r":
		return m.loadSummary()
	default:
		for i := range homeViews {
			if homeKey(i) == name {
				return m.open(i)
			}
		}
	}
	return nil
}

func (m *homeModel) View() string {
	if m.active >= 0 {
		return m.views[m.active].View()
	}
	lines := []string{"", "  " + accent.Bold(true).Render("LAKE"), "  " + muted.Render(time.Now().Format("Monday, January 2")), ""}
	for i, v := range homeViews {
		label := fmt.Sprintf("%s  %-9s", homeKey(i), v.name)
		if i == m.cursor {
			label = accent.Render(label)
		}
		detail := muted.Render(m.summary[v.name])
		if m.views[i] != nil && m.summary[v.name] == "" {
			detail = muted.Render("open")
		} else if m.views[i] != nil {
			detail += muted.Render(" · open")
		}
		lines = append(lines, row(label+"  "+detail, i, m.cursor, max(20, m.width-2)))
	}
	lines = append(lines, "")
	if m.status != "" {
		lines = append(lines, "  "+muted.Render(clip(safeText(m.status), max(1, m.width-4))))
	}
	lines = append(lines, "  "+muted.Render("j/k · Enter or 1–0 open · r refresh · q quit"))
	return lipgloss.NewStyle().Padding(0, 2).Render(strings.Join(lines, "\n"))
}
