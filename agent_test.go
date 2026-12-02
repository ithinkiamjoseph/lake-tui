package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSearchCommandSendsFiltersAndPrintsText(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Path != "/rest/v1/rpc/search" || r.Header.Get("Content-Profile") != "core" || r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("unexpected request %s %s %v", r.Method, r.URL, r.Header)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["q"] != "roof estimate" || body["max_results"] != float64(5) {
			t.Fatalf("body = %v", body)
		}
		if tables, _ := body["in_tables"].([]any); len(tables) != 2 || tables[0] != "tasks" || tables[1] != "calendar_events" {
			t.Fatalf("in_tables = %v", body["in_tables"])
		}
		if areas, _ := body["in_areas"].([]any); len(areas) != 1 || areas[0] != "homelife" {
			t.Fatalf("in_areas = %v", body["in_areas"])
		}
		return response(200, `[{"source_table":"tasks","id":"e0e0e92b-8590-4fa8-9a9a-12ebd2ba7d63","title":"Contact roof people","snippet":"Contact **roof** people","relevant_at":"2026-11-21T02:54:28Z","rank":1.6}]`)
	})
	var out bytes.Buffer
	if err := searchCommand(c, []string{"roof", "estimate", "--type", "task,events", "--area=homelife", "--limit", "5"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"Task: Contact roof people · Nov", "  Contact **roof** people", "  id e0e0e92b-8590-4fa8-9a9a-12ebd2ba7d63"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestSearchCommandJSONAndSince(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["max_results"] != float64(100) {
			t.Fatalf("since should widen max_results, got %v", body["max_results"])
		}
		recent := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
		return response(200, `[{"source_table":"notes","id":"a","title":"New","relevant_at":"`+recent+`"},{"source_table":"notes","id":"b","title":"Old","relevant_at":"2020-01-01T00:00:00Z"},{"source_table":"notes","id":"c","title":"Undated"}]`)
	})
	var out bytes.Buffer
	if err := searchCommand(c, []string{"plans", "--since", "7d", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var hits []searchHit
	if err := json.Unmarshal(out.Bytes(), &hits); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if len(hits) != 1 || hits[0].ID != "a" || hits[0].Table != "notes" {
		t.Fatalf("hits = %+v", hits)
	}
	if !strings.Contains(out.String(), `"table": "notes"`) {
		t.Fatalf("JSON should use table, got %s", out.String())
	}
}

func TestSearchCommandEmptyJSONIsArray(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) { return response(200, `[]`) })
	var out bytes.Buffer
	if err := searchCommand(c, []string{"nothing", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestSearchCommandRejectsBadInput(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		t.Fatal("no request expected")
		return nil, nil
	})
	for _, args := range [][]string{{}, {"x", "--type", "widgets"}, {"x", "--area", "work"}, {"x", "--limit", "0"}, {"x", "--since", "yesterday"}, {"x", "--bogus", "1"}, {"x", "--type"}} {
		if err := searchCommand(c, args, &bytes.Buffer{}); err == nil {
			t.Fatalf("args %v should fail", args)
		}
	}
}

func TestGetCommandFindsTableAndLinks(t *testing.T) {
	const id = "e0e0e92b-8590-4fa8-9a9a-12ebd2ba7d63"
	const jenn = "11111111-2222-3333-4444-555555555555"
	const entry = "66666666-7777-8888-9999-000000000000"
	step := 0
	c := testClient(func(r *http.Request) (*http.Response, error) {
		step++
		if r.Method != "GET" {
			t.Fatalf("get must only read, got %s", r.Method)
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/rest/v1/v_search_index":
			if q.Get("id") == "eq."+id {
				return response(200, `[{"source_table":"tasks"}]`)
			}
			if q.Get("id") != "in.("+jenn+","+entry+")" {
				t.Fatalf("title lookup = %s", q.Get("id"))
			}
			return response(200, `[{"id":"`+jenn+`","title":"Jenn"},{"id":"`+entry+`","title":"Morning journal"}]`)
		case "/rest/v1/tasks":
			if q.Get("id") != "eq."+id || q.Get("select") != "*" {
				t.Fatalf("record query = %s", r.URL.RawQuery)
			}
			return response(200, `[{"id":"`+id+`","owner_id":"o","title":"Contact roof people","status":"todo","areas":["homelife"],"priority":2,"due_date":null,"notes":"Ask about the\nState Farm estimate","metadata":{"remind_at":"2026-12-03T09:00:00-05:00"}}]`)
		case "/rest/v1/links":
			if q.Get("or") != "(from_id.eq."+id+",to_id.eq."+id+")" {
				t.Fatalf("links filter = %s", q.Get("or"))
			}
			return response(200, `[{"from_table":"tasks","from_id":"`+id+`","relation":"mentions","to_table":"people","to_id":"`+jenn+`"},{"from_table":"entries","from_id":"`+entry+`","relation":"mentions","to_table":"tasks","to_id":"`+id+`"}]`)
		}
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})
	var out bytes.Buffer
	if err := getCommand(c, []string{id}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"Task: Contact roof people\n",
		"areas: homelife\n",
		"status: todo\n",
		`metadata: {"remind_at":"2026-12-03T09:00:00-05:00"}`,
		"notes:\nAsk about the\nState Farm estimate\n",
		"→ mentions Person: Jenn · id " + jenn,
		"← mentions Journal: Morning journal · id " + entry,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "owner_id") || strings.Contains(text, "due_date") {
		t.Fatalf("hidden or empty fields printed:\n%s", text)
	}

	out.Reset()
	if err := getCommand(c, []string{id, "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Table  string         `json:"table"`
		Record map[string]any `json:"record"`
		Links  []recordLink   `json:"links"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Table != "tasks" || got.Record["title"] != "Contact roof people" || len(got.Links) != 2 || got.Links[0].Title != "Morning journal" {
		t.Fatalf("json = %+v", got)
	}
}

func TestGetCommandWithTypeAndMissing(t *testing.T) {
	const id = "e0e0e92b-8590-4fa8-9a9a-12ebd2ba7d63"
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/rest/v1/v_search_index" {
			t.Fatal("--type should skip the index lookup")
		}
		return response(200, `[]`)
	})
	err := getCommand(c, []string{id, "--type", "comments"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no Comment record") {
		t.Fatalf("err = %v", err)
	}
	if err := getCommand(c, []string{"not-an-id"}, &bytes.Buffer{}); err == nil {
		t.Fatal("bad id should fail")
	}
}
