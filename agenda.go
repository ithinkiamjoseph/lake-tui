package main

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// On the Agenda is a short list of what matters most right now, across
// everything in Lake: a task, a note, a person, an event. * puts the selected
// record on the agenda, or takes it off, in any view. The mark is the time it
// was added, kept in the record's metadata.agenda, so no table needs a new
// column; the Agenda view lists every record that has one, oldest first.

const agendaKey = "*"

var agendaMark = accent.Render("◆")

func onAgenda(md metadata) bool { return metadataValue[string](md, "agenda") != "" }

// agendaPrefix marks a title on the agenda.
func agendaPrefix(md metadata) string {
	if onAgenda(md) {
		return agendaMark + " "
	}
	return ""
}

// agendaChanged reports a record put on the agenda or taken off. Every open
// view hears it and updates its copy; by is the view that asked.
type agendaChanged struct {
	table, id string
	on        bool
	at        string // when it was added, if on
	by        any
	err       error
}

// toggleAgenda puts a record on the agenda, or takes it off when it's on.
func toggleAgenda(c *client, by any, table, id string, md metadata) tea.Cmd {
	on := !onAgenda(md)
	return func() tea.Msg {
		var value any // null takes it off
		at := ""
		if on {
			at = time.Now().UTC().Format(time.RFC3339)
			value = at
		}
		err := mergeMetadata(c, table, id, map[string]any{"agenda": value})
		return agendaChanged{table, id, on, at, by, err}
	}
}

// apply updates a record's metadata when msg is about it.
func (msg agendaChanged) apply(table, id string, md *metadata) {
	if msg.err != nil || msg.table != table || msg.id != id {
		return
	}
	if msg.on {
		*md = metadataWith(*md, "agenda", msg.at)
	} else {
		*md = metadataWith[any](*md, "agenda", nil)
	}
}

// status is the line for the view that asked, or "" for the others.
func (msg agendaChanged) status(self any) string {
	if msg.by != self {
		return ""
	}
	return resultStatus(msg.err, map[bool]string{true: "On the agenda", false: "Off the agenda"}[msg.on])
}

type agendaItem struct {
	table, id, title string
	added            time.Time
	done             bool
	when             string // a due date or start time, when there is one
}

// agendaTables are the tables a record on the agenda can come from.
var agendaTables = []struct{ table, columns string }{
	{"tasks", "id,title,status,do_date,due_date,metadata"},
	{"projects", "id,name,status,metadata"},
	{"notes", "id,title,metadata"},
	{"calendar_events", "id,title,start_time,all_day,metadata"},
	{"people", "id,name,metadata"},
	{"library", "id,title,metadata"},
	{"entries", "id,title,metadata"},
	{"places", "id,name,metadata"},
	{"records", "id,title,metadata"},
}

type agendaRow struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Name     string     `json:"name"`
	Status   string     `json:"status"`
	DoDate   string     `json:"do_date"`
	DueDate  string     `json:"due_date"`
	Start    *time.Time `json:"start_time"`
	AllDay   bool       `json:"all_day"`
	Metadata metadata   `json:"metadata"`
}

// loadAgenda lists every record on the agenda. A table that fails to load
// is reported, and the others are still listed.
func loadAgenda(c *client) ([]agendaItem, error) {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		items []agendaItem
		first error
	)
	today := dateOf(time.Now()).Format(time.DateOnly)
	for _, t := range agendaTables {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := listRows[agendaRow](c, t.table, t.columns, "id.asc", url.Values{"metadata->>agenda": {"not.is.null"}})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if first == nil {
					first = fmt.Errorf("%s: %w", tableLabel(t.table), err)
				}
				return
			}
			for _, r := range rows {
				item := agendaItem{table: t.table, id: r.ID, title: cmp.Or(strings.TrimSpace(r.Title), strings.TrimSpace(r.Name), "Untitled")}
				item.added, _ = time.Parse(time.RFC3339, metadataValue[string](r.Metadata, "agenda"))
				switch t.table {
				case "tasks":
					item.done = r.Status == "done"
					if r.DueDate != "" {
						item.when = "due " + dayDescription(r.DueDate, today)
					} else if r.DoDate != "" {
						item.when = dayDescription(r.DoDate, today)
					}
				case "projects":
					item.done = r.Status == "completed" || r.Status == "done"
				case "calendar_events":
					if r.Start != nil {
						item.when = r.Start.Local().Format("Mon Jan 2")
						if !r.AllDay {
							item.when += " " + clock(*r.Start)
						}
					}
				}
				items = append(items, item)
			}
		}()
	}
	wg.Wait()
	slices.SortStableFunc(items, func(a, b agendaItem) int {
		if a.done != b.done {
			if a.done {
				return 1
			}
			return -1
		}
		return cmp.Or(a.added.Compare(b.added), strings.Compare(a.id, b.id))
	})
	return items, first
}

type agendaLoaded struct {
	items []agendaItem
	err   error
}

type agendaModel struct {
	frame
	api      *client
	items    []agendaItem
	cursor   int
	loaded   bool
	previews map[string]*recordModel // by table/id, cleared on each load
	scroll   int
}

