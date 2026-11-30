package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRefreshThenUseCoreAPI(t *testing.T) {
	dir := t.TempDir()
	c := &client{
		config:  config{URL: "https://example.test", Key: "sb_publishable_test"},
		dir:     dir,
		session: session{AccessToken: "expired", RefreshToken: "refresh", UserID: "user"},
	}
	requests := 0
	c.http = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if got := r.Header.Get("apikey"); got != c.Key {
			t.Fatalf("apikey = %q", got)
		}
		reply := &http.Response{StatusCode: 200, Header: make(http.Header)}
		switch requests {
		case 1:
			if r.Method != "POST" || r.URL.Path != "/auth/v1/token" || r.URL.Query().Get("grant_type") != "refresh_token" {
				t.Fatalf("unexpected auth request: %s %s", r.Method, r.URL)
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["refresh_token"] != "refresh" {
				t.Fatalf("unexpected auth payload: %v", err)
			}
			reply.Body = io.NopCloser(strings.NewReader(`{"access_token":"fresh","refresh_token":"rotated","expires_in":3600,"user":{"id":"user"}}`))
		case 2:
			if r.Method != "GET" || r.URL.Path != "/rest/v1/notes" || r.URL.Query().Get("deleted_at") != "is.null" {
				t.Fatalf("unexpected list request: %s %s", r.Method, r.URL)
			}
			reply.Header.Set("Content-Range", "0-0/1")
			reply.Body = io.NopCloser(strings.NewReader(`[{"id":"note"}]`))
		case 3:
			if r.Method != "PATCH" || r.URL.Path != "/rest/v1/notes" || r.URL.Query().Get("id") != "eq.note" || r.URL.Query().Get("deleted_at") != "is.null" {
				t.Fatalf("unexpected change request: %s %s", r.Method, r.URL)
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["deleted_at"] == "" {
				t.Fatalf("missing soft-delete timestamp: %v", err)
			}
			reply.StatusCode = 204
			reply.Body = http.NoBody
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		if requests > 1 && (r.Header.Get("Authorization") != "Bearer fresh" || r.Header.Get("Accept-Profile") != "core" || r.Header.Get("Content-Profile") != "core") {
			t.Fatal("missing authenticated core headers")
		}
		return reply, nil
	})}
	rows, err := listRows[struct{ ID string }](c, "notes", "id", "id.asc", nil)
	if err != nil || len(rows) != 1 || rows[0].ID != "note" {
		t.Fatalf("list = %v, %v", rows, err)
	}
	if err := c.change("notes", "note", map[string]any{"deleted_at": time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "session.json")
	stat, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode().Perm() != 0600 {
		t.Fatalf("session mode = %o", stat.Mode().Perm())
	}
	var saved session
	if err := readJSON(file, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.AccessToken != "fresh" || saved.RefreshToken != "rotated" || saved.UserID != "user" || saved.ExpiresAt <= time.Now().Unix() {
		t.Fatal("session was not rotated")
	}
}
