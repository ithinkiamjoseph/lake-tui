package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func testClient(handler transportFunc) *client {
	return &client{
		config:  config{URL: "https://example.test", Key: "sb_publishable_test"},
		http:    &http.Client{Transport: handler},
		session: session{AccessToken: "user-token", ExpiresAt: time.Now().Add(time.Hour).Unix()},
	}
}

func response(code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestMetadataPatchPreservesKeysAndRetries(t *testing.T) {
	for _, table := range []string{"tasks", "notes"} {
		t.Run(table, func(t *testing.T) {
			calls := 0
			c := testClient(func(r *http.Request) (*http.Response, error) {
				calls++
				q := r.URL.Query()
				if r.URL.Path != "/rest/v1/"+table || q.Get("id") != "eq.test" || q.Get("deleted_at") != "is.null" ||
					r.Header.Get("Accept-Profile") != "core" || r.Header.Get("Content-Profile") != "core" {
					t.Fatalf("unexpected request %s %s %v", r.Method, r.URL, r.Header)
				}
				switch calls {
				case 1:
					return response(200, `[{"metadata":null,"updated_at":null}]`)
				case 2, 4:
					var patch struct{ Metadata metadata }
					if r.Method != "PATCH" || json.NewDecoder(r.Body).Decode(&patch) != nil {
						t.Fatalf("invalid patch: %s", r.Method)
					}
					if table == "tasks" && metadataValue[string](patch.Metadata, "notes") != "# detail" {
						t.Fatal("task notes missing from payload")
					}
					if table == "notes" && !metadataValue[bool](patch.Metadata, "pinned") {
						t.Fatal("pin missing from payload")
					}
					if calls == 2 {
						if q.Get("updated_at") != "is.null" {
							t.Fatal("missing null version condition")
						}
						return response(200, `[]`)
					}
					if q.Get("updated_at") != "eq.2026-11-30T08:00:00+00:00" ||
						string(patch.Metadata["other"]) != `{"large":9007199254740993}` {
						t.Fatalf("metadata or version lost: %v, %s", patch, r.URL)
					}
					return response(200, `[{"id":"test"}]`)
				case 3:
					return response(200, `[{"metadata":{"other":{"large":9007199254740993}},"updated_at":"2026-11-30T08:00:00+00:00"}]`)
				default:
					t.Fatalf("unexpected request %d", calls)
					return nil, nil
				}
			})
			var err error
			if table == "tasks" {
				err = updateMetadata(c, table, "test", "notes", "# detail")
			} else {
				err = updateMetadata(c, table, "test", "pinned", true)
			}
			if err != nil || calls != 4 {
				t.Fatalf("patch: %v, %d calls", err, calls)
			}
		})
	}
}

func press(m tea.Model, key string) tea.Cmd {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	if key == " " {
		msg.Type = tea.KeySpace
	}
	_, cmd := m.Update(msg)
	return cmd
}

func TestTaskUndoAndCompleted(t *testing.T) {
	var writes []string
	fail := false
	c := testClient(func(r *http.Request) (*http.Response, error) {
		var body struct{ Status string }
		id := r.URL.Query().Get("id")
		if r.Method != "PATCH" || r.URL.Path != "/rest/v1/tasks" || r.URL.Query().Get("deleted_at") != "is.null" ||
			json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatalf("unexpected task write %s %s", r.Method, r.URL)
		}
		writes = append(writes, id+" "+body.Status)
		if fail {
			return response(500, `{"message":"write failed"}`)
		}
		return response(204, "")
	})
	m := newTasks(c)
	m.right = true
	tasks := []task{{ID: "first", Status: "todo"}, {ID: "second", Status: "todo"},
		{ID: "old", Status: "done", UpdatedAt: time.Now().Add(-time.Hour)}}
	m.Update(tasksLoaded{tasks: tasks})
	for range 2 {
		cmd := press(m, " ")
		m.Update(cmd())
		m.Update(tasksLoaded{tasks: tasks})
	}
	m.side = logbookView
	if got := m.visible(); len(got) != 3 || got[0].ID != "second" || got[2].ID != "old" {
		t.Fatalf("unexpected completed ordering: %v", got)
	}
	fail = true
	cmd := press(m, "u")
	if m.side != inboxView || m.visible()[m.cursor].ID != "second" {
		t.Fatal("undo did not immediately reveal task")
	}
	m.Update(cmd())
	if m.side != logbookView || m.tasks[1].Status != "done" || len(m.completed) != 2 {
		t.Fatal("failed undo was not rolled back")
	}
	fail = false
	cmd = press(m, "u")
	m.Update(cmd())
	m.Update(tasksLoaded{tasks: tasks})
	m.side = logbookView
	m.cursor = 0
	cmd = press(m, " ")
	m.Update(cmd())
	if len(m.completed) != 0 || m.tasks[0].Status != "todo" || m.tasks[1].Status != "todo" {
		t.Fatal("completed toggle did not reopen remaining recent task")
	}
	if got := strings.Join(writes, ", "); got != "eq.first done, eq.second done, eq.second todo, eq.second todo, eq.first todo" {
		t.Fatalf("writes = %s", got)
	}
}

