package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// cover is a 40×60 picture, red on top and blue below, with a clear top-left corner.
func cover(t *testing.T) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 60))
	for y := range 60 {
		for x := range 40 {
			c := color.NRGBA{255, 0, 0, 255}
			if y >= 30 {
				c = color.NRGBA{0, 0, 255, 255}
			}
			if x < 10 && y < 10 {
				c = color.NRGBA{}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLibraryImageFetchAndRender(t *testing.T) {
	data := cover(t)
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://covers.test/dune.png" {
			return response(404, "")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data))}, nil
	})
	thumb, err := c.fetchImage("https://covers.test/dune.png")
	if err != nil {
		t.Fatal(err)
	}
	if b := thumb.Bounds(); b.Dx() != 64 || b.Dy() != 96 {
		t.Fatalf("thumb is %v, want 64×96", b)
	}
	lines := renderImage(thumb, 60)
	// 15 rows tall keeps the 2:3 shape in 20 columns.
	if len(lines) != imageMaxRows || lipWidth(lines[0]) != 20 {
		t.Fatalf("rendered %d rows of width %d", len(lines), lipWidth(lines[0]))
	}
	if narrow := renderImage(thumb, 12); len(narrow) != 9 || lipWidth(narrow[0]) != 12 {
		t.Fatalf("narrow render %d rows of width %d", len(narrow), lipWidth(narrow[0]))
	}
	if !strings.HasPrefix(lines[0], " ") || !strings.Contains(lines[0], "▀") {
		t.Errorf("clear corner not left blank: %q", lines[0])
	}

	if _, err := c.fetchImage("https://covers.test/missing.png"); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("missing image error = %v", err)
	}
	if _, err := imageLink("ftp://covers.test/x.png"); err == nil {
		t.Error("ftp link accepted")
	}
}

func TestLibrarySavesAndShowsImageLink(t *testing.T) {
	c, writes := libraryFixture(t)
	m := newLibrary(c)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	settle(t, m, m.Init())
	press(m, "e") // Dune
	m.modal.fields[4].SetValue("not a link")
	press(m, "enter")
	if m.modal == nil || !strings.Contains(m.modal.message, "https://") {
		t.Fatal("a bad image link was accepted")
	}
	m.modal.fields[4].SetValue("https://example.test/dune.png")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	settle(t, m, cmd)
	w := writes()
	if len(w) != 2 || !strings.Contains(w[1], `"image":"https://example.test/dune.png"`) || !strings.Contains(w[1], `"added_from":"mention"`) {
		t.Fatalf("writes = %v", w)
	}

	// The fixture answers the image link with JSON, so it can't be drawn.
	m.items[1].Metadata = metadataWith(m.items[1].Metadata, "image", "https://example.test/dune.png")
	settle(t, m, m.imageCmd())
	if view := m.View(); !strings.Contains(view, "Image unavailable") || !strings.Contains(view, "Image       https://example.test/dune.png") {
		t.Fatalf("image state missing:\n%s", view)
	}
}

func TestLookupsFindImages(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "openlibrary.org/search.json":
			if !strings.Contains(r.URL.Query().Get("fields"), "cover_i") {
				t.Errorf("Open Library fields = %q", r.URL.Query().Get("fields"))
			}
			return response(200, `{"docs":[{"key":"/works/OL893415W","title":"Dune","author_name":["Frank Herbert"],"first_publish_year":1965,"cover_i":11481354},
				{"key":"/works/OL2W","title":"Dune Messiah"}]}`)
		case "api.tvmaze.com/search/shows":
			return response(200, `[{"show":{"name":"Bluey","url":"https://www.tvmaze.com/shows/41821/bluey","image":{"medium":"https://static.tvmaze.com/m.jpg","original":"https://static.tvmaze.com/o.jpg"}}},
				{"show":{"name":"Bluey Minisodes","image":null}}]`)
		}
		return response(404, `{}`)
	})
	books, err := openLibraryMatches(c, libraryItem{Title: "Dune"})
	if err != nil || len(books) != 2 || books[0].Image != "https://covers.openlibrary.org/b/id/11481354-L.jpg" || books[1].Image != "" {
		t.Fatalf("Open Library = %+v, %v", books, err)
	}
	shows, err := tvmazeMatches(c, libraryItem{Title: "Bluey"})
	if err != nil || len(shows) != 2 || shows[0].Image != "https://static.tvmaze.com/o.jpg" || shows[1].Image != "" {
		t.Fatalf("TVmaze = %+v, %v", shows, err)
	}
	if got := withoutTracking("https://upload.wikimedia.org/a.jpg?utm_source=x&utm_campaign=api"); got != "https://upload.wikimedia.org/a.jpg" {
		t.Errorf("withoutTracking = %q", got)
	}
}
