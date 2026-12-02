package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSplitFrontMatter(t *testing.T) {
	fm, body := splitFrontMatter("---\nproject: Lake\ntags: #research, tui, research\nrelated: [[Roadmap, v2]], [[Things]]\n---\n# Body\ntext")
	if !fm.present || fm.lines != 5 || fm.project != "Lake" || body != "# Body\ntext" ||
		!slices.Equal(fm.tags, []string{"research", "tui"}) || !slices.Equal(fm.related, []string{"Roadmap, v2", "Things"}) {
		t.Fatalf("parsed %+v, body %q", fm, body)
	}
	// While typing, the block runs through its key lines even before the closing ---.
	if fm, body := splitFrontMatter("---\nproject: Lake\nNotes here"); fm.project != "Lake" || body != "Notes here" {
		t.Fatalf("unclosed: %+v %q", fm, body)
	}
	if fm, _ := splitFrontMatter("---\nprojec: Lake\n---\n"); len(fm.problems) != 1 {
		t.Fatalf("unknown key not reported: %+v", fm)
	}
	if fm, _ := splitFrontMatter("---\nrelated: [[Road\n---\n"); len(fm.problems) != 1 {
		t.Fatalf("unclosed link not reported: %+v", fm)
	}
	for _, content := range []string{"---\nJust a rule\n---\ntext", "--- \n\nHello", "Plain note", "---"} {
		if fm, body := splitFrontMatter(content); fm.present || body != content {
			t.Errorf("%q treated as front matter: %+v", content, fm)
		}
	}
	if formatFrontMatter("", nil, nil) != "" {
		t.Fatal("empty front matter should not be shown")
	}
}

func TestFrontMatterSavesColumnsAndLinks(t *testing.T) {
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		writes = append(writes, r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("id")+" "+string(body))
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/v1/links":
			var link map[string]string
			_ = json.Unmarshal(body, &link)
			return response(201, `[{"id":"new-link","from_id":"`+link["from_id"]+`","to_id":"`+link["to_id"]+`"}]`)
		case r.Method == http.MethodDelete:
			return response(204, "")
		}
		h := http.Header{"Content-Range": {"0-0/1"}}
		return &http.Response{StatusCode: 204, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	m := newNotes(c)
	m.today = "2026-12-02"
	lake, other := "lake-id", "other-id"
	m.Update(notesLoaded{
		dailyID:  "research",
		projects: []project{{ID: lake, Name: "Lake"}, {ID: other, Name: "Garden"}},
		links:    []noteLink{{ID: "old-link", FromID: "roadmap", ToID: "research"}, {ID: "hidden", FromID: "research", ToID: "gone"}},
		notes: []note{
			{ID: "research", Title: "Research", Content: "Research\nbody", ProjectID: &other, Tags: []string{"old"}},
			{ID: "roadmap", Title: "Roadmap", UpdatedAt: time.Now()},
			{ID: "things", Title: "Things"},
		},
	})
	want := "---\nproject: Garden\ntags: old\nrelated: [[Roadmap]]\n---\nResearch\nbody"
	if m.editor.Value() != want {
		t.Fatalf("buffer = %q", m.editor.Value())
	}

	// An unknown project leaves the project alone but still saves the rest.
	m.editor.SetValue("---\nproject: Lak\ntags: tui\nrelated: [[Things]]\n---\nResearch\nbody")
	m.revise(m.editor.Value())
	m.Update(m.save(m.active)())
	if !strings.Contains(m.status, `no project named "Lak"`) || strings.Contains(writes[0], "project_id") ||
		!strings.Contains(writes[0], `"tags":["tui"]`) || strings.Contains(writes[0], "---") {
		t.Fatalf("status %q, writes %v", m.status, writes)
	}
	if len(writes) != 3 || !strings.HasPrefix(writes[1], "DELETE /rest/v1/links eq.old-link") ||
		!strings.Contains(writes[2], `"from_id":"research"`) || !strings.Contains(writes[2], `"to_id":"things"`) {
		t.Fatalf("link writes = %v", writes)
	}
	if !slices.ContainsFunc(m.notes, func(d *noteDraft) bool { return d.ID == "things" && len(d.related) == 1 }) {
		t.Fatal("the linked note did not learn about its new link")
	}

	// Fixing the name sets the project; removing the block clears what it showed.
	writes = nil
	m.editor.SetValue("---\nproject: lake\ntags: tui\nrelated: [[Things]]\n---\nResearch\nbody")
	m.revise(m.editor.Value())
	m.Update(m.save(m.active)())
	if m.status != "" || len(writes) != 1 || !strings.Contains(writes[0], `"project_id":"lake-id"`) {
		t.Fatalf("status %q, writes %v", m.status, writes)
	}
	writes = nil
	m.editor.SetValue("Research\nbody")
	m.revise(m.editor.Value())
	m.Update(m.save(m.active)())
	if len(writes) != 2 || !strings.Contains(writes[0], `"project_id":null`) || !strings.Contains(writes[0], `"tags":[]`) ||
		!strings.HasPrefix(writes[1], "DELETE /rest/v1/links eq.new-link") {
		t.Fatalf("clearing writes = %v", writes)
	}
	if d := m.active; d.ProjectID != nil || len(d.Tags) != 0 || len(d.related) != 1 || d.related[0].ID != "hidden" {
		t.Fatalf("cleared state = %+v, links %v", d.note, d.related)
	}
	if m.frontBuffer(m.active) != "Research\nbody" {
		t.Fatal("a note with nothing linked should have no front matter")
	}
}
