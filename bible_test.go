package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const bibleTestPassage = `{"reference":"Proverbs 30:1-2","translation_id":"web","verses":[{"verse":1,"text":"The words of Agur.\n"},{"verse":2,"text":"Surely I am more brutish than any man."}]}`

func testBiblePassage(t *testing.T) biblePassage {
	t.Helper()
	var p biblePassage
	if err := json.Unmarshal([]byte(bibleTestPassage), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBibleLookupNormalizesReferences(t *testing.T) {
	for input, want := range map[string]string{
		"proverbs30": "proverbs 30", "prov30:1-15": "prov 30:1-15", " 1Jn2:1 – 3 ": "1 jn 2:1-3",
		"Song of Solomon 2": "song of solomon 2",
	} {
		got, err := bibleReference(input)
		if err != nil || got != want {
			t.Errorf("%q became %q, %v; want %q", input, got, err, want)
		}
	}
	if _, err := bibleReference("https://example.com/"); err == nil {
		t.Error("accepted a URL as a reference")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prov 30:1-2" || r.URL.Query().Get("translation") != "web" {
			t.Errorf("unexpected passage request: %s", r.URL)
		}
		fmt.Fprint(w, bibleTestPassage)
	}))
	defer srv.Close()
	p, err := fetchBiblePassage(srv.Client(), srv.URL+"/", "prov 30:1-2")
	if err != nil || p.label() != "Proverbs 30:1-2 (WEB)" || len(p.Verses) != 2 {
		t.Fatalf("unexpected passage: %+v, %v", p, err)
	}
}

