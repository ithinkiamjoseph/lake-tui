package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

const elfWikitext = `{{Short description|2003 film}}
{{Infobox film
| image          = Elf movie.jpg
| alt            = A man dressed as an elf stands between the letters "''e''" and "''f''".
| director       = [[Jon Favreau]]
| starring       = {{plainlist|<!--Per poster billing-->
* [[Will Ferrell]]
* [[James Caan]]
* [[Zooey Deschanel]]
* [[Mary Steenburgen]]
* [[Ed Asner]]
}}
| studio         = {{plainlist|
* Guy Walks Into a Bar
}}
| distributor    = [[New Line Cinema]]
| released       = {{Film date|2003|11|07}}
| runtime        = 97 minutes<ref name="BOM"/>
| country        = United States<ref name=afi>{{cite web |url=https://example.test |title=Elf}}</ref>
}}
'''Elf''' is a 2003 film.`

func TestInfoboxParsesWikitext(t *testing.T) {
	name, fields := infobox(elfWikitext)
	want := map[string]string{
		"director": "Jon Favreau", "starring": "Will Ferrell, James Caan, Zooey Deschanel, Mary Steenburgen, Ed Asner",
		"studio": "Guy Walks Into a Bar", "distributor": "New Line Cinema", "released": "2003",
		"runtime": "97 minutes", "country": "United States",
	}
	if name != "film" {
		t.Errorf("infobox type = %q", name)
	}
	for key, value := range want {
		if fields[key] != value {
			t.Errorf("%s = %q, want %q", key, fields[key], value)
		}
	}
	if got := wikiText(`'''Microsoft Windows'''<br>1998<br>{{ubl|[[Game Boy Advance|GBA]]|Nintendo DS}}`); got != "Microsoft Windows, 1998, GBA, Nintendo DS" {
		t.Errorf("wikiText = %q", got)
	}
	if got := listHead("a, b, c, d, e", 4); got != "a, b, c, d, …" {
		t.Errorf("listHead = %q", got)
	}
}

func libraryFixture(t *testing.T) (*client, func() []string) {
	var mu sync.Mutex
	var writes []string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		switch r.URL.Host {
		case "en.wikipedia.org":
			if q.Get("gsrsearch") != "Elf film" || q.Get("pilicense") != "any" || !strings.Contains(q.Get("prop"), "pageimages") {
				t.Errorf("Wikipedia query = %v", q)
			}
			content, _ := json.Marshal(elfWikitext)
			return response(200, `{"query":{"pages":[
				{"index":2,"title":"Elf (disambiguation)","pageprops":{"disambiguation":""}},
				{"index":3,"title":"Elf Bowling","description":"1998 video game","revisions":[{"slots":{"main":{"content":"{{Infobox video game\n| developer = NStorm\n}}"}}}]},
				{"index":1,"title":"Elf (film)","description":"2003 American Christmas comedy film","fullurl":"https://en.wikipedia.org/wiki/Elf_(film)",
				 "thumbnail":{"source":"https://example.test/Elf_movie.jpg?utm_source=en.wikipedia.org&utm_campaign=api"},
				 "extract":"Elf is a 2003 American Christmas comedy film directed by Jon Favreau.","revisions":[{"slots":{"main":{"content":`+string(content)+`}}}]}]}}`)
		case "example.test":
		default:
			t.Errorf("unexpected request to %s", r.URL)
			return response(404, `{}`)
		}
		if r.Method != http.MethodGet {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+string(body))
			mu.Unlock()
			if q.Get("select") == "id" { // the metadata merge's versioned patch
				return response(200, `[{"id":"m1"}]`)
			}
			return &http.Response{StatusCode: 204, Header: http.Header{"Content-Range": {"0-0/1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		switch r.URL.Path {
		case "/rest/v1/library":
			if q.Get("select") == "metadata,updated_at" {
				return response(200, `[{"metadata":{"added_from":"mention"},"updated_at":"2026-12-01T20:17:29Z"}]`)
			}
			if q.Get("media_type") != "in.(book,game,movie,tv_show)" {
				t.Errorf("library filter = %q", q.Get("media_type"))
			}
			return response(200, `[
				{"id":"m1","media_type":"movie","title":"Elf","creator":null,"status":"queued","summary":"Jenn wants to watch this.","metadata":{},"source":"api","created_at":"2026-12-01T20:17:29Z"},
				{"id":"b1","media_type":"book","title":"Dune","creator":"Frank Herbert","status":"in_progress","metadata":{"year":1965},"created_at":"2026-12-01T20:14:59Z"},
				{"id":"tv","media_type":"tv_show","title":"The Star Wars Holiday Special","status":"completed","metadata":{"year":1978,"aliases":["Star Wars Holiday Special"]},"created_at":"2026-12-01T20:08:36Z"},
				{"id":"g1","media_type":"game","title":"Orion Blue","status":"queued","metadata":{},"created_at":"2026-12-01T11:10:23Z"}]`)
		case "/rest/v1/v_item_links":
			if q.Get("item_table") != "eq.library" || !strings.HasPrefix(q.Get("order"), "created_at.desc") {
				t.Errorf("links query = %v", q)
			}
			return response(200, `[{"item_id":"tv","direction":"in","relation":"about","other_table":"entries","other_title":"Finished The Star Wars Holiday Special","created_at":"2026-12-01T20:14:21Z"},
				{"item_id":"tv","direction":"in","relation":"mentions","other_table":"notes","other_title":"Lake vision","created_at":"2026-12-01T22:43:33Z"}]`)
		}
		return response(200, `[]`)
	})
	return c, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), writes...) }
}

