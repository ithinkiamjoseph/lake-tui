package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const (
	agendaNote   = "a1111111-1111-1111-1111-111111111111"
	agendaTask   = "a2222222-2222-2222-2222-222222222222"
	agendaPerson = "a3333333-3333-3333-3333-333333333333"
)

// agendaClient serves a note, a finished task and a person, keeping each
// one's metadata.agenda as it's set and cleared.
func agendaClient(t *testing.T) (*client, func() []string) {
	var mu sync.Mutex
	var writes []string
	agenda := map[string]string{
		"notes/" + agendaNote: "2026-12-01T09:00:00Z",
		"tasks/" + agendaTask: "2026-11-30T09:00:00Z",
	}
	rows := map[string]map[string]string{
		"notes":  {agendaNote: `"title":"Big idea","content":"Spice is the thing"`},
		"tasks":  {agendaTask: `"title":"Pay rent","status":"done"`},
		"people": {agendaPerson: `"name":"Beth Wood","role":"family"`},
	}
	meta := func(key string) string {
		if at := agenda[key]; at != "" {
			return `{"agenda":"` + at + `"}`
		}
		return `{}`
	}
	c := testClient(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		table := strings.TrimPrefix(r.URL.Path, "/rest/v1/")
		id := strings.TrimPrefix(q.Get("id"), "eq.")
		if r.Method == http.MethodPatch {
			var body struct{ Metadata map[string]any }
			data, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(data, &body)
			writes = append(writes, table+" "+string(data))
			if at, ok := body.Metadata["agenda"].(string); ok {
				agenda[table+"/"+id] = at
			} else {
				delete(agenda, table+"/"+id)
			}
			return response(200, `[{"id":"`+id+`"}]`)
		}
		if r.Header.Get("Prefer") == "count=exact" {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Range": {"0-0/0"}}, Body: io.NopCloser(strings.NewReader(`[]`))}, nil
		}
		var out []string
		for rowID, fields := range rows[table] {
			key := table + "/" + rowID
			switch {
			case q.Has("metadata->>agenda") && agenda[key] == "":
			case id != "" && id != rowID:
			case q.Get("select") == "metadata,updated_at":
				out = append(out, `{"metadata":`+meta(key)+`,"updated_at":"2026-12-01T10:00:00Z"}`)
			default:
				out = append(out, `{"id":"`+rowID+`",`+fields+`,"metadata":`+meta(key)+`}`)
			}
		}
		return response(200, "["+strings.Join(out, ",")+"]")
	})
	return c, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), writes...)
	}
}

func TestAgendaListsMarksAndOpens(t *testing.T) {
	t.Cleanup(func() { launched = false })
	c, writes := agendaClient(t)
	m := newHome(c)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	settle(t, m, m.Init())
	if home := m.View(); !strings.Contains(home, "a  Agenda") || !strings.Contains(home, "1 on the agenda") || !strings.Contains(home, "2  Tasks") {
		t.Fatalf("home:\n%s", home)
	}

	// The open note first, the finished task last, with the note previewed.
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	view := ansi.Strip(m.View())
	note, task := strings.Index(view, "Big idea"), strings.Index(view, "✓ Pay rent")
	if !strings.Contains(view, "ON THE AGENDA · 2") || note < 0 || task < note || !strings.Contains(view, "Spice is the thing") {
		t.Fatalf("agenda:\n%s", view)
	}

	// * in People puts Beth on the agenda; she's marked there and listed here.
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("*")})
	if w := writes(); len(w) != 1 || !strings.Contains(w[0], `people {"metadata":{"agenda":"20`) {
		t.Fatalf("writes = %v", w)
	}
	if view := m.View(); !strings.Contains(view, "◆") || !strings.Contains(view, "On the agenda") {
		t.Fatalf("people after *:\n%s", view)
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "ON THE AGENDA · 3") || !strings.Contains(view, "Person  Beth Wood") {
		t.Fatalf("agenda after adding Beth:\n%s", view)
	}

	// * here takes the note off.
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("*")})
	if w := writes(); len(w) != 2 || !strings.Contains(w[1], `notes {"metadata":{"agenda":null}}`) {
		t.Fatalf("writes = %v", w)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "ON THE AGENDA · 2") || strings.Contains(view, "Big idea") {
		t.Fatalf("agenda after taking the note off:\n%s", view)
	}

	// Enter opens Beth in People, and q comes back to the agenda.
	send(m, t, tea.KeyMsg{Type: tea.KeyEnter})
	if m.active != homeIndex("People") || !strings.Contains(m.View(), "q back") {
		t.Fatalf("Beth not opened: active %d\n%s", m.active, m.View())
	}
	send(m, t, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if m.active != homeIndex("Agenda") {
		t.Fatalf("q went to %d, not the agenda", m.active)
	}
}