func TestProjectProgressAndVisibility(t *testing.T) {
	m := &tasksModel{side: firstProject, projects: []project{{ID: "p", Status: "active"}}, tasks: []task{
		{ID: "open", ProjectID: "p", Status: "todo"}, {ID: "done", ProjectID: "p", Status: "done"},
		{ID: "other", ProjectID: "q", Status: "done"},
	}}
	if got := m.projectProgress("p", 30); got != "[█████░░░░░] 1/2 · 50%" {
		t.Fatalf("progress = %q", got)
	}
	if got := m.projectProgress("q-empty", 30); got != "[░░░░░░░░░░] 0/0 · 0%" {
		t.Fatalf("empty progress = %q", got)
	}
	if visible := m.visible(); len(visible) != 1 || visible[0].ID != "open" {
		t.Fatalf("default project tasks = %v", visible)
	}
	press(m, "c")
	if visible := m.visible(); len(visible) != 2 || visible[1].ID != "done" {
		t.Fatalf("toggled project tasks = %v", visible)
	}
}

func TestNotesPinOrderAndSidebarLabel(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/rest/v1/projects" || r.URL.Path == "/rest/v1/links" {
			return response(200, "[]")
		}
		if r.URL.Query().Get("order") != "updated_at.desc,id.asc" || !strings.Contains(r.URL.Query().Get("select"), "metadata") {
			t.Fatalf("unexpected list query %s", r.URL)
		}
		return response(200, `[{"id":"new"},{"id":"new-pin","metadata":{"pinned":true}},
			{"id":"daily","metadata":{"daily_date":"2026-11-30"}},{"id":"old"},{"id":"old-pin","metadata":{"pinned":true}}]`)
	})
	m := newNotes(c)
	m.today = "2026-11-30"
	m.Update(m.Init()())
	if m.active.ID != "daily" || !m.editor.Focused() {
		t.Fatal("startup did not focus the daily note")
	}
	var ids []string
	for _, n := range m.visible() {
		ids = append(ids, n.ID)
	}
	if strings.Join(ids, ",") != "new-pin,old-pin,daily,new,old" {
		t.Fatalf("pin order = %v", ids)
	}
	n := note{Title: "界界界\nextra text", Metadata: metadataWith(metadataWith(nil, "pinned", true), "daily_date", "2026-11-30")}
	label := ansi.Strip(noteLabel(n, "2026-11-30", 16))
	if label != "★ 界界… [TODAY]" || lipWidth(label) > 16 {
		t.Fatalf("sidebar label = %q (%d cells)", label, lipWidth(label))
	}
}

func TestDailyNoteFindOrCreate(t *testing.T) {
	const date = "2026-11-30"
	exists := false
	posts := 0
	c := testClient(func(r *http.Request) (*http.Response, error) {
		const row = `[{"id":"daily","title":"2026-11-30","note_type":"scratch","metadata":{"daily_date":"2026-11-30"}}]`
		if r.Method == "GET" {
			if q := r.URL.Query(); q.Get("metadata->>daily_date") != "eq."+date || q.Get("deleted_at") != "is.null" {
				t.Fatalf("bad daily filter: %s", r.URL)
			}
			if exists {
				return response(200, row)
			}
			return response(200, "[]")
		}
		posts++
		var body struct {
			Title      string
			Type       string `json:"note_type"`
			Visibility string
			Areas      []string
			Metadata   map[string]string
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Title != date ||
			body.Type != "scratch" || body.Visibility != "private" || strings.Join(body.Areas, ",") != "personal" ||
			body.Metadata["daily_date"] != date || r.Header.Get("Prefer") != "return=representation" {
			t.Fatalf("bad daily create: %v", body)
		}
		exists = true
		return response(201, row)
	})
	for range 2 {
		n, err := c.dailyNote(date)
		if err != nil || n.ID != "daily" {
			t.Fatalf("daily note = %v, %v", n, err)
		}
	}
	if posts != 1 {
		t.Fatalf("daily creation requests = %d", posts)
	}
}

func TestConciergeConfirmationAndResult(t *testing.T) {
	calls := 0
	c := testClient(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]string
		if r.Method != "POST" || r.URL.Path != "/functions/v1/ingest-capture" ||
			r.Header.Get("Authorization") != "Bearer concierge" || r.Header.Get("x-capture-secret") != "concierge" || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Content-Profile") != "" || json.NewDecoder(r.Body).Decode(&body) != nil ||
			body["raw_text"] != "Title\n\nBody" || body["source"] != "api" {
			t.Fatalf("bad Concierge request: %s %s %v", r.Method, r.URL, body)
		}
		switch calls {
		case 1:
			return response(200, `{"status":"filed","target_table":"core.tasks","summary":"Follow up"}`)
		case 2:
			return response(202, `{"status":"needs_review"}`)
		default:
			return response(403, `{"error":"capture rejected"}`)
		}
	})
	m := newNotes(c)
	m.Update(notesLoaded{notes: []note{{ID: "1", Title: "Title", Content: "Body"}}})
	noteKey(m, tea.KeyCtrlF)
	if !strings.Contains(m.status, "CAPTURE_SECRET") || calls != 0 {
		t.Fatal("missing secret was not reported")
	}
	c.CaptureSecret = "concierge"
	if cmd := noteKey(m, tea.KeyCtrlF); cmd != nil || !strings.Contains(m.footerStatus(), "y/n") {
		t.Fatal("Concierge confirmation missing")
	}
	press(m, "n")
	if calls != 0 {
		t.Fatal("cancelled Concierge request was sent")
	}
	for _, want := range []string{"core.tasks · Follow up", "Saved for review", "Error · Supabase HTTP 403: capture rejected"} {
		noteKey(m, tea.KeyCtrlF)
		cmd := press(m, "y")
		m.Update(cmd())
		if m.status != want {
			t.Fatalf("footer = %q, want %q", m.status, want)
		}
	}
}