func TestLibraryListsDetailsAndMentions(t *testing.T) {
	c, writes := libraryFixture(t)
	m := newLibrary(c)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())

	// Grouped by type in a fixed order, "The" ignored when sorting.
	view := m.View()
	at := 0
	for _, s := range []string{"BOOKS", "Dune 1965", "VIDEO GAMES", "Orion Blue", "MOVIES", "Elf", "TV SHOWS", "The Star Wars Holiday Special"} {
		i := strings.Index(view[at:], s)
		if i < 0 {
			t.Fatalf("list missing %q after %d:\n%s", s, at, view)
		}
		at += i
	}
	if !strings.Contains(view, "Author      Frank Herbert") || !strings.Contains(view, "Status      reading") {
		t.Fatalf("book detail wrong:\n%s", view)
	}

	// The TV special shows its mentions, and the search finds it by alias.
	press(m, "/")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("holiday special")})
	press(m, "enter")
	view = m.View()
	for _, s := range []string{"Status      watched", "Also called Star Wars Holiday Special", "MENTIONS · 2", "Note    Lake vision", "Entry   Finished The Star Wars Holiday Special", "about"} {
		if !strings.Contains(view, s) {
			t.Fatalf("TV detail missing %q:\n%s", s, view)
		}
	}
	press(m, "/")
	press(m, "esc")

	// t steps through types; on Movies, s moves Elf from queued to watching.
	press(m, "t")
	press(m, "t")
	press(m, "t")
	if view := m.View(); !strings.Contains(view, "LIBRARY · MOVIES") || strings.Contains(view, "Dune") {
		t.Fatalf("type filter wrong:\n%s", view)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	settle(t, m, cmd)
	if w := writes(); len(w) != 1 || !strings.Contains(w[0], "PATCH /rest/v1/library?") || !strings.Contains(w[0], `{"status":"in_progress"}`) || m.status != "Elf · watching" {
		t.Fatalf("status change: %v %q", w, m.status)
	}
}

