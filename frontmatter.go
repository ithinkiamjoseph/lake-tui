package main

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Front matter is a view of database columns and links, never stored in a note's
// content. It is drawn from the row when a note opens and written back on save.
type frontMatter struct {
	present  bool
	lines    int // buffer lines the block occupies
	project  string
	tags     []string
	related  []string
	problems []string // when non-empty, no field is written
}

var (
	frontKeyLine = regexp.MustCompile(`^\s*([A-Za-z_]+)\s*:(.*)$`)
	wikiLink     = regexp.MustCompile(`\[\[([^\[\]]*)\]\]`)
)

// splitFrontMatter separates a leading front matter block from the note body.
// The block starts with "---" and runs to a closing "---", or, while it is still
// being typed, through the run of "key:" lines after the opener.
func splitFrontMatter(buffer string) (frontMatter, string) {
	lines := strings.Split(buffer, "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return frontMatter{}, buffer
	}
	end, next := -1, -1
	for i := 1; i < min(len(lines), 30); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end, next = i, i+1
			break
		}
	}
	if end < 0 {
		end = 1
		for end < len(lines) && frontKeyLine.MatchString(lines[end]) {
			end++
		}
		next = end
	}
	fm := frontMatter{present: true, lines: next}
	keys := 0
	for _, line := range lines[1:end] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		match := frontKeyLine.FindStringSubmatch(line)
		if match == nil {
			return frontMatter{}, buffer
		}
		keys++
		value := strings.TrimSpace(match[2])
		switch strings.ToLower(match[1]) {
		case "project":
			fm.project = strings.Trim(value, "[]")
		case "tags":
			fm.tags = splitList(value, func(s string) string { return strings.TrimPrefix(s, "#") })
		case "related":
			if strings.Count(value, "[[") != strings.Count(value, "]]") {
				fm.problems = append(fm.problems, "close each [[link]]")
				continue
			}
			if strings.Contains(value, "[[") {
				for _, m := range wikiLink.FindAllStringSubmatch(value, -1) {
					fm.related = appendUnique(fm.related, strings.TrimSpace(m[1]))
				}
			} else {
				fm.related = splitList(value, nil)
			}
		default:
			fm.problems = append(fm.problems, fmt.Sprintf("unknown field %q (use project, tags, related)", match[1]))
		}
	}
	if keys == 0 {
		return frontMatter{}, buffer
	}
	return fm, strings.Join(lines[next:], "\n")
}

func splitList(value string, clean func(string) string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if clean != nil {
			item = strings.TrimSpace(clean(item))
		}
		out = appendUnique(out, item)
	}
	return out
}

func appendUnique(list []string, item string) []string {
	if item == "" || slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, item) }) {
		return list
	}
	return append(list, item)
}

// formatFrontMatter draws the block for a note, or "" when nothing is linked.
func formatFrontMatter(project string, tags, related []string) string {
	if project == "" && len(tags) == 0 && len(related) == 0 {
		return ""
	}
	links := make([]string, len(related))
	for i, r := range related {
		links[i] = "[[" + r + "]]"
	}
	return "---\nproject: " + project + "\ntags: " + strings.Join(tags, ", ") +
		"\nrelated: " + strings.Join(links, ", ") + "\n---\n"
}

// noteLink is a core.links row joining two notes with relation "related".
type noteLink struct {
	ID     string `json:"id"`
	FromID string `json:"from_id"`
	ToID   string `json:"to_id"`
}

func (l noteLink) other(id string) string {
	if l.FromID == id {
		return l.ToID
	}
	return l.FromID
}

const noteLinkFilter = "relation=eq.related&from_table=eq.notes&to_table=eq.notes"

func (c *client) noteLinks() ([]noteLink, error) {
	filters, _ := url.ParseQuery(noteLinkFilter)
	return listRowsWithSoftDelete[noteLink](c, "links", "id,from_id,to_id", "created_at.asc,id.asc", filters, false)
}

func (c *client) linkNotes(from, to string) (noteLink, error) {
	var rows []noteLink
	body := map[string]any{"from_table": "notes", "from_id": from, "relation": "related", "to_table": "notes", "to_id": to, "visibility": "private"}
	if _, err := c.rest(http.MethodPost, "links", url.Values{"select": {"id,from_id,to_id"}}, "return=representation", body, &rows); err != nil {
		return noteLink{}, err
	}
	if len(rows) != 1 {
		return noteLink{}, fmt.Errorf("Supabase did not return the new link")
	}
	return rows[0], nil
}

