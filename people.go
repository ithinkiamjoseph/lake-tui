package main

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const personColumns = "id,name,role,relationship,birthday,contact_info,notes,visibility,areas,metadata,updated_at"

type person struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Role         string    `json:"role"`
	Relationship string    `json:"relationship"`
	Birthday     string    `json:"birthday"`
	ContactInfo  metadata  `json:"contact_info"`
	Notes        string    `json:"notes"`
	Visibility   string    `json:"visibility"`
	Areas        []string  `json:"areas"`
	Metadata     metadata  `json:"metadata"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Roles in display order, matching core.family_role.
var personRoles = []string{"parent", "kid", "extended", "contact"}
var roleGroups = map[string]string{"parent": "FAMILY", "kid": "FAMILY", "extended": "EXTENDED FAMILY", "contact": "CONTACTS"}

// Contact fields Lake edits inside contact_info; other keys there are kept as they are.
var contactFields = []struct{ key, label string }{{"email", "Email"}, {"phone", "Phone"}, {"address", "Address"}}

func (p person) contact(key string) string { return metadataValue[string](p.ContactInfo, key) }
func (p person) aliases() []string         { return metadataValue[[]string](p.Metadata, "aliases") }

func roleRank(role string) int {
	if i := slices.Index(personRoles, role); i >= 0 {
		return i
	}
	return len(personRoles)
}

// birthdayDetail adds age and days until the next birthday to a YYYY-MM-DD date.
func birthdayDetail(birthday string, now time.Time) string {
	born, err := time.ParseInLocation(time.DateOnly, birthday, now.Location())
	if err != nil {
		return birthday
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	next := time.Date(today.Year(), born.Month(), born.Day(), 0, 0, 0, 0, now.Location())
	if next.Before(today) {
		next = next.AddDate(1, 0, 0)
	}
	age := next.Year() - born.Year() - 1
	days := int(next.Sub(today).Hours()/24 + 0.5)
	when := fmt.Sprintf("birthday in %d days", days)
	switch days {
	case 0:
		age++
		when = "birthday today"
	case 1:
		when = "birthday tomorrow"
	}
	if age < 0 {
		return birthday + " · " + when
	}
	return fmt.Sprintf("%s · age %d · %s", birthday, age, when)
}

// personLink is a row of core.v_item_links: something linked to a person, with its title.
type personLink struct {
	ItemID     string    `json:"item_id"`
	Direction  string    `json:"direction"`
	Relation   string    `json:"relation"`
	OtherTable string    `json:"other_table"`
	OtherTitle string    `json:"other_title"`
	CreatedAt  time.Time `json:"created_at"`
}

// linkKinds names the tables links come from; others show their table name.
var linkKinds = map[string]string{
	"notes": "Note", "tasks": "Task", "entries": "Entry", "projects": "Project", "people": "Person",
	"library": "Library", "places": "Place", "calendar_events": "Event", "records": "Record",
}

func (c *client) personLinks() (map[string][]personLink, error) { return c.itemLinks("people") }

// itemLinks loads every link to or from rows of a table, keyed by row id.
func (c *client) itemLinks(table string) (map[string][]personLink, error) {
	filters := url.Values{"item_table": {"eq." + table}}
	links, err := listRowsWithSoftDelete[personLink](c, "v_item_links",
		"item_id,direction,relation,other_table,other_title,created_at", "created_at.desc,link_id.asc", filters, false)
	if err != nil {
		return nil, err
	}
	byItem := map[string][]personLink{}
	for _, l := range links {
		byItem[l.ItemID] = append(byItem[l.ItemID], l)
	}
	return byItem, nil
}

type peopleLoaded struct {
	people []person
	links  map[string][]personLink
	err    error
}

type personChanged struct {
	err          error
	action, id   string
	draft        string
	selectByName string
}

type personNotesClosed struct {
	person        person
	content, path string
	err           error
}

type peopleModel struct {
	frame
	api       *client
	people    []person
	links     map[string][]personLink
	cursor    int
	search    textinput.Model
	searching bool
	modal     *form
	editing   *person // nil while adding someone new
}

func newPeople(c *client) *peopleModel {
	search := textinput.New()
	search.Prompt = "/ "
	search.Placeholder = "Search people"
	return &peopleModel{frame: frame{busy: true, status: "Loading people…"}, api: c, search: search}
}

func (m *peopleModel) load() tea.Cmd {
	api := m.api
	return func() tea.Msg { return loadPeople(api) }
}

func loadPeople(api *client) peopleLoaded {
	people, err := listRows[person](api, "people", personColumns, "name.asc,id.asc", nil)
	if err != nil {
		return peopleLoaded{err: err}
	}
	links, err := api.personLinks()
	if err != nil {
		err = fmt.Errorf("links unavailable: %w", err)
	}
	return peopleLoaded{people, links, err}
}

func (m *peopleModel) Init() tea.Cmd { return m.load() }

// visible is the filtered list, family first, then by name.
func (m *peopleModel) visible() []person {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	var visible []person
	for _, p := range m.people {
		haystack := strings.ToLower(strings.Join(append([]string{p.Name, p.Relationship, p.contact("email")}, p.aliases()...), " "))
		if query == "" || strings.Contains(haystack, query) {
			visible = append(visible, p)
		}
	}
	slices.SortStableFunc(visible, func(a, b person) int {
		if ga, gb := roleGroups[a.Role], roleGroups[b.Role]; ga != gb {
			return roleRank(a.Role) - roleRank(b.Role)
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return visible
}

func (m *peopleModel) selected() (person, bool) {
	people := m.visible()
	if m.cursor < len(people) {
		return people[m.cursor], true
	}
	return person{}, false
}

func (m *peopleModel) openForm(p *person) tea.Cmd {
	m.editing = p
	title := "Add person"
	value := person{Role: "contact"}
	if p != nil {
		title, value = "Edit "+safeText(p.Name), *p
	}
	labels := []string{"Name", "Relationship", "Birthday"}
	for _, f := range contactFields {
		labels = append(labels, f.label)
	}
	m.modal = newForm("person", title, personRoles, append(labels, "Aliases")...)
	values := []string{value.Name, value.Relationship, value.Birthday}
	for _, f := range contactFields {
		values = append(values, value.contact(f.key))
	}
	values = append(values, strings.Join(value.aliases(), ", "))
	for i, v := range values {
		m.modal.fields[i].SetValue(v)
		m.modal.fields[i].CursorEnd()
	}
	m.modal.choice = max(0, slices.Index(personRoles, value.Role))
	m.modal.choiceLabel = "Role"
	m.modal.hint = "Tab field · ←/→ role · Birthday YYYY-MM-DD · Enter save · Esc cancel"
	return textBlink()
}

func (m *peopleModel) submit() tea.Cmd {
	f := m.modal
	value := func(i int) string { return strings.TrimSpace(f.fields[i].Value()) }
	name := value(0)
	if name == "" {
		f.message = "Enter a name."
		return nil
	}
	birthday := value(2)
	if birthday != "" {
		if _, err := time.Parse(time.DateOnly, birthday); err != nil {
			f.message = "Use YYYY-MM-DD for the birthday."
			return nil
		}
	}
	var current person
	if m.editing != nil {
		current = *m.editing
	}
	contact := maps.Clone(current.ContactInfo)
	if contact == nil {
		contact = metadata{}
	}
	for i, field := range contactFields {
		if v := value(3 + i); v != "" {
			contact = metadataWith(contact, field.key, v)
		} else {
			delete(contact, field.key)
		}
	}
	aliases := splitList(value(3+len(contactFields)), nil)
	if aliases == nil {
		aliases = []string{}
	}
	body := map[string]any{
		"name": name, "role": personRoles[f.choice], "relationship": optional(value(1)),
		"birthday": optional(birthday), "contact_info": contact,
	}
	m.modal, m.busy, m.status = nil, true, "Saving…"
	api, id := m.api, current.ID
	if id == "" {
		body["visibility"] = "private"
		body["metadata"] = metadataWith(metadata{}, "aliases", aliases)
		return func() tea.Msg {
			return personChanged{err: api.change("people", "", body), action: "Person added", selectByName: name}
		}
	}
	aliasesChanged := !slices.Equal(aliases, current.aliases()) && (len(aliases) > 0 || len(current.aliases()) > 0)
	return func() tea.Msg {
		err := api.change("people", id, body)
		if err == nil && aliasesChanged {
			err = updateMetadata(api, "people", id, "aliases", aliases)
		}
		return personChanged{err: err, action: "Saved " + name, id: id}
	}
}

func (m *peopleModel) editNotes(p person) tea.Cmd {
	cmd, err := editMarkdown(p.Notes, func(content, path string, err error) tea.Msg {
		return personNotesClosed{p, content, path, err}
	})
	if err != nil {
		m.status = resultStatus(err, "")
		return nil
	}
	m.busy = true
	return cmd
}

func (m *peopleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case peopleLoaded:
		m.busy = false
		if msg.people == nil && msg.err != nil {
			m.status = resultStatus(msg.err, "")
			return m, nil
		}
		m.people, m.links = msg.people, msg.links
		if msg.err != nil {
			m.status = resultStatus(msg.err, "")
		}
		m.cursor = moveCursor(m.cursor, 0, len(m.visible()))
		if m.status == "Loading people…" || m.status == "Refreshing…" {
			m.status = ""
		}
		return m, nil
	case personChanged:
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
		return m, func() tea.Msg { return peopleReloaded{loadPeople(api), msg} }
	case peopleReloaded:
		m.Update(msg.peopleLoaded)
		// Keep the cursor on the person just saved or added.
		for i, p := range m.visible() {
			if (msg.changed.id != "" && p.ID == msg.changed.id) || (msg.changed.id == "" && p.Name == msg.changed.selectByName) {
				m.cursor = i
			}
		}
		return m, nil
	case personNotesClosed:
		m.busy = false
		if msg.err != nil {
			m.status = "Draft kept at " + msg.path + " · " + resultStatus(msg.err, "")
			return m, nil
		}
		if msg.content == msg.person.Notes {
			_ = os.Remove(msg.path)
			return m, nil
		}
		m.busy, m.status = true, "Saving…"
		api, p := m.api, msg.person
		return m, func() tea.Msg {
			err := api.change("people", p.ID, map[string]any{"notes": optional(strings.TrimRight(msg.content, "\n"))})
			return personChanged{err: err, action: "Notes saved for " + p.Name, id: p.ID, draft: msg.path}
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

type peopleReloaded struct {
	peopleLoaded
	changed personChanged
}

func (m *peopleModel) key(key tea.KeyMsg) tea.Cmd {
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
		m.cursor = moveCursor(0, 0, len(m.visible()))
		return cmd
	}
	switch name {
	case "q":
		return tea.Quit
	case "up", "down", "j", "k":
		m.cursor = moveCursor(m.cursor, direction(name), len(m.visible()))
		return nil
	case "/":
		m.searching = true
		return m.search.Focus()
	}
	if m.busy {
		return nil
	}
	p, ok := m.selected()
	switch name {
	case "r":
		m.busy, m.status = true, "Refreshing…"
		return m.load()
	case "a":
		return m.openForm(nil)
	case "e", "enter":
		if ok {
			return m.openForm(&p)
		}
	case "n":
		if ok {
			return m.editNotes(p)
		}
	}
	return nil
}

func (m *peopleModel) detail(p person, width int) []string {
	lines := []string{accent.Bold(true).Render(clip(safeText(p.Name), width))}
	subtitle := p.Role
	if p.Relationship != "" {
		subtitle += " · " + p.Relationship
	}
	lines = append(lines, muted.Render(clip(safeText(subtitle), width)), "")
	field := func(label, value string) {
		text := muted.Render("—")
		if value != "" {
			text = safeText(value)
		}
		lines = append(lines, clip(area.Render(fmt.Sprintf("%-12s", label))+text, width))
	}
	birthday := ""
	if p.Birthday != "" {
		birthday = birthdayDetail(p.Birthday, time.Now())
	}
	field("Birthday", birthday)
	for _, f := range contactFields {
		field(f.label, p.contact(f.key))
	}
	field("Aliases", strings.Join(p.aliases(), ", "))
	// Other contact_info keys are shown read-only so nothing stored is hidden.
	var extra []string
	for key := range p.ContactInfo {
		if !slices.ContainsFunc(contactFields, func(f struct{ key, label string }) bool { return f.key == key }) {
			extra = append(extra, key)
		}
	}
	slices.Sort(extra)
	for _, key := range extra {
		field(key, strings.Trim(string(p.ContactInfo[key]), `"`))
	}
	field("Visibility", p.Visibility)
	lines = append(lines, m.linkLines(p, width)...)
	lines = append(lines, "", muted.Render("NOTES"))
	if strings.TrimSpace(p.Notes) == "" {
		lines = append(lines, muted.Render("No notes · press n to write some"))
	}
	code := false
	for _, line := range strings.Split(strings.TrimRight(p.Notes, "\n"), "\n") {
		if strings.TrimSpace(p.Notes) == "" {
			break
		}
		fence := strings.HasPrefix(strings.TrimSpace(line), "```")
		lines = append(lines, renderMarkdownLine(line, width, code || fence)...)
		if fence {
			code = !code
		}
	}
	return lines
}

