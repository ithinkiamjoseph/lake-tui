package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Links between records are listed under a person, a library item or any
// record. Tab moves into the list, j/k step through it, and Enter opens the
// linked record: in its own view when Lake has one (a note in Notes, a task
// in Tasks), otherwise in the record view below.

// openLink asks the app to show a linked record. plain asks for the record
// view even when the table has a view of its own, because that view couldn't
// find the record.
type openLink struct {
	table, id string
	plain     bool
}

// showRecord tells a view to select one of its records.
type showRecord struct{ table, id string }

func (s showRecord) missing() tea.Cmd {
	return func() tea.Msg { return openLink{s.table, s.id, true} }
}

// linkFocus is the selection in a detail pane's links while they have focus.
// Moving it only highlights a link; Enter opens it.
type linkFocus struct {
	on    bool
	index int
}

// toggle moves focus into the links, or back out. It does nothing when there are none.
func (f *linkFocus) toggle(links []personLink) {
	if f.on || len(links) == 0 {
		f.on = false
		return
	}
	f.on, f.index = true, min(f.index, len(links)-1)
}

// key handles the keys the links take while focused.
func (f *linkFocus) key(name string, links []personLink) (bool, tea.Cmd) {
	if !f.on {
		return false, nil
	}
	switch name {
	case "j", "down", "k", "up":
		f.index = moveCursor(f.index, direction(name), len(links))
	case "esc", "tab", "shift+tab", "h", "left":
		f.on = false
	case "enter", "l", "right":
		if f.index < len(links) {
			l := links[f.index]
			return true, func() tea.Msg { return openLink{table: l.OtherTable, id: l.OtherID} }
		}
	default:
		return false, nil
	}
	return true, nil
}

// selected is the highlighted link, or -1 when the links don't have focus.
func (f linkFocus) selected() int {
	if f.on {
		return f.index
	}
	return -1
}

// scrollFor keeps line at in view in a pane of rows lines that starts at scroll.
func scrollFor(at, scroll, rows int) int {
	if at < 0 {
		return scroll
	}
	if at < scroll {
		return at
	}
	if at > scroll+rows {
		return at - rows
	}
	return scroll
}

// linkList renders links under a heading, newest first, or nothing when
// there are none. With selected ≥ 0 the links have focus: each gets a row
// marker, and at is the line of the selected one.
func linkList(heading string, links []personLink, width, selected int) (lines []string, at int) {
	at = -1
	if len(links) == 0 {
		return nil, at
	}
	lines = []string{"", muted.Render(fmt.Sprintf("%s · %d", heading, len(links)))}
	if selected >= 0 {
		width -= 2
	}
	for i, l := range links {
		kind := linkKinds[l.OtherTable]
		if kind == "" {
			kind = l.OtherTable
		}
		title := strings.TrimSpace(l.OtherTitle)
		if title == "" {
			title = "Untitled"
		}
		var extra []string
		if l.Relation != "mentions" && l.Relation != "related" {
			extra = append(extra, l.Relation)
		}
		if !l.CreatedAt.IsZero() {
			extra = append(extra, l.CreatedAt.Local().Format("Jan 2, 2006"))
		}
		suffix := ""
		if len(extra) > 0 {
			suffix = "  " + muted.Render(strings.Join(extra, " · "))
		}
		label := area.Render(fmt.Sprintf("%-8s", kind))
		room := max(1, width-lipWidth(label)-lipWidth(suffix))
		line := clip(label+clip(safeText(title), room)+suffix, width)
		if selected >= 0 {
			if i == selected {
				at = len(lines)
			}
			line = row(line, i, selected, width+2)
		}
		lines = append(lines, line)
	}
	return lines, at
}

// recordModel shows any record the way lake get prints it: its fields, its
// text, and its links, which open like links anywhere else.
type recordModel struct {
	frame
	api       *client
	table, id string
	record    map[string]any
	links     []personLink
	focus     linkFocus
	scroll    int
	loaded    bool
	err       error
	preview   bool // shown beside another list: no metadata line
}

type recordLoaded struct {
	model  *recordModel
	table  string
	record map[string]any
	links  []recordLink
	err    error
}

func newRecord(c *client, table, id string) *recordModel {
	return &recordModel{frame: frame{busy: true, right: true, status: "Loading…"}, api: c, table: table, id: id, focus: linkFocus{on: true}}
}

func (m *recordModel) Init() tea.Cmd {
	api, table, id := m.api, m.table, m.id
	return func() tea.Msg {
		table, record, links, err := fetchRecord(api, table, id)
		return recordLoaded{m, table, record, links, err}
	}
}