func (c *client) unlink(id string) error {
	_, err := c.rest(http.MethodDelete, "links", url.Values{"id": {"eq." + id}}, "return=minimal", nil, nil)
	return err
}

// frontPlan is the database work a save needs to match the note's front matter.
type frontPlan struct {
	fields  map[string]any
	project *string
	tags    []string
	shown   []string // related note IDs the block now lists
	add     []string
	remove  []noteLink
	warning string
}

// planFront resolves front matter names against loaded projects and notes.
// A field whose names don't all resolve is left unchanged and reported.
func (m *notesModel) planFront(d *noteDraft) frontPlan {
	fm := d.front
	plan := frontPlan{fields: map[string]any{}, shown: d.shownRelated}
	if len(fm.problems) > 0 {
		plan.warning = "Front matter not saved: " + strings.Join(fm.problems, "; ")
		return plan
	}
	var warnings []string
	current := ""
	if d.ProjectID != nil {
		current = *d.ProjectID
	}
	switch {
	case fm.project == "" && d.shownProject && current != "":
		plan.project = new(string)
	case fm.project != "":
		i := slices.IndexFunc(m.projects, func(p project) bool { return strings.EqualFold(p.Name, fm.project) })
		if i < 0 {
			warnings = append(warnings, fmt.Sprintf("no project named %q", fm.project))
		} else if m.projects[i].ID != current {
			plan.project = &m.projects[i].ID
		}
	}
	if plan.project != nil {
		plan.fields["project_id"] = optional(*plan.project)
	}
	tags := fm.tags
	if tags == nil {
		tags = []string{}
	}
	if !slices.Equal(tags, d.Tags) && (len(tags) > 0 || len(d.Tags) > 0) {
		plan.tags = tags
		plan.fields["tags"] = tags
	}
	var want []string
	var missing []string
	for _, name := range fm.related {
		var best *noteDraft
		for _, n := range m.notes {
			if n.ID != "" && n != d && strings.EqualFold(n.Title, name) && (best == nil || n.UpdatedAt.After(best.UpdatedAt)) {
				best = n
			}
		}
		if best == nil {
			missing = append(missing, fmt.Sprintf("%q", name))
		} else if !slices.Contains(want, best.ID) {
			want = append(want, best.ID)
		}
	}
	if len(missing) > 0 {
		warnings = append(warnings, "no note titled "+strings.Join(missing, ", "))
	} else {
		plan.shown = want
		for _, id := range want {
			if !slices.ContainsFunc(d.related, func(l noteLink) bool { return l.other(d.ID) == id }) {
				plan.add = append(plan.add, id)
			}
		}
		// Only drop links the block was showing, so links made elsewhere survive.
		for _, l := range d.related {
			if other := l.other(d.ID); slices.Contains(d.shownRelated, other) && !slices.Contains(want, other) {
				plan.remove = append(plan.remove, l)
			}
		}
	}
	if len(warnings) > 0 {
		plan.warning = "Front matter: " + strings.Join(warnings, "; ")
	}
	return plan
}

// frontBuffer is the editor text for a note: its front matter, then its content.
func (m *notesModel) frontBuffer(d *noteDraft) string {
	content := strings.ReplaceAll(d.Content, "\r\n", "\n")
	projectName := ""
	d.shownProject = false
	if d.ProjectID != nil {
		if i := slices.IndexFunc(m.projects, func(p project) bool { return p.ID == *d.ProjectID }); i >= 0 {
			projectName, d.shownProject = m.projects[i].Name, true
		}
	}
	var related []string
	d.shownRelated = nil
	for _, l := range d.related {
		other := l.other(d.ID)
		i := slices.IndexFunc(m.notes, func(n *noteDraft) bool { return n.ID == other })
		if i >= 0 && m.notes[i].Title != "" && !slices.Contains(d.shownRelated, other) {
			related = append(related, m.notes[i].Title)
			d.shownRelated = append(d.shownRelated, other)
		}
	}
	block := formatFrontMatter(projectName, d.Tags, related)
	d.front, _ = splitFrontMatter(block + content)
	return block + content
}
