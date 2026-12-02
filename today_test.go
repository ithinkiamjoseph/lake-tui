package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func todayFixture(t *testing.T, captured *[]string) *client {
	today := dateOf(time.Now())
	at := func(h, m int) string { return today.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute).Format(time.RFC3339) }
	return testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/functions/v1/ingest-capture":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.Header.Get("x-capture-secret") != "s3cret" || body["source"] != "api" {
				t.Fatalf("bad capture %v %v", r.Header, body)
			}
			*captured = append(*captured, body["raw_text"])
			return response(200, `{"target_table":"core.tasks","summary":"Buy furnace filters"}`)
		case r.Method == http.MethodPatch:
			*captured = append(*captured, "PATCH "+q.Get("id"))
			return &http.Response{StatusCode: 204, Header: http.Header{"Content-Range": {"0-0/1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		case r.URL.Path == "/rest/v1/inbox_items":
			if r.Header.Get("Accept-Profile") != "concierge" || len(q["created_at"]) != 2 ||
				!strings.HasPrefix(q["created_at"][0], "gte.") || !strings.HasPrefix(q["created_at"][1], "lt.") || q.Has("deleted_at") {
				t.Fatalf("bad captures query %s %v", r.URL, r.Header)
			}
			if q["created_at"][0] != "gte."+today.Format(time.RFC3339) {
				return response(200, `[]`)
			}
			return response(200, `[{"id":"c1","raw_text":"Call Joe about the deck\nhe said Tuesday","source":"pebble_ring","status":"filed","proposed_table":"core.tasks","created_at":"`+at(9, 14)+`"},
				{"id":"c2","raw_text":"Idea for Lake: weekly review","source":"api","status":"needs_review","proposed_table":"core.notes","created_at":"`+at(10, 2)+`"}]`)
		case r.URL.Path == "/rest/v1/calendar_events":
			return response(200, `[{"id":"e1","title":"Dentist","start_time":"`+at(15, 0)+`","end_time":"`+at(16, 0)+`","location":"Main St"}]`)
		case r.URL.Path == "/rest/v1/tasks":
			return response(200, `[{"id":"t1","title":"Pay water bill","status":"todo","due_date":"`+today.AddDate(0, 0, -1).Format(time.DateOnly)+`","project_id":"p"},
				{"id":"t2","title":"Next week","status":"todo","due_date":"`+today.AddDate(0, 0, 7).Format(time.DateOnly)+`"}]`)
		case r.URL.Path == "/rest/v1/projects":
			return response(200, `[{"id":"p","name":"House","status":"active"}]`)
		}
		return response(200, `[]`)
	})
}

func TestTodayShowsDayAndCaptures(t *testing.T) {
	var sent []string
	c := todayFixture(t, &sent)
	c.CaptureSecret = "s3cret"
	m := newToday(c)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(m.Init()())
	view := m.View()
	order := []string{"Today", "EVENTS · 1", "3pm–4pm", "Dentist", "Main St", "TASKS · 1", "Pay water bill", "overdue", "[House]",
		"CAPTURED · 2", "Idea for Lake: weekly review", "needs review", "Call Joe about the deck"}
	at := 0
	for _, s := range order {
		i := strings.Index(view[at:], s)
		if i < 0 {
			t.Fatalf("view missing %q after offset %d:\n%s", s, at, view)
		}
		at += i
	}
	if strings.Contains(view, "Next week") {
		t.Error("a task due next week is on Today")
	}

	// Selecting a capture shows its full text and where it went.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if view := m.View(); !strings.Contains(view, "he said Tuesday") || !strings.Contains(view, "→ core.tasks · filed · from ring") {
		t.Fatalf("capture detail missing:\n%s", view)
	}

	// Space on the task completes it and keeps it listed, checked.
	m.cursor = 0
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m.Update(cmd())
	if sent[0] != "PATCH eq.t1" || !strings.Contains(m.View(), "[x]") || m.status != "Task completed" {
		t.Fatalf("check: %v %q", sent, m.status)
	}

	// c opens the capture box; Enter sends to Concierge, then Today reloads.
	press(m, "c")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Buy furnace filters")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("20x25")})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	_, reload := m.Update(cmd())
	if sent[1] != "Buy furnace filters\n20x25" || m.capturing || m.status != "Lake → core.tasks · Buy furnace filters" || reload == nil {
		t.Fatalf("capture: %q %q", sent, m.status)
	}
	if _, ok := reload().(todayLoaded); !ok {
		t.Fatal("capture did not reload today")
	}

	// Other days drop stale loads and show that day's tasks only.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("l")})
	m.Update(todayLoaded{day: dateOf(time.Now())})
	if m.busy != true {
		t.Fatal("a stale load for the previous day was applied")
	}
	m.Update(cmd())
	if strings.Contains(m.View(), "Pay water bill") {
		t.Error("overdue tasks belong on today, not tomorrow")
	}
}

func TestCaptureCommand(t *testing.T) {
	t.Setenv("PATH", "") // no notify-send in tests
	var sent []string
	c := todayFixture(t, &sent)
	c.CaptureSecret = "s3cret"
	if err := captureCommand(c, []string{"Buy", "furnace", "filters"}); err != nil || sent[0] != "Buy furnace filters" {
		t.Fatalf("capture: %v %v", err, sent)
	}
	c.CaptureSecret = ""
	if err := captureCommand(c, []string{"x"}); err == nil || !strings.Contains(err.Error(), "CAPTURE_SECRET") {
		t.Fatalf("missing secret: %v", err)
	}
}