func newAgenda(c *client) *agendaModel {
	return &agendaModel{frame: frame{busy: true, borderless: true, status: "Loading…"}, api: c}
}

func (m *agendaModel) Init() tea.Cmd { return m.load() }

func (m *agendaModel) load() tea.Cmd {
	api := m.api
	return func() tea.Msg {
		items, err := loadAgenda(api)
		return agendaLoaded{items, err}
	}
}

func (m *agendaModel) selected() (agendaItem, bool) {
	if m.cursor < len(m.items) {
		return m.items[m.cursor], true
	}
	return agendaItem{}, false
}

// preview starts loading the selected record for the right pane.
func (m *agendaModel) preview() tea.Cmd {
	it, ok := m.selected()
	if !ok {
		return nil
	}
	key := it.table + "/" + it.id
	if m.previews == nil {
		m.previews = map[string]*recordModel{}
	}
	if _, ok := m.previews[key]; ok {
		return nil
	}
	r := newRecord(m.api, it.table, it.id)
	r.focus.on, r.preview = false, true
	m.previews[key] = r
	return r.Init()
}

func (m *agendaModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case agendaLoaded:
		m.busy, m.loaded = false, true
		m.status = resultStatus(msg.err, "")
		if msg.err == nil || len(msg.items) > 0 {
			m.items = msg.items
		}
		m.cursor = moveCursor(m.cursor, 0, len(m.items))
		m.previews, m.scroll = nil, 0
		return m, m.preview()
	case recordLoaded:
		for _, r := range m.previews {
			if r == msg.model {
				r.Update(msg)
			}
		}
	case agendaChanged:
		if status := msg.status(m); status != "" {
			m.status = status
		}
		return m, m.load()
	case tea.KeyMsg:
		name := msg.String()
		switch name {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "j", "down", "k", "up":
			if next := moveCursor(m.cursor, direction(name), len(m.items)); next != m.cursor {
				m.cursor, m.scroll = next, 0
				return m, m.preview()
			}
		case "pgdown", "ctrl+d":
			m.scroll += max(1, m.height/2)
		case "pgup", "ctrl+u":
			m.scroll = max(0, m.scroll-max(1, m.height/2))
		case "enter", "l", "right":
			if it, ok := m.selected(); ok {
				return m, func() tea.Msg { return openLink{table: it.table, id: it.id} }
			}
		case agendaKey:
			if it, ok := m.selected(); ok {
				// Everything listed here is on the agenda, so this takes it off.
				m.items = slices.Delete(m.items, m.cursor, m.cursor+1)
				m.cursor = moveCursor(m.cursor, 0, len(m.items))
				m.busy, m.status = true, "Taking "+safeText(it.title)+" off the agenda…"
				on := metadataWith(metadata{}, "agenda", "on")
				return m, tea.Batch(toggleAgenda(m.api, m, it.table, it.id, on), m.preview())
			}
		case "r":
			m.busy, m.status = true, "Refreshing…"
			return m, m.load()
		}
	}
	return m, nil
}

func (m *agendaModel) View() string {
	lw, rw, rows := m.sizes()
	left := []string{muted.Render(fmt.Sprintf("ON THE AGENDA · %d", len(m.items))), ""}
	var right []string
	if len(m.items) == 0 && m.loaded {
		left = append(left, muted.Render("Nothing on the agenda"))
		right = wrapText(muted.Render("Press * on a task, note, person, event or library item to put it on the agenda. It stays here until you press * again."), rw-2)
	}
	start := 0
	if m.cursor > rows-3 {
		start = m.cursor - (rows - 3)
	}
	for i := start; i < len(m.items) && len(left) <= rows; i++ {
		it := m.items[i]
		kind := cmp.Or(linkKinds[it.table], tableLabel(it.table))
		title := safeText(it.title)
		if it.done {
			title = muted.Render("✓ " + title)
		}
		label := area.Render(fmt.Sprintf("%-8s", kind))
		suffix := ""
		if it.when != "" {
			suffix = "  " + muted.Render(it.when)
		}
		width := lw - 2
		room := max(1, width-lipWidth(label)-lipWidth(suffix))
		left = append(left, row(clip(label+clip(title, room)+suffix, width), i, m.cursor, lw))
	}
	if it, ok := m.selected(); ok {
		if r := m.previews[it.table+"/"+it.id]; r != nil && r.record != nil {
			fields, body, _ := r.panes(rw-2, rw-2)
			right = append(fields, "")
			right = append(right, body...)
		} else if r != nil && r.err != nil {
			right = []string{muted.Render(clip("Couldn't load · "+safeText(r.err.Error()), rw-2))}
		} else {
			right = []string{muted.Render("Loading…")}
		}
	}
	m.scroll = min(m.scroll, max(0, len(right)-rows-1))
	right = right[min(m.scroll, len(right)):]
	if len(right) > rows+1 {
		right = right[:rows+1]
	}
	footer := "j/k · Enter open · * take off the agenda · PgDn scroll · r refresh · " + exitHint("q")
	return m.draw(strings.Join(left, "\n"), strings.Join(right, "\n"), footer)
}
