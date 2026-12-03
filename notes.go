package main

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const noteColumns = "id,title,content,note_type,areas,topics,project_id,tags,metadata,created_at,updated_at"
const noteOrder = "updated_at.desc,id.asc"
const noteSaveDelay = 1500 * time.Millisecond

type note struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Type      string    `json:"note_type"`
	Areas     []string  `json:"areas"`
	Topics    []string  `json:"topics"`
	ProjectID *string   `json:"project_id"`
	Tags      []string  `json:"tags"`
	Metadata  metadata  `json:"metadata"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (n note) pinned() bool      { return metadataValue[bool](n.Metadata, "pinned") }
func (n note) dailyDate() string { return metadataValue[string](n.Metadata, "daily_date") }

func autoNoteTitle(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimLeftFunc(line, unicode.IsSpace)
		if rest := strings.TrimLeft(line, "#"); len(rest) < len(line) && strings.TrimLeftFunc(rest, unicode.IsSpace) != rest {
			line = rest
		}
		line = strings.TrimSpace(line)
		if line != "" {
			chars := []rune(line)
			return strings.TrimSpace(string(chars[:min(len(chars), 60)]))
		}
	}
	return ""
}

func scratchNoteBody(title, content string, meta metadata) map[string]any {
	return map[string]any{
		"title": title, "content": content, "note_type": "scratch", "visibility": "private",
		"areas": []string{"personal"}, "metadata": meta,
	}
}

func (c *client) insertNote(body map[string]any) (note, error) {
	var rows []note
	_, err := c.rest(http.MethodPost, "notes", url.Values{"select": {noteColumns}}, "return=representation", body, &rows)
	if err != nil {
		return note{}, err
	}
	if len(rows) != 1 || rows[0].ID == "" {
		return note{}, errors.New("Supabase did not return the created note")
	}
	return rows[0], nil
}

func (c *client) dailyNote(date string) (note, error) {
	query := url.Values{
		"metadata->>daily_date": {"eq." + date},
		"deleted_at":            {"is.null"},
		"select":                {noteColumns},
		"order":                 {"updated_at.desc,id.asc"},
		"limit":                 {"1"},
	}
	var notes []note
	_, err := c.rest(http.MethodGet, "notes", query, "", nil, &notes)
	if err != nil {
		return note{}, err
	}
	if len(notes) > 0 {
		return notes[0], nil
	}
	return c.insertNote(scratchNoteBody(date, "", metadataWith(nil, "daily_date", date)))
}

type noteDraft struct {
	note
	revision, saved, queued uint64
	saving, pinning         bool
	editorFiles             []string
	saveError               string
	// Front matter: what the buffer says, the note's links, and what the block showed.
	front        frontMatter
	related      []noteLink
	shownRelated []string
	shownProject bool
	frontWarning string
}

func (d *noteDraft) dirty() bool {
	return d.revision != d.saved && (d.ID != "" || d.saving || strings.TrimSpace(d.Content) != "")
}

type notesLoaded struct {
	notes    []note
	projects []project
	links    []noteLink
	dailyID  string
	err      error
}
type dailyLoaded struct {
	note note
	err  error
}
type noteSaveTick struct {
	draft    *noteDraft
	revision uint64
}
type noteSaved struct {
	noteSaveTick
	row            note
	plan           frontPlan
	added, removed []noteLink
	err            error
}
type notePinned struct {
	draft  *noteDraft
	pinned bool
	err    error
}
type noteDeleted struct {
	draft *noteDraft
	err   error
}
type noteFiled struct {
	status string
	err    error
}
type editorClosed struct {
	content, path string
	err           error
}

// A flush barrier is used for actions that must wait for persistence.
type noteFlush struct {
	drafts []*noteDraft
	after  func() tea.Cmd
}

type notesModel struct {
	frame
	api                  *client
	notes                []*noteDraft
	projects             []project
	active               *noteDraft
	editor               textarea.Model
	search               textinput.Model
	today                string
	searching, collapsed bool
	confirm              string
	flush                *noteFlush
	filing               bool
	scroll               int
	loaded               bool
	pendingDaily         string
	pendingNote          string // a note to open once notes load
}

func newNotes(c *client) *notesModel {
	search := textinput.New()
	search.Prompt = "/ "
	search.Placeholder = "Search notes"
	editor := textarea.New()
	editor.Prompt = ""
	editor.ShowLineNumbers = false
	editor.MaxHeight = 0
	editor.MaxWidth = 0
	editor.Cursor.Style = accent
	return &notesModel{
		frame: frame{busy: true, right: true, status: "Loading notes…"},
		api:   c, editor: editor, search: search, today: time.Now().Format(time.DateOnly),
	}
}

func (m *notesModel) Init() tea.Cmd {
	api, date := m.api, m.today
	return func() tea.Msg {
		notes, err := listRows[note](api, "notes", noteColumns, noteOrder, nil)
		if err != nil {
			return notesLoaded{err: err}
		}
		loaded := notesLoaded{notes: notes}
		loaded.projects, err = listRows[project](api, "projects", "id,name,status", "name.asc,id.asc", nil)
		if err == nil {
			loaded.links, err = api.noteLinks()
		}
		if err != nil {
			loaded.err = fmt.Errorf("front matter unavailable: %w", err)
		}
		for _, n := range notes {
			if n.dailyDate() == date {
				loaded.dailyID = n.ID
				return loaded
			}
		}
		daily, err := api.dailyNote(date)
		if err == nil {
			loaded.notes = append(loaded.notes, daily)
			loaded.dailyID = daily.ID
		} else {
			loaded.err = err
		}
		return loaded
	}
}

func (m *notesModel) visible() []*noteDraft {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	var visible []*noteDraft
	for _, d := range m.notes {
		if d.ID == "" && !d.dirty() && !d.saving {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(d.Title), query) || strings.Contains(strings.ToLower(d.Content), query) {
			visible = append(visible, d)
		}
	}
	rank := func(d *noteDraft) int {
		switch {
		case d.pinned():
			return 0
		case d.dailyDate() == m.today:
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(visible, func(a, b *noteDraft) int {
		if diff := rank(a) - rank(b); diff != 0 {
			return diff
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	return visible
}

func (m *notesModel) focusEditor() tea.Cmd {
	m.searching = false
	m.search.Blur()
	m.right = true
	return m.editor.Focus()
}

// focusList moves focus from the editor to the notes list, revealing it if hidden.
func (m *notesModel) focusList() {
	m.right, m.collapsed = false, false
	m.editor.Blur()
	m.resize()
}

func (m *notesModel) show(d *noteDraft) {
	if d != m.active {
		m.active = d
		m.scroll = 0
		m.editor.Reset()
		if d != nil {
			m.editor.SetValue(m.frontBuffer(d))
		}
	}
}

func (m *notesModel) switchNote(d *noteDraft) tea.Cmd {
	if d == m.active {
		return nil
	}
	previous := m.active
	cmd := m.save(previous)
	m.show(d)
	if previous != nil && previous.ID == "" && !previous.dirty() && !previous.saving && len(previous.editorFiles) == 0 {
		m.notes = slices.DeleteFunc(m.notes, func(d *noteDraft) bool { return d == previous })
	}
	return cmd
}

func (m *notesModel) newDraft() tea.Cmd {
	d := &noteDraft{}
	m.notes = append(m.notes, d)
	return tea.Batch(m.switchNote(d), m.focusEditor())
}

func (m *notesModel) openToday() tea.Cmd {
	m.today = time.Now().Format(time.DateOnly)
	return m.openDaily(m.today)
}

// openDailyNote asks Notes to open a date's daily note, creating it if needed.
type openDailyNote struct{ date string }

// openDaily focuses the daily note for a date. Before the notes have loaded it
// waits, so the note isn't fetched twice.
func (m *notesModel) openDaily(date string) tea.Cmd {
	if !m.loaded {
		m.pendingDaily = date
		return nil
	}
	m.search.Reset()
	for _, d := range m.visible() {
		if d.dailyDate() == date {
			if d == m.active {
				return tea.Batch(m.save(d), m.focusEditor())
			}
			return tea.Batch(m.switchNote(d), m.focusEditor())
		}
	}
	save := m.save(m.active)
	m.busy = true
	m.status = "Opening daily note…"
	api := m.api
	return tea.Batch(save, func() tea.Msg {
		n, err := api.dailyNote(date)
		return dailyLoaded{note: n, err: err}
	})
}

// openNote focuses a note by id, as a link opens it.
func (m *notesModel) openNote(r showRecord) tea.Cmd {
	if !m.loaded {
		m.pendingNote = r.id
		return nil
	}
	m.search.Reset()
	i := slices.IndexFunc(m.notes, func(d *noteDraft) bool { return d.ID == r.id })
	if i < 0 {
		return r.missing()
	}
	return tea.Batch(m.switchNote(m.notes[i]), m.focusEditor())
}

// insertTime types the time as inline code at the cursor: `11:50 AM`.
func (m *notesModel) insertTime() tea.Cmd {
	before := m.editor.Value()
	m.editor.InsertString("`" + time.Now().Format("3:04 PM") + "`")
	return m.edited(before)
}

func (m *notesModel) revise(buffer string) noteSaveTick {
	d := m.active
	front, content := splitFrontMatter(buffer)
	d.front, d.Content = front, content
	if d.dailyDate() == "" {
		d.Title = autoNoteTitle(content)
	}
	d.revision++
	return noteSaveTick{draft: d, revision: d.revision}
}

func (m *notesModel) save(d *noteDraft) tea.Cmd {
	if d == nil || !d.dirty() {
		return nil
	}
	if d.saving {
		d.queued = d.revision
		return nil
	}
	d.saving = true
	d.queued = 0
	plan := m.planFront(d)
	if plan.warning != "" {
		m.status = plan.warning
	} else if d.frontWarning != "" && m.status == d.frontWarning {
		m.status = ""
	}
	d.frontWarning = plan.warning
	snapshot, revision, api := d.note, d.revision, m.api
	return func() tea.Msg {
		snapshot.UpdatedAt = time.Now().UTC()
		saved := noteSaved{noteSaveTick: noteSaveTick{d, revision}, plan: plan}
		var err error
		if snapshot.ID == "" {
			body := scratchNoteBody(snapshot.Title, snapshot.Content, metadata{})
			maps.Copy(body, plan.fields)
			snapshot, err = api.insertNote(body)
		} else {
			body := map[string]any{"title": snapshot.Title, "content": snapshot.Content, "updated_at": snapshot.UpdatedAt}
			maps.Copy(body, plan.fields)
			err = api.change("notes", snapshot.ID, body)
		}
		for _, l := range plan.remove {
			if err == nil {
				if err = api.unlink(l.ID); err == nil {
					saved.removed = append(saved.removed, l)
				}
			}
		}
		for _, other := range plan.add {
			if err == nil {
				var l noteLink
				if l, err = api.linkNotes(snapshot.ID, other); err == nil {
					saved.added = append(saved.added, l)
				}
			}
		}
		saved.row, saved.err = snapshot, err
		return saved
	}
}

// applyLinks records link changes on both notes they join.
func (m *notesModel) applyLinks(added, removed []noteLink) {
	for _, n := range m.notes {
		n.related = slices.DeleteFunc(n.related, func(l noteLink) bool {
			return slices.ContainsFunc(removed, func(r noteLink) bool { return r.ID == l.ID })
		})
		for _, l := range added {
			if n.ID != "" && (l.FromID == n.ID || l.ToID == n.ID) {
				n.related = append(n.related, l)
			}
		}
	}
}

func (m *notesModel) savedNote(msg noteSaved) tea.Cmd {
	d := msg.draft
	d.saving = false
	if d.ID == "" && msg.row.ID != "" {
		d.ID = msg.row.ID
	}
	m.applyLinks(msg.added, msg.removed)
	if msg.err != nil {
		m.status = resultStatus(msg.err, "")
		if len(d.editorFiles) > 0 {
			m.status = "Draft kept at " + d.editorFiles[len(d.editorFiles)-1] + " · " + m.status
		}
		d.saveError = m.status
		if m.flush != nil && slices.Contains(m.flush.drafts, d) {
			m.flush = nil
		}
		// A newer revision may already have finished its debounce while the
		// failed write was in flight. Give that revision its own save attempt.
		if d.queued > msg.revision && d.queued == d.revision {
			return m.save(d)
		}
		return nil
	}
	if d.saveError != "" && m.status == d.saveError {
		m.status = ""
	}
	d.saveError = ""
	if d.CreatedAt.IsZero() {
		d.Type, d.Areas, d.Topics = msg.row.Type, msg.row.Areas, msg.row.Topics
		d.CreatedAt, d.Metadata = msg.row.CreatedAt, msg.row.Metadata
	}
	if msg.plan.project != nil {
		d.ProjectID, d.shownProject = msg.plan.project, *msg.plan.project != ""
		if !d.shownProject {
			d.ProjectID = nil
		}
	}
	if msg.plan.tags != nil {
		d.Tags = msg.plan.tags
	}
	d.shownRelated = msg.plan.shown
	d.saved, d.UpdatedAt = msg.revision, msg.row.UpdatedAt
	if d.saved == d.revision {
		for _, path := range d.editorFiles {
			_ = os.Remove(path)
		}
		d.editorFiles = nil
	}
	flushing := m.flush != nil && slices.Contains(m.flush.drafts, d)
	if (flushing && d.dirty()) || (d.queued == d.revision && d.queued > d.saved) {
		return m.save(d)
	}
	return m.finishFlush()
}

func (m *notesModel) flushBefore(drafts []*noteDraft, after func() tea.Cmd) tea.Cmd {
	m.flush = &noteFlush{drafts: drafts, after: after}
	var cmds []tea.Cmd
	for _, d := range drafts {
		cmds = append(cmds, m.save(d))
	}
	return tea.Batch(append(cmds, m.finishFlush())...)
}

func (m *notesModel) finishFlush() tea.Cmd {
	if m.flush == nil {
		return nil
	}
	for _, d := range m.flush.drafts {
		if d.saving || d.dirty() || d.pinning {
			return nil
		}
	}
	after := m.flush.after
	m.flush = nil
	return after()
}

func (m *notesModel) pin() tea.Cmd {
	d := m.active
	if d == nil || d.pinning || (d.ID == "" && !d.dirty()) {
		return nil
	}
	if d.ID == "" {
		return m.flushBefore([]*noteDraft{d}, m.pin)
	}
	d.pinning = true
	id, pinned, api := d.ID, !d.pinned(), m.api
	return func() tea.Msg {
		return notePinned{d, pinned, updateMetadata(api, "notes", id, "pinned", pinned)}
	}
}

// agenda puts the open note on the agenda, or takes it off. A new note is
// saved first so it has a record to mark.
func (m *notesModel) agenda() tea.Cmd {
	d := m.active
	if d == nil || (d.ID == "" && !d.dirty()) {
		return nil
	}
	if d.ID == "" {
		return m.flushBefore([]*noteDraft{d}, m.agenda)
	}
	m.status = "Saving…"
	return toggleAgenda(m.api, m, "notes", d.ID, d.Metadata)
}

func (m *notesModel) deleteActive() tea.Cmd {
	d := m.active
	return m.flushBefore([]*noteDraft{d}, func() tea.Cmd {
		m.busy = true
		id, api := d.ID, m.api
		return func() tea.Msg {
			return noteDeleted{d, api.change("notes", id, map[string]any{"deleted_at": time.Now().UTC()})}
		}
	})
}

func (m *notesModel) editExternally() tea.Cmd {
	if m.active == nil {
		return nil
	}
	return m.flushBefore([]*noteDraft{m.active}, func() tea.Cmd {
		cmd, err := editMarkdown(m.editor.Value(), func(content, path string, err error) tea.Msg {
			return editorClosed{content, path, err}
		})
		m.status = resultStatus(err, "")
		m.busy = err == nil
		return cmd
	})
}

func (m *notesModel) fileActive() tea.Cmd {
	n, api := m.active.note, m.api
	m.filing = true
	m.status = "Sending to Concierge…"
	return func() tea.Msg {
		status, err := api.fileNote(n)
		return noteFiled{status, err}
	}
}

func (m *notesModel) footerStatus() string {
	switch m.confirm {
	case "file":
		return "Send to Concierge? (y/n)"
	case "delete":
		return fmt.Sprintf("Delete %q? (y/n)", safeText(m.active.Title))
	default:
		return m.status
	}
}

func (m *notesModel) key(key tea.KeyMsg) (bool, tea.Cmd) {
	name := key.String()
	if m.busy || m.flush != nil {
		return true, nil
	}
	if m.confirm != "" {
		switch name {
		case "y":
			action := m.confirm
			m.confirm, m.status = "", ""
			if action == "file" {
				return true, m.fileActive()
			}
			return true, m.deleteActive()
		case "n", "esc":
			m.confirm, m.status = "", ""
		case "ctrl+q", "ctrl+c", "ctrl+t", "ctrl+n", "ctrl+b", "ctrl+s", "ctrl+p", "ctrl+e", "ctrl+f":
			m.confirm, m.status = "", ""
			return m.key(key)
		}
		return true, nil
	}
	switch name {
	case "ctrl+q", "ctrl+c":
		return true, m.flushBefore(m.notes, func() tea.Cmd { return tea.Quit })
	case "ctrl+t":
		return true, m.openToday()
	case "ctrl+n":
		return true, m.newDraft()
	case "ctrl+b":
		m.collapsed = !m.collapsed
		m.resize()
		if m.collapsed {
			return true, m.focusEditor()
		}
		return true, nil
	case "ctrl+s":
		return true, m.save(m.active)
	case "ctrl+p":
		return true, m.pin()
	case "ctrl+e":
		return true, m.editExternally()
	case "ctrl+f":
		if m.active != nil && !m.filing {
			if m.api.CaptureSecret == "" {
				m.status = "Set CAPTURE_SECRET in config.json or LAKE_CAPTURE_SECRET"
			} else {
				m.confirm = "file"
			}
		}
		return true, nil
	}
	if m.right {
		switch name {
		case "esc":
			m.focusList()
			return true, nil
		case "enter", "ctrl+x", "tab", "shift+tab":
			if m.active != nil {
				return m.editMarkdownLine(name)
			}
		case "alt+t":
			if m.active != nil {
				return true, m.insertTime()
			}
		case "alt+a":
			return true, m.agenda()
		}
		return false, nil
	}
	if m.searching {
		switch name {
		case "esc":
			m.search.Reset()
			m.searching = false
			m.search.Blur()
			return true, m.selectFiltered()
		case "enter":
			if m.active != nil {
				return true, m.focusEditor()
			}
			m.searching = false
			m.search.Blur()
			return true, nil
		}
		return false, nil
	}
	switch name {
	case "j", "k", "up", "down":
		notes := m.visible()
		if len(notes) != 0 {
			index := slices.Index(notes, m.active)
			if index < 0 {
				return true, m.switchNote(notes[0])
			}
			return true, m.switchNote(notes[moveCursor(index, direction(name), len(notes))])
		}
	case "/":
		m.searching = true
		return true, m.search.Focus()
	case "enter", "i":
		if m.active != nil {
			return true, m.focusEditor()
		}
	case "p":
		return true, m.pin()
	case agendaKey:
		return true, m.agenda()
	case "d":
		if m.active != nil && m.active.ID != "" {
			m.confirm = "delete"
		}
	}
	return true, nil
}

func (m *notesModel) selectFiltered() tea.Cmd {
	notes := m.visible()
	if slices.Contains(notes, m.active) {
		return nil
	}
	if len(notes) == 0 {
		return m.switchNote(nil)
	}
	return m.switchNote(notes[0])
}

func (m *notesModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resize()
		return m, nil
	case notesLoaded:
		m.busy = false
		m.status = resultStatus(msg.err, "")
		m.projects = msg.projects
		var daily *noteDraft
		for _, n := range msg.notes {
			d := &noteDraft{note: n}
			m.notes = append(m.notes, d)
			if n.ID == msg.dailyID {
				daily = d
			}
		}
		m.applyLinks(msg.links, nil)
		m.loaded = msg.notes != nil
		if daily != nil {
			m.show(daily)
		}
		if pending := m.pendingNote; pending != "" && m.loaded {
			m.pendingNote, m.pendingDaily = "", ""
			return m, m.openNote(showRecord{"notes", pending})
		}
		if pending := m.pendingDaily; pending != "" && m.loaded {
			m.pendingDaily = ""
			return m, m.openDaily(pending)
		}
		if m.active != nil {
			return m, m.focusEditor()
		}
		m.right = false
		return m, m.selectFiltered()
	case openDailyNote:
		return m, m.openDaily(msg.date)
	case showRecord:
		return m, m.openNote(msg)
	case dailyLoaded:
		m.busy = false
		m.status = resultStatus(msg.err, "")
		if msg.err == nil {
			// Reuse a draft we already hold for this note rather than listing it twice.
			if i := slices.IndexFunc(m.notes, func(d *noteDraft) bool { return d.ID == msg.note.ID }); i >= 0 {
				return m, tea.Batch(m.switchNote(m.notes[i]), m.focusEditor())
			}
			d := &noteDraft{note: msg.note}
			m.notes = append(m.notes, d)
			return m, tea.Batch(m.switchNote(d), m.focusEditor())
		}
		return m, nil
	case noteSaveTick:
		if msg.revision == msg.draft.revision {
			return m, m.save(msg.draft)
		}
		return m, nil
	case noteSaved:
		return m, m.savedNote(msg)
	case agendaChanged:
		for _, d := range m.notes {
			msg.apply("notes", d.ID, &d.Metadata)
		}
		if status := msg.status(m); status != "" {
			m.status = status
		}
		return m, nil
	case notePinned:
		msg.draft.pinning = false
		m.status = resultStatus(msg.err, "")
		if msg.err == nil {
			msg.draft.Metadata = metadataWith(msg.draft.Metadata, "pinned", msg.pinned)
		}
		return m, m.finishFlush()
	case noteDeleted:
		m.busy = false
		m.status = resultStatus(msg.err, "Note deleted")
		if msg.err == nil {
			m.notes = slices.DeleteFunc(m.notes, func(d *noteDraft) bool { return d == msg.draft })
			return m, m.selectFiltered()
		}
		return m, nil
	case noteFiled:
		m.filing = false
		m.status = resultStatus(msg.err, msg.status)
		return m, nil
	case editorClosed:
		m.busy = false
		if msg.err != nil {
			m.status = "Draft kept at " + msg.path + " · " + resultStatus(msg.err, "")
			return m, m.focusEditor()
		}
		if msg.content == m.editor.Value() {
			_ = os.Remove(msg.path)
			return m, m.focusEditor()
		}
		m.editor.SetValue(strings.ReplaceAll(msg.content, "\r\n", "\n"))
		m.revise(msg.content)
		if m.active.dirty() {
			m.active.editorFiles = append(m.active.editorFiles, msg.path)
		} else {
			_ = os.Remove(msg.path)
		}
		return m, tea.Batch(m.save(m.active), m.focusEditor())
	case tea.KeyMsg:
		if handled, cmd := m.key(msg); handled {
			return m, cmd
		}
	}
	if m.busy || m.flush != nil || m.confirm != "" {
		return m, nil
	}
	if m.searching {
		before := m.search.Value()
		var cmd tea.Cmd
		m.search, cmd = m.search.Update(msg)
		if before != m.search.Value() {
			cmd = tea.Batch(cmd, m.selectFiltered())
		}
		return m, cmd
	}
	if m.right && m.active != nil {
		before := m.editor.Value()
		var cmd tea.Cmd
		m.editor, cmd = m.editor.Update(msg)
		return m, tea.Batch(cmd, m.edited(before))
	}
	return m, nil
}

// edited records a change made in the editor and schedules a debounced save.
func (m *notesModel) edited(before string) tea.Cmd {
	after := m.editor.Value()
	if before == after {
		return nil
	}
	tick := m.revise(after)
	return tea.Tick(noteSaveDelay, func(time.Time) tea.Msg { return tick })
}

// editMarkdownLine handles the list editing keys: Enter continues a list,
// Ctrl+X toggles a checkbox and Tab/Shift+Tab nest list items.
func (m *notesModel) editMarkdownLine(name string) (bool, tea.Cmd) {
	before := m.editor.Value()
	lines := strings.Split(before, "\n")
	row, info := m.editor.Line(), m.editor.LineInfo()
	line, col := lines[row], info.StartColumn+info.ColumnOffset
	item, isItem := parseListItem(line)
	switch name {
	case "enter":
		if !isItem || col < item.prefix {
			return false, nil
		}
		if strings.TrimSpace(item.text) == "" {
			// Enter on an empty item ends the list.
			m.setLine(lines, row, "", 0)
		} else {
			insert, _ := continueList(line, col)
			m.editor.InsertString(insert)
		}
	case "ctrl+x":
		toggled := toggleTask(line)
		m.setLine(lines, row, toggled, max(0, col+len([]rune(toggled))-len([]rune(line))))
	case "tab":
		if !isItem {
			return true, nil
		}
		m.setLine(lines, row, "  "+line, col+2)
	case "shift+tab":
		if !isItem {
			return true, nil
		}
		trimmed := strings.TrimPrefix(line, "\t")
		if trimmed == line {
			trimmed = strings.TrimPrefix(strings.TrimPrefix(line, " "), " ")
		}
		m.setLine(lines, row, trimmed, max(0, col-(len(line)-len(trimmed))))
	}
	return true, m.edited(before)
}

func (m *notesModel) setLine(lines []string, row int, line string, col int) {
	lines[row] = line
	m.editor.SetValue(strings.Join(lines, "\n"))
	for m.editor.Line() > row {
		m.editor.CursorUp()
	}
	m.editor.SetCursor(col)
}

func noteLabel(n note, today string, width int) string {
	var prefix, suffix string
	if n.pinned() {
		prefix = accent.Render("★ ")
	}
	prefix += agendaPrefix(n.Metadata)
	if n.dailyDate() == today {
		badge := "[TODAY]"
		if width-lipWidth(prefix) > lipWidth(badge)+1 {
			badge = " " + badge
		}
		suffix = muted.Render(badge)
	}
	return ansi.Truncate(prefix+ansi.Truncate(safeText(n.Title), max(0, width-lipWidth(prefix)-lipWidth(suffix)), "…")+suffix, width, "")
}

func (m *notesModel) canvasSize() (left, right, rows int) {
	rows = max(1, m.height-5)
	if m.collapsed {
		return 0, max(1, m.width-4), rows
	}
	left = min(36, max(12, m.width/3))
	return left, max(1, m.width-left-8), rows
}

func (m *notesModel) resize() {
	left, right, rows := m.canvasSize()
	m.search.Width = max(1, left-2)
	m.editor.SetWidth(right)
	m.editor.SetHeight(rows)
}

func (m *notesModel) header(width int) string {
	if m.active == nil {
		return ""
	}
	title := m.active.Title
	if m.active.dailyDate() == m.today {
		title = m.today + " (TODAY)"
	} else if title == "" {
		title = "Untitled"
	}
	var status string
	switch {
	case m.active.saving:
		status = muted.Render("○ Saving…")
	case m.active.dirty():
		status = accent.Render("●")
	case m.active.ID != "":
		status = muted.Render("✓ Saved")
	}
	room := max(0, width-lipWidth(status))
	if status != "" {
		room = max(0, room-1)
	}
	title = ansi.Truncate(safeText(title), room, "…")
	return title + strings.Repeat(" ", max(0, width-lipWidth(title)-lipWidth(status))) + status
}

func (m *notesModel) View() string {
	if m.width < 30 || m.height < 7 {
		return "Lake · enlarge terminal"
	}
	lw, rw, rows := m.canvasSize()
	pane := func(content string, width int, active bool) string {
		return borderlessPane(content, width+2, rows, active)
	}
	canvas := pane(m.header(rw)+"\n"+renderNoteEditor(m.editor, rw, rows, &m.scroll), rw, m.right)
	if !m.collapsed {
		left := []string{ansi.Truncate(m.search.View(), lw, "")}
		notes := m.visible()
		cursor := slices.Index(notes, m.active)
		start := startRow(cursor, rows)
		for i := start; i < min(len(notes), start+rows); i++ {
			left = append(left, row(noteLabel(notes[i].note, m.today, lw-2), i, cursor, lw))
		}
		canvas = lipgloss.JoinHorizontal(lipgloss.Top, pane(strings.Join(left, "\n"), lw, !m.right), canvas)
	}
	footer := "Esc Notes list  ^T Today  ^N New  ^P Pin  ^X Task  Alt+T Time  Alt+A Agenda  ^B Sidebar  ^S Save  ^F File  ^E Nvim  " + exitHint("^Q")
	if !m.right {
		footer = "j/k Select  Enter Edit  / Search  p Pin  * Agenda  d Delete  ^N New  ^T Today  ^B Hide list  " + exitHint("^Q")
	}
	return canvas + "\n" + muted.Render(ansi.Truncate(safeText(m.footerStatus()), m.width, "…")) +
		"\n" + muted.Render(ansi.Truncate(footer, m.width, "…"))
}
