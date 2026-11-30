package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestStreamFitsShortTerminal(t *testing.T) {
	for _, hideDays := range []bool{false, true} {
		m := newStream(nil)
		m.width, m.height = 48, 12
		m.right, m.hideDays = true, hideDays
		m.days = []streamDay{{date: "2026-01-01", items: []streamItem{{
			category: "Note", text: strings.Repeat("a", 500),
			comments: []streamComment{{Body: strings.Repeat("界", 250)}},
		}}}}
		view := m.View()
		if width, height := lipgloss.Size(view); width > m.width || height > m.height {
			t.Errorf("hidden sidebar = %t: view %dx%d exceeds terminal %dx%d", hideDays, width, height, m.width, m.height)
		}
		if !strings.Contains(strings.Split(view, "\n")[1], "2026-01-01") {
			t.Errorf("hidden sidebar = %t: day header is missing from top of view", hideDays)
		}
	}
}

func TestStreamEntryDetails(t *testing.T) {
	m := newStream(nil)
	m.width, m.height, m.busy = 48, 12, false
	m.local = time.UTC
	m.days = []streamDay{{date: "2026-01-02", items: []streamItem{
		{category: "Task", text: "Another entry"},
		{category: "Entry", text: "Selected entry\n" + strings.Repeat("Long capture text\n", 20),
			at:       time.Date(2026, 1, 2, 12, 34, 0, 0, time.UTC),
			comments: []streamComment{{AuthorName: "user", Body: "First comment"}, {AuthorName: "assistant", Body: "Final comment"}}},
	}}}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.right || m.detail {
		t.Fatal("Enter from Days should focus the timeline")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if view := m.View(); !m.detail || !strings.Contains(view, "12:34") ||
		!strings.Contains(view, "Selected entry") || strings.Contains(view, "Another entry") {
		t.Fatalf("unexpected detail view:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	view := m.View()
	if !strings.Contains(view, "Final comment") || !strings.Contains(view, "First comment") {
		t.Fatalf("comments missing from the bottom of details:\n%s", view)
	}
	if width, height := lipgloss.Size(view); width > m.width || height > m.height {
		t.Fatalf("detail view %dx%d exceeds terminal %dx%d", width, height, m.width, m.height)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.detail || !m.right || m.item != 1 {
		t.Fatal("Esc should return to the same timeline selection")
	}
}

func TestGroupStreamByLocalDate(t *testing.T) {
	local := time.FixedZone("UTC-5", -5*60*60)
	makeItem := func(key string, day, hour int) streamItem {
		return streamItem{key: key, at: time.Date(2026, 1, day, hour, 0, 0, 0, time.UTC)}
	}
	days := groupStream([]streamItem{
		makeItem("late", 2, 3),
		makeItem("new day", 2, 5),
		makeItem("early", 1, 20),
	}, local)
	if len(days) != 2 || days[0].date != "2026-01-02" || days[1].date != "2026-01-01" {
		t.Fatalf("unexpected local grouping: %+v", days)
	}
	if items := days[1].items; len(items) != 2 || items[0].key != "early" || items[1].key != "late" {
		t.Fatalf("unexpected chronological order: %+v", items)
	}
}

func TestStreamCommentsStayHiddenUntilEntryOpens(t *testing.T) {
	m := newStream(nil)
	m.width, m.height = 100, 24
	m.days = []streamDay{{date: "2026-01-01", items: []streamItem{
		{category: "Entry", text: "first capture", comments: []streamComment{{Body: "first comment"}}},
		{category: "Note", text: "second capture", comments: []streamComment{{Body: "second comment"}}},
	}}}
	m.busy = false
	if view := m.View(); strings.Contains(view, "first comment") || strings.Contains(view, "second comment") {
		t.Fatal("comments expanded with Days focused")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if view := m.View(); strings.Contains(view, "first comment") || strings.Contains(view, "second comment") || strings.Count(view, "[1 note]") != 2 {
		t.Fatalf("timeline should show counts only:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if view := m.View(); strings.Contains(view, "second comment") {
		t.Fatalf("moving the cursor exposed the comment:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if view := m.View(); strings.Contains(view, "first comment") || !strings.Contains(view, "second comment") {
		t.Fatalf("entry details should show only its own comment:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if view := m.View(); strings.Contains(view, "second comment") || strings.Count(view, "[1 note]") != 2 {
		t.Fatalf("closing the entry should collapse comments again:\n%s", view)
	}
}

func TestStreamAPIAndCommentSubmission(t *testing.T) {
	c := &client{
		config:  config{URL: "https://example.test", Key: "test-key"},
		session: session{AccessToken: "test-token", ExpiresAt: time.Now().Add(time.Hour).Unix()},
	}
	inboxRequests := 0
	commentRequests := 0
	c.http = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		schema := "concierge"
		if r.URL.Path == "/rest/v1/tasks" {
			schema = "core"
		}
		if r.Header.Get("apikey") != c.Key || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal("missing stream authentication headers")
		}
		for _, name := range []string{"Accept-Profile", "Content-Profile"} {
			if values := r.Header.Values(name); len(values) != 1 || values[0] != schema {
				t.Fatalf("%s = %v for %s", name, values, r.URL)
			}
		}
		query := r.URL.Query()
		status, body := http.StatusOK, "[]"
		switch r.Method + " " + r.URL.Path {
		case "GET /rest/v1/inbox_items":
			if query.Get("limit") != "200" || !strings.HasPrefix(query.Get("order"), "created_at.desc") {
				t.Fatalf("unexpected inbox query: %v", query)
			}
			inboxRequests++
			if inboxRequests == 1 {
				if query.Get("deleted_at") != "is.null" {
					t.Fatalf("initial inbox query lacked soft-delete filter: %v", query)
				}
				status, body = http.StatusBadRequest, `{"code":"42703","message":"column inbox_items.deleted_at does not exist"}`
				break
			}
			if inboxRequests != 2 || query.Has("deleted_at") {
				t.Fatalf("unexpected inbox retry: %v", query)
			}
			body = `[{"id":"capture","raw_text":"Captured note","category":"note","created_at":"2026-01-02T12:00:00Z"}]`
		case "GET /rest/v1/stream_comments":
			if query.Get("inbox_item_id") != "in.(capture)" || !strings.HasPrefix(query.Get("order"), "created_at.asc") {
				t.Fatalf("unexpected comments query: %v", query)
			}
			commentRequests++
			if commentRequests == 1 {
				if query.Get("deleted_at") != "is.null" {
					t.Fatalf("initial comments query lacked soft-delete filter: %v", query)
				}
				status, body = http.StatusBadRequest, `{"code":"42703","message":"column stream_comments.deleted_at does not exist"}`
				break
			}
			if commentRequests != 2 || query.Has("deleted_at") || query.Get("offset") != "0" {
				t.Fatalf("unexpected comments retry: %v", query)
			}
			body = `[{"inbox_item_id":"capture","author_name":"user","body":"Existing note"}]`
		case "GET /rest/v1/agent_activity":
			if query.Get("target_table") != "eq.core.tasks" || query.Get("limit") != "100" {
				t.Fatalf("unexpected task activity query: %v", query)
			}
			body = `[{"id":"audit","target_id":"task","action":"update","old_data":{"status":"todo"},"new_data":{"status":"done"},"created_at":"2026-01-03T12:00:00Z"}]`
		case "GET /rest/v1/tasks":
			body = `[{"id":"task","title":"Sample task","status":"done","created_at":"2026-01-02T10:00:00Z","updated_at":"2026-01-04T12:00:00Z"}]`
		case "POST /rest/v1/stream_comments":
			var fields map[string]string
			if err := json.NewDecoder(r.Body).Decode(&fields); err != nil || len(fields) != 4 ||
				fields["inbox_item_id"] != "capture" || fields["author_name"] != "user" ||
				fields["author_type"] != "user" || fields["body"] != "Follow up" {
				t.Fatalf("unexpected comment payload: %v, %v", fields, err)
			}
			status, body = http.StatusCreated, ""
		default:
			t.Fatalf("unexpected stream request: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	m := newStream(c)
	m.local = time.UTC
	m.Update(m.Init()())
	if len(m.days) != 2 || m.status != "" || commentRequests != 2 {
		t.Fatalf("unexpected load result: %+v, %q", m.days, m.status)
	}
	if item := m.days[0].items[0]; item.category != "Completed" || item.text != "Sample task" || m.days[0].date != "2026-01-03" {
		t.Fatalf("unexpected completion: %+v", item)
	}
	if item := m.days[1].items[0]; item.category != "Task" || item.text != "Sample task" {
		t.Fatalf("unexpected creation: %+v", item)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	m.input.SetValue("Follow up")
	_, save := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if save == nil {
		t.Fatal("comment submit did not start a request")
	}
	m.Update(save())
	if item := m.selected(); len(item.comments) != 2 || item.comments[0].Body != "Existing note" ||
		item.comments[1].Body != "Follow up" || m.editing || !m.detail {
		t.Fatalf("comment did not update selection: %+v", item)
	}
}
