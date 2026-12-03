package main

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// A task's detail screen: everything about one task, each part editable,
// with its comments. Reminders are metadata.remind_at, which the
// send-reminders edge function pushes to the phone once it passes.

var importantMark = lipgloss.NewStyle().Foreground(lipgloss.Color("#E5484D")).Bold(true).Render("!")

// Priority 1 is important, as the tasks web app sorts and labels it (P1).
func (t task) important() bool { return t.Priority == 1 }

// titlePrefix is the red ! for important tasks, then the agenda mark.
func (t task) titlePrefix() string {
	prefix := agendaPrefix(t.Metadata)
	if t.important() {
		prefix = importantMark + " " + prefix
	}
	return prefix
}

func (t task) remindAt() (time.Time, bool) {
	at, err := time.Parse(time.RFC3339, metadataValue[string](t.Metadata, "remind_at"))
	return at, err == nil
}

// reminderSent reports whether send-reminders already pushed the current reminder.
func (t task) reminderSent() bool {
	at, ok := t.remindAt()
	sent, err := time.Parse(time.RFC3339, metadataValue[string](t.Metadata, "reminded_at"))
	return ok && err == nil && !sent.Before(at)
}

// pendingReminder is the reminder still to come, if any.
func (t task) pendingReminder() (time.Time, bool) {
	at, ok := t.remindAt()
	return at, ok && !t.reminderSent() && t.Status != "done"
}

// reminderLabel reads like "Fri Dec 4, 9am" or "today 2:30pm".
func reminderLabel(at time.Time, now time.Time) string {
	day := dateOf(at)
	switch today := dateOf(now); {
	case day.Equal(today):
		return "today " + clock(at)
	case day.Equal(today.AddDate(0, 0, 1)):
		return "tomorrow " + clock(at)
	case day.Year() != today.Year():
		return at.In(time.Local).Format("Mon Jan 2 2006, ") + clock(at)
	}
	return at.In(time.Local).Format("Mon Jan 2, ") + clock(at)
}

// parseRemind reads +2h, 9am, fri 2pm, tomorrow 8:30am, 12-24 or 2026-12-24 14:00.
// A date alone means 9am; a time alone means its next occurrence.
func parseRemind(input string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return time.Time{}, nil
	}
	if rest, ok := strings.CutPrefix(s, "+"); ok {
		d, err := time.ParseDuration(rest)
		if err != nil || d <= 0 {
			return time.Time{}, errors.New("write a delay like +30m or +2h")
		}
		return now.Add(d).Truncate(time.Minute), nil
	}
	fields := strings.Fields(s)
	datePart, hour, minute := s, 9, 0
	hasTime := false
	// The time is the last word, or the last two when written "9 am".
	for n := min(2, len(fields)); n >= 1 && !hasTime; n-- {
		if h, m, err := parseClock(strings.Join(fields[len(fields)-n:], " ")); err == nil {
			datePart, hour, minute, hasTime = strings.Join(fields[:len(fields)-n], " "), h, m, true
		}
	}
	at := func(date time.Time) time.Time {
		return time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, time.Local)
	}
	if datePart == "" {
		when := at(dateOf(now))
		if !when.After(now) {
			when = when.AddDate(0, 0, 1)
		}
		return when, nil
	}
	date, err := parseDay(datePart, now)
	if err != nil || date == "" {
		return time.Time{}, errors.New("try fri 9am, tomorrow 2pm, 12-24 8am or +2h")
	}
	day, _ := time.ParseInLocation(time.DateOnly, date, time.Local)
	when := at(day)
	if !when.After(now) {
		return time.Time{}, errors.New("that time has already passed")
	}
	return when, nil
}

// areaChoices are every combination of Lake's areas, for the ←/→ picker.
var areaChoices = [][]string{
	{}, {"personal"}, {"homelife"}, {"perimeter"},
	{"personal", "homelife"}, {"personal", "perimeter"}, {"homelife", "perimeter"},
	{"personal", "homelife", "perimeter"},
}

