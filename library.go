package main

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Library lists the books, games, movies and TV shows in core.library, with
// each one's details, notes and everything that mentions it.

const libraryColumns = "id,media_type,title,creator,url,status,summary,metadata,areas,source,created_at,updated_at"

type libraryItem struct {
	ID        string    `json:"id"`
	MediaType string    `json:"media_type"`
	Title     string    `json:"title"`
	Creator   string    `json:"creator"`
	URL       string    `json:"url"`
	Status    string    `json:"status"`
	Summary   string    `json:"summary"`
	Metadata  metadata  `json:"metadata"`
	Areas     []string  `json:"areas"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// libraryTypes are the media types Library shows, in display order. Other
// types in core.library (videos, articles, podcasts…) are left out.
// libraryKind describes a media type: its words for the creator and for using it.
type libraryKind struct{ key, label, group, creator, verb, doing string }

var libraryTypes = []libraryKind{
	{"book", "Book", "BOOKS", "Author", "read", "reading"},
	{"game", "Video game", "VIDEO GAMES", "Developer", "play", "playing"},
	{"movie", "Movie", "MOVIES", "Director", "watch", "watching"},
	{"tv_show", "TV show", "TV SHOWS", "Creator", "watch", "watching"},
}

var libraryStatuses = []string{"queued", "in_progress", "completed", "dropped"}

func libraryType(key string) int {
	return slices.IndexFunc(libraryTypes, func(t libraryKind) bool { return t.key == key })
}

func (it libraryItem) kind() libraryKind {
	if i := libraryType(it.MediaType); i >= 0 {
		return libraryTypes[i]
	}
	return libraryKind{it.MediaType, it.MediaType, strings.ToUpper(it.MediaType), "Creator", "use", "using"}
}

// statusLabel says a status in the item's own words: want to read, playing, watched.
func (it libraryItem) statusLabel() string {
	k := it.kind()
	switch it.Status {
	case "queued":
		return "want to " + k.verb
	case "in_progress":
		return k.doing
	case "completed":
		return map[string]string{"read": "read", "play": "played", "watch": "watched"}[k.verb]
	}
	return strings.ReplaceAll(it.Status, "_", " ")
}

func (it libraryItem) statusMark() string {
	switch it.Status {
	case "in_progress":
		return accent.Render("◐")
	case "completed":
		return area.Render("●")
	case "dropped":
		return muted.Render("×")
	}
	return muted.Render("○")
}

func (it libraryItem) year() int {
	return int(metadataValue[float64](it.Metadata, "year"))
}

func (it libraryItem) aliases() []string { return metadataValue[[]string](it.Metadata, "aliases") }

// sortTitle drops a leading article so "The Hobbit" sorts under H.
func sortTitle(title string) string {
	t := strings.ToLower(strings.TrimSpace(title))
	for _, article := range []string{"the ", "a ", "an "} {
		if rest, ok := strings.CutPrefix(t, article); ok && rest != "" {
			return rest
		}
	}
	return t
}

type libraryLoaded struct {
	items []libraryItem
	links map[string][]personLink
	err   error
}

type libraryChanged struct {
	err           error
	action, id    string
	draft         string
	selectByTitle string
}

type libraryReloaded struct {
	libraryLoaded
	changed libraryChanged
}

type libraryFound struct {
	id      string
	matches []libraryMatch
	err     error
}

type libraryNotesClosed struct {
	item          libraryItem
	content, path string
	err           error
}

type libraryModel struct {
	frame
	api       *client
	items     []libraryItem
	links     map[string][]personLink
	cursor    int
	scroll    int
	filter    int // -1 for every type, else an index into libraryTypes
	search    textinput.Model
	searching bool
	modal     *form
	editing   *libraryItem // nil while adding
	finding   string       // id of the item being looked up
	found     []libraryMatch
	foundFor  string
	pick      int
	images    map[string]*libraryImage // by link
	focus     linkFocus
	pending   *showRecord // an item to select once the library loads
}

func newLibrary(c *client) *libraryModel {
	search := textinput.New()
	search.Prompt = "/ "
	search.Placeholder = "Search library"
	return &libraryModel{frame: frame{busy: true, status: "Loading library…"}, api: c, search: search, filter: -1}
}

func libraryTypeFilter() url.Values {
	keys := make([]string, len(libraryTypes))
	for i, t := range libraryTypes {
		keys[i] = t.key
	}
	return url.Values{"media_type": {"in.(" + strings.Join(keys, ",") + ")"}}
}

func loadLibrary(api *client) libraryLoaded {
	items, err := listRows[libraryItem](api, "library", libraryColumns, "title.asc,id.asc", libraryTypeFilter())
	if err != nil {
		return libraryLoaded{err: err}
	}
	links, err := api.itemLinks("library")
	if err != nil {
		err = fmt.Errorf("mentions unavailable: %w", err)
	}
	return libraryLoaded{items, links, err}
}

func (m *libraryModel) load() tea.Cmd {
	api := m.api
	return func() tea.Msg { return loadLibrary(api) }
}

func (m *libraryModel) Init() tea.Cmd { return m.load() }

// visible is the filtered list, grouped by type, then by title.
func (m *libraryModel) visible() []libraryItem {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	var visible []libraryItem
	for _, it := range m.items {
		if m.filter >= 0 && it.MediaType != libraryTypes[m.filter].key {
			continue
		}
		haystack := strings.ToLower(strings.Join(append([]string{it.Title, it.Creator}, it.aliases()...), " "))
		if query == "" || strings.Contains(haystack, query) {
			visible = append(visible, it)
		}
	}
	slices.SortStableFunc(visible, func(a, b libraryItem) int {
		if ta, tb := libraryType(a.MediaType), libraryType(b.MediaType); ta != tb {
			return ta - tb
		}
		return strings.Compare(sortTitle(a.Title), sortTitle(b.Title))
	})
	return visible
}

func (m *libraryModel) selected() (libraryItem, bool) {
	items := m.visible()
	if m.cursor < len(items) {
		return items[m.cursor], true
	}
	return libraryItem{}, false
}

func (m *libraryModel) typeLabels() []string {
	labels := make([]string, len(libraryTypes))
	for i, t := range libraryTypes {
		labels[i] = t.label
	}
	return labels
}

func (m *libraryModel) openForm(it *libraryItem) tea.Cmd {
	m.editing = it
	title, value := "Add to library", libraryItem{MediaType: "book"}
	if m.filter >= 0 {
		value.MediaType = libraryTypes[m.filter].key
	}
	if it != nil {
		title, value = "Edit "+safeText(it.Title), *it
	}
	m.modal = newForm("library", title, m.typeLabels(), "Title", "Creator", "Year", "Link", "Image")
	year := ""
	if value.year() > 0 {
		year = strconv.Itoa(value.year())
	}
	for i, v := range []string{value.Title, value.Creator, year, value.URL, value.image()} {
		m.modal.fields[i].SetValue(v)
		m.modal.fields[i].CursorEnd()
	}
	m.modal.choice = max(0, libraryType(value.MediaType))
	m.modal.choiceLabel = "Type"
	m.modal.hint = "Tab field · ←/→ type · Enter save · Esc cancel"
	return textBlink()
}

func (m *libraryModel) submit() tea.Cmd {
	f := m.modal
	value := func(i int) string { return strings.TrimSpace(f.fields[i].Value()) }
	title := value(0)
	if title == "" {
		f.message = "Enter a title."
		return nil
	}
	year := 0
	if text := value(2); text != "" {
		var err error
		if year, err = strconv.Atoi(text); err != nil || year < 1000 || year > 2100 {
			f.message = "Use a four-digit year."
			return nil
		}
	}
	img, err := imageLink(value(4))
	if err != nil {
		f.message = err.Error()
		return nil
	}
	body := map[string]any{
		"title": title, "creator": optional(value(1)), "url": optional(value(3)), "media_type": libraryTypes[f.choice].key,
	}
	m.modal, m.busy, m.status = nil, true, "Saving…"
	api := m.api
	if m.editing == nil {
		meta := metadata{}
		if year > 0 {
			meta = metadataWith(meta, "year", year)
		}
		if img != "" {
			meta = metadataWith(meta, "image", img)
		}
		body["visibility"], body["status"], body["metadata"] = "private", "queued", metadataWith(meta, "added_from", "lake")
		return func() tea.Msg {
			return libraryChanged{err: api.change("library", "", body), action: "Added " + title, selectByTitle: title}
		}
	}
	current := *m.editing
	return func() tea.Msg {
		err := api.change("library", current.ID, body)
		if err == nil && year != current.year() {
			var stored any // an empty year clears it
			if year > 0 {
				stored = year
			}
			err = updateMetadata(api, "library", current.ID, "year", stored)
		}
		if err == nil && img != current.image() {
			var stored any // an empty link clears it
			if img != "" {
				stored = img
			}
			err = updateMetadata(api, "library", current.ID, "image", stored)
		}
		return libraryChanged{err: err, action: "Saved " + title, id: current.ID}
	}
}

// find looks the selected item up online.
func (m *libraryModel) find(it libraryItem) tea.Cmd {
	m.finding, m.busy, m.status = it.ID, true, "Looking up "+it.Title+" online…"
	api := m.api
	return func() tea.Msg {
		matches, err := lookupLibrary(api, it)
		return libraryFound{it.ID, matches, err}
	}
}

// saveFound stores a match's details. It fills the creator and link only
// when they're empty, and never touches the title or your notes.
func (m *libraryModel) saveFound(it libraryItem, found libraryMatch) tea.Cmd {
	m.found, m.busy, m.status = nil, true, "Saving details…"
	body := map[string]any{}
	if it.Creator == "" && found.Creator != "" {
		body["creator"] = found.Creator
	}
	if it.URL == "" && found.URL != "" {
		body["url"] = found.URL
	}
	meta := map[string]any{
		"description": found.Description,
		"details":     found.Details,
		"lookup":      map[string]any{"source": found.Source, "title": found.Title, "url": found.URL, "at": time.Now().UTC().Format(time.RFC3339)},
	}
	if found.Year > 0 {
		meta["year"] = found.Year
	}
	if it.image() == "" && found.Image != "" {
		meta["image"] = found.Image
	}
	api := m.api
	return func() tea.Msg {
		var err error
		if len(body) > 0 {
			err = api.change("library", it.ID, body)
		}
		if err == nil {
			err = mergeMetadata(api, "library", it.ID, meta)
		}
		return libraryChanged{err: err, action: "Details from " + found.Source + " saved to " + it.Title, id: it.ID}
	}
}

func (m *libraryModel) editNotes(it libraryItem) tea.Cmd {
	cmd, err := editMarkdown(it.Summary, func(content, path string, err error) tea.Msg {
		return libraryNotesClosed{it, content, path, err}
	})
	if err != nil {
		m.status = resultStatus(err, "")
		return nil
	}
	m.busy = true
	return cmd
}

// Update handles a message, then fetches the selected item's picture if it's new.
func (m *libraryModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := m.update(msg)
	return m, tea.Batch(cmd, m.imageCmd())
}

func (m *libraryModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case agendaChanged:
		for i := range m.items {
			msg.apply("library", m.items[i].ID, &m.items[i].Metadata)
		}
		if status := msg.status(m); status != "" {
			m.status = status
		}
		return m, nil
	case libraryImageLoaded:
		if state := m.images[msg.url]; state != nil {
			state.thumb, state.err = msg.thumb, msg.err
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case libraryLoaded:
		m.busy = false
		if msg.items == nil && msg.err != nil {
			m.status = resultStatus(msg.err, "")
			return m, nil
		}
		m.items, m.links = msg.items, msg.links
		if msg.err != nil {
			m.status = resultStatus(msg.err, "")
		} else if m.status == "Loading library…" || m.status == "Refreshing…" {
			m.status = ""
		}
		m.cursor = moveCursor(m.cursor, 0, len(m.visible()))
		if pending := m.pending; pending != nil {
			m.pending = nil
			return m, m.show(*pending)
		}
		return m, nil
	case showRecord:
		if m.items == nil {
			m.pending = &msg
			return m, nil
		}
		return m, m.show(msg)
	case libraryChanged:
		m.busy = false
		m.status = resultStatus(msg.err, msg.action)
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
		api := m.api
		return m, func() tea.Msg { return libraryReloaded{loadLibrary(api), msg} }
	case libraryReloaded:
		m.Update(msg.libraryLoaded)
		if msg.err == nil {
			m.status = msg.changed.action
		}
		for i, it := range m.visible() {
			if (msg.changed.id != "" && it.ID == msg.changed.id) || (msg.changed.id == "" && it.Title == msg.changed.selectByTitle) {
				m.cursor = i
			}
		}
		return m, nil
	case libraryFound:
		if msg.id != m.finding {
			return m, nil
		}
		m.busy, m.finding = false, ""
		it, ok := m.selected()
		switch {
		case msg.err != nil:
			m.status = resultStatus(msg.err, "")
		case len(msg.matches) == 0:
			m.status = "Nothing found online for " + it.Title
		case !ok || it.ID != msg.id:
			m.status = "" // moved on while looking
		default:
			m.found, m.foundFor, m.pick, m.status = msg.matches, msg.id, 0, ""
		}
		return m, nil
	case libraryNotesClosed:
		m.busy = false
		if msg.err != nil {
			m.status = "Draft kept at " + msg.path + " · " + resultStatus(msg.err, "")
			return m, nil
		}
		if msg.content == msg.item.Summary {
			_ = os.Remove(msg.path)
			return m, nil
		}
		m.busy, m.status = true, "Saving…"
		api, it := m.api, msg.item
		return m, func() tea.Msg {
			err := api.change("library", it.ID, map[string]any{"summary": optional(strings.TrimRight(msg.content, "\n"))})
			return libraryChanged{err: err, action: "Notes saved for " + it.Title, id: it.ID, draft: msg.path}
		}
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	if m.modal != nil {
		return m, m.modal.update(msg)
	}
	if m.searching {
		var cmd tea.Cmd
		m.search, cmd = m.search.Update(msg)
		return m, cmd
	}
	return m, nil
}

// show selects an item, clearing the search and type filter so it's in the list.
func (m *libraryModel) show(r showRecord) tea.Cmd {
	m.search.Reset()
	m.searching, m.filter, m.found = false, -1, nil
	m.search.Blur()
	i := slices.IndexFunc(m.visible(), func(it libraryItem) bool { return it.ID == r.id })
	if i < 0 {
		return r.missing() // a video, article or podcast, which Library leaves out
	}
	m.cursor, m.scroll, m.focus, m.right = i, 0, linkFocus{}, false
	return nil
}

func (m *libraryModel) key(key tea.KeyMsg) tea.Cmd {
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
			return m.submit()
		}
		return m.modal.update(key)
	}
	if m.found != nil {
		switch name {
		case "esc", "q":
			m.found = nil
		case "tab", "right", "l", "j", "down":
			m.pick = (m.pick + 1) % len(m.found)
		case "shift+tab", "left", "h", "k", "up":
			m.pick = (m.pick - 1 + len(m.found)) % len(m.found)
		case "enter":
			if it, ok := m.selected(); ok && it.ID == m.foundFor {
				return m.saveFound(it, m.found[m.pick])
			}
			m.found = nil
		}
		return nil
	}
	if m.searching {
		switch name {
		case "esc":
			m.search.Reset()
			fallthrough
		case "enter":
			m.searching = false
			m.search.Blur()
			m.cursor = moveCursor(m.cursor, 0, len(m.visible()))
			return nil
		}
		var cmd tea.Cmd
		m.search, cmd = m.search.Update(key)
		m.cursor, m.scroll = moveCursor(0, 0, len(m.visible())), 0
		return cmd
	}
	if it, ok := m.selected(); ok {
		if handled, cmd := m.focus.key(name, m.links[it.ID]); handled {
			m.right = m.focus.on
			return cmd
		}
	}
	switch name {
	case "q":
		return tea.Quit
	case "up", "down", "j", "k":
		m.cursor, m.scroll = moveCursor(m.cursor, direction(name), len(m.visible())), 0
		m.focus.index = 0
		return nil
	case "tab":
		if it, ok := m.selected(); ok {
			m.focus.toggle(m.links[it.ID])
			m.right = m.focus.on
		}
		return nil
	case "pgdown", "ctrl+d":
		m.scroll += max(1, m.height/2)
		return nil
	case "pgup", "ctrl+u":
		m.scroll = max(0, m.scroll-max(1, m.height/2))
		return nil
	case "/":
		m.searching = true
		return m.search.Focus()
	case "t":
		m.filter++
		if m.filter >= len(libraryTypes) {
			m.filter = -1
		}
		m.cursor, m.scroll = moveCursor(0, 0, len(m.visible())), 0
		return nil
	}
	if m.busy {
		return nil
	}
	it, ok := m.selected()
	switch name {
	case "r":
		m.busy, m.status = true, "Refreshing…"
		return m.load()
	case "a":
		return m.openForm(nil)
	case "e", "enter":
		if ok {
			return m.openForm(&it)
		}
	case "n":
		if ok {
			return m.editNotes(it)
		}
	case "f":
		if ok {
			return m.find(it)
		}
	case agendaKey:
		if ok {
			m.status = "Saving…"
			return toggleAgenda(m.api, m, "library", it.ID, it.Metadata)
		}
	case "s":
		if ok {
			next := libraryStatuses[(slices.Index(libraryStatuses, it.Status)+1)%len(libraryStatuses)]
			it.Status = next
			m.busy, m.status = true, "Saving…"
			api := m.api
			return func() tea.Msg {
				err := api.change("library", it.ID, map[string]any{"status": next})
				return libraryChanged{err: err, action: safeText(it.Title) + " · " + it.statusLabel(), id: it.ID}
			}
		}
	}
	return nil
}

func wrapText(text string, width int) []string {
	return strings.Split(ansi.Wrap(safeTextLines(text), max(10, width), ""), "\n")
}

// safeTextLines is safeText that keeps line breaks.
func safeTextLines(s string) string {
	parts := strings.Split(strings.TrimSpace(s), "\n")
	for i, p := range parts {
		parts[i] = safeText(p)
	}
	return strings.Join(parts, "\n")
}

func libraryField(label, value string, width int) string {
	text := muted.Render("—")
	if value != "" {
		text = safeText(value)
	}
	return clip(area.Render(fmt.Sprintf("%-12s", label))+text, width)
}

// detail is the item's pane, and the line of the selected link (-1 for none).
func (m *libraryModel) detail(it libraryItem, width int) ([]string, int) {
	k := it.kind()
	var lines []string
	if link := it.image(); link != "" {
		lines = append(m.imageLines(link, width), "")
	}
	lines = append(lines, agendaPrefix(it.Metadata)+accent.Bold(true).Render(clip(safeText(it.Title), width)))
	subtitle := []string{k.label}
	if it.year() > 0 {
		subtitle = append(subtitle, strconv.Itoa(it.year()))
	}
	if it.Creator != "" {
		subtitle = append(subtitle, it.Creator)
	}
	lines = append(lines, muted.Render(clip(safeText(strings.Join(subtitle, " · ")), width)), "")
	field := func(label, value string) { lines = append(lines, libraryField(label, value, width)) }
	field("Status", it.statusLabel())
	field(k.creator, it.Creator)
	year := ""
	if it.year() > 0 {
		year = strconv.Itoa(it.year())
	}
	field("Year", year)
	for _, d := range metadataValue[[]libraryDetail](it.Metadata, "details") {
		field(d.Label, d.Value)
	}
	field("Link", it.URL)
	field("Image", it.image())
	if aliases := it.aliases(); len(aliases) > 0 {
		field("Also called", strings.Join(aliases, ", "))
	}
	if len(it.Areas) > 0 {
		field("Areas", strings.Join(it.Areas, ", "))
	}
	added := it.CreatedAt.Local().Format("Jan 2, 2006")
	if source := captureSources[it.Source]; source != "" {
		added += " from " + source
	}
	field("Added", added)

	lines = append(lines, "", muted.Render("NOTES"))
	if strings.TrimSpace(it.Summary) == "" {
		lines = append(lines, muted.Render("No notes · press n to write some"))
	} else {
		code := false
		for _, line := range strings.Split(strings.TrimRight(it.Summary, "\n"), "\n") {
			fence := strings.HasPrefix(strings.TrimSpace(line), "```")
			lines = append(lines, renderMarkdownLine(line, width, code || fence)...)
			if fence {
				code = !code
			}
		}
	}
	mentions, at := linkList("MENTIONS", m.links[it.ID], width, m.focus.selected())
	if at >= 0 {
		at += len(lines)
	}
	if len(mentions) == 0 {
		mentions = []string{"", muted.Render("MENTIONS · 0"), muted.Render("Nothing mentions this yet")}
	}
	if len(metadataValue[map[string]string](it.Metadata, "lookup")) == 0 {
		mentions = append(mentions, "", muted.Render("f finds details online"))
	}
	return append(lines, mentions...), at
}

