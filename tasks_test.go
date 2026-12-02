package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestParseDay(t *testing.T) {
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.Local) // a Wednesday
	cases := map[string]string{
		"": "", "today": "2026-12-02", "tom": "2026-12-03", "+3": "2026-12-05", "+2w": "2026-12-16",
		"fri": "2026-12-04", "wed": "2026-12-09", "Monday": "2026-12-07", "12-25": "2026-12-25",
		"1/5": "2027-01-05", "2027-03-01": "2027-03-01",
	}
	for input, want := range cases {
		if got, err := parseDay(input, now); err != nil || got != want {
			t.Errorf("parseDay(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, bad := range []string{"soon", "2026-13-01", "+x", "fr"} {
		if _, err := parseDay(bad, now); err == nil {
			t.Errorf("parseDay(%q) should fail", bad)
		}
	}
}

func headingProject() *tasksModel {
	headings, _ := json.Marshal([]string{"Next", "Task Features", "Empty"})
	return &tasksModel{frame: frame{width: 120, height: 30, right: true}, side: firstProject,
		projects: []project{{ID: "p", Name: "Lake", Status: "active", Metadata: metadata{"headings": headings}}},
		tasks: []task{
			{ID: "feature", Title: "Feature work", ProjectID: "p", Status: "todo", Metadata: metadataWith(nil, "heading", "Task Features")},
			{ID: "loose", Title: "Loose task", ProjectID: "p", Status: "todo"},
			{ID: "next", Title: "Next thing", ProjectID: "p", Status: "todo", Metadata: metadataWith(nil, "heading", "Next")},
			{ID: "stale", Title: "Stale heading", ProjectID: "p", Status: "todo", Metadata: metadataWith(nil, "heading", "Gone")},
		}}
}

func TestProjectHeadingsGroupTasks(t *testing.T) {
	m := headingProject()
	var ids []string
	for _, t := range m.visible() {
		ids = append(ids, t.ID)
	}
	if strings.Join(ids, " ") != "loose stale next feature" {
		t.Fatalf("heading order = %v", ids)
	}
	view := m.View()
	order := []string{"Loose task", "Stale heading", "Next ─", "Next thing", "Task Features ─", "Feature work", "Empty ─"}
	at := 0
	for _, s := range order {
		i := strings.Index(view[at:], s)
		if i < 0 {
			t.Fatalf("view missing %q after offset %d:\n%s", s, at, view)
		}
		at += i
	}
}

func TestDueDateAndHeadingWrites(t *testing.T) {
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return response(200, `[{"metadata":{"heading":"Next"},"updated_at":"2026-12-01T00:00:00+00:00"}]`)
		}
		body, _ := io.ReadAll(r.Body)
		writes = append(writes, r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("id")+" "+string(body))
		if r.Method == http.MethodPatch && strings.Contains(string(body), "metadata") {
			return response(200, `[{"id":"x"}]`)
		}
		h := http.Header{"Content-Range": {"0-0/1"}}
		return &http.Response{StatusCode: 204, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	m := headingProject()
	m.api = c
	m.busy = false

	// d on the first task ("Loose task") sets a due date from a friendly phrase.
	press(m, "d")
	m.modal.fields[0].SetValue("2026-12-24")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(taskChanged); msg.err != nil || msg.action != "Due 2026-12-24" {
		t.Fatalf("due: %+v", msg)
	}
	if len(writes) != 1 || !strings.Contains(writes[0], `PATCH /rest/v1/tasks eq.loose {"due_date":"2026-12-24"}`) {
		t.Fatalf("due writes = %v", writes)
	}

	// m moves the task under a heading in the same project.
	m.busy, writes = false, nil
	press(m, "m")
	m.modal.choice = slices.Index(m.modal.choices, "Lake › Task Features")
	if m.modal.choice < 0 {
		t.Fatalf("move choices = %v", m.modal.choices)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(taskChanged); msg.err != nil {
		t.Fatalf("move: %v", msg.err)
	}
	if len(writes) != 1 || !strings.Contains(writes[0], `"heading":"Task Features"`) || strings.Contains(writes[0], "project_id") {
		t.Fatalf("move writes = %v", writes)
	}

	// H adds a heading to the project's metadata, rejecting duplicates.
	m.busy, writes = false, nil
	press(m, "H")
	m.modal.fields[0].SetValue("next")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal == nil || m.modal.message == "" {
		t.Fatal("duplicate heading accepted")
	}
	m.modal.fields[0].SetValue("Later")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(taskChanged); msg.err != nil {
		t.Fatalf("heading: %v", msg.err)
	}
	if len(writes) != 1 || !strings.Contains(writes[0], `PATCH /rest/v1/projects eq.p`) ||
		!strings.Contains(writes[0], `"headings":["Next","Task Features","Empty","Later"]`) {
		t.Fatalf("heading writes = %v", writes)
	}

	// a in a project defaults the new task to the selected task's heading.
	m.busy, writes = false, nil
	m.cursor = 2 // "Next thing"
	press(m, "a")
	if m.modal.choices[m.modal.choice] != "Next" {
		t.Fatalf("add heading default = %q", m.modal.choices[m.modal.choice])
	}
	m.modal.fields[0].SetValue("New one")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(taskChanged); msg.err != nil {
		t.Fatalf("add: %v", msg.err)
	}
	if len(writes) != 1 || !strings.Contains(writes[0], `"metadata":{"heading":"Next"}`) || !strings.Contains(writes[0], `"project_id":"p"`) {
		t.Fatalf("add writes = %v", writes)
	}
}

func TestRenameAndDeleteHeading(t *testing.T) {
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return response(200, `[{"metadata":{},"updated_at":"2026-12-01T00:00:00+00:00"}]`)
		}
		body, _ := io.ReadAll(r.Body)
		writes = append(writes, r.URL.Path+" "+r.URL.Query().Get("id")+" "+string(body))
		return response(200, `[{"id":"x"}]`)
	})
	m := headingProject()
	m.api = c
	// Rows: Loose task, Stale heading, [Next], Next thing, [Task Features], Feature work, [Empty].
	m.cursor = 2
	if h, ok := m.currentHeading(); !ok || h != 0 {
		t.Fatalf("cursor 2 should be the Next heading, got %d %v", h, ok)
	}
	if view := m.View(); !strings.Contains(view, "› Next ─") || !strings.Contains(view, "e rename heading") {
		t.Fatalf("heading row not selectable:\n%s", view)
	}

	press(m, "e")
	m.modal.fields[0].SetValue("task features")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal == nil || m.modal.message == "" {
		t.Fatal("rename onto another heading accepted")
	}
	m.modal.fields[0].SetValue("Now")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(taskChanged); msg.err != nil || msg.action != "Heading renamed" {
		t.Fatalf("rename: %+v", msg)
	}
	if len(writes) != 2 || !strings.Contains(writes[0], `/rest/v1/tasks eq.next {"metadata":{"heading":"Now"}}`) ||
		!strings.Contains(writes[1], `/rest/v1/projects eq.p {"metadata":{"headings":["Now","Task Features","Empty"]}}`) {
		t.Fatalf("rename writes = %v", writes)
	}

	m.busy, writes = false, nil
	m.cursor = 4 // Task Features
	press(m, "x")
	if !strings.Contains(m.modal.message, "1 task stays") {
		t.Fatalf("delete confirm = %q", m.modal.message)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(taskChanged); msg.err != nil || msg.action != "Heading deleted" {
		t.Fatalf("delete: %+v", msg)
	}
	if len(writes) != 2 || !strings.Contains(writes[0], `"headings":["Next","Empty"]`) ||
		!strings.Contains(writes[1], `/rest/v1/tasks eq.feature {"metadata":{"heading":""}}`) {
		t.Fatalf("delete writes = %v", writes)
	}
	if m.project("p").headings()[1] != "Task Features" {
		t.Fatal("submit should not change local headings before the reload")
	}
}
