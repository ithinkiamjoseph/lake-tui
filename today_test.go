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

func todayFixture(t *testing.T, captured *[]string) *client {
	today := dateOf(time.Now())
	at := func(h, m int) string {
		return today.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute).Format(time.RFC3339)
	}
	return testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if weather, ok := weatherFixture(r, today); ok {
			return weather, nil
		}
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
		case r.URL.Path == "/rest/v1/notes" && q.Get("metadata->>daily_date") == "eq."+today.Format(time.DateOnly):
			return response(200, `[{"id":"d1","content":"Slept well. Big day.","updated_at":"`+at(7, 5)+`"}]`)
		case r.URL.Path == "/rest/v1/daily_metrics":
			if q.Get("metric_date") != "eq."+today.Format(time.DateOnly) || q.Get("person_id") != "is.null" {
				return response(200, `[]`)
			}
			return response(200, `[{"metric":"weight_kg","value":80},{"metric":"steps","value":8412},{"metric":"hrv_ms","value":54},
				{"metric":"protein_g","value":100},{"metric":"carbs_g","value":200},{"metric":"fat_g","value":50}]`)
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
	settle(t, m, m.Init())
	view := m.View()
	m.pounds = true
	order := []string{"Today", "Partly cloudy · 52° now · 60° / 36° · 40% rain (0.3 in) · sun 7:25am–5:26pm", "176.4 lb · 8,412 steps · HRV 54 ms · ≈ 1,650 kcal · P 100g C 200g F 50g",
		"≡ Daily note", "4 words · edited 7:05am", "EVENTS · 1", "3pm–4pm", "Dentist", "Main St", "TASKS · 1", "Pay water bill", "overdue", "[House]",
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

	// The daily note row comes first; Enter or n asks to open that day's note.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg, ok := cmd().(openDailyNote); !ok || msg.date != dateOf(time.Now()).Format(time.DateOnly) {
		t.Fatalf("daily note link = %#v", msg)
	}

	// Selecting a capture shows its full text and where it went.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if view := m.View(); !strings.Contains(view, "he said Tuesday") || !strings.Contains(view, "→ core.tasks · filed · from ring") {
		t.Fatalf("capture detail missing:\n%s", view)
	}

	// Space on the task completes it and keeps it listed, checked.
	m.cursor = 1
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeySpace})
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
	if !slices.ContainsFunc(drain(reload), func(msg tea.Msg) bool { _, ok := msg.(todayLoaded); return ok }) {
		t.Fatal("capture did not reload today")
	}

	// Other days drop stale loads and show that day's tasks only.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("l")})
	m.Update(todayLoaded{day: dateOf(time.Now())})
	if m.busy != true {
		t.Fatal("a stale load for the previous day was applied")
	}
	for _, msg := range drain(cmd) {
		m.Update(msg)
	}
	if view := m.View(); strings.Contains(view, "Pay water bill") || strings.Contains(view, "♥") || !strings.Contains(view, "not started") {
		t.Errorf("tomorrow should have no overdue tasks, health or daily note:\n%s", view)
	}
	if view := m.View(); !strings.Contains(view, "Clear · 48° / 30° · 0% rain · sun") || strings.Contains(view, "now") {
		t.Errorf("tomorrow's forecast missing or shows current conditions:\n%s", view)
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

func TestTodayDailyNoteOpensNotes(t *testing.T) {
	t.Cleanup(func() { launched = false })
	c, _ := homeClient(t)
	m := newHome(c)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	notesAt := homeIndex("Notes")
	// The link arrives before Notes has ever been opened: Notes opens, loads, then shows that date.
	date := dateOf(time.Now()).AddDate(0, 0, -3).Format(time.DateOnly)
	_, cmd := m.Update(openDailyNote{date})
	settle(t, m, cmd)
	notes := m.views[notesAt].(*notesModel)
	if m.active != notesAt || notes.pendingDaily != "" || notes.active == nil || notes.active.dailyDate() != date {
		t.Fatalf("notes not opened on the daily note: active %d, pending %q", m.active, notes.pendingDaily)
	}
	if m.views[0] != nil {
		t.Fatal("the link reached Today, which would also open an editor")
	}
	count := 0
	for _, d := range notes.notes {
		if d.dailyDate() == notes.today {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("today's daily note loaded %d times", count)
	}
}

// weatherFixture answers the zip and Open-Meteo requests with today, yesterday and tomorrow.
func weatherFixture(r *http.Request, today time.Time) (*http.Response, bool) {
	day := func(offset int) string { return today.AddDate(0, 0, offset).Format(time.DateOnly) }
	var body string
	switch r.URL.Host {
	case "api.zippopotam.us":
		if r.URL.Path != "/us/30534" {
			return nil, false
		}
		body = `{"places":[{"place name":"Dawsonville","state abbreviation":"GA","latitude":"34.4537","longitude":"-84.155"}]}`
	case "api.open-meteo.com":
		q := r.URL.Query()
		if q.Get("latitude") != "34.4537" || q.Get("past_days") != "92" || q.Get("temperature_unit") != "fahrenheit" {
			return nil, false
		}
		body = `{"current":{"temperature_2m":52.4,"weather_code":2},"daily":{
			"time":["` + day(-1) + `","` + day(0) + `","` + day(1) + `"],
			"weather_code":[61,3,0],"temperature_2m_max":[55.9,60.0,48],"temperature_2m_min":[40.2,35.5,30],
			"precipitation_sum":[0.42,0.3,0],"precipitation_probability_max":[90,40,0],
			"sunrise":["` + day(-1) + `T07:24","` + day(0) + `T07:25","` + day(1) + `T07:26"],
			"sunset":["` + day(-1) + `T17:26","` + day(0) + `T17:26","` + day(1) + `T17:25"]}}`
	default:
		return nil, false
	}
	resp, _ := response(200, body)
	return resp, true
}
