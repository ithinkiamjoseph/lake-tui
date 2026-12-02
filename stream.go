package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type streamCommentSaved struct {
	comment streamComment
	err     error
}

type streamModel struct {
	frame
	api       *client
	local     *time.Location
	days      []streamDay
	day, item int
	scroll    int
	hideDays  bool
	detail    bool
	detailTop int
	editing   bool
	input     textinput.Model
}

func newStream(c *client) *streamModel {
	input := textinput.New()
	input.Prompt = "Note › "
	input.PromptStyle = accent
	return &streamModel{
		frame: frame{busy: true, status: "Loading stream…"},
		api:   c, local: time.Local, input: input,
	}
}

func (m *streamModel) Init() tea.Cmd { return m.load() }

func (m *streamModel) load() tea.Cmd {
	api, local := m.api, m.local
	return func() tea.Msg { return api.loadStream(local) }
}

func (m *streamModel) selected() *streamItem {
	if len(m.days) == 0 {
		return nil
	}
	return &m.days[m.day].items[m.item]
}

func (m *streamModel) applyLoad(msg streamLoaded) {
	m.busy = false
	if msg.err != nil {
		m.status = msg.err.Error()
		return
	}
	var date, key string
	if item := m.selected(); item != nil {
		date, key = m.days[m.day].date, item.key
	}
	wasDetail := m.detail
	m.days = msg.days
	m.day, m.item, m.scroll = 0, 0, 0
	m.detail, m.detailTop = false, 0
	if i := slices.IndexFunc(m.days, func(day streamDay) bool { return day.date == date }); i >= 0 {
		m.day = i
		if j := slices.IndexFunc(m.days[i].items, func(item streamItem) bool { return item.key == key }); j >= 0 {
			m.item = j
			m.detail = wasDetail
		}
	}
	var warnings []string
	if msg.commentErr != nil {
		warnings = append(warnings, "Comments unavailable · "+msg.commentErr.Error())
	}
	if msg.taskErr != nil {
		warnings = append(warnings, "Task history unavailable")
	}
	m.status = strings.Join(warnings, " · ")
}

func (m *streamModel) saveComment() tea.Cmd {
	body := strings.TrimSpace(m.input.Value())
	item := m.selected()
	if body == "" || item == nil || item.inboxID == "" {
		return nil
	}
	inboxID := item.inboxID
	payload := map[string]any{
		"inbox_item_id": inboxID, "author_type": "user", "author_name": "user", "body": body,
	}
	api := m.api
	m.busy, m.status = true, "Saving note…"
	m.input.Blur()
	return func() tea.Msg {
		if err := api.change(streamCommentsTable, "", payload); err != nil {
			return streamCommentSaved{err: err}
		}
		return streamCommentSaved{comment: streamComment{InboxItemID: inboxID, AuthorName: "user", Body: body}}
	}
}

