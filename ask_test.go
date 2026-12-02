package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func askClient(t *testing.T, reply func(body map[string]any) (*http.Response, error)) *client {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://example.test/functions/v1/ask-lake" || r.Header.Get("x-capture-secret") != "s3cret" ||
			r.Header.Get("x-region") != "us-west-2" || r.Header.Get("Authorization") != "" {
			t.Fatalf("bad ask request %s %v", r.URL, r.Header)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		return reply(body)
	})
	c.CaptureSecret = "s3cret"
	return c
}

// runAsk types a question, presses Enter and feeds the streamed events back in.
func runAsk(t *testing.T, m *askModel, question string) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(question)})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	for cmd != nil {
		msg := cmd()
		if msg == nil {
			break
		}
		_, cmd = m.Update(msg)
	}
}

func TestAskStreamsFastAnswer(t *testing.T) {
	t.Setenv("LAKE_ASK_REGION", "us-west-2")
	c := askClient(t, func(body map[string]any) (*http.Response, error) {
		if body["question"] != "Who is Finn's teacher?" || body["fast"] != true || body["effort"] != "medium" {
			t.Fatalf("bad body %v", body)
		}
		stream := "event: delta\ndata: {\"text\": \"Finn's teacher \"}\n\n" +
			"event: reset\ndata: {}\n\n" +
			"event: delta\ndata: {\"text\": \"Finn's teacher is **Ms. Hale**.\"}\n\n" +
			"event: done\ndata: {\"status\":\"answered\",\"answer\":\"ignored\",\"sources\":[{\"table\":\"people\",\"title\":\"Ms. Hale\"}],\"timing\":{\"planner\":false}}\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}, nil
	})
	m := newAsk(c)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	runAsk(t, m, "Who is Finn's teacher?")
	turn := m.turns[0]
	if m.asking || turn.err != "" || turn.answer != "Finn's teacher is **Ms. Hale**." || turn.result.Status != "answered" {
		t.Fatalf("turn = %+v", turn)
	}
	view := m.View()
	for _, s := range []string{"FAST", "Who is Finn's teacher?", "Finn's teacher is Ms. Hale.", "From your lake", "· people: Ms. Hale", "fast · first words"} {
		if !strings.Contains(view, s) {
			t.Errorf("view missing %q:\n%s", s, view)
		}
	}
	if strings.Contains(view, "used planner") {
		t.Error("planner false reported as used")
	}
}

func TestAskCarefulAndErrors(t *testing.T) {
	t.Setenv("LAKE_ASK_REGION", "us-west-2")
	unauthorized := false
	c := askClient(t, func(body map[string]any) (*http.Response, error) {
		if unauthorized {
			return response(401, `{"error":"Unauthorized"}`)
		}
		if _, fast := body["fast"]; fast {
			t.Fatalf("careful mode sent fast: %v", body)
		}
		return response(200, `{"status":"none","answer":"I don't know the plumber's number.","add_suggestion":"Plumber: Joe, 555-0100"}`)
	})
	m := newAsk(c)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	runAsk(t, m, "plumber number?")
	view := m.View()
	for _, s := range []string{"CAREFUL", "I don't know the plumber's number.", "Not in your lake", "To add it, capture: Plumber: Joe, 555-0100", "careful · done"} {
		if !strings.Contains(view, s) {
			t.Errorf("view missing %q:\n%s", s, view)
		}
	}
	unauthorized = true
	runAsk(t, m, "again")
	if m.turns[1].err != "Unauthorized" || m.asking {
		t.Fatalf("error turn = %+v", m.turns[1])
	}
	// Up moves to the newer question, down to the older one.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.selected != 0 || !strings.Contains(m.View(), "› plumber number?") {
		t.Fatalf("history selection = %d", m.selected)
	}
	c.CaptureSecret = ""
	runAsk(t, m, "no secret")
	if !strings.Contains(m.turns[2].err, "CAPTURE_SECRET") {
		t.Fatalf("missing secret error = %q", m.turns[2].err)
	}
}
