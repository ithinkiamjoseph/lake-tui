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

func TestParseClock(t *testing.T) {
	good := map[string][2]int{"9": {9, 0}, "9am": {9, 0}, "9:30pm": {21, 30}, "12am": {0, 0}, "12pm": {12, 0},
		"14:00": {14, 0}, "noon": {12, 0}, "7 p": {19, 0}, "midnight": {0, 0}}
	for in, want := range good {
		if h, m, err := parseClock(in); err != nil || h != want[0] || m != want[1] {
			t.Errorf("parseClock(%q) = %d:%d %v", in, h, m, err)
		}
	}
	for _, bad := range []string{"25", "13pm", "9:7", "9:60", "soon", ""} {
		if _, _, err := parseClock(bad); err == nil {
			t.Errorf("parseClock(%q) should fail", bad)
		}
	}
}

func TestEventTimesAndSpan(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.Local) }

	start, end, allDay, err := eventTimes("fri", "", "", now)
	if err != nil || !allDay || !start.Equal(day(4)) || !end.Equal(day(5)) {
		t.Fatalf("all day = %v %v %v %v", start, end, allDay, err)
	}
	start, end, _, err = eventTimes("12-04", "", "12-06", now)
	if first, last := (event{Start: start, End: end, AllDay: true}).span(); err != nil || !first.Equal(day(4)) || !last.Equal(day(6)) {
		t.Fatalf("multi-day span = %v %v %v", first, last, err)
	}
	start, end, allDay, err = eventTimes("2026-12-03", "9:30am", "", now)
	if err != nil || allDay || start.Hour() != 9 || end.Sub(start) != time.Hour {
		t.Fatalf("timed default = %v %v %v", start, end, err)
	}
	if _, end, _, _ = eventTimes("today", "2pm", "+90m", now); end.Hour() != 15 || end.Minute() != 30 {
		t.Fatalf("+90m end = %v", end)
	}
	for _, c := range [][3]string{{"today", "3pm", "2pm"}, {"", "", ""}, {"today", "9am", "+x"}, {"12-05", "", "12-04"}} {
		if _, _, _, err := eventTimes(c[0], c[1], c[2], now); err == nil {
			t.Errorf("eventTimes(%q) should fail", c)
		}
	}

	// Muse stores all-day events at local midnight with an exclusive end; read 05:00 UTC the same way.
	muse := event{AllDay: true, Start: time.Date(2026, 12, 10, 5, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC)}
	if first, last := muse.span(); !first.Equal(day(10)) || !last.Equal(day(17)) || !muse.on(day(17)) || muse.on(day(18)) {
		t.Fatalf("muse span = %v – %v", first, last)
	}
	timed := event{Start: time.Date(2026, 12, 3, 9, 30, 0, 0, time.Local), End: time.Date(2026, 12, 3, 10, 30, 0, 0, time.Local)}
	if timed.when(day(3)) != "9:30am–10:30am" || !timed.on(day(3)) || timed.on(day(4)) {
		t.Fatalf("timed when = %q", timed.when(day(3)))
	}
}