func TestLibraryFindsDetailsOnline(t *testing.T) {
	c, writes := libraryFixture(t)
	m := newLibrary(c)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())
	m.cursor = 2 // Elf, a movie with no director yet
	if it, _ := m.selected(); it.Title != "Elf" {
		t.Fatalf("selected %q", it.Title)
	}

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	settle(t, m, cmd)
	view := m.View()
	// The film page fits a movie, so it's the only match; the game and disambiguation pages are left out.
	for _, s := range []string{"FOUND ON WIKIPEDIA · 1 of 1", "Elf", "2003 · Jon Favreau", "Director    Jon Favreau", "Starring    Will Ferrell, James Caan, Zooey Deschanel, Mary Steenburgen, …",
		"Runtime     97 minutes", "directed by Jon Favreau", "Saves the description, details, year, director, link and image. Your title and notes stay as they are.", "Image unavailable"} {
		if !strings.Contains(view, s) {
			t.Fatalf("preview missing %q:\n%s", s, view)
		}
	}
	if strings.Contains(view, "Elf Bowling") {
		t.Fatal("a video game matched a movie")
	}

	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	settle(t, m, cmd)
	w := writes()
	if len(w) != 2 {
		t.Fatalf("writes = %v", w)
	}
	if !strings.Contains(w[0], `"creator":"Jon Favreau"`) || !strings.Contains(w[0], `"url":"https://en.wikipedia.org/wiki/Elf_(film)"`) || strings.Contains(w[0], "title") {
		t.Errorf("fields patch = %s", w[0])
	}
	for _, s := range []string{`"added_from":"mention"`, `"year":2003`, `"description":"Elf is a 2003`, `{"label":"Runtime","value":"97 minutes"}`, `"source":"Wikipedia"`, `"image":"https://example.test/Elf_movie.jpg"`} {
		if !strings.Contains(w[1], s) {
			t.Errorf("metadata patch missing %s: %s", s, w[1])
		}
	}
	// The saved description isn't shown, so the mentions stay in view.
	m.items[0].Metadata = metadataWith(m.items[0].Metadata, "description", "Elf is a 2003 American Christmas comedy film.")
	if view := m.View(); strings.Contains(view, "ABOUT") || strings.Contains(view, "Christmas comedy") {
		t.Errorf("description shown:\n%s", view)
	}
	if m.found != nil || !strings.Contains(m.status, "Details from Wikipedia saved to Elf") {
		t.Errorf("after save: found %v, status %q", m.found, m.status)
	}
}

func TestLibraryAddsItems(t *testing.T) {
	c, writes := libraryFixture(t)
	m := newLibrary(c)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())
	press(m, "a")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Hades")})
	press(m, "tab")
	press(m, "tab")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("20x")})
	press(m, "enter")
	if m.modal == nil || m.modal.message != "Use a four-digit year." {
		t.Fatal("a bad year was accepted")
	}
	m.modal.fields[2].SetValue("2020")
	m.modal.focus = len(m.modal.fields)
	press(m, "right") // Book → Video game
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	settle(t, m, cmd)
	w := writes()
	if len(w) != 1 || !strings.HasPrefix(w[0], "POST /rest/v1/library") {
		t.Fatalf("writes = %v", w)
	}
	for _, s := range []string{`"title":"Hades"`, `"media_type":"game"`, `"status":"queued"`, `"year":2020`, `"visibility":"private"`} {
		if !strings.Contains(w[0], s) {
			t.Errorf("insert missing %s: %s", s, w[0])
		}
	}
}

func TestHomeOpensLibraryWithZero(t *testing.T) {
	t.Cleanup(func() { launched = false })
	c, _ := homeClient(t)
	m := newHome(c)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	settle(t, m, m.Init())
	if view := m.View(); !strings.Contains(view, "9  Calendar") || !strings.Contains(view, "0  Library") || !strings.Contains(view, "54 items") {
		t.Fatalf("home missing Library:\n%s", view)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("0")})
	settle(t, m, cmd)
	if _, ok := m.views[m.active].(*libraryModel); !ok || !strings.Contains(m.View(), "LIBRARY") {
		t.Fatalf("0 did not open Library:\n%s", m.View())
	}
}

func TestLookupHelpers(t *testing.T) {
	it := libraryItem{Title: "The Star Wars Holiday Special"}
	if !sameTitle("Star Wars Holiday Special", it) || !sameTitle("the star wars: holiday special", it) || sameTitle("The Lego Star Wars Holiday Special", it) {
		t.Error("sameTitle matched wrongly")
	}
	if got := plainMarkdown("**Book Two** of [Dune](https://x.test) and [more][1]"); got != "Book Two of Dune and more" {
		t.Errorf("plainMarkdown = %q", got)
	}
}

func TestLookupTitleMatching(t *testing.T) {
	gta := libraryItem{Title: "Grand Theft Auto 6"}
	if !sameTitle("Grand Theft Auto VI", gta) || sameTitle("Grand Theft Auto", gta) {
		t.Error("numerals not matched")
	}
	if !similarTitle("Grand Theft Auto VI: The Album", gta) || similarTitle("Red Faction", libraryItem{Title: "Orion Blue"}) {
		t.Error("similarTitle wrong")
	}
	if !similarTitle("Elf-Man", libraryItem{Title: "Elf"}) || !similarTitle("Star Wars Holiday Special", libraryItem{Title: "The Star Wars Holiday Special"}) {
		t.Error("similar titles rejected")
	}
}
