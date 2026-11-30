package main

import (
	"io"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestBibleESVReaderKeepsWEBForChatAndNotes(t *testing.T) {
	t.Setenv("LAKE_BIBLE_READING", "")
	web := testBiblePassage(t)
	const esvText = "Sample ESV display text."
	httpClient := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		var reply string
		switch req.URL.Host {
		case "api.esv.org":
			query := req.URL.Query()
			if req.Method != http.MethodGet || req.URL.Path != "/v3/passage/text/" ||
				req.Header.Get("Authorization") != "Token esv-test-key" || query.Get("q") != web.Reference ||
				query.Get("include-copyright") != "true" || query.Get("include-short-copyright") != "false" {
				t.Errorf("unexpected Crossway request: %s", req.URL)
			}
			reply = `{"canonical":"Proverbs 30:1-2","passages":["` + esvText + `\n\nCopyright notice."]}`
		case "api.openai.com":
			body, err := io.ReadAll(req.Body)
			if err != nil || !strings.Contains(string(body), "The words of Agur.") ||
				strings.Contains(string(body), esvText) || req.Header.Get("Authorization") != "Bearer ai-test-key" {
				t.Errorf("OpenAI request did not use only WEB: %s (%v)", body, err)
			}
			reply = `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"A reply."}]}]}`
		default:
			t.Fatalf("unexpected host: %s", req.URL.Host)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	m := newBible(&client{http: httpClient}, "")
	m.esvKey, m.aiKey, m.aiHTTP = "esv-test-key", "ai-test-key", httpClient
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.Update(bibleLoaded{study: newBibleStudy(web), draft: "A reflection.", resumed: true})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	_, load := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if load == nil || !strings.Contains(m.View(), "Loading ESV") {
		t.Fatal("expected to load the ESV from the reading pane")
	}
	m.Update(load())
	view := m.View()
	if !strings.Contains(view, "Proverbs 30:1-2 (ESV)") || !strings.Contains(view, esvText) ||
		!strings.Contains(view, esvSource) || !strings.Contains(view, "Copyright notice.") {
		t.Fatalf("missing ESV reading content or attribution:\n%s", view)
	}
	note := m.study.content(m.editor.Value())
	if m.dirty() || !strings.Contains(note, "(WEB)") || strings.Contains(note, esvText) {
		t.Fatalf("reading ESV changed the study note: %s", note)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlX})
	m.input.SetValue("Who is speaking?")
	_, ask := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	msg := ask()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, cmd := range batch {
			if answer, ok := cmd().(bibleAnswered); ok {
				msg = answer
			}
		}
	}
	answer, ok := msg.(bibleAnswered)
	if !ok || answer.err != nil || answer.answer.Text != "A reply." {
		t.Fatalf("unexpected chat result: %+v", msg)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	_, switchBack := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if switchBack != nil || !strings.Contains(m.View(), "Proverbs 30:1-2 (WEB)") {
		t.Fatal("expected to return to the WEB reading without a fetch")
	}
}

func TestBibleESVFailureAndStaleResult(t *testing.T) {
	t.Setenv("LAKE_BIBLE_READING", "esv")
	t.Setenv("LAKE_ESV_API_KEY", "")
	m := newBible(&client{http: http.DefaultClient}, "")
	m.Update(bibleLoaded{study: newBibleStudy(testBiblePassage(t)), resumed: true})
	if m.readingESV || !strings.Contains(m.status, "LAKE_ESV_API_KEY") {
		t.Fatal("startup without an ESV key should keep WEB available")
	}
	m.esvKey, m.readingESV = "test-key", true
	m.Update(bibleLoaded{study: newBibleStudy(testBiblePassage(t)), resumed: true})
	previousGeneration := m.esvGeneration
	m.Update(bibleLoaded{study: m.study, resumed: true})
	m.Update(bibleESVLoaded{generation: previousGeneration, reading: esvReading{text: "Stale text"}})
	if m.esv.text != "" || !m.esvLoading {
		t.Fatal("a response for a previous view should be ignored even for the same study")
	}
	m.Update(bibleESVLoaded{generation: m.esvGeneration, err: io.ErrUnexpectedEOF})
	if m.readingESV || m.esvLoading || !strings.Contains(m.status, "Showing WEB") {
		t.Fatal("ESV request failure should fall back to WEB")
	}
}