func TestMatchPeople(t *testing.T) {
	people := []person{{ID: "a", Name: "Ada Wood"}, {ID: "b", Name: "Beth Wood", Metadata: metadataWith(nil, "aliases", []string{"Mom"})},
		{ID: "c", Name: "Ben Hale"}, {ID: "d", Name: "Ben Ortiz"}}
	if ids, err := matchPeople("ada, mom, Ben Hale, Ada Wood", people); err != nil || strings.Join(ids, ",") != "a,b,c" {
		t.Fatalf("ids = %v %v", ids, err)
	}
	if _, err := matchPeople("Ben, Zoe", people); err == nil || !strings.Contains(err.Error(), `"Ben" matches 2 people`) || !strings.Contains(err.Error(), `no one named "Zoe"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestCalendarAddAndEditEvent(t *testing.T) {
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return response(200, `[]`)
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		writes = append(writes, r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("id")+" "+string(body))
		if r.Method == http.MethodPost && r.URL.Path == "/rest/v1/calendar_events" {
			return response(201, `[{"id":"new-event"}]`)
		}
		return &http.Response{StatusCode: 204, Header: http.Header{"Content-Range": {"0-0/1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	m := newCalendar(c)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(calendarLoaded{people: []person{{ID: "ada", Name: "Ada Wood"}, {ID: "beth", Name: "Beth Wood"}}, events: []event{}})
	m.day = time.Date(2026, 12, 3, 0, 0, 0, 0, time.Local)

	press(m, "a")
	if m.modal.fields[1].Value() != "2026-12-03" {
		t.Fatalf("date not prefilled: %q", m.modal.fields[1].Value())
	}
	m.modal.fields[0].SetValue("Dentist")
	m.modal.fields[2].SetValue("9:30am")
	m.modal.fields[4].SetValue("Main St Dental")
	m.modal.fields[5].SetValue("Zed")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal == nil || !strings.Contains(m.modal.message, `no one named "Zed"`) {
		t.Fatal("unknown attendee accepted")
	}
	m.modal.fields[5].SetValue("ada, beth")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	msg := cmd().(eventChanged)
	if msg.err != nil || msg.id != "new-event" || msg.action != "Added Dentist" {
		t.Fatalf("add: %+v", msg)
	}
	var created map[string]any
	_ = json.Unmarshal([]byte(strings.SplitN(writes[0], " ", 4)[3]), &created)
	start, _ := time.Parse(time.RFC3339, created["start_time"].(string))
	if len(writes) != 3 || created["all_day"] != false || created["location"] != "Main St Dental" || created["visibility"] != "parents" ||
		!start.Equal(time.Date(2026, 12, 3, 9, 30, 0, 0, time.Local)) ||
		!strings.Contains(writes[1], `"from_id":"new-event"`) || !strings.Contains(writes[1], `"relation":"attendee"`) || !strings.Contains(writes[2], `"to_id":"beth"`) {
		t.Fatalf("add writes = %v", writes)
	}

	// Editing drops Beth: the event is patched and her attendee link deleted.
	writes = nil
	e := event{ID: "new-event", Title: "Dentist", Start: start, End: start.Add(time.Hour), Visibility: "parents", Source: "manual"}
	m.Update(calendarLoaded{events: []event{e}, people: m.people,
		attendees: []attendee{{ID: "l1", FromID: "new-event", ToID: "ada"}, {ID: "l2", FromID: "new-event", ToID: "beth"}}})
	m.busy = false
	view := m.View()
	for _, s := range []string{"December 2026", "Thursday, December 3", "9:30am–10:30am", "Dentist", "with Ada Wood, Beth Wood"} {
		if !strings.Contains(view, s) {
			t.Errorf("view missing %q:\n%s", s, view)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	press(m, "e")
	if m.modal.fields[2].Value() != "9:30am" || m.modal.fields[5].Value() != "Ada Wood, Beth Wood" {
		t.Fatalf("edit form = %q %q", m.modal.fields[2].Value(), m.modal.fields[5].Value())
	}
	m.modal.fields[5].SetValue("Ada")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(eventChanged); msg.err != nil {
		t.Fatalf("edit: %v", msg.err)
	}
	if len(writes) != 2 || !strings.HasPrefix(writes[0], "PATCH /rest/v1/calendar_events eq.new-event") || !strings.HasPrefix(writes[1], "DELETE /rest/v1/links eq.l2") {
		t.Fatalf("edit writes = %v", writes)
	}

	// x asks first, then soft-deletes.
	writes = nil
	m.busy = false
	press(m, "x")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	cmd()
	if len(writes) != 1 || !strings.Contains(writes[0], "deleted_at") {
		t.Fatalf("delete writes = %v", writes)
	}
}

func TestDayMovesKeepTheDate(t *testing.T) {
	late := time.Date(2026, 12, 2, 23, 30, 0, 0, time.Local)
	want := time.Date(2026, 12, 2, 0, 0, 0, 0, time.Local)
	c := newCalendar(nil)
	c.moveDay(late)
	d := newToday(nil)
	d.setDay(late)
	if !c.day.Equal(want) || !d.day.Equal(want) {
		t.Fatalf("an evening time moved the day: calendar %v, today %v", c.day, d.day)
	}
}
