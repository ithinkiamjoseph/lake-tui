package main

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	dunePerson = "11111111-1111-1111-1111-111111111111"
	duneBook   = "22222222-2222-2222-2222-222222222222"
	duneNote   = "33333333-3333-3333-3333-333333333333"
	duneTask   = "44444444-4444-4444-4444-444444444444"
	dunePlace  = "55555555-5555-5555-5555-555555555555"
)

// linksClient serves a person and a book that link to a note, a task, a
// place and each other.
func linksClient(t *testing.T) (*client, func() []string) {
	var mu sync.Mutex
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method != http.MethodGet {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path+" "+string(body))
			mu.Unlock()
			if q.Get("select") == "id" {
				return response(200, `[{"id":"`+strings.TrimPrefix(q.Get("id"), "eq.")+`"}]`)
			}
			return &http.Response{StatusCode: 204, Header: http.Header{"Content-Range": {"0-0/1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if r.Header.Get("Prefer") == "count=exact" {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Range": {"0-0/3"}}, Body: io.NopCloser(strings.NewReader(`[]`))}, nil
		}
		switch r.URL.Path {
		case "/rest/v1/people":
			return response(200, `[{"id":"`+dunePerson+`","name":"Frank Herbert","role":"contact"}]`)
		case "/rest/v1/library":
			return response(200, `[{"id":"`+duneBook+`","media_type":"book","title":"Dune","status":"queued","metadata":{},"created_at":"2026-12-01T20:14:59Z"}]`)
		case "/rest/v1/notes":
			return response(200, `[{"id":"`+duneNote+`","title":"Dune thoughts","content":"Spice","metadata":{}},
				{"id":"daily","title":"today","content":"","metadata":{"daily_date":"`+newNotes(nil).today+`"}}]`)
		case "/rest/v1/tasks":
			if q.Get("select") == "metadata,updated_at" {
				return response(200, `[{"metadata":{"source":"lake"},"updated_at":"2026-12-01T20:00:00Z"}]`)
			}
			return response(200, `[{"id":"`+duneTask+`","title":"Return Dune to the library","status":"todo","metadata":{"notes":"Due Friday"}}]`)
		case "/rest/v1/v_item_links":
			l := func(item, table, id, title string) string {
				return `{"item_id":"` + item + `","direction":"in","relation":"mentions","other_table":"` + table + `","other_id":"` + id + `","other_title":"` + title + `","created_at":"2026-12-01T20:00:00Z"}`
			}
			switch q.Get("item_table") {
			case "eq.library":
				return response(200, "["+l(duneBook, "notes", duneNote, "Dune thoughts")+","+l(duneBook, "tasks", duneTask, "Return Dune to the library")+","+
					l(duneBook, "places", dunePlace, "Arrakis Books")+","+l(duneBook, "people", dunePerson, "Frank Herbert")+"]")
			case "eq.people":
				return response(200, "["+l(dunePerson, "library", duneBook, "Dune")+"]")
			}
		case "/rest/v1/places":
			if q.Has("metadata->>agenda") {
				return response(200, `[]`)
			}
			if q.Get("id") != "eq."+dunePlace {
				t.Errorf("place query = %v", q)
			}
			return response(200, `[{"id":"`+dunePlace+`","name":"Arrakis Books","address":"12 Desert Rd","notes":"Used bookshop"}]`)
		case "/rest/v1/links":
			return response(200, `[{"from_table":"places","from_id":"`+dunePlace+`","relation":"about","to_table":"library","to_id":"`+duneBook+`"}]`)
		case "/rest/v1/v_search_index":
			return response(200, `[{"id":"`+duneBook+`","title":"Dune"}]`)
		}
		return response(200, `[]`)
	})
	return c, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(writes) }
}

func homeIndex(name string) int {
	return slices.IndexFunc(homeViews, func(v homeView) bool { return v.name == name })
}

func send(m tea.Model, t *testing.T, msg tea.KeyMsg) {
	_, cmd := m.Update(msg)
	settle(t, m, cmd)
}