func (m *streamModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.Width = max(1, m.width-8)
	case streamLoaded:
		m.applyLoad(msg)
	case streamCommentSaved:
		m.busy = false
		m.status = resultStatus(msg.err, "Note added")
		if msg.err != nil {
			return m, m.input.Focus()
		}
		if item := m.selected(); item != nil && item.inboxID == msg.comment.InboxItemID {
			item.comments = append(item.comments, msg.comment)
		}
		m.editing = false
		m.input.Reset()
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if !m.editing && msg.String() == "q" {
			return m, tea.Quit
		}
		if m.busy {
			return m, nil
		}
		if m.editing {
			switch msg.String() {
			case "esc":
				m.editing = false
				m.input.Blur()
				m.input.Reset()
				m.status = ""
				return m, nil
			case "enter":
				return m, m.saveComment()
			}
			break
		}
		if m.detail {
			switch msg.String() {
			case "esc", "enter":
				m.detail = false
				return m, nil
			case "up", "down", "j", "k", "pgup", "pgdown", "home", "end":
				width, rows := m.detailSize()
				last := max(0, len(streamItemLines(*m.selected(), m.local, width, true, true))-rows)
				top := min(m.detailTop, last)
				switch msg.String() {
				case "pgup":
					top -= max(1, rows-1)
				case "pgdown":
					top += max(1, rows-1)
				case "home":
					top = 0
				case "end":
					top = last
				default:
					top += direction(msg.String())
				}
				m.detailTop = min(last, max(0, top))
				return m, nil
			case "n", "c", "r":
				// Use the same note and refresh commands as the timeline.
			default:
				return m, nil
			}
		}

		switch msg.String() {
		case "ctrl+b":
			m.hideDays = !m.hideDays
			if m.hideDays {
				m.right = true
			}
			m.scroll = 0
		case "tab":
			if !m.hideDays {
				m.right = !m.right
				m.scroll = 0
			}
		case "enter":
			if m.right && m.selected() != nil {
				m.detail, m.detailTop = true, 0
			}
			m.right = true
		case "r":
			m.busy, m.status = true, "Refreshing stream…"
			return m, m.load()
		case "n", "c":
			if item := m.selected(); m.right && item != nil && item.inboxID != "" {
				m.editing = true
				m.input.Reset()
				m.status = "Enter save · Esc cancel"
				return m, m.input.Focus()
			}
		case "pgdown", "pgup":
			if m.right {
				_, width, rows := m.streamSize()
				_, _, length := m.timelineLines(width)
				step := max(1, rows-2)
				if msg.String() == "pgup" {
					step = -step
				}
				m.scroll = min(max(0, length-(rows-1)), max(0, m.scroll+step))
			}
		default:
			if delta := direction(msg.String()); delta != 0 && len(m.days) > 0 {
				if m.right {
					m.item = moveCursor(m.item, delta, len(m.days[m.day].items))
				} else {
					next := moveCursor(m.day, delta, len(m.days))
					if next != m.day {
						m.day, m.item = next, 0
					}
				}
				m.scroll = 0
			}
		}
	}
	if m.editing && !m.busy {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func streamItemLines(item streamItem, local *time.Location, width int, selected, showComments bool) []string {
	heading := item.at.In(local).Format("15:04") + "  " + item.category
	var badge string
	if len(item.comments) > 0 {
		noun := "notes"
		if len(item.comments) == 1 {
			noun = "note"
		}
		badge = fmt.Sprintf("[%d %s]", len(item.comments), noun)
		if lipWidth(heading)+lipWidth(badge)+4 <= width {
			heading += "  " + badge
			badge = ""
		}
	}
	style := muted
	cursor := -1
	if selected {
		style, cursor = accent, 0
	}
	first, rest := heading, ""
	if lipWidth(heading) > width-2 {
		first, rest, _ = strings.Cut(heading, "  ")
	}
	lines := []string{row(style.Render(first), 0, cursor, width)}
	appendText := func(prefix, text string, style lipgloss.Style) {
		for _, paragraph := range strings.Split(text, "\n") {
			for _, line := range strings.Split(ansi.Hardwrap(safeText(paragraph), max(1, width-lipWidth(prefix)), true), "\n") {
				lines = append(lines, prefix+style.Render(line))
			}
		}
	}
	if rest != "" {
		appendText("  ", rest, style)
	}
	if badge != "" {
		appendText("  ", badge, muted)
	}
	appendText("  ", item.text, lipgloss.NewStyle())
	if showComments {
		for _, comment := range item.comments {
			label := comment.AuthorName
			if label == "" {
				label = "Note"
			}
			appendText("    ", label+" · "+comment.Body, muted)
		}
	}
	return lines
}

func (m *streamModel) timelineLines(width int) (lines []string, start, length int) {
	if len(m.days) == 0 {
		return []string{"No stream items"}, 0, 0
	}
	for index, item := range m.days[m.day].items {
		selected := index == m.item
		block := streamItemLines(item, m.local, width, selected && m.right, false)
		if selected {
			start, length = len(lines), len(block)
		}
		lines = append(lines, block...)
		if index+1 < len(m.days[m.day].items) {
			lines = append(lines, "")
		}
	}
	return lines, start, length
}

func (m *streamModel) streamSize() (left, right, rows int) {
	left, right, rows = m.sizes()
	if m.hideDays {
		right = max(12, m.width-4)
	}
	// Lip Gloss subtracts horizontal padding from the pane width when wrapping.
	return left - 2, right - 2, rows
}

func (m *streamModel) View() string {
	if m.width < 36 || m.height < 11 {
		return "Lake · enlarge terminal"
	}
	if m.detail {
		return m.detailView()
	}
	lw, rw, rows := m.streamSize()
	today := time.Now().In(m.local).Format(time.DateOnly)
	side := []string{accent.Render("Days")}
	if !m.hideDays {
		start := startRow(m.day, rows)
		for i := start; i < min(start+rows, len(m.days)); i++ {
			day := m.days[i]
			label := fmt.Sprintf("%s %d", day.date, len(day.items))
			if lipWidth(label)+2 > lw {
				style := lipgloss.NewStyle()
				if day.date == today {
					style = accent
				}
				side = append(side, clip(style.Bold(i == m.day).Render(label), lw))
			} else {
				if day.date == today {
					label = accent.Render(label)
				}
				side = append(side, row(label, i, m.day, lw))
			}
		}
	}
	header := "Stream"
	if len(m.days) > 0 {
		header = m.days[m.day].date
	}
	lines, selected, length := m.timelineLines(rw)
	start := max(0, selected+length-rows)
	if length >= rows {
		start = selected + min(m.scroll, length-rows)
	}
	feed := accent.Render(header) + "\n" + strings.Join(lines[start:min(start+rows, len(lines))], "\n")
	footer := "Enter details · Tab pane · j/k move · Ctrl+B days · n/c note · r refresh · " + exitHint("q")
	if length > rows {
		footer = "PgUp/PgDn scroll · " + footer
	}
	if m.editing {
		footer = m.input.View()
	}
	if !m.hideDays {
		return m.draw(strings.Join(side, "\n"), feed, footer)
	}
	return m.drawStreamPane(feed, footer, rw, rows)
}

func (m *streamModel) detailSize() (width, rows int) {
	return max(1, m.width-4), max(1, m.height-6)
}

func (m *streamModel) detailView() string {
	width, rows := m.detailSize()
	item := m.selected()
	lines := streamItemLines(*item, m.local, width, true, true)
	start := min(m.detailTop, max(0, len(lines)-rows))
	header := item.at.In(m.local).Format(time.DateOnly)
	content := accent.Render(header) + "\n" + strings.Join(lines[start:min(start+rows, len(lines))], "\n")
	footer := "Esc/Enter back · ↑/↓ scroll · PgUp/PgDn"
	if item.inboxID != "" {
		footer += " · n/c note"
	}
	if m.editing {
		footer = m.input.View()
	}
	return m.drawStreamPane(content, footer, width, rows)
}

func (m *streamModel) drawStreamPane(content, footer string, width, rows int) string {
	pane := lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(lipgloss.Color("#FE5000")).
		Padding(0, 1).Width(width + 2).Height(rows + 1).Render(content)
	return pane + "\n" + muted.Render(clip(safeText(m.status), m.width)) + "\n" + clip(footer, m.width)
}
