package main

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
)

type project struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Status   string   `json:"status"`
	Metadata metadata `json:"metadata"`
}

// headings are a project's Things-style sections, in display order.
func (p project) headings() []string { return metadataValue[[]string](p.Metadata, "headings") }

type task struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ProjectID string    `json:"project_id"`
	DoDate    string    `json:"do_date"`
	DueDate   string    `json:"due_date"`
	Status    string    `json:"status"`
	Priority  int       `json:"priority"`
	Areas     []string  `json:"areas"`
	UpdatedAt time.Time `json:"updated_at"`
	Metadata  metadata  `json:"metadata"`
}

type tasksLoaded struct {
	projects []project
	tasks    []task
	err      error
}

// Sidebar views, in Things order with Important after Today. Projects follow logbookView.
const (
	inboxView = iota
	todayView
	importantView
	upcomingView
	anytimeView
	somedayView
	logbookView
	firstProject
)

var viewNames = []string{"Inbox", "Today", "Important", "Upcoming", "Anytime", "Someday", "Logbook"}

// heading names the project heading a task sits under, or "" for none.
func (t task) heading() string { return metadataValue[string](t.Metadata, "heading") }

// headingIndex is a task's position among headings, or -1 when it has no (known) heading.
func headingIndex(t task, headings []string) int { return slices.Index(headings, t.heading()) }

// parseDay reads a typed date: today, tomorrow, a weekday, +N, +Nw, MM-DD or YYYY-MM-DD.
func parseDay(input string, now time.Time) (string, error) {
	s := strings.ToLower(strings.TrimSpace(input))
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := func(t time.Time) (string, error) { return t.Format(time.DateOnly), nil }
	switch s {
	case "":
		return "", nil
	case "today", "tod":
		return day(today)
	case "tomorrow", "tom", "tmr":
		return day(today.AddDate(0, 0, 1))
	}
	if rest, ok := strings.CutPrefix(s, "+"); ok {
		unit := 1
		if trimmed, weeks := strings.CutSuffix(rest, "w"); weeks {
			rest, unit = trimmed, 7
		} else {
			rest = strings.TrimSuffix(rest, "d")
		}
		if n, err := strconv.Atoi(rest); err == nil && n >= 0 && n < 10000 {
			return day(today.AddDate(0, 0, n*unit))
		}
	}
	if len(s) >= 3 {
		for offset := 1; offset <= 7; offset++ {
			next := today.AddDate(0, 0, offset)
			if strings.HasPrefix(strings.ToLower(next.Weekday().String()), s) {
				return day(next)
			}
		}
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, now.Location()); err == nil {
		return day(t)
	}
	for _, layout := range []string{"01-02", "1/2"} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			t = t.AddDate(today.Year(), 0, 0)
			if t.Before(today) {
				t = t.AddDate(1, 0, 0)
			}
			return day(t)
		}
	}
	return "", fmt.Errorf("try today, tomorrow, fri, +3, 12-25 or YYYY-MM-DD")
}

type moveTarget struct{ projectID, heading string }

// Someday is a placeholder flag until there is a way to set it from the TUI.
func (t task) someday() bool { return metadataValue[bool](t.Metadata, "someday") }

// nextDate is the earliest future do or due date, or "" if neither is after today.
func (t task) nextDate(today string) string {
	next := ""
	for _, d := range []string{t.DoDate, t.DueDate} {
		if d > today && (next == "" || d < next) {
			next = d
		}
	}
	return next
}

type taskChanged struct {
	err          error
	action       string
	draft        string
	previous     *task
	undo         bool
	side, cursor int
}

type tasksModel struct {
	frame
	api          *client
	projects     []project
	tasks        []task
	side, cursor int
	modal        *form
	moveTargets  []moveTarget
	headingEdit  int
	completed    []string
	showDone     bool
	detail       string // id of the task whose detail screen is open
	detailScroll int
	comments     []taskComment
	commentsErr  string
	notes        *textarea.Model // the open notes editor, typed into in the detail pane
	notesTask    task
	notesSaving  bool
	pending      *showRecord // a task or project to open once tasks load
}

func newTasks(c *client) *tasksModel {
	return &tasksModel{frame: frame{busy: true, borderless: true, status: "Loading tasks…"}, api: c}
}

