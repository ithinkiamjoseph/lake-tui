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

func TestBirthdayDetail(t *testing.T) {
	now := time.Date(2026, 12, 2, 18, 0, 0, 0, time.Local)
	cases := map[string]string{
		"1990-12-02": "1990-12-02 · age 36 · birthday today",
		"1990-12-03": "1990-12-03 · age 35 · birthday tomorrow",
		"2020-01-10": "2020-01-10 · age 6 · birthday in 39 days",
		"1990-11-30": "1990-11-30 · age 36 · birthday in 363 days",
		"not a date": "not a date",
	}
	for in, want := range cases {
		if got := birthdayDetail(in, now); got != want {
			t.Errorf("birthdayDetail(%q) = %q, want %q", in, got, want)
		}
	}
}

func peopleFixture(c *client) *peopleModel {
	m := newPeople(c)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m.Update(peopleLoaded{people: []person{
		{ID: "z", Name: "Zed Plumber", Role: "contact", Relationship: "plumber"},
		{ID: "k", Name: "Ada", Role: "kid", Relationship: "daughter", Birthday: "2019-04-01"},
		{ID: "p", Name: "Beth", Role: "parent", Relationship: "wife", Visibility: "family",
			ContactInfo: metadata{"email": json.RawMessage(`"beth@example.test"`), "fax": json.RawMessage(`"555"`)},
			Metadata:    metadata{"aliases": json.RawMessage(`["B"]`)}, Notes: "- likes **tea**"},
	}})
	return m
}

func TestPeopleListAndDetail(t *testing.T) {
	m := peopleFixture(nil)
	var names []string
	for _, p := range m.visible() {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "Ada,Beth,Zed Plumber" {
		t.Fatalf("order = %v", names)
	}
	m.cursor = 1
	m.links = map[string][]personLink{"p": {
		{ItemID: "p", Relation: "mentions", OtherTable: "notes", OtherTitle: "Call about school", CreatedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local)},
		{ItemID: "p", Relation: "attendee", OtherTable: "entries", OtherTitle: "Dinner"},
	}}
	view := m.View()
	for _, s := range []string{"FAMILY", "CONTACTS", "› Beth", "beth@example.test", "fax", "B", "NOTES", "likes",
		"LINKS · 2", "Note    Call about school  Nov 20, 2026", "Entry   Dinner  attendee"} {
		if !strings.Contains(view, s) {
			t.Errorf("view missing %q:\n%s", s, view)
		}
	}
	press(m, "/")
	press(m, "plum")
	if p, _ := m.selected(); p.ID != "z" || len(m.visible()) != 1 {
		t.Fatalf("search selected %q", p.Name)
	}
}

func TestPeopleEditAndAdd(t *testing.T) {
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("select") == "metadata,updated_at" {
				return response(200, `[{"metadata":{"aliases":["B"],"added_from":"x"},"updated_at":"2026-12-01T00:00:00+00:00"}]`)
			}
			return response(200, `[]`)
		}
		body, _ := io.ReadAll(r.Body)
		writes = append(writes, r.Method+" "+r.URL.Query().Get("id")+" "+string(body))
		if r.Method == http.MethodPatch && strings.Contains(string(body), "metadata") {
			return response(200, `[{"id":"p"}]`)
		}
		h := http.Header{"Content-Range": {"0-0/1"}}
		return &http.Response{StatusCode: 204, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	m := peopleFixture(c)
	m.busy = false
	m.cursor = 1 // Beth
	press(m, "e")
	if m.modal.fields[3].Value() != "beth@example.test" || m.modal.fields[6].Value() != "B" || m.modal.choices[m.modal.choice] != "parent" {
		t.Fatalf("form not prefilled: %q %q", m.modal.fields[3].Value(), m.modal.fields[6].Value())
	}
	m.modal.fields[2].SetValue("1988-02-30")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal == nil || !strings.Contains(m.modal.message, "YYYY-MM-DD") {
		t.Fatal("bad birthday accepted")
	}
	m.modal.fields[2].SetValue("1988-02-14")
	m.modal.fields[3].SetValue("")
	m.modal.fields[4].SetValue("555-0100")
	m.modal.fields[6].SetValue("B, Bethy")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(personChanged); msg.err != nil {
		t.Fatalf("save: %v", msg.err)
	}
	if len(writes) != 2 || !strings.Contains(writes[0], `"birthday":"1988-02-14"`) ||
		!strings.Contains(writes[0], `"contact_info":{"fax":"555","phone":"555-0100"}`) || !strings.Contains(writes[0], `"role":"parent"`) ||
		!strings.Contains(writes[1], `"aliases":["B","Bethy"]`) || !strings.Contains(writes[1], `"added_from":"x"`) {
		t.Fatalf("edit writes = %v", writes)
	}

	writes = nil
	m.busy = false
	press(m, "a")
	m.modal.fields[0].SetValue("Dr Lee")
	m.modal.fields[1].SetValue("dentist")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if msg := cmd().(personChanged); msg.err != nil || msg.action != "Person added" {
		t.Fatalf("add: %+v", msg)
	}
	if len(writes) != 1 || !strings.HasPrefix(writes[0], "POST") || !strings.Contains(writes[0], `"role":"contact"`) ||
		!strings.Contains(writes[0], `"visibility":"private"`) || !strings.Contains(writes[0], `"relationship":"dentist"`) {
		t.Fatalf("add writes = %v", writes)
	}
}

func TestLoadPeopleQueriesLinksView(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/rest/v1/people":
			return response(200, `[{"id":"p","name":"Beth","role":"parent"}]`)
		case "/rest/v1/v_item_links":
			if q.Get("item_table") != "eq.people" || q.Has("deleted_at") || r.Header.Get("Accept-Profile") != "core" {
				t.Fatalf("bad links query %s", r.URL)
			}
			return response(200, `[{"item_id":"p","direction":"in","relation":"mentions","other_table":"tasks","other_title":"Call Beth"}]`)
		}
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})
	loaded := loadPeople(c)
	if loaded.err != nil || len(loaded.links["p"]) != 1 || loaded.links["p"][0].OtherTitle != "Call Beth" {
		t.Fatalf("loaded = %+v", loaded)
	}
}