func TestLinksOpenInTheirViews(t *testing.T) {
	t.Cleanup(func() { launched = false })
	c, _ := linksClient(t)
	m := newHome(c)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("0")})
	if view := m.View(); !strings.Contains(view, "MENTIONS · 4") || strings.Contains(view, "› Note") {
		t.Fatalf("library mentions:\n%s", view)
	}

	// Tab focuses the mentions; j only moves the highlight.
	send(m, t, tea.KeyMsg{Type: tea.KeyTab})
	if view := m.View(); !strings.Contains(view, "› Note    Dune thoughts") || !strings.Contains(view, "Enter open") {
		t.Fatalf("focused mentions:\n%s", view)
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if view := m.View(); !strings.Contains(view, "› Task    Return Dune") || m.active != homeIndex("Library") {
		t.Fatalf("j didn't move to the task:\n%s", view)
	}

	// Enter opens the task's detail screen in Tasks; q comes back.
	send(m, t, tea.KeyMsg{Type: tea.KeyEnter})
	tasks := m.views[homeIndex("Tasks")].(*tasksModel)
	if m.active != homeIndex("Tasks") || tasks.detail != duneTask {
		t.Fatalf("task not opened: active %d detail %q", m.active, tasks.detail)
	}
	if view := m.View(); !strings.Contains(view, "Due Friday") {
		t.Fatalf("task detail:\n%s", view)
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if m.active != homeIndex("Library") || !strings.Contains(m.View(), "› Task") {
		t.Fatalf("q didn't return to the library mention: active %d\n%s", m.active, m.View())
	}

	// The note opens in Notes, focused on its text.
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	send(m, t, tea.KeyMsg{Type: tea.KeyEnter})
	notes := m.views[homeIndex("Notes")].(*notesModel)
	if m.active != homeIndex("Notes") || notes.active == nil || notes.active.ID != duneNote {
		t.Fatalf("note not opened: active %d", m.active)
	}
	if !strings.Contains(m.View(), "^Q back") {
		t.Errorf("Notes footer doesn't say it goes back:\n%s", m.View())
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyCtrlQ})
	if m.active != homeIndex("Library") {
		t.Fatalf("Ctrl+Q didn't return to the library: %d", m.active)
	}

	// A place has no view, so it opens in the record view, whose own links open too.
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	send(m, t, tea.KeyMsg{Type: tea.KeyEnter})
	view := m.View()
	for _, s := range []string{"PLACE", "Arrakis Books", "address 12 Desert Rd", "NOTES", "Used bookshop", "› Library Dune", "q back"} {
		if !strings.Contains(view, s) {
			t.Fatalf("record view missing %q:\n%s", s, view)
		}
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyEnter}) // back to Dune, in Library
	if m.active != homeIndex("Library") {
		t.Fatalf("record link didn't open Library: %d", m.active)
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if m.active != recordSlot || !strings.Contains(m.View(), "Arrakis Books") {
		t.Fatalf("q didn't return to the place: %d", m.active)
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if m.active != -1 {
		t.Fatalf("q didn't end on the home screen: %d", m.active)
	}

	// People's links open the same way.
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	send(m, t, tea.KeyMsg{Type: tea.KeyTab})
	send(m, t, tea.KeyMsg{Type: tea.KeyEnter})
	library := m.views[homeIndex("Library")].(*libraryModel)
	if it, _ := library.selected(); m.active != homeIndex("Library") || it.ID != duneBook || library.focus.on {
		t.Fatalf("person's link didn't open the book: active %d", m.active)
	}
}

func TestTaskNotesAreTypedInPlace(t *testing.T) {
	c, writes := linksClient(t)
	m := newTasks(c)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())
	m.side = inboxView
	send(m, t, tea.KeyMsg{Type: tea.KeyTab})
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if m.notes == nil || !strings.Contains(m.View(), "NOTES · typing") || !strings.Contains(m.View(), "Esc save and close") {
		t.Fatalf("notes editor not open:\n%s", m.View())
	}
	// Keys type into the notes instead of acting on the task.
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q bring receipt")})
	if m.notes == nil || len(writes()) != 0 {
		t.Fatal("typing acted on the task")
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyEsc})
	w := writes()
	if len(w) != 1 || !strings.Contains(w[0], `"notes":"Due Friday\nq bring receipt"`) || !strings.Contains(w[0], `"source":"lake"`) {
		t.Fatalf("writes = %v", w)
	}
	if m.notes != nil || m.status != "Task notes saved" {
		t.Errorf("editor still open (%v) or status %q", m.notes != nil, m.status)
	}

	// Esc without changes just closes.
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	send(m, t, tea.KeyMsg{Type: tea.KeyEsc})
	if m.notes != nil || len(writes()) != 1 {
		t.Error("unchanged notes were saved")
	}
}

func TestNotesInsertTime(t *testing.T) {
	c, _ := linksClient(t)
	m := newNotes(c)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())
	before := m.editor.Value()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t"), Alt: true})
	got := strings.TrimPrefix(m.editor.Value(), before)
	if len(got) < 9 || got[0] != '`' || got[len(got)-1] != '`' {
		t.Fatalf("inserted %q", got)
	}
	if _, err := time.Parse("3:04 PM", strings.Trim(got, "`")); err != nil {
		t.Errorf("inserted %q: %v", got, err)
	}
	if !m.active.dirty() {
		t.Error("the inserted time isn't saved")
	}
}

func TestSingleViewQuitsAndFollowsLinks(t *testing.T) {
	c, _ := linksClient(t)
	m := newSingle(c, "People", newPeople(c))
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())
	if view := m.View(); !strings.Contains(view, "q quit") {
		t.Fatalf("footer:\n%s", view)
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyTab})
	send(m, t, tea.KeyMsg{Type: tea.KeyEnter})
	if m.active != homeIndex("Library") || !strings.Contains(m.View(), "q back") {
		t.Fatalf("link didn't open Library: %d", m.active)
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if msgs := drain(cmd); len(msgs) != 1 {
		t.Fatalf("q on People gave %v", msgs)
	} else if _, cmd := m.Update(msgs[0]); cmd == nil {
		t.Fatal("q on People didn't quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q on People didn't quit")
	}
}