func (m *tasksModel) load() tea.Cmd {
	return func() tea.Msg {
		projects, err := listRows[project](m.api, "projects", "id,name,status,metadata", "name.asc,id.asc", nil)
		if err != nil {
			return tasksLoaded{err: err}
		}
		// Subtasks (from Lake Lists) belong to their parent, not the list.
		tasks, err := listRows[task](m.api, "tasks", "id,title,project_id,do_date,due_date,status,priority,areas,updated_at,metadata", "due_date.asc.nullslast,id.asc", url.Values{"parent_task_id": {"is.null"}})
		return tasksLoaded{projects, tasks, err}
	}
}

func (m *tasksModel) Init() tea.Cmd { return m.load() }

func (m *tasksModel) activeProjects() []project {
	var active []project
	for _, p := range m.projects {
		if p.Status == "active" {
			active = append(active, p)
		}
	}
	return active
}

func (m *tasksModel) projectID() string { return m.sideProjectID(m.side) }

func (m *tasksModel) sideProjectID(side int) string {
	active := m.activeProjects()
	if side < firstProject || side-firstProject >= len(active) {
		return ""
	}
	return active[side-firstProject].ID
}

func (m *tasksModel) project(id string) project {
	i := slices.IndexFunc(m.projects, func(p project) bool { return p.ID == id })
	if i < 0 {
		return project{}
	}
	return m.projects[i]
}

func (m *tasksModel) visible() []task { return m.visibleIn(m.side) }

// listRow is one selectable line in the task pane: a task, or a project heading.
type listRow struct {
	task    task
	heading int // index into the project's headings, or -1 for a task
}

// rows lists the task pane. In a project, each heading is its own row above its tasks.
func (m *tasksModel) rows() []listRow {
	tasks := m.visible()
	var rows []listRow
	id := m.projectID()
	if id == "" {
		for _, t := range tasks {
			rows = append(rows, listRow{t, -1})
		}
		return rows
	}
	headings := m.project(id).headings()
	next := 0 // visible() sorts project tasks by heading
	for h := -1; h < len(headings); h++ {
		if h >= 0 {
			rows = append(rows, listRow{heading: h})
		}
		for ; next < len(tasks) && headingIndex(tasks[next], headings) == h; next++ {
			rows = append(rows, listRow{tasks[next], -1})
		}
	}
	return rows
}

// current is the task under the cursor, if the cursor is on a task.
func (m *tasksModel) current() (task, bool) {
	rows := m.rows()
	if m.cursor < len(rows) && rows[m.cursor].heading < 0 {
		return rows[m.cursor].task, true
	}
	return task{}, false
}

// currentHeading is the heading under the cursor, if the cursor is on a heading.
func (m *tasksModel) currentHeading() (int, bool) {
	rows := m.rows()
	if m.cursor < len(rows) && rows[m.cursor].heading >= 0 {
		return rows[m.cursor].heading, true
	}
	return -1, false
}

// headingTasks are a project's tasks under a heading, done ones included.
func (m *tasksModel) headingTasks(id, heading string) []task {
	var tasks []task
	for _, t := range m.tasks {
		if t.ProjectID == id && t.heading() == heading {
			tasks = append(tasks, t)
		}
	}
	return tasks
}

func (m *tasksModel) inView(t task, side int, today string) bool {
	done, someday := t.Status == "done", t.someday()
	dueToday := (t.DoDate != "" && t.DoDate <= today) || (t.DueDate != "" && t.DueDate <= today)
	switch side {
	case inboxView:
		return !done && !someday && t.ProjectID == "" && t.DoDate == ""
	case todayView:
		return !done && !someday && dueToday
	case importantView:
		return !done && !someday && t.important()
	case upcomingView:
		return !done && !someday && !dueToday && t.nextDate(today) != ""
	case anytimeView:
		return !done && !someday && !m.inView(t, inboxView, today) && (t.DoDate == "" || t.DoDate <= today)
	case somedayView:
		return !done && someday
	case logbookView:
		return done
	}
	return t.ProjectID == m.sideProjectID(side) && (!done || m.showDone)
}

