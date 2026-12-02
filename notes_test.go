package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func noteKey(m *notesModel, key tea.KeyType) tea.Cmd {
	_, cmd := m.Update(tea.KeyMsg{Type: key})
	return cmd
}

func TestAutoNoteTitle(t *testing.T) {
	for _, tc := range []struct{ content, title string }{
		{"\n\t## Heading  \nSecond line", "Heading"},
		{"\n  # \nActual title", "Actual title"},
		{"#hashtag\nLater", "#hashtag"},
		{"  \n ", ""},
		{strings.Repeat("界", 61), strings.Repeat("界", 60)},
	} {
		if got := autoNoteTitle(tc.content); got != tc.title {
			t.Errorf("autoNoteTitle(%q) = %q, want %q", tc.content, got, tc.title)
		}
	}
}

func TestNoteDebounceAndInFlightRevision(t *testing.T) {
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		writes = append(writes, r.Method+" "+body["content"].(string))
		switch r.Method {
		case http.MethodPost:
			if body["title"] != "First" || body["visibility"] != "private" || body["note_type"] != "scratch" ||
				body["areas"].([]any)[0] != "personal" || len(body["metadata"].(map[string]any)) != 0 {
				t.Fatalf("unexpected tiny note: %v", body)
			}
			return response(201, `[{"id":"new","title":"First","content":"# First"}]`)
		case http.MethodPatch:
			if r.URL.Query().Get("id") != "eq.new" || r.URL.Query().Get("deleted_at") != "is.null" ||
				body["title"] != "Second" || body["updated_at"] == nil {
				t.Fatalf("unexpected patch: %s %v", r.URL, body)
			}
			return response(204, "")
		}
		t.Fatalf("unexpected method: %s", r.Method)
		return nil, nil
	})
	m := newNotes(c)
	m.Update(notesLoaded{})
	noteKey(m, tea.KeyCtrlN)
	if cmd := noteKey(m, tea.KeyCtrlS); cmd != nil {
		t.Fatal("blank canvas triggered a save")
	}
	stale := m.revise("F")
	first := m.revise("# First")
	if _, cmd := m.Update(stale); cmd != nil {
		t.Fatal("stale revision triggered a save")
	}
	_, post := m.Update(first)
	if post == nil || !m.active.saving {
		t.Fatal("current revision did not start save")
	}
	second := m.revise("Second")
	if _, cmd := m.Update(second); cmd != nil {
		t.Fatal("save overlapped the in-flight POST")
	}
	noteKey(m, tea.KeyCtrlN)
	if m.active == first.draft || m.editor.Value() != "" || !m.editor.Focused() {
		t.Fatal("new canvas did not open immediately during the POST")
	}
	_, patch := m.Update(post())
	if patch == nil || first.draft.ID != "new" || first.draft.Content != "Second" || m.active.ID != "" {
		t.Fatal("POST completion lost newer edits or replaced the active canvas")
	}
	_, cmd := m.Update(patch())
	if cmd != nil || first.draft.dirty() || first.draft.saving ||
		strings.Join(writes, ",") != "POST # First,PATCH Second" {
		t.Fatalf("unexpected final save state: %v, %v", first.draft, writes)
	}
}

func TestNotesStartupCreatesAndFocusesDaily(t *testing.T) {
	const date = "2026-11-30"
	var requests []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/rest/v1/projects" || r.URL.Path == "/rest/v1/links" {
			return response(200, "[]")
		}
		filter := r.URL.Query().Get("metadata->>daily_date")
		requests = append(requests, r.Method+" "+filter)
		if r.Header.Get("Accept-Profile") != "core" || r.Header.Get("Content-Profile") != "core" ||
			r.URL.Query().Get("select") != noteColumns {
			t.Fatalf("unexpected notes request: %s %s", r.Method, r.URL)
		}
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("deleted_at") != "is.null" {
				t.Fatalf("missing deletion filter: %s", r.URL)
			}
			return response(200, "[]")
		}
		return response(201, `[{"id":"daily","title":"2026-11-30","metadata":{"daily_date":"2026-11-30"}}]`)
	})
	m := newNotes(c)
	m.today = date
	m.Update(m.Init()())
	if got := strings.Join(requests, ","); got != "GET ,GET eq."+date+",POST " {
		t.Fatalf("startup requests = %q", got)
	}
	if m.active == nil || m.active.ID != "daily" || !m.editor.Focused() {
		t.Fatal("startup did not focus the created daily note")
	}
}

func TestNotesCanvasFocusAndQuitFlush(t *testing.T) {
	fail := true
	c := testClient(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if r.Method != http.MethodPatch || json.NewDecoder(r.Body).Decode(&body) != nil ||
			body["title"] != "2026-11-30" || body["content"] != "Draft" {
			t.Fatalf("unexpected daily update: %s %v", r.Method, body)
		}
		if fail {
			return response(500, `{"message":"try again"}`)
		}
		return response(204, "")
	})
	m := newNotes(c)
	m.today = "2026-11-30"
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	m.Update(notesLoaded{
		dailyID: "today",
		notes:   []note{{ID: "today", Title: m.today, Metadata: metadataWith(nil, "daily_date", m.today)}},
	})
	noteKey(m, tea.KeyCtrlB)
	if !m.collapsed || m.editor.Width() != 86 || m.editor.Height() != 19 {
		t.Fatal("collapsed canvas did not fill the terminal")
	}
	noteKey(m, tea.KeyEsc)
	if m.collapsed || m.editor.Focused() {
		t.Fatal("Escape did not reveal and focus the sidebar")
	}
	if !strings.Contains(m.View(), "Enter Edit") {
		t.Fatal("list footer does not explain how to return to the editor")
	}
	press(m, "i")
	if !m.editor.Focused() || !strings.Contains(m.View(), "Esc Notes list") {
		t.Fatal("i did not return to the editor")
	}
	noteKey(m, tea.KeyEsc)
	press(m, "i")
	if cmd := press(m, "Draft"); cmd == nil || !m.active.dirty() || m.active.Content != "Draft" {
		t.Fatal("typing did not queue a debounce or update the canvas")
	}
	lines := strings.Split(m.View(), "\n")
	if len(lines) != 24 || lipWidth(lines[0]) != 90 {
		t.Logf("canvas:\n%s", m.View())
		t.Fatalf("unexpected canvas dimensions: %d x %d", lipWidth(lines[0]), len(lines))
	}
	cmd := noteKey(m, tea.KeyCtrlQ)
	if _, quit := m.Update(cmd()); quit != nil || !m.active.dirty() || m.flush != nil ||
		!strings.Contains(m.status, "try again") {
		t.Fatal("failed quit flush did not leave the draft open")
	}
	fail = false
	cmd = noteKey(m, tea.KeyCtrlQ)
	_, quit := m.Update(cmd())
	if quit == nil || m.active.dirty() {
		t.Fatal("quit did not wait for the successful save")
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("successful quit flush did not exit")
	}
}