// foundView previews a match before it's saved.
func (m *libraryModel) foundView(it libraryItem, width int) []string {
	f := m.found[m.pick]
	lines := []string{muted.Render(fmt.Sprintf("FOUND ON %s · %d of %d", strings.ToUpper(f.Source), m.pick+1, len(m.found)))}
	if f.Image != "" {
		lines = append(append(lines, m.imageLines(f.Image, width)...), "")
	}
	lines = append(lines, accent.Bold(true).Render(clip(safeText(f.Title), width)))
	var subtitle []string
	if f.Year > 0 {
		subtitle = append(subtitle, strconv.Itoa(f.Year))
	}
	if f.Creator != "" {
		subtitle = append(subtitle, f.Creator)
	}
	lines = append(lines, muted.Render(clip(safeText(strings.Join(subtitle, " · ")), width)), "")
	if f.Creator != "" {
		lines = append(lines, libraryField(it.kind().creator, f.Creator, width))
	}
	for _, d := range f.Details {
		lines = append(lines, libraryField(d.Label, d.Value, width))
	}
	if f.URL != "" {
		lines = append(lines, libraryField("Link", f.URL, width))
	}
	if f.Description != "" {
		lines = append(lines, "")
		lines = append(lines, wrapText(f.Description, width)...)
	}
	var fills []string
	if it.Creator == "" && f.Creator != "" {
		fills = append(fills, strings.ToLower(it.kind().creator))
	}
	if it.URL == "" && f.URL != "" {
		fills = append(fills, "link")
	}
	if it.image() == "" && f.Image != "" {
		fills = append(fills, "image")
	}
	saves := append([]string{"description", "details", "year"}, fills...)
	kept := "title and notes"
	if it.image() != "" {
		kept = "title, notes and image"
	}
	note := "Saves the " + strings.Join(saves[:len(saves)-1], ", ") + " and " + saves[len(saves)-1] + ". Your " + kept + " stay as they are."
	return append(lines, "", muted.Render(note))
}