func TestBibleStudyRetryResumeAndSave(t *testing.T) {
	study := newBibleStudy(testBiblePassage(t))
	firstVersion := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	var row note
	var inserts, updates int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/v1/notes" || r.Header.Get("Accept-Profile") != "core" || r.Header.Get("Authorization") != "Bearer user-token" {
			t.Errorf("unexpected Supabase request: %s %s", r.Method, r.URL)
		}
		query := r.URL.Query()
		if r.Method == http.MethodGet {
			if query.Get("deleted_at") != "is.null" || query.Get("metadata->>bible_reference") != "not.is.null" {
				t.Errorf("GET is missing filters: %s", r.URL)
			}
			if query.Get("id") == "" {
				_ = json.NewEncoder(w).Encode([]bibleHistoryItem{{row.ID, study.Reference, study.Translation, row.UpdatedAt}})
				return
			}
			_ = json.NewEncoder(w).Encode([]note{row})
			return
		}
		var body struct {
			note
			Visibility string
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if !strings.Contains(body.Content, "> 1  The words of Agur.") {
			t.Errorf("no passage in saved content: %q", body.Content)
		}
		if r.Method == http.MethodPost {
			if body.ID != study.id || body.Visibility != "private" || metadataValue[string](body.Metadata, "bible_reference") != study.Reference ||
				query.Get("on_conflict") != "id" || !strings.Contains(r.Header.Get("Prefer"), "ignore-duplicates") {
				t.Errorf("study insert does not preserve identity and privacy: %+v", body)
			}
			inserts++
			if inserts == 1 {
				row = body.note
				row.UpdatedAt = firstVersion
				row.Metadata = metadataWith(row.Metadata, "pinned", true)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			fmt.Fprint(w, `[]`)
			return
		}
		if query.Get("id") != "eq."+study.id || query.Get("deleted_at") != "is.null" {
			t.Errorf("update lacked the study filter: %s", r.URL)
		}
		if query.Get("updated_at") != "eq."+row.UpdatedAt.Format(time.RFC3339Nano) {
			fmt.Fprint(w, `[]`)
			return
		}
		updates++
		row.Content, row.Metadata, row.UpdatedAt = body.Content, body.Metadata, body.UpdatedAt
		_ = json.NewEncoder(w).Encode([]note{row})
	}))
	defer srv.Close()
	c := &client{config: config{URL: srv.URL}, http: srv.Client(), session: session{
		AccessToken: "user-token", ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}}
	if _, err := c.saveBibleStudy(study, "", false); err == nil {
		t.Fatal("expected ambiguous first response")
	}
	study.chat = []bibleAnswer{{"Who speaks?", "Agur."}}
	if _, err := c.saveBibleStudy(study, "A reflection", false); err != nil {
		t.Fatal(err)
	}
	items, err := c.bibleHistory()
	if err != nil || len(items) != 1 || items[0].ID != study.id {
		t.Fatalf("unexpected history: %+v, %v", items, err)
	}
	found, err := c.bibleNote(items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	resumed, draft, err := restoreBibleStudy(found)
	if err != nil || draft != "A reflection" || len(resumed.chat) != 1 || resumed.chat[0] != study.chat[0] ||
		resumed.Verses[1].Text != strings.TrimSpace(study.Verses[1].Text) || !found.pinned() {
		t.Fatalf("unexpected reopened study: %+v, %q, %v", resumed, draft, err)
	}
	if _, err := c.saveBibleStudy(resumed, "An edit", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.saveBibleStudy(resumed, "Stale edit", true); err == nil {
		t.Fatal("stale edit should not replace a newer save")
	}
	if inserts != 2 || updates != 2 {
		t.Fatalf("unexpected writes: %d inserts, %d updates", inserts, updates)
	}
}

func TestBibleStudyRestoresLegacyMarkdown(t *testing.T) {
	study := newBibleStudy(testBiblePassage(t))
	draft := "A reflection\n\n### Study question\n\nPreviously saved answer."
	row := note{ID: study.id, Content: study.content(draft), Metadata: study.saveMetadata()}
	resumed, found, err := restoreBibleStudy(row)
	if err != nil || found != draft || len(resumed.chat) != 0 || len(resumed.Verses) != 2 {
		t.Fatalf("unexpected legacy study: %+v, %q, %v", resumed, found, err)
	}
}

func TestBibleQuestionSendsPassageAndParsesAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input               []bibleChatMessage
			Model, Instructions string
			Store               *bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.Header.Get("Authorization") != "Bearer ai-token" || r.Header.Get("apikey") != "" ||
			body.Store == nil || *body.Store || body.Model != "model" || len(body.Input) != 4 ||
			!strings.Contains(body.Input[0].Content, "1  The words of Agur.") ||
			body.Input[1] != (bibleChatMessage{"user", "What is this passage?"}) ||
			body.Input[2] != (bibleChatMessage{"assistant", "An oracle."}) ||
			body.Input[3] != (bibleChatMessage{"user", "Who is speaking?"}) {
			t.Errorf("unexpected AI request: %+v", body)
		}
		if !strings.Contains(body.Instructions, "Reformed Presbyterian") || !strings.Contains(body.Instructions, "Westminster Confession of Faith") {
			t.Errorf("AI request is missing the study perspective: %q", body.Instructions)
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"reasoning"},{"type":"message","content":[{"type":"output_text","text":"Agur is named in verse 1."}]}]}`)
	}))
	defer srv.Close()
	answer, err := askBibleQuestion(srv.Client(), srv.URL, "ai-token", "model", testBiblePassage(t), []bibleAnswer{{"What is this passage?", "An oracle."}}, "Who is speaking?")
	if err != nil || answer != "Agur is named in verse 1." {
		t.Fatalf("unexpected answer: %q, %v", answer, err)
	}
}

func TestBibleEditorContinuesDuringAnswer(t *testing.T) {
	m := newBible(&client{http: http.DefaultClient}, "")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.Update(bibleLoaded{study: newBibleStudy(testBiblePassage(t))})
	m.Update(bibleSaved{draft: ""})
	m.aiKey = "test"
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlX})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Who is speaking?")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Keep writing.")})
	m.Update(bibleAnswered{studyID: m.study.id, answer: bibleAnswer{"Who is speaking?", "Agur is named in verse 1."}})
	if m.editor.Value() != "Keep writing." || m.focus != bibleEditor || !strings.Contains(m.View(), "Agur is named") {
		t.Fatalf("answer failed to preserve the active editor: %q", m.editor.Value())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlY})
	if !strings.Contains(m.editor.Value(), "Keep writing.\n\n> [!quote] Bible Study Answer\n> **Question**") {
		t.Error("inserting the answer displaced the note content")
	}
	for _, width := range []int{36, 62, 100} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		view := m.View()
		if lipgloss.Width(view) > width || lipgloss.Height(view) > 24 || !strings.Contains(view, "Ctrl+Q quit") {
			t.Errorf("view exceeded terminal size or lost key hints at width %d: %dx%d\n%s", width, lipgloss.Width(view), lipgloss.Height(view), view)
		}
	}
}

func TestBibleHistoryReopensDraftAndChat(t *testing.T) {
	m := newBible(&client{http: http.DefaultClient}, "")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	study := newBibleStudy(testBiblePassage(t))
	study.chat = []bibleAnswer{{"Who is speaking?", "Agur."}, {"What did he ask for?", "Neither poverty nor riches."}}
	m.Update(bibleHistoryLoaded{items: []bibleHistoryItem{{ID: study.id, Reference: study.Reference, Translation: study.Translation}}})
	if !strings.Contains(m.View(), "Saved studies") || !strings.Contains(m.View(), study.label()) {
		t.Fatalf("study missing from history: %s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	_, cmd := m.Update(bibleLoaded{study: study, draft: "A saved reflection.", resumed: true})
	if m.dirty() || m.saving || m.editor.Value() != "A saved reflection." || !m.showAnswer || !strings.Contains(m.View(), "Neither poverty nor riches.") {
		t.Fatalf("history failed to reopen the saved state: %s", m.View())
	}
	if cmd == nil || m.study.id != study.id {
		t.Fatal("expected focus on the reopened study")
	}
}
