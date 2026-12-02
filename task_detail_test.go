package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestParseRemind(t *testing.T) {
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.Local) // Wednesday 3pm
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.Local) }
	cases := map[string]time.Time{
		"fri 9am": at(4, 9, 0), "tomorrow 2:30pm": at(3, 14, 30), "9am": at(3, 9, 0), "4pm": at(2, 16, 0),
		"fri": at(4, 9, 0), "12-24 8 am": at(24, 8, 0), "2026-12-05 14:00": at(5, 14, 0), "+2h": at(2, 17, 0),
	}
	for in, want := range cases {
		if got, err := parseRemind(in, now); err != nil || !got.Equal(want) {
			t.Errorf("parseRemind(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if got, err := parseRemind("", now); err != nil || !got.IsZero() {
		t.Errorf("empty should clear: %v %v", got, err)
	}
	for _, bad := range []string{"today 9am", "someday", "+x", "fri 25pm"} {
		if _, err := parseRemind(bad, now); err == nil {
			t.Errorf("parseRemind(%q) should fail", bad)
		}
	}
	if areaChoiceIndex([]string{"perimeter", "personal"}) != 5 || areaChoiceIndex(nil) != 0 {
		t.Error("area choice lookup")
	}
}

func TestTaskDetailEdits(t *testing.T) {
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method == http.MethodGet {
			switch {
			case r.URL.Path == "/rest/v1/task_comments":
				if q.Get("task_id") != "eq.t1" || q.Get("deleted_at") != "is.null" {
					t.Fatalf("bad comments query %s", r.URL)
				}
				return response(200, `[{"id":"c1","body":"Called them, waiting to hear back.","source":"manual","created_at":"2026-12-01T14:05:00Z"}]`)
			case q.Get("select") == "metadata,updated_at":
				return response(200, `[{"metadata":{"notes":"keep"},"updated_at":"2026-12-01T00:00:00+00:00"}]`)
			}
			return response(200, `[]`)
		}
		body, _ := io.ReadAll(r.Body)
		writes = append(writes, r.Method+" "+r.URL.Path+" "+q.Get("id")+" "+string(body))
		if r.Method == http.MethodPatch && strings.Contains(string(body), "metadata") {
			return response(200, `[{"id":"t1"}]`)
		}
		return &http.Response{StatusCode: 204, Header: http.Header{"Content-Range": {"0-0/1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	soon := time.Now().Add(26 * time.Hour).Truncate(time.Minute)
	m := newTasks(c)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(tasksLoaded{
		projects: []project{{ID: "p", Name: "House", Status: "active"}},
		tasks: []task{{ID: "t1", Title: "Pay water bill", Status: "todo", Priority: 1, ProjectID: "", Areas: []string{"homelife"},
			Metadata: metadataWith(metadataWith(nil, "notes", "Account **4411**"), "remind_at", soon.Format(time.RFC3339))}},
	})
	m.busy, m.right = false, true

	list := m.View()
	if !strings.Contains(list, "[ ] ! ≡ Pay water bill") || !strings.Contains(list, "◷ ") {
		t.Fatalf("list should show the red ! and the reminder:\n%s", list)
	}

	// Enter opens the task and loads its comments.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(cmd())
	view := m.View()
	for _, s := range []string{"! Pay water bill", "[ ] todo · Inbox", "Areas      Homelife", "Reminder", "will push to your phone",
		"Important  ! yes", "Account 4411", "COMMENTS · 1", "Called them, waiting to hear back.", "Esc back"} {
		if !strings.Contains(view, s) {
			t.Errorf("detail missing %q:\n%s", s, view)
		}
	}

	do := func(keys []string, value string, choice int) {
		t.Helper()
		writes = nil
		m.busy = false
		for _, k := range keys {
			press(m, k)
		}
		if m.modal != nil {
			if len(m.modal.fields) > 0 {
				m.modal.fields[0].SetValue(value)
			}
			if choice >= 0 {
				m.modal.choice = choice
			}
			_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		} else {
			cmd = nil
		}
		if cmd != nil {
			if msg, ok := cmd().(taskChanged); ok && msg.err != nil {
				t.Fatalf("%v: %v", keys, msg.err)
			}
		}
	}
	do([]string{"t"}, "Pay the water bill", -1)
	do([]string{"s"}, "2026-12-09", -1)
	if !strings.Contains(writes[0], `{"do_date":"2026-12-09"}`) {
		t.Fatalf("when = %v", writes)
	}
	do([]string{"r"}, "+3h", -1)
	if len(writes) != 1 || !strings.Contains(writes[0], `"remind_at":"`) || !strings.Contains(writes[0], `"notes":"keep"`) {
		t.Fatalf("reminder = %v", writes)
	}
	do([]string{"r"}, "", -1)
	if !strings.Contains(writes[0], `"remind_at":""`) {
		t.Fatalf("clear reminder = %v", writes)
	}
	do([]string{"A"}, "", 5)
	if !strings.Contains(writes[0], `{"areas":["personal","perimeter"]}`) {
		t.Fatalf("areas = %v", writes)
	}
	writes = nil
	m.busy = false
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("!")})
	cmd()
	if !strings.Contains(writes[0], `{"priority":2}`) || m.tasks[0].important() {
		t.Fatalf("important toggle = %v", writes)
	}
	do([]string{"c"}, "Paid online.", -1)
	if !strings.HasPrefix(writes[0], `POST /rest/v1/task_comments  {"body":"Paid online.","source":"manual","task_id":"t1"}`) {
		t.Fatalf("comment = %v", writes)
	}
	do([]string{"t"}, "", -1)
	if m.modal == nil || m.modal.message == "" {
		t.Fatal("an empty title was accepted")
	}
	m.modal = nil

	// Esc returns to the list; A works there too.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.detail != "" || strings.Contains(m.View(), "COMMENTS") {
		t.Fatal("Esc did not close the detail")
	}
	press(m, "A")
	if m.modal == nil || m.modal.kind != "areas" {
		t.Fatal("A in the list should open the area picker")
	}
}