func (m *tasksModel) visibleIn(side int) []task {
	today := time.Now().Format(time.DateOnly)
	var visible []task
	for _, t := range m.tasks {
		if m.inView(t, side, today) {
			visible = append(visible, t)
		}
	}
	switch side {
	case logbookView:
		slices.SortStableFunc(visible, func(a, b task) int {
			if order := b.UpdatedAt.Compare(a.UpdatedAt); order != 0 {
				return order
			}
			return strings.Compare(a.ID, b.ID)
		})
	case upcomingView:
		slices.SortStableFunc(visible, func(a, b task) int { return strings.Compare(a.nextDate(today), b.nextDate(today)) })
	}
	if id := m.sideProjectID(side); id != "" {
		// Tasks without a heading come first, then each heading in order.
		headings := m.project(id).headings()
		slices.SortStableFunc(visible, func(a, b task) int { return headingIndex(a, headings) - headingIndex(b, headings) })
	}
	if side < firstProject {
		// Group by area, keeping each view's order within a group; tasks without an area go last.
		slices.SortStableFunc(visible, func(a, b task) int {
			ka, kb := areaHeading(a), areaHeading(b)
			if (ka == "") != (kb == "") {
				return strings.Compare(kb, ka)
			}
			return strings.Compare(ka, kb)
		})
	}
	return visible
}

// areaHeading names a task's area group; a task in several areas gets a combined group.
func areaHeading(t task) string {
	var names []string
	for _, a := range t.Areas {
		if a = strings.TrimSpace(a); a != "" {
			names = append(names, strings.ToUpper(a[:1])+a[1:])
		}
	}
	return strings.Join(names, " · ")
}

func (m *tasksModel) write(table, id string, body map[string]any, action string) tea.Cmd {
	m.busy = true
	m.status = "Saving…"
	m.modal = nil
	return func() tea.Msg { return taskChanged{err: m.api.change(table, id, body), action: action} }
}

// run performs a write off the UI goroutine, then reloads.
func (m *tasksModel) run(action string, write func() error) tea.Cmd {
	m.busy = true
	m.status = "Saving…"
	m.modal = nil
	return func() tea.Msg { return taskChanged{err: write(), action: action} }
}

func (m *tasksModel) changeStatus(index int, status string, undo bool) tea.Cmd {
	previous := m.tasks[index]
	result := taskChanged{previous: &previous, undo: undo, side: m.side, cursor: m.cursor, action: "Task completed"}
	if status == "todo" {
		result.action = "Task reopened"
	}
	m.tasks[index].Status = status
	if status == "done" {
		m.tasks[index].UpdatedAt = time.Now()
	}
	if undo {
		find := func() int {
			return slices.IndexFunc(m.rows(), func(r listRow) bool { return r.heading < 0 && r.task.ID == previous.ID })
		}
		i := find()
		for side := 0; i < 0 && side < firstProject+len(m.activeProjects()); side++ {
			m.side = side
			i = find()
		}
		m.cursor = max(0, i)
	}
	m.cursor = moveCursor(m.cursor, 0, len(m.rows()))
	m.busy = true
	m.status = "Saving…"
	return func() tea.Msg {
		result.err = m.api.change("tasks", previous.ID, map[string]any{"status": status})
		return result
	}
}

func (m *tasksModel) undoCompletion() tea.Cmd {
	for len(m.completed) > 0 {
		last := len(m.completed) - 1
		id := m.completed[last]
		m.completed = m.completed[:last]
		i := slices.IndexFunc(m.tasks, func(t task) bool { return t.ID == id && t.Status == "done" })
		if i >= 0 {
			return m.changeStatus(i, "todo", true)
		}
	}
	m.status = "No recent task to undo"
	return nil
}

// edit opens the task's notes for typing in its detail pane.
func (m *tasksModel) edit(t task) tea.Cmd {
	var open tea.Cmd
	if m.detail != t.ID {
		open = m.openDetail(t)
	}
	editor := textarea.New()
	editor.Prompt = ""
	editor.ShowLineNumbers = false
	editor.MaxHeight, editor.MaxWidth = 0, 0
	editor.Cursor.Style = accent
	editor.SetValue(metadataValue[string](t.Metadata, "notes"))
	m.notes, m.notesTask, m.right = &editor, t, true
	return tea.Batch(open, m.notes.Focus())
}

// closeNotes saves the notes being typed. The editor stays open until they're saved.
func (m *tasksModel) closeNotes() tea.Cmd {
	value, t := strings.TrimRight(m.notes.Value(), "\n"), m.notesTask
	if value == strings.TrimRight(metadataValue[string](t.Metadata, "notes"), "\n") {
		m.notes = nil
		return nil
	}
	m.busy, m.notesSaving, m.status = true, true, "Saving…"
	api := m.api
	return func() tea.Msg {
		err := updateMetadata(api, "tasks", t.ID, "notes", value)
		return taskChanged{err: err, action: "Task notes saved"}
	}
}