func areaChoiceLabels() []string {
	labels := make([]string, len(areaChoices))
	for i, c := range areaChoices {
		if len(c) == 0 {
			labels[i] = "No area"
			continue
		}
		labels[i] = areaHeading(task{Areas: c})
	}
	return labels
}

func areaChoiceIndex(areas []string) int {
	for i, c := range areaChoices {
		if len(c) == len(areas) && !slices.ContainsFunc(areas, func(a string) bool { return !slices.Contains(c, a) }) {
			return i
		}
	}
	return 0
}

type taskComment struct {
	ID        string    `json:"id"`
	Body      string    `json:"body"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
}

type taskCommentsLoaded struct {
	taskID   string
	comments []taskComment
	err      error
}

func (m *tasksModel) loadComments(id string) tea.Cmd {
	api := m.api
	return func() tea.Msg {
		query := url.Values{"task_id": {"eq." + id}, "deleted_at": {"is.null"}, "select": {"id,body,source,created_at"}, "order": {"created_at.asc,id.asc"}}
		var comments []taskComment
		_, err := api.rest(http.MethodGet, "task_comments", query, "", nil, &comments)
		return taskCommentsLoaded{id, comments, err}
	}
}

// detailTask is the task whose detail screen is open.
func (m *tasksModel) detailTask() (task, bool) {
	i := slices.IndexFunc(m.tasks, func(t task) bool { return t.ID == m.detail })
	if m.detail == "" || i < 0 {
		return task{}, false
	}
	return m.tasks[i], true
}

// target is the task an edit applies to: the open detail, or the list selection.
func (m *tasksModel) target() (task, bool) {
	if m.detail != "" {
		return m.detailTask()
	}
	return m.current()
}

func (m *tasksModel) openDetail(t task) tea.Cmd {
	m.detail, m.right, m.comments, m.detailScroll = t.ID, true, nil, 0
	m.commentsErr = ""
	return m.loadComments(t.ID)
}

// field opens a one-line form prefilled with a value.
func (m *tasksModel) field(kind, title, label, value, hint string) tea.Cmd {
	m.modal = newForm(kind, title, nil, label)
	m.modal.fields[0].SetValue(value)
	m.modal.fields[0].CursorEnd()
	m.modal.hint = hint
	return textBlink()
}

func (m *tasksModel) editAreas(t task) {
	m.modal = newForm("areas", "Areas · "+safeText(t.Title), areaChoiceLabels())
	m.modal.choice = areaChoiceIndex(t.Areas)
	m.modal.hint = "←/→ choose · Enter save · Esc cancel"
}

func (m *tasksModel) toggleImportant(t task) tea.Cmd {
	priority, action := 1, "Marked important"
	if t.important() {
		priority, action = 2, "No longer important"
	}
	if i := slices.IndexFunc(m.tasks, func(x task) bool { return x.ID == t.ID }); i >= 0 {
		m.tasks[i].Priority = priority
	}
	m.cursor = moveCursor(m.cursor, 0, len(m.rows())) // unmarked, it leaves Important
	return m.write("tasks", t.ID, map[string]any{"priority": priority}, action)
}

// detailKey handles keys on the detail screen; unhandled keys fall through to the list.
func (m *tasksModel) detailKey(name string) (bool, tea.Cmd) {
	t, ok := m.detailTask()
	if !ok {
		m.detail = ""
		return false, nil
	}
	switch name {
	case "esc", "h", "left", "backspace":
		m.detail = ""
		return true, nil
	case "pgdown", "ctrl+d", "J":
		m.detailScroll += max(1, m.height/2)
		return true, nil
	case "pgup", "ctrl+u", "K":
		m.detailScroll = max(0, m.detailScroll-max(1, m.height/2))
		return true, nil
	case "j", "k", "down", "up":
		// Step to the next or previous task, skipping headings.
		rows := m.rows()
		for i := m.cursor + direction(name); i >= 0 && i < len(rows); i += direction(name) {
			if rows[i].heading < 0 {
				m.cursor = i
				return true, m.openDetail(rows[i].task)
			}
		}
		return true, nil
	}
	if m.busy {
		return name != "q" && name != "tab", nil
	}
	switch name {
	case "t":
		return true, m.field("title", "Title", "Title", t.Title, "Enter save · Esc cancel")
	case "s":
		return true, m.field("when", "When · "+safeText(t.Title), "When", t.DoDate, "today · tom · fri · +3 · 12-25 · empty clears · Enter save")
	case "d":
		return true, m.field("due", "Due date · "+safeText(t.Title), "Due", t.DueDate, "today · tom · fri · +3 · +2w · 12-25 · empty clears · Enter save")
	case "r":
		value := ""
		if at, ok := t.remindAt(); ok && !t.reminderSent() {
			value = at.In(time.Local).Format(time.DateOnly) + " " + clock(at)
		}
		return true, m.field("remind", "Reminder · "+safeText(t.Title), "Remind", value, "fri 9am · tomorrow 2pm · 8:30am · +2h · empty clears · pushes to your phone")
	case "!":
		return true, m.toggleImportant(t)
	case agendaKey:
		m.status = "Saving…"
		return true, toggleAgenda(m.api, m, "tasks", t.ID, t.Metadata)
	case "A":
		m.editAreas(t)
		return true, nil
	case "c":
		return true, m.field("comment", "Comment · "+safeText(t.Title), "Comment", "", "Enter add · Esc cancel")
	case "e", "enter":
		return true, m.edit(t)
	}
	return false, nil
}

// submitDetail saves the detail screen's forms (and the list's area picker).
func (m *tasksModel) submitDetail(f *form, t task) (bool, tea.Cmd) {
	value := strings.TrimSpace(f.fields0())
	switch f.kind {
	case "title":
		if value == "" {
			f.message = "Enter a title."
			return true, nil
		}
		return true, m.write("tasks", t.ID, map[string]any{"title": value}, "Title saved")
	case "when":
		date, err := parseDay(value, time.Now())
		if err != nil {
			f.message = "Unknown date: " + err.Error()
			return true, nil
		}
		action := "Scheduled " + date
		if date == "" {
			action = "Schedule cleared"
		}
		return true, m.write("tasks", t.ID, map[string]any{"do_date": optional(date)}, action)
	case "remind":
		at, err := parseRemind(value, time.Now())
		if err != nil {
			f.message = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
			return true, nil
		}
		stored, action := "", "Reminder cleared"
		if !at.IsZero() {
			stored, action = at.Format(time.RFC3339), "Reminder set for "+reminderLabel(at, time.Now())
		}
		api := m.api
		return true, m.run(action, func() error { return updateMetadata(api, "tasks", t.ID, "remind_at", stored) })
	case "areas":
		areas := areaChoices[f.choice]
		return true, m.write("tasks", t.ID, map[string]any{"areas": areas}, "Areas: "+f.choices[f.choice])
	case "comment":
		if value == "" {
			f.message = "Write a comment."
			return true, nil
		}
		m.modal, m.busy, m.status = nil, true, "Saving…"
		api := m.api
		return true, func() tea.Msg {
			_, err := api.rest(http.MethodPost, "task_comments", url.Values{}, "return=minimal",
				map[string]any{"task_id": t.ID, "body": value, "source": "manual"}, nil)
			return taskChanged{err: err, action: "Comment added"}
		}
	}
	return false, nil
}

func (f *form) fields0() string {
	if len(f.fields) == 0 {
		return ""
	}
	return f.fields[0].Value()
}

func (m *tasksModel) detailLines(t task, width int) []string {
	now := time.Now()
	today := now.Format(time.DateOnly)
	box := "[ ] "
	if t.Status == "done" {
		box = "[x] "
	}
	lines := []string{t.titlePrefix() + accent.Bold(true).Render(clip(safeText(t.Title), width-6))}
	var where []string
	where = append(where, box+strings.ReplaceAll(t.Status, "_", " "))
	if p := m.project(t.ProjectID); p.Name != "" {
		place := p.Name
		if h := t.heading(); h != "" && slices.Contains(p.headings(), h) {
			place += " › " + h
		}
		where = append(where, place)
	} else {
		where = append(where, "Inbox")
	}
	lines = append(lines, muted.Render(clip(safeText(strings.Join(where, " · ")), width)), "")

	field := func(label, value string) {
		text := muted.Render("—")
		if value != "" {
			text = value
		}
		lines = append(lines, clip(area.Render(fmt.Sprintf("%-11s", label))+text, width))
	}
	areas := areaHeading(t)
	field("Areas", safeText(areas))
	when := ""
	if t.DoDate != "" {
		when = dayDescription(t.DoDate, today)
	}
	field("When", when)
	due := ""
	if t.DueDate != "" {
		due = dayDescription(t.DueDate, today)
		if t.DueDate < today && t.Status != "done" {
			due = accent.Render(due)
		}
	}
	field("Due", due)
	reminder := ""
	if at, ok := t.remindAt(); ok {
		reminder = reminderLabel(at, now)
		switch {
		case t.reminderSent():
			reminder = muted.Render(reminder + " · sent")
		case at.Before(now.Add(-24 * time.Hour)):
			reminder = muted.Render(reminder + " · missed")
		default:
			reminder += muted.Render(" · will push to your phone")
		}
	}
	field("Reminder", reminder)
	important := ""
	if t.important() {
		important = importantMark + " yes"
	}
	field("Important", important)
	agenda := ""
	if onAgenda(t.Metadata) {
		agenda = agendaMark + " yes"
	}
	field("Agenda", agenda)

	lines = append(lines, "", muted.Render("NOTES"))
	notes := strings.TrimRight(metadataValue[string](t.Metadata, "notes"), "\n")
	if strings.TrimSpace(notes) == "" {
		lines = append(lines, muted.Render("No notes · e to write some"))
	} else {
		code := false
		for _, line := range strings.Split(notes, "\n") {
			fence := strings.HasPrefix(strings.TrimSpace(line), "```")
			lines = append(lines, renderMarkdownLine(line, width, code || fence)...)
			if fence {
				code = !code
			}
		}
	}

	lines = append(lines, "", muted.Render(fmt.Sprintf("COMMENTS · %d", len(m.comments))))
	switch {
	case m.commentsErr != "":
		lines = append(lines, accent.Render(clip("Error · "+m.commentsErr, width)))
	case m.comments == nil:
		lines = append(lines, muted.Render("Loading…"))
	case len(m.comments) == 0:
		lines = append(lines, muted.Render("No comments · c to add one"))
	}
	for _, c := range m.comments {
		stamp := c.CreatedAt.In(time.Local).Format("Jan 2") + " " + clock(c.CreatedAt)
		if c.Source != "" && c.Source != "manual" {
			stamp += " · " + c.Source
		}
		lines = append(lines, muted.Render(stamp))
		for _, line := range strings.Split(ansi.Wrap(safeText(strings.TrimSpace(c.Body)), max(10, width-2), ""), "\n") {
			lines = append(lines, "  "+line)
		}
	}
	return lines
}

// dayDescription reads a YYYY-MM-DD date as "Fri Dec 4 · in 2 days".
func dayDescription(date, today string) string {
	d, err := time.ParseInLocation(time.DateOnly, date, time.Local)
	t, err2 := time.ParseInLocation(time.DateOnly, today, time.Local)
	if err != nil || err2 != nil {
		return date
	}
	days := int(math.Round(d.Sub(t).Hours() / 24))
	label := d.Format("Mon Jan 2")
	if d.Year() != t.Year() {
		label = d.Format("Mon Jan 2 2006")
	}
	switch {
	case days == 0:
		return label + " · today"
	case days == 1:
		return label + " · tomorrow"
	case days == -1:
		return label + " · yesterday"
	case days > 1:
		return fmt.Sprintf("%s · in %d days", label, days)
	}
	return fmt.Sprintf("%s · %d days ago", label, -days)
}
