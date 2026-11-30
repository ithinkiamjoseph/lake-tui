package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type project struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type task struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ProjectID string    `json:"project_id"`
	DoDate    string    `json:"do_date"`
	DueDate   string    `json:"due_date"`
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
	Metadata  metadata  `json:"metadata"`
}

type tasksLoaded struct {
	projects []project
	tasks    []task
	err      error
}

const completedView = 3
const firstProject = completedView + 1

type taskChanged struct {
	err          error
	action       string
	draft        string
	previous     *task
	undo         bool
	side, cursor int
}

type taskEditorClosed struct {
	task          task
	content, path string
	err           error
}

type tasksModel struct {
	frame
	api          *client
	projects     []project
	tasks        []task
	side, cursor int
	modal        *form
	completed    []string
	showDone     bool
}

func newTasks(c *client) *tasksModel {
	return &tasksModel{frame: frame{busy: true, status: "Loading tasks…"}, api: c}
}

func (m *tasksModel) load() tea.Cmd {
	return func() tea.Msg {
		projects, err := listRows[project](m.api, "projects", "id,name,status", "name.asc,id.asc", nil)
		if err != nil {
			return tasksLoaded{err: err}
		}
		tasks, err := listRows[task](m.api, "tasks", "id,title,project_id,do_date,due_date,status,updated_at,metadata", "due_date.asc.nullslast,id.asc", nil)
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

func (m *tasksModel) projectID() string {
	if m.side < firstProject {
		return ""
	}
	active := m.activeProjects()
	if m.side-firstProject >= len(active) {
		return ""
	}
	return active[m.side-firstProject].ID
}

func (m *tasksModel) visible() []task {
	today := time.Now().Format(time.DateOnly)
	projectID := m.projectID()
	var visible []task
	for _, task := range m.tasks {
		done := task.Status == "done"
		if (m.side == completedView && !done) || (done && m.side != completedView && (projectID == "" || !m.showDone)) {
			continue
		}
		switch m.side {
		case 0:
			if task.ProjectID != "" {
				continue
			}
		case 1:
			if (task.DoDate == "" || task.DoDate > today) && (task.DueDate == "" || task.DueDate > today) {
				continue
			}
		case 2, completedView:
		default:
			if task.ProjectID != projectID {
				continue
			}
		}
		visible = append(visible, task)
	}
	if m.side == completedView {
		slices.SortFunc(visible, func(a, b task) int {
			if order := b.UpdatedAt.Compare(a.UpdatedAt); order != 0 {
				return order
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	return visible
}

func (m *tasksModel) write(table, id string, body map[string]any, action string) tea.Cmd {
	m.busy = true
	m.status = "Saving…"
	m.modal = nil
	return func() tea.Msg { return taskChanged{err: m.api.change(table, id, body), action: action} }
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
		i := slices.IndexFunc(m.visible(), func(t task) bool { return t.ID == previous.ID })
		if i < 0 {
			m.side = 2
			i = slices.IndexFunc(m.visible(), func(t task) bool { return t.ID == previous.ID })
		}
		m.cursor = i
	}
	m.cursor = moveCursor(m.cursor, 0, len(m.visible()))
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

func (m *tasksModel) edit(t task) tea.Cmd {
	cmd, err := editMarkdown(metadataValue[string](t.Metadata, "notes"), func(content, path string, err error) tea.Msg {
		return taskEditorClosed{t, content, path, err}
	})
	if err != nil {
		m.status = resultStatus(err, "")
		return nil
	}
	m.busy = true
	return cmd
}

func (m *tasksModel) projectProgress(id string, width int) string {
	done, total := 0, 0
	for _, t := range m.tasks {
		if t.ProjectID == id {
			total++
			if t.Status == "done" {
				done++
			}
		}
	}
	percent := 0
	if total > 0 {
		percent = 100 * done / total
	}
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
	if f.kind == "move" {
		tasks := m.visible()
		if m.cursor >= len(tasks) {
			m.modal = nil
			return nil
		}
		var id string
		if f.choice > 0 {
			id = m.activeProjects()[f.choice-1].ID
		}
		return m.write("tasks", tasks[m.cursor].ID, map[string]any{"project_id": optional(id)}, "Task moved")
	}
	title := strings.TrimSpace(f.fields[0].Value())
	if title == "" {
		f.message = "Enter a name."
		return nil
	}
	if f.kind == "project" {
		return m.write("projects", "", map[string]any{"name": title, "status": "active", "visibility": "private"}, "Project created")
	}
	due := strings.TrimSpace(f.fields[1].Value())
	if due != "" {
		if _, err := time.Parse(time.DateOnly, due); err != nil {
			f.message = "Use YYYY-MM-DD for the due date."
			return nil
		}
	}
	return m.write("tasks", "", map[string]any{"title": title, "due_date": optional(due), "project_id": optional(m.projectID()), "status": "todo", "visibility": "private"}, "Task added")
}

func (m *tasksModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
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
		m.cursor = moveCursor(m.cursor, 0, len(m.visible()))
		if m.status == "Loading tasks…" || m.status == "Refreshing…" {
			m.status = ""
		}
	case taskEditorClosed:
		m.busy = false
		m.status = ""
		if msg.err != nil {
			m.status = "Draft kept at " + msg.path + " · " + resultStatus(msg.err, "")
			return m, nil
		}
		if msg.content == metadataValue[string](msg.task.Metadata, "notes") {
			_ = os.Remove(msg.path)
			return m, nil
		}
		m.busy = true
		m.status = "Saving…"
		return m, func() tea.Msg {
			err := updateMetadata(m.api, "tasks", msg.task.ID, "notes", msg.content)
			return taskChanged{err: err, action: "Task notes saved", draft: msg.path}
		}
	case taskChanged:
		m.busy = false
		m.status = resultStatus(msg.err, msg.action)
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
		return m, m.load()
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
		tasks := m.visible()
		switch key.String() {
		case "q":
			return m, tea.Quit
		case "tab":
			m.right = !m.right
		case "up", "down", "j", "k":
			step := direction(key.String())
			if m.right {
				m.cursor = moveCursor(m.cursor, step, len(tasks))
			} else {
				next := moveCursor(m.side, step, firstProject+len(m.activeProjects()))
				if next != m.side {
					m.side, m.cursor = next, 0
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
				m.modal = newForm("task", "Add task", nil, "Title", "Due date (optional)")
				return m, textBlink()
			case "p":
				m.modal = newForm("project", "New project", nil, "Name")
				return m, textBlink()
			case "m":
				if !m.right || m.cursor >= len(tasks) {
					return m, nil
				}
				choices := []string{"Inbox"}
				selected := 0
				for i, p := range m.activeProjects() {
					choices = append(choices, p.Name)
					if p.ID == tasks[m.cursor].ProjectID {
						selected = i + 1
					}
				}
				m.modal = newForm("move", "Move task", choices)
				m.modal.choice = selected
			case "u":
				return m, m.undoCompletion()
			case "c":
				if m.projectID() != "" {
					m.showDone = !m.showDone
					m.cursor = moveCursor(m.cursor, 0, len(m.visible()))
				}
			case "enter", "e":
				if m.cursor < len(tasks) {
					return m, m.edit(tasks[m.cursor])
				}
			case " ":
				if m.cursor >= len(tasks) || (!m.right && tasks[m.cursor].Status != "done") {
					return m, nil
				}
				selected := tasks[m.cursor]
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
	left := []string{muted.Render("VIEWS")}
	names := []string{"Inbox", "Today", "All Open", "Completed", "────────"}
	for _, p := range m.activeProjects() {
		names = append(names, safeText(p.Name))
	}
	selected := m.side
	if selected >= firstProject {
		selected++
	}
	for i := startRow(selected, rows); i < min(len(names), startRow(selected, rows)+rows); i++ {
		left = append(left, row(names[i], i, selected, lw))
	}
	projects := map[string]string{}
	for _, p := range m.projects {
		projects[p.ID] = safeText(p.Name)
	}
	right := []string{muted.Render("OPEN TASKS")}
	id := m.projectID()
	switch {
	case id != "":
		right = []string{accent.Render(clip(projects[id], rw)), muted.Render(clip(m.projectProgress(id, rw), rw))}
		rows--
	case m.side == completedView:
		right[0] = muted.Render("COMPLETED")
	}
	tasks := m.visible()
	if len(tasks) == 0 {
		right = append(right, muted.Render("No tasks"))
	}
	today := time.Now().Format(time.DateOnly)
	for i := startRow(m.cursor, rows); i < min(len(tasks), startRow(m.cursor, rows)+rows); i++ {
		t := tasks[i]
		metadata := ""
		if t.DueDate != "" {
			style := muted
			if t.DueDate < today {
				style = accent
			}
			metadata = "  " + style.Render(safeText(t.DueDate))
		}
		if name := projects[t.ProjectID]; name != "" && (m.side >= 1 && m.side <= completedView) {
			metadata += "  " + muted.Render("["+clip(name, max(1, rw/4))+"]")
		}
		checkbox := "[ ] "
		if t.Status == "done" {
			checkbox = "[x] "
		}
		if metadataValue[string](t.Metadata, "notes") != "" {
			checkbox += muted.Render("≡ ")
		}
		title := checkbox + safeText(t.Title)
		if lipWidth(metadata)+8 < rw {
			title = clip(title, rw-2-lipWidth(metadata)) + metadata
		}
		right = append(right, row(title, i, m.cursor, rw))
	}
	content := strings.Join(right, "\n")
	if m.modal != nil {
		content = m.modal.view(rw)
	}
	return m.draw(strings.Join(left, "\n"), content, "Tab · j/k · Space check · e notes · u undo · c project done · a add · p project · m move · r refresh · q quit")
}