// show opens a task's detail screen, or a project, as a link opens it.
func (m *tasksModel) show(r showRecord) tea.Cmd {
	if m.tasks == nil && m.projects == nil {
		m.pending = &r
		return nil
	}
	if m.notes != nil {
		return nil // finish typing notes first
	}
	if r.table == "projects" {
		i := slices.IndexFunc(m.activeProjects(), func(p project) bool { return p.ID == r.id })
		if i < 0 {
			return r.missing()
		}
		m.side, m.cursor, m.detail, m.right = firstProject+i, 0, "", true
		return nil
	}
	i := slices.IndexFunc(m.tasks, func(t task) bool { return t.ID == r.id })
	if i < 0 {
		return r.missing()
	}
	t, today := m.tasks[i], time.Now().Format(time.DateOnly)
	// Its project if it shows there, else the first view it's in.
	sides := []int{}
	if p := slices.IndexFunc(m.activeProjects(), func(p project) bool { return p.ID == t.ProjectID }); p >= 0 {
		sides = append(sides, firstProject+p)
	}
	for side := range firstProject {
		sides = append(sides, side)
	}
	for _, side := range sides {
		if m.inView(t, side, today) {
			m.side = side
			m.cursor = max(0, slices.IndexFunc(m.rows(), func(row listRow) bool { return row.heading < 0 && row.task.ID == t.ID }))
			return m.openDetail(t)
		}
	}
	return r.missing()
}

func (m *tasksModel) projectCounts(id string) (done, total, percent int) {
	for _, t := range m.tasks {
		if t.ProjectID == id {
			total++
			if t.Status == "done" {
				done++
			}
		}
	}
	if total > 0 {
		percent = 100 * done / total
	}
	return done, total, percent
}

// sidebarProject renders a project row with a Things-style progress pie and count.
func (m *tasksModel) sidebarProject(p project, width int) string {
	done, total, percent := m.projectCounts(p.ID)
	// Nerd Font glyphs (circle outline, then circle slices 1–8) so every pie comes from one font at one size.
	pie := "\U000F0130"
	if total > 0 && done > 0 {
		pie = string(rune(0xF0A9E + min(7, (percent*8+99)/100-1)))
	}
	count := muted.Render(fmt.Sprintf("%d/%d", done, total))
	name := clip(agendaPrefix(p.Metadata)+safeText(p.Name), max(1, width-8-lipWidth(count)))
	gap := max(1, width-4-lipWidth(pie)-1-lipWidth(name)-lipWidth(count))
	return accent.Render(pie) + " " + name + strings.Repeat(" ", gap) + count
}

func (m *tasksModel) projectProgress(id string, width int) string {
	done, total, percent := m.projectCounts(id)
	label := fmt.Sprintf(" %d/%d · %d%%", done, total, percent)
	cells := min(10, max(1, width-2-lipWidth(label)))
	filled := cells * percent / 100
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", cells-filled) + "]" + label
}