func (m *libraryModel) View() string {
	lw, rw, rows := m.sizes()
	heading := "LIBRARY"
	if m.filter >= 0 {
		heading += " · " + libraryTypes[m.filter].group
	}
	left := []string{muted.Render(heading)}
	if m.searching || m.search.Value() != "" {
		left[0] = clip(m.search.View(), lw)
	}
	items := m.visible()
	var lines []string
	cursorLine := 0
	for i, it := range items {
		if i == 0 || items[i-1].MediaType != it.MediaType {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, "  "+areaHeader.Render(it.kind().group))
		}
		if i == m.cursor {
			cursorLine = len(lines)
		}
		label := it.statusMark() + " " + agendaPrefix(it.Metadata) + safeText(it.Title)
		if it.year() > 0 {
			label += " " + muted.Render(strconv.Itoa(it.year()))
		}
		lines = append(lines, row(label, i, m.cursor, lw-2))
	}
	if len(items) == 0 && !m.busy {
		lines = append(lines, muted.Render("Nothing here · a to add"))
	}
	start := startRow(cursorLine, rows)
	left = append(left, lines[start:min(len(lines), start+rows)]...)

	cw := rw - 2
	var right []string
	if it, ok := m.selected(); ok {
		if m.found != nil && it.ID == m.foundFor {
			right = m.foundView(it, cw)
		} else {
			var at int
			right, at = m.detail(it, cw)
			m.scroll = scrollFor(at, m.scroll, rows)
		}
	}
	m.scroll = min(m.scroll, max(0, len(right)-rows-1))
	right = right[min(m.scroll, len(right)):]
	if len(right) > rows+1 {
		right = right[:rows+1]
	}
	content := strings.Join(right, "\n")
	if m.modal != nil {
		content = m.modal.view(cw)
	}
	footer := "j/k · Tab mentions · e edit · s status · n notes · * agenda · f find online · a add · t type · / search · PgDn scroll · " + exitHint("q")
	switch {
	case m.searching:
		footer = "Type to filter · Enter keep · Esc clear"
	case m.found != nil:
		footer = "Enter save these details · Tab next match · Esc cancel"
	case m.focus.on:
		footer = "j/k mention · Enter open · Esc back to library · " + exitHint("q")
	}
	return m.draw(strings.Join(left, "\n"), content, footer)
}