func (m *peopleModel) View() string {
	lw, rw, rows := m.sizes()
	left := []string{clip(m.search.View(), lw)}
	if !m.searching && m.search.Value() == "" {
		left[0] = muted.Render("PEOPLE")
	}
	people := m.visible()
	var lines []string
	cursorLine := 0
	for i, p := range people {
		if i == 0 || roleGroups[p.Role] != roleGroups[people[i-1].Role] {
			if i > 0 {
				lines = append(lines, "")
			}
			group := roleGroups[p.Role]
			if group == "" {
				group = strings.ToUpper(p.Role)
			}
			lines = append(lines, "  "+areaHeader.Render(group))
		}
		if i == m.cursor {
			cursorLine = len(lines)
		}
		label := safeText(p.Name)
		if p.Relationship != "" {
			label += " " + muted.Render(safeText(p.Relationship))
		}
		lines = append(lines, row(label, i, m.cursor, lw-2))
	}
	if len(people) == 0 && !m.busy {
		lines = append(lines, muted.Render("No people"))
	}
	start := startRow(cursorLine, rows)
	left = append(left, lines[start:min(len(lines), start+rows)]...)

	cw := rw - 2
	var right []string
	if p, ok := m.selected(); ok {
		right = m.detail(p, cw)
	}
	if len(right) > rows+1 {
		right = right[:rows+1]
	}
	content := strings.Join(right, "\n")
	if m.modal != nil {
		content = m.modal.view(cw)
	}
	footer := "j/k · e edit · n notes · a add · / search · r refresh · " + exitHint("q")
	if m.searching {
		footer = "Type to filter · Enter keep · Esc clear"
	}
	return m.draw(strings.Join(left, "\n"), content, footer)
}

// linkLines lists what mentions or is linked to a person, newest first.
func (m *peopleModel) linkLines(p person, width int) []string {
	return linkList("LINKS", m.links[p.ID], width)
}

// linkList renders links under a heading, newest first, or nothing when there are none.
func linkList(heading string, links []personLink, width int) []string {
	if len(links) == 0 {
		return nil
	}
	lines := []string{"", muted.Render(fmt.Sprintf("%s · %d", heading, len(links)))}
	for _, l := range links {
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
		lines = append(lines, clip(label+clip(safeText(title), room)+suffix, width))
	}
	return lines
}