func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (m *tasksModel) submit() tea.Cmd {
	f := m.modal
	switch f.kind {
	case "delete-heading":
		id := m.projectID()
		headings := m.project(id).headings()
		if m.headingEdit >= len(headings) {
			m.modal = nil
			return nil
		}
		name, api := headings[m.headingEdit], m.api
		tasks := m.headingTasks(id, name)
		return m.run("Heading deleted", func() error {
			if err := updateMetadata(api, "projects", id, "headings", slices.Delete(slices.Clone(headings), m.headingEdit, m.headingEdit+1)); err != nil {
				return err
			}
			for _, t := range tasks {
				if err := updateMetadata(api, "tasks", t.ID, "heading", ""); err != nil {
					return err
				}
			}
			return nil
		})
	}
	t, selected := m.target()
	if selected {
		if handled, cmd := m.submitDetail(f, t); handled {
			return cmd
		}
	}
	switch f.kind {
	case "move":
		if !selected {
			m.modal = nil
			return nil
		}
		target, api := m.moveTargets[f.choice], m.api
		return m.run("Task moved", func() error {
			if t.ProjectID != target.projectID {
				if err := api.change("tasks", t.ID, map[string]any{"project_id": optional(target.projectID)}); err != nil {
					return err
				}
			}
			if t.heading() != target.heading {
				return updateMetadata(api, "tasks", t.ID, "heading", target.heading)
			}
			return nil
		})
	case "due":
		if !selected {
			m.modal = nil
			return nil
		}
		due, err := parseDay(f.fields[0].Value(), time.Now())
		if err != nil {
			f.message = "Unknown date: " + err.Error()
			return nil
		}
		action := "Due " + due
		if due == "" {
			action = "Due date cleared"
		}
		return m.write("tasks", t.ID, map[string]any{"due_date": optional(due)}, action)
	}
	title := strings.TrimSpace(f.fields[0].Value())
	if title == "" {
		f.message = "Enter a name."
		return nil
	}
	switch f.kind {
	case "project":
		return m.write("projects", "", map[string]any{"name": title, "status": "active", "visibility": "private"}, "Project created")
	case "heading", "rename-heading":
		id := m.projectID()
		headings := slices.Clone(m.project(id).headings())
		editing := -1
		if f.kind == "rename-heading" {
			if m.headingEdit >= len(headings) {
				m.modal = nil
				return nil
			}
			editing = m.headingEdit
		}
		for i, h := range headings {
			if i != editing && strings.EqualFold(h, title) {
				f.message = "That heading already exists."
				return nil
			}
		}
		api := m.api
		if editing < 0 {
			return m.run("Heading added", func() error {
				return updateMetadata(api, "projects", id, "headings", append(headings, title))
			})
		}
		old := headings[editing]
		if old == title {
			m.modal = nil
			return nil
		}
		headings[editing] = title
		tasks := m.headingTasks(id, old)
		return m.run("Heading renamed", func() error {
			// Move the tasks first so none are left pointing at a missing heading name.
			for _, t := range tasks {
				if err := updateMetadata(api, "tasks", t.ID, "heading", title); err != nil {
					return err
				}
			}
			return updateMetadata(api, "projects", id, "headings", headings)
		})
	}
	due, err := parseDay(f.fields[1].Value(), time.Now())
	if err != nil {
		f.message = "Unknown due date: " + err.Error()
		return nil
	}
	body := map[string]any{"title": title, "due_date": optional(due), "project_id": optional(m.projectID()), "status": "todo", "visibility": "private"}
	if f.choice > 0 && len(f.choices) > 0 {
		body["metadata"] = metadataWith(metadata{}, "heading", f.choices[f.choice])
	}
	return m.write("tasks", "", body, "Task added")
}

// Update sends keys to the notes editor while it's open, and everything else
// to the editor and the list.
func (m *tasksModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.notes == nil {
		return m.update(msg)
	}
	if key, ok := msg.(tea.KeyMsg); ok {
		if m.busy {
			return m, nil
		}
		if name := key.String(); name == "esc" || name == "ctrl+c" || name == "ctrl+s" {
			return m, m.closeNotes()
		}
		editor, cmd := m.notes.Update(msg)
		*m.notes = editor
		return m, cmd
	}
	editor, cmd := m.notes.Update(msg)
	*m.notes = editor
	_, more := m.update(msg)
	return m, tea.Batch(cmd, more)
}

