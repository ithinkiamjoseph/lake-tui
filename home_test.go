package main

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// drain runs a command tree and returns its messages, like the Bubble Tea runtime would.
func drain(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	// Skip timers (cursor blinks, save debounces); tests deliver those by hand.
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-result:
	case <-time.After(100 * time.Millisecond):
		return nil
	}
	switch msg := msg.(type) {
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range msg {
			out = append(out, drain(c)...)
		}
		return out
	case nil:
		return nil
	default:
		return []tea.Msg{msg}
	}
}

// settle feeds every message a command produces back into the model until it goes quiet.
func settle(t *testing.T, m tea.Model, cmd tea.Cmd) {
	for range 20 {
		msgs := drain(cmd)
		if len(msgs) == 0 {
			return
		}
		var next []tea.Cmd
		for _, msg := range msgs {
			if _, ok := msg.(tea.QuitMsg); ok {
				t.Fatal("a view quit the whole app")
			}
			_, c := m.Update(msg)
			next = append(next, c)
		}
		cmd = tea.Batch(next...)
	}
}

func homeClient(t *testing.T) (*client, *[]string) {
	var mu sync.Mutex
	var writes []string
	return testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path+" "+string(body))
			mu.Unlock()
			return &http.Response{StatusCode: 204, Header: http.Header{"Content-Range": {"0-0/1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if r.Header.Get("Prefer") == "count=exact" {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Range": {"0-0/54"}}, Body: io.NopCloser(strings.NewReader(`[{"id":"x"}]`))}, nil
		}
		switch r.URL.Path {
		case "/rest/v1/tasks":
			return response(200, `[{"id":"t1","title":"Call plumber","status":"todo"},{"id":"t2","title":"Overdue","status":"todo","do_date":"2000-01-01"}]`)
		case "/rest/v1/notes":
			if date := strings.TrimPrefix(r.URL.Query().Get("metadata->>daily_date"), "eq."); date != "" {
				return response(200, `[{"id":"daily-`+date+`","title":"`+date+`","metadata":{"daily_date":"`+date+`"}}]`)
			}
			return response(200, `[{"id":"daily","title":"today","content":"","metadata":{"daily_date":"`+newNotes(nil).today+`"}}]`)
		}
		return response(200, `[]`)
	}), &writes
}

func TestHomeOpensViewsAndReturns(t *testing.T) {
	t.Cleanup(func() { launched = false })
	c, writes := homeClient(t)
	m := newHome(c)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	settle(t, m, m.Init())
	view := m.View()
	for _, s := range []string{"LAKE", "1  Today", "54 captured", "2  Tasks", "1 today", "54 notes", "54 people", "7  Bible", "9  Calendar"} {
		if !strings.Contains(view, s) {
			t.Errorf("home missing %q:\n%s", s, view)
		}
	}

	// 2 opens Tasks; q goes home instead of quitting.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	settle(t, m, cmd)
	if m.active != homeIndex("Tasks") || !strings.Contains(m.View(), "Call plumber") || !strings.Contains(m.View(), "q home") {
		t.Fatalf("tasks not shown:\n%s", m.View())
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	settle(t, m, cmd)
	if m.active != -1 || !strings.Contains(m.View(), "· open") {
		t.Fatalf("q did not return home:\n%s", m.View())
	}

	// Notes: typing, then Ctrl+Q saves before returning home.
	m.cursor = homeIndex("Notes")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	settle(t, m, cmd)
	notes := m.views[homeIndex("Notes")].(*notesModel)
	if m.active != homeIndex("Notes") || !notes.editor.Focused() {
		t.Fatalf("notes not focused:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Draft")})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlQ})
	settle(t, m, cmd)
	if m.active != -1 || notes.active.dirty() || len(*writes) == 0 || !strings.Contains((*writes)[len(*writes)-1], "Draft") {
		t.Fatalf("notes did not save before going home: active %d, writes %v", m.active, *writes)
	}

	// Reopening keeps the same notes session.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	settle(t, m, cmd)
	if m.views[homeIndex("Notes")] != notes || notes.active.Content != "Draft" {
		t.Fatal("notes session was not kept")
	}

	// q on the home screen quits.
	m.active = -1
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q on home did not quit")
	}
}

func TestBackgroundSavesReachClosedViews(t *testing.T) {
	t.Cleanup(func() { launched = false })
	c, _ := homeClient(t)
	m := newHome(c)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	settle(t, m, cmd)
	notes := m.views[homeIndex("Notes")].(*notesModel)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	tick := noteSaveTick{draft: notes.active, revision: notes.active.revision}
	m.active = -1 // the debounce fires after leaving notes
	_, cmd = m.Update(tick)
	settle(t, m, cmd)
	if notes.active.dirty() {
		t.Fatal("a debounced save was dropped while on the home screen")
	}
}