func TestCaptureSecretConfigAndOverride(t *testing.T) {
	t.Setenv("LAKE_SUPABASE_URL", "https://example.test")
	t.Setenv("LAKE_SUPABASE_ANON_KEY", "sb_publishable_test")
	t.Setenv("LAKE_CAPTURE_SECRET", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"CAPTURE_SECRET":" configured "}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"configured", "override"} {
		c, err := newClient(dir)
		if err != nil || c.CaptureSecret != want {
			t.Fatalf("capture secret was not loaded from expected source: %v", err)
		}
		t.Setenv("LAKE_CAPTURE_SECRET", "override")
	}
}

func TestThingsViewsAndSidebar(t *testing.T) {
	today := time.Now()
	day := func(offset int) string { return today.AddDate(0, 0, offset).Format(time.DateOnly) }
	m := &tasksModel{frame: frame{width: 120, height: 30}, projects: []project{{ID: "p", Name: "Garden", Status: "active"}}, tasks: []task{
		{ID: "inbox", Status: "todo", Areas: []string{"personal"}},
		{ID: "today", Status: "todo", DoDate: day(0), ProjectID: "p"},
		{ID: "later", Status: "todo", DoDate: day(5)},
		{ID: "soon", Status: "todo", DueDate: day(2), ProjectID: "p", Priority: 1},
		{ID: "any", Title: strings.Repeat("long title ", 12), Status: "todo", ProjectID: "p", Areas: []string{"homelife"}},
		{ID: "maybe", Status: "todo", Metadata: metadata{"someday": json.RawMessage("true")}},
		{ID: "done", Status: "done", ProjectID: "p", Priority: 1},
	}}
	want := map[int]string{inboxView: "inbox", todayView: "today", importantView: "soon", upcomingView: "soon later",
		anytimeView: "any today soon", somedayView: "maybe", logbookView: "done", firstProject: "today soon any"}
	for side, ids := range want {
		var got []string
		for _, t := range m.visibleIn(side) {
			got = append(got, t.ID)
		}
		if strings.Join(got, " ") != ids {
			t.Errorf("view %d = %v, want %s", side, got, ids)
		}
	}
	view := m.View()
	for _, s := range []string{"Important", "Upcoming", "Someday", "Logbook", "PROJECTS", "\U000F0A9F Garden", "1/4", "Personal"} {
		if !strings.Contains(view, s) {
			t.Errorf("view missing %q:\n%s", s, view)
		}
	}
	m.side = anytimeView
	view = m.View()
	lines := strings.Split(view, "\n")
	if !strings.Contains(view, "Homelife") || !strings.Contains(view, "No Area") || !strings.Contains(lines[3], "[Garden]") ||
		strings.Contains(lines[4], "long") {
		t.Errorf("anytime should group by area without wrapping rows:\n%s", view)
	}
	m.side = firstProject
	if view := m.View(); strings.Contains(view, "No Area") || !strings.Contains(view, "Homelife") {
		t.Errorf("project view should show areas on rows, not headings:\n%s", view)
	}
	m.side = anytimeView
}