func (m *tasksModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case showRecord:
		return m, m.show(msg)
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tasksLoaded:
		m.busy = false
		if msg.err != nil {
			m.status = resultStatus(msg.err, "")
			return m, nil
		}
		id := m.projectID()
		m.projects, m.tasks = msg.projects, msg.tasks
		if m.side >= firstProject {
			m.side = 0
			for i, p := range m.activeProjects() {
				if p.ID == id {
					m.side = i + firstProject
					break
				}
			}
		}
		m.cursor = moveCursor(m.cursor, 0, len(m.rows()))
		if m.status == "Loading tasks…" || m.status == "Refreshing…" {
			m.status = ""
		}
		if pending := m.pending; pending != nil {
			m.pending = nil
			return m, m.show(*pending)
		}
	case taskCommentsLoaded:
		if msg.taskID == m.detail {
			m.comments, m.commentsErr = msg.comments, ""
			if m.comments == nil {
				m.comments = []taskComment{}
			}
			if msg.err != nil {
				m.commentsErr = msg.err.Error()
			}
		}
		return m, nil
	case taskChanged:
		m.busy = false
		m.status = resultStatus(msg.err, msg.action)
		if m.notesSaving {
			m.notesSaving = false
			if msg.err == nil {
				m.notes = nil
			} else {
				m.status += " · notes kept open"
			}
		}
		if msg.previous != nil {
			id := msg.previous.ID
			if msg.err != nil {
				i := slices.IndexFunc(m.tasks, func(t task) bool { return t.ID == id })
				m.tasks[i] = *msg.previous
				m.side, m.cursor = msg.side, msg.cursor
				if msg.undo {
					m.completed = append(m.completed, id)
				}
			} else if msg.previous.Status == "done" {
				m.completed = slices.DeleteFunc(m.completed, func(completed string) bool { return completed == id })
			} else {
				m.completed = append(m.completed, id)
			}
		}
		if msg.err != nil {
			if msg.draft != "" {
				m.status = "Draft kept at " + msg.draft + " · " + m.status
			}
			return m, nil
		}
		if msg.draft != "" {
			_ = os.Remove(msg.draft)
		}
		m.busy = true
		if m.detail != "" {
			// Comments may have changed too.
			return m, tea.Batch(m.load(), m.loadComments(m.detail))
		}
		return m, m.load()
	}

	if msg, ok := msg.(agendaChanged); ok {
		for i := range m.tasks {
			msg.apply("tasks", m.tasks[i].ID, &m.tasks[i].Metadata)
		}
		for i := range m.projects {
			msg.apply("projects", m.projects[i].ID, &m.projects[i].Metadata)
		}
		if status := msg.status(m); status != "" {
			m.status = status
		}
		return m, nil
	}

	if key, ok := msg.(tea.KeyMsg); ok {
		if key.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.modal != nil {
			switch key.String() {
			case "esc":
				m.modal = nil
				return m, nil
			case "enter":
				return m, m.submit()
			}
			return m, m.modal.update(msg)
		}
		if m.detail != "" && m.right {
			if handled, cmd := m.detailKey(key.String()); handled {
				return m, cmd
			}
		}
		rows := m.rows()
		current, onTask := m.current()
		heading, onHeading := m.currentHeading()
		switch key.String() {
		case "q":
			return m, tea.Quit
		case "tab":
			m.right = !m.right
		case "up", "down", "j", "k":
			step := direction(key.String())
			if m.right {
				m.cursor = moveCursor(m.cursor, step, len(rows))
			} else {
				next := moveCursor(m.side, step, firstProject+len(m.activeProjects()))
				if next != m.side {
					m.side, m.cursor, m.detail = next, 0, ""
				}
			}
		default:
			if m.busy {
				return m, nil
			}
			switch key.String() {
			case "r":
				m.busy = true
				m.status = "Refreshing…"
				return m, m.load()
			case "a":
				var choices []string
				selected := 0
				if headings := m.project(m.projectID()).headings(); len(headings) > 0 {
					choices = append([]string{"No heading"}, headings...)
					if m.right && onTask {
						selected = headingIndex(current, headings) + 1
					} else if m.right && onHeading {
						selected = heading + 1
					}
				}
				m.modal = newForm("task", "Add task", choices, "Title", "Due date (optional)")
				m.modal.choice = selected
				m.modal.hint = "Tab field · ←/→ heading · Enter save · Esc cancel"
				return m, textBlink()
			case "H":
				if m.projectID() == "" {
					m.status = "Open a project to add a heading"
					return m, nil
				}
				m.modal = newForm("heading", "New heading", nil, "Name")
				return m, textBlink()
			case "d":
				if !m.right || !onTask {
					return m, nil
				}
				m.modal = newForm("due", "Due date · "+safeText(current.Title), nil, "Due")
				m.modal.fields[0].SetValue(current.DueDate)
				m.modal.fields[0].CursorEnd()
				m.modal.hint = "today · tom · fri · +3 · +2w · 12-25 · empty clears · Enter save"
				return m, textBlink()
			case "p":
				m.modal = newForm("project", "New project", nil, "Name")
				return m, textBlink()
			case "m":
				if !m.right || !onTask {
					return m, nil
				}
				from := moveTarget{current.ProjectID, current.heading()}
				choices := []string{"Inbox"}
				m.moveTargets = []moveTarget{{}}
				selected := 0
				for _, p := range m.activeProjects() {
					choices = append(choices, p.Name)
					m.moveTargets = append(m.moveTargets, moveTarget{projectID: p.ID})
					for _, h := range p.headings() {
						choices = append(choices, p.Name+" › "+h)
						m.moveTargets = append(m.moveTargets, moveTarget{p.ID, h})
					}
				}
				if i := slices.Index(m.moveTargets, from); i >= 0 {
					selected = i
				} else if i := slices.Index(m.moveTargets, moveTarget{projectID: from.projectID}); i >= 0 {
					selected = i
				}
				m.modal = newForm("move", "Move task", choices)
				m.modal.choice = selected
			case "u":
				return m, m.undoCompletion()
			case "c":
				if m.projectID() != "" {
					m.showDone = !m.showDone
					m.cursor = moveCursor(m.cursor, 0, len(m.rows()))
				}
			case "!":
				if m.right && onTask {
					return m, m.toggleImportant(current)
				}
			case agendaKey:
				switch {
				case m.right && onTask:
					m.status = "Saving…"
					return m, toggleAgenda(m.api, m, "tasks", current.ID, current.Metadata)
				case !m.right && m.projectID() != "":
					p := m.project(m.projectID())
					m.status = "Saving…"
					return m, toggleAgenda(m.api, m, "projects", p.ID, p.Metadata)
				}
			case "A":
				if m.right && onTask {
					m.editAreas(current)
				}
			case "enter":
				if onTask {
					return m, m.openDetail(current)
				}
				if onHeading {
					m.headingEdit = heading
					m.modal = newForm("rename-heading", "Rename heading", nil, "Name")
					m.modal.fields[0].SetValue(m.project(m.projectID()).headings()[heading])
					m.modal.fields[0].CursorEnd()
					return m, textBlink()
				}
			case "e":
				if onTask {
					return m, m.edit(current)
				}
				if onHeading {
					m.headingEdit = heading
					m.modal = newForm("rename-heading", "Rename heading", nil, "Name")
					m.modal.fields[0].SetValue(m.project(m.projectID()).headings()[heading])
					m.modal.fields[0].CursorEnd()
					return m, textBlink()
				}
			case "x":
				if !m.right || !onHeading {
					return m, nil
				}
				m.headingEdit = heading
				name := m.project(m.projectID()).headings()[heading]
				count := len(m.headingTasks(m.projectID(), name))
				m.modal = newForm("delete-heading", fmt.Sprintf("Delete heading %q?", safeText(name)), nil)
				m.modal.message = fmt.Sprintf("Its %d tasks stay in the project, without a heading.", count)
				if count == 1 {
					m.modal.message = "Its 1 task stays in the project, without a heading."
				}
				m.modal.hint = "Enter delete · Esc cancel"
			case " ":
				if !onTask || (!m.right && current.Status != "done") {
					return m, nil
				}
				selected := current
				status := "done"
				if selected.Status == "done" {
					status = "todo"
				}
				i := slices.IndexFunc(m.tasks, func(t task) bool { return t.ID == selected.ID })
				return m, m.changeStatus(i, status, false)
			}
		}
	} else if m.modal != nil {
		return m, m.modal.update(msg)
	}
	return m, nil
}