func (m *recordModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case recordLoaded:
		if msg.model != m {
			return m, nil
		}
		m.busy, m.loaded, m.err, m.status = false, true, msg.err, resultStatus(msg.err, "")
		if msg.err == nil {
			m.table, m.record, m.links = msg.table, msg.record, nil
			for _, l := range msg.links {
				m.links = append(m.links, personLink{Relation: l.Relation, OtherTable: l.Table, OtherID: l.ID, OtherTitle: l.Title})
			}
		}
	case agendaChanged:
		if msg.err == nil && msg.table == m.table && msg.id == m.id && m.record != nil {
			raw, _ := m.record["metadata"].(map[string]any)
			if raw == nil {
				raw = map[string]any{}
			}
			if msg.on {
				raw["agenda"] = msg.at
			} else {
				delete(raw, "agenda")
			}
			m.record["metadata"] = raw
		}
		if status := msg.status(m); status != "" {
			m.status = status
		}
	case tea.KeyMsg:
		name := msg.String()
		switch name {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "pgdown", "ctrl+d":
			m.scroll += max(1, m.height/2)
		case "pgup", "ctrl+u":
			m.scroll = max(0, m.scroll-max(1, m.height/2))
		case "r":
			m.busy, m.status = true, "Refreshing…"
			return m, m.Init()
		case agendaKey:
			if m.record != nil {
				m.status = "Saving…"
				return m, toggleAgenda(m.api, m, m.table, m.id, m.metadata())
			}
		case "j", "down", "k", "up", "enter", "l", "right":
			m.focus.on = true
			_, cmd := m.focus.key(name, m.links)
			return m, cmd
		}
	}
	return m, nil
}

func (m *recordModel) title() string {
	for _, key := range []string{"title", "name"} {
		if s, ok := m.record[key].(string); ok && strings.TrimSpace(s) != "" {
			return oneLine(s)
		}
	}
	return "Untitled"
}

// panes renders the record: its kind, title and fields for the left pane,
// and its text and links for the right. at is the line of the selected link.
func (m *recordModel) panes(lw, rw int) (left, right []string, at int) {
	kind := linkKinds[m.table]
	if kind == "" {
		kind = tableLabel(m.table)
	}
	left = []string{muted.Render(strings.ToUpper(kind))}
	at = -1
	if m.record != nil {
		// The fields, as lake get prints them, without the title line or the body.
		var out bytes.Buffer
		fields := map[string]any{}
		for key, value := range m.record {
			if !slices.Contains(bodyFields, key) && !(m.preview && key == "metadata") {
				fields[key] = value
			}
		}
		printRecord(&out, m.table, fields, nil)
		left = append(left, agendaPrefix(m.metadata())+accent.Bold(true).Render(clip(m.title(), lw)), "")
		for _, line := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n")[2:] {
			key, value, _ := strings.Cut(line, ": ")
			left = append(left, wrapText(area.Render(key)+" "+value, lw)...)
		}
		for _, key := range bodyFields {
			if s, ok := m.record[key].(string); ok && strings.TrimSpace(s) != "" {
				if len(right) > 0 {
					right = append(right, "")
				}
				right = append(right, muted.Render(strings.ToUpper(key)))
				code := false
				for _, line := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
					fence := strings.HasPrefix(strings.TrimSpace(line), "```")
					right = append(right, renderMarkdownLine(line, rw, code || fence)...)
					if fence {
						code = !code
					}
				}
			}
		}
		links, linkAt := linkList("LINKS", m.links, rw, m.focus.selected())
		if linkAt >= 0 {
			at = len(right) + linkAt
		}
		right = append(right, links...)
		if len(right) == 0 {
			right = []string{muted.Render("No text or links")}
		}
	} else if m.err != nil {
		left = append(left, muted.Render(clip("Couldn't load "+m.id, lw)))
	}
	return left, right, at
}

// metadata is the record's metadata, as the views keep it.
func (m *recordModel) metadata() metadata {
	md := metadata{}
	if raw, ok := m.record["metadata"].(map[string]any); ok {
		for key, value := range raw {
			md = metadataWith(md, key, value)
		}
	}
	return md
}

func (m *recordModel) View() string {
	lw, rw, rows := m.sizes()
	left, right, at := m.panes(lw, rw-2)
	if len(left) > rows+1 {
		left = left[:rows+1]
	}
	m.scroll = scrollFor(at, m.scroll, rows)
	m.scroll = min(m.scroll, max(0, len(right)-rows-1))
	right = right[min(m.scroll, len(right)):]
	if len(right) > rows+1 {
		right = right[:rows+1]
	}
	footer := "j/k links · Enter open · * agenda · PgDn scroll · r refresh · " + exitHint("q")
	return m.draw(strings.Join(left, "\n"), strings.Join(right, "\n"), footer)
}
