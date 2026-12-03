package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const meContextJSON = `[
 {"key":"me.who","content":"Husband to Jenn, dad to Finn and Nora.","updated_at":"2026-12-02T23:00:00Z"},
 {"key":"me.corrections","content":"Woody's fixes.\n\n- 2026-12-03: I'm keeping the Leica","updated_at":"2026-12-03T01:00:00Z"},
 {"key":"me.now","content":"# Woody right now\n\n## Goals\n- Building Lake [T1, N2]\n\n## Refs\nT1 tasks:abc","updated_at":"2026-12-03T10:00:00Z"}
]`

func meServer(t *testing.T) *client {
	return testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Header.Get("Accept-Profile") != "core" || r.Header.Get("Authorization") != "Bearer user-token" {
			t.Fatalf("unexpected request %s %s %v", r.Method, r.URL, r.Header)
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/rest/v1/context":
			if q.Get("key") != "in.(me.who,me.corrections,me.now)" {
				t.Fatalf("context query = %v", q)
			}
			return response(200, meContextJSON)
		case "/rest/v1/tasks":
			if q.Get("metadata->>significance") != "in.(1,2,3)" || q.Get("deleted_at") != "is.null" {
				t.Fatalf("hearts query = %v", q)
			}
			return response(200, `[{"id":"t1","title":"Finn's birthday party","metadata":{"significance":2,"significance_why":"He turns 8"}},{"id":"t2","title":"Bad level","metadata":{"significance":"7"}}]`)
		case "/rest/v1/people":
			return response(200, `[{"id":"p1","name":"Jenn","metadata":{"significance":"3"}}]`)
		default:
			return response(200, `[]`)
		}
	})
}

func TestMeCommandTextStripsRefsAndOrdersHearts(t *testing.T) {
	var out bytes.Buffer
	if err := meCommand(meServer(t), nil, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"# Who you are (your words)\nHusband to Jenn",
		"# Your fixes (these override Right now)",
		"- 2026-12-03: I'm keeping the Leica",
		"- Building Lake\n",
		"♥♥♥ Person: Jenn\n  id p1\n♥♥ Task: Finn's birthday party · He turns 8",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
	for _, bad := range []string{"[T1", "## Refs", "Bad level"} {
		if strings.Contains(text, bad) {
			t.Fatalf("output should not hold %q:\n%s", bad, text)
		}
	}
	if strings.Index(text, "Your fixes") > strings.Index(text, "Right now") {
		t.Fatalf("fixes should come before Right now:\n%s", text)
	}
}

func TestMeCommandJSONAndPart(t *testing.T) {
	var out bytes.Buffer
	if err := meCommand(meServer(t), []string{"--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Who, Fixes, Now *mePart
		Hearts          []heart
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if got.Who == nil || got.Fixes == nil || got.Now == nil || !strings.Contains(got.Now.Content, "[T1, N2]") {
		t.Fatalf("parts = %+v", got)
	}
	if len(got.Hearts) != 2 || got.Hearts[0].ID != "p1" || got.Hearts[0].Level != 3 || got.Hearts[1].Why != "He turns 8" {
		t.Fatalf("hearts = %+v", got.Hearts)
	}

	out.Reset()
	calls := 0
	c := testClient(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/rest/v1/context" {
			t.Fatalf("--part who should only read context, got %s", r.URL.Path)
		}
		return response(200, meContextJSON)
	})
	if err := meCommand(c, []string{"--part", "who"}, &out); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || strings.TrimSpace(out.String()) != "Husband to Jenn, dad to Finn and Nora." {
		t.Fatalf("calls = %d, output = %q", calls, out.String())
	}
}

func TestMeCommandRejectsBadInput(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) { t.Fatal("no request expected"); return nil, nil })
	for _, args := range [][]string{{"--part", "mood"}, {"--since", "7d"}, {"extra"}} {
		if err := meCommand(c, args, &bytes.Buffer{}); err == nil {
			t.Fatalf("%v should fail", args)
		}
	}
}