func (m *tasksModel) View() string {
	lw, rw, rows := m.sizes()
	names := slices.Clone(viewNames)
	names = append(names, "", muted.Render("PROJECTS"))
	for _, p := range m.activeProjects() {
		names = append(names, m.sidebarProject(p, lw))
	}
	selected := m.side
	if selected >= firstProject {
		selected += 2
	}
	var left []string
	for i := startRow(selected, rows+1); i < min(len(names), startRow(selected, rows+1)+rows+1); i++ {
		left = append(left, row(names[i], i, selected, lw))
	}
	projects := map[string]string{}
	for _, p := range m.projects {
		projects[p.ID] = safeText(p.Name)
	}
	// cw is the text width inside the pane's padding.
	cw := rw - 2
	id := m.projectID()
	var right []string
	if id != "" {
		right = []string{accent.Render(clip(projects[id], cw)), muted.Render(clip(m.projectProgress(id, cw), cw))}
		rows--
	} else {
		right = []string{muted.Render(strings.ToUpper(viewNames[min(m.side, len(viewNames)-1)]))}
	}
	tasks := m.visible()
	if len(tasks) == 0 {
		right = append(right, muted.Render("No tasks"))
		if len(m.project(id).headings()) > 0 {
			right = append(right, "")
		}
	}
	today := time.Now().Format(time.DateOnly)
	var lines []string
	headings := m.project(id).headings()
	cursorLine := 0
	rowList := m.rows()
	for i, r := range rowList {
		if i == m.cursor {
			cursorLine = len(lines)
		}
		if r.heading >= 0 {
			if len(lines) > 0 {
				lines = append(lines, "")
				if i == m.cursor {
					cursorLine++
				}
			}
			name := clip(safeText(headings[r.heading]), cw-6)
			rule := strings.Repeat("─", max(0, cw-3-lipWidth(name)))
			lines = append(lines, row(projectHeader.Render(name)+" "+muted.Render(rule), i, m.cursor, cw))
			continue
		}
		t := r.task
		if id == "" && (i == 0 || areaHeading(t) != areaHeading(rowList[i-1].task)) {
			heading := areaHeading(t)
			if heading == "" {
				heading = "No Area"
			}
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, "  "+areaHeader.Render(clip(safeText(heading), cw-2)))
		}
		var details []string
		if t.DoDate > today {
			details = append(details, muted.Render("do "+safeText(t.DoDate)))
		}
		if t.DueDate != "" {
			style := muted
			if t.DueDate < today {
				style = accent
			}
			details = append(details, style.Render(safeText(t.DueDate)))
		}
		if name := projects[t.ProjectID]; name != "" && id == "" {
			details = append(details, muted.Render("["+clip(name, max(1, cw/4))+"]"))
		}
		if heading := areaHeading(t); heading != "" && id != "" {
			details = append(details, area.Render(clip(safeText(heading), max(1, cw/4))))
		}
		metadata := ""
		if len(details) > 0 {
			metadata = "  " + strings.Join(details, "  ")
		}
		checkbox := "[ ] "
		if t.Status == "done" {
			checkbox = "[x] "
		}
		checkbox += t.titlePrefix()
		if metadataValue[string](t.Metadata, "notes") != "" {
			checkbox += muted.Render("≡ ")
		}
		if at, ok := t.pendingReminder(); ok {
			details = append(details, muted.Render("◷ "+reminderLabel(at, time.Now())))
			metadata = "  " + strings.Join(details, "  ")
		}
		title := checkbox + safeText(t.Title)
		if lipWidth(metadata)+8 < cw-2 {
			title = clip(title, cw-2-lipWidth(metadata)) + metadata
		}
		if i == m.cursor {
			cursorLine = len(lines)
		}
		lines = append(lines, row(title, i, m.cursor, cw))
	}
	start := startRow(cursorLine, rows)
	right = append(right, lines[start:min(len(lines), start+rows)]...)
	if t, ok := m.detailTask(); ok {
		detail := m.detailLines(t, cw)
		visible := rows + 1
		if id != "" {
			visible++ // the project header rows are replaced too
		}
		if m.notes != nil {
			// Typing notes: the title, then the editor in the rest of the pane.
			m.notes.SetWidth(cw)
			m.notes.SetHeight(max(1, visible-3))
			detail = []string{detail[0], "", muted.Render("NOTES · typing")}
			detail = append(detail, strings.Split(m.notes.View(), "\n")...)
		}
		m.detailScroll = max(0, min(m.detailScroll, len(detail)-visible))
		right = detail[m.detailScroll:min(len(detail), m.detailScroll+visible)]
	}
	content := strings.Join(right, "\n")
	if m.modal != nil {
		content = m.modal.view(rw)
	}
	footer := "Enter open · ␣ check · ! important · * agenda · A area · d due · e notes · m move · a add · H heading · p project · u undo · c done · r refresh · " + exitHint("q")
	if m.notes != nil {
		footer = "Type notes · Enter new line · Esc save and close"
	} else if m.detail != "" && m.right {
		footer = "Esc back · j/k next task · t title · s when · d due · r remind · ! important · A area · e notes · c comment · m move · ␣ done · PgUp/PgDn"
	} else if _, onHeading := m.currentHeading(); onHeading && m.right {
		footer = "Tab · j/k · e rename heading · x delete heading · a add task here · H new heading · " + exitHint("q")
	}
	return m.draw(strings.Join(left, "\n"), content, footer)
}
