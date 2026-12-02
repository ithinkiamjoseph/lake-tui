package main

import (
	"cmp"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type bibleLoaded struct {
	study   bibleStudy
	draft   string
	resumed bool
	err     error
}

type bibleHistoryLoaded struct {
	items []bibleHistoryItem
	err   error
}

type bibleSaved struct {
	draft     string
	chatCount int
	row       note
	err       error
}

type bibleAnswered struct {
	studyID string
	answer  bibleAnswer
	err     error
}

type bibleESVLoaded struct {
	generation uint64
	reading    esvReading
	err        error
}

type bibleFocus int

const (
	bibleReferenceInput bibleFocus = iota
	bibleEditor
	bibleReader
	bibleQuestionInput
	bibleHistoryView
)

type bibleAction int

const (
	bibleStay bibleAction = iota
	bibleNewPassage
	bibleBrowseHistory
	bibleQuit
)

type bibleModel struct {
	api                     *client
	aiHTTP                  *http.Client
	aiKey, aiModel          string
	esvKey                  string
	esv                     esvReading
	esvGeneration           uint64
	readingESV, esvLoading  bool
	study                   bibleStudy
	history                 []bibleHistoryItem
	historyIndex            int
	editor                  textarea.Model
	input                   textinput.Model
	verses, answers         viewport.Model
	width, height           int
	focus                   bibleFocus
	afterSave               bibleAction
	loaded, created         bool
	loading, saving, asking bool
	showAnswer, saveAgain   bool
	savedDraft, status      string
	savedChatCount          int
}

func newBible(c *client, ref string) *bibleModel {
	input := textinput.New()
	input.CharLimit = 200
	input.SetValue(ref)
	input.Prompt = "Passage  "
	input.Placeholder = "proverbs30 or prov30:1-15"
	input.Focus()
	editor := textarea.New()
	editor.Prompt = ""
	editor.Placeholder = "Write your study notes…"
	editor.ShowLineNumbers = false
	editor.CharLimit, editor.MaxWidth, editor.MaxHeight = 0, 0, 0
	editor.Cursor.Style = accent
	return &bibleModel{
		api: c, editor: editor, input: input,
		aiHTTP:     &http.Client{Timeout: 60 * time.Second, CheckRedirect: c.http.CheckRedirect},
		aiKey:      strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		aiModel:    cmp.Or(strings.TrimSpace(os.Getenv("LAKE_OPENAI_MODEL")), defaultBibleModel),
		esvKey:     strings.TrimSpace(os.Getenv("LAKE_ESV_API_KEY")),
		readingESV: strings.EqualFold(strings.TrimSpace(os.Getenv("LAKE_BIBLE_READING")), "esv"),
		verses:     viewport.New(0, 0), answers: viewport.New(0, 0),
	}
}

func (m *bibleModel) Init() tea.Cmd {
	if strings.TrimSpace(m.input.Value()) != "" {
		return m.lookup()
	}
	return textinput.Blink
}

func (m *bibleModel) lookup() tea.Cmd {
	ref, err := bibleReference(m.input.Value())
	if err != nil {
		m.status = err.Error()
		return textinput.Blink
	}
	m.loading = true
	m.status = "Looking up " + ref + "…"
	httpClient := m.api.http
	return func() tea.Msg {
		passage, err := fetchBiblePassage(httpClient, bibleAPI, ref)
		if err != nil {
			return bibleLoaded{err: err}
		}
		return bibleLoaded{study: newBibleStudy(passage)}
	}
}

func (m *bibleModel) setFocus(focus bibleFocus) tea.Cmd {
	m.focus = focus
	m.input.Blur()
	m.editor.Blur()
	switch focus {
	case bibleReferenceInput:
		m.input.Prompt, m.input.Placeholder, m.input.CharLimit = "Passage  ", "proverbs30 or prov30:1-15", 200
		m.input.Reset()
		return m.input.Focus()
	case bibleQuestionInput:
		m.input.Prompt, m.input.Placeholder, m.input.CharLimit = "Ask  ", "Question about this passage", 1500
		m.input.Reset()
		return m.input.Focus()
	case bibleEditor:
		return m.editor.Focus()
	}
	return nil
}

func (m *bibleModel) ask() tea.Cmd {
	question := strings.TrimSpace(m.input.Value())
	if question == "" {
		return nil
	}
	m.asking = true
	m.status = "Asking OpenAI… You can keep writing."
	study, key, model, httpClient := m.study, m.aiKey, m.aiModel, m.aiHTTP
	return tea.Batch(m.setFocus(bibleEditor), func() tea.Msg {
		answer, err := askBibleQuestion(httpClient, openAIResponses, key, model, study.biblePassage, study.chat, question)
		return bibleAnswered{study.id, bibleAnswer{question, answer}, err}
	})
}

func (m *bibleModel) loadESV() tea.Cmd {
	if m.esvKey == "" {
		m.readingESV = false
		m.status = "Set LAKE_ESV_API_KEY to enable ESV reading."
		return nil
	}
	if m.esvLoading || m.esv.text != "" {
		return nil
	}
	m.esvLoading = true
	httpClient, key, reference, generation := m.api.http, m.esvKey, m.study.Reference, m.esvGeneration
	return func() tea.Msg {
		reading, err := fetchESVReading(httpClient, esvAPI, key, reference)
		return bibleESVLoaded{generation, reading, err}
	}
}

func (m *bibleModel) save() tea.Cmd {
	if !m.loaded {
		return nil
	}
	if m.saving {
		m.saveAgain = true
		return nil
	}
	draft := m.editor.Value()
	if !m.dirty() {
		return m.finishAction()
	}
	m.saving = true
	api, study, created := m.api, m.study, m.created
	return func() tea.Msg {
		row, err := api.saveBibleStudy(study, draft, created)
		return bibleSaved{draft, len(study.chat), row, err}
	}
}

func (m *bibleModel) dirty() bool {
	return !m.created || m.savedDraft != m.editor.Value() || m.savedChatCount != len(m.study.chat)
}

func (m *bibleModel) browseHistory() tea.Cmd {
	m.setFocus(bibleHistoryView)
	m.history, m.historyIndex = nil, 0
	m.loading, m.status = true, "Loading saved studies…"
	api := m.api
	return func() tea.Msg {
		items, err := api.bibleHistory()
		return bibleHistoryLoaded{items, err}
	}
}

func (m *bibleModel) openHistoryItem() tea.Cmd {
	if len(m.history) == 0 {
		return nil
	}
	m.loading, m.status = true, "Opening study…"
	api, id := m.api, m.history[m.historyIndex].ID
	return func() tea.Msg {
		row, err := api.bibleNote(id)
		if err != nil {
			return bibleLoaded{err: err}
		}
		study, draft, err := restoreBibleStudy(row)
		return bibleLoaded{study, draft, true, err}
	}
}

func (m *bibleModel) finishAction() tea.Cmd {
	if m.afterSave != bibleStay && m.asking {
		m.status = "Waiting for the answer so the chat can be saved…"
		return nil
	}
	action := m.afterSave
	m.afterSave = bibleStay
	switch action {
	case bibleQuit:
		return tea.Quit
	case bibleBrowseHistory:
		return m.browseHistory()
	case bibleNewPassage:
		m.status = ""
		return m.setFocus(bibleReferenceInput)
	}
	return nil
}

func (m *bibleModel) key(key tea.KeyMsg) (bool, tea.Cmd) {
	name := key.String()
	if name == "ctrl+q" || name == "ctrl+c" {
		if !m.loaded {
			return true, tea.Quit
		}
		m.afterSave = bibleQuit
		return true, m.save()
	}
	if m.loading || m.afterSave != bibleStay {
		return true, nil
	}
	if m.focus == bibleHistoryView {
		switch name {
		case "esc":
			m.status = ""
			if m.loaded {
				return true, m.setFocus(bibleEditor)
			}
			return true, m.setFocus(bibleReferenceInput)
		case "enter":
			return true, m.openHistoryItem()
		case "ctrl+o":
			return true, m.browseHistory()
		}
		m.historyIndex = moveCursor(m.historyIndex, direction(name), len(m.history))
		return true, nil
	}
	if name == "ctrl+o" && m.focus != bibleQuestionInput {
		if !m.loaded {
			return true, m.browseHistory()
		}
		m.afterSave = bibleBrowseHistory
		return true, m.save()
	}
	switch m.focus {
	case bibleReferenceInput, bibleQuestionInput:
		switch name {
		case "esc":
			if m.loaded {
				m.status = ""
				return true, m.setFocus(bibleEditor)
			}
		case "enter":
			if m.focus == bibleReferenceInput {
				return true, m.lookup()
			}
			return true, m.ask()
		}
		return false, nil
	}
	switch name {
	case "e":
		if m.focus == bibleReader {
			m.status = ""
			m.readingESV, m.showAnswer = !m.readingESV, false
			var cmd tea.Cmd
			if m.readingESV {
				cmd = m.loadESV()
			}
			m.refreshVerses()
			m.verses.GotoTop()
			return true, cmd
		}
	case "ctrl+n":
		m.afterSave = bibleNewPassage
		return true, m.save()
	case "ctrl+s":
		m.status = ""
		return true, m.save()
	case "ctrl+x":
		if m.asking {
			m.status = "Waiting for OpenAI…"
		} else if m.aiKey == "" {
			m.status = "Set OPENAI_API_KEY before launching Lake to ask a question."
		} else {
			m.status = "Enter sends your question and the WEB passage to OpenAI."
			return true, m.setFocus(bibleQuestionInput)
		}
		return true, nil
	case "ctrl+t":
		if len(m.study.chat) > 0 {
			m.showAnswer = !m.showAnswer
		}
		return true, nil
	case "ctrl+y":
		if m.showAnswer {
			m.editor.InsertString(m.study.chat[len(m.study.chat)-1].callout())
			m.status = "Inserted answer at the note cursor."
			return true, m.setFocus(bibleEditor)
		}
	case "tab", "shift+tab":
		if m.focus == bibleEditor {
			return true, m.setFocus(bibleReader)
		}
		return true, m.setFocus(bibleEditor)
	}
	return false, nil
}

func (m *bibleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resize()
		return m, nil
	case bibleHistoryLoaded:
		m.loading = false
		m.status = resultStatus(msg.err, "")
		m.history = msg.items
		return m, nil
	case bibleLoaded:
		m.loading = false
		m.status = resultStatus(msg.err, "")
		if msg.err != nil {
			if m.focus == bibleReferenceInput {
				return m, textinput.Blink
			}
			return m, nil
		}
		m.study = msg.study
		m.esvGeneration++
		m.esv, m.esvLoading = esvReading{}, false
		m.loaded, m.created = true, msg.resumed
		m.asking = false
		m.showAnswer = len(msg.study.chat) > 0
		m.editor.Reset()
		m.editor.SetValue(msg.draft)
		m.savedDraft, m.savedChatCount = m.editor.Value(), len(msg.study.chat)
		var esvCmd tea.Cmd
		if m.readingESV {
			esvCmd = m.loadESV()
		}
		m.resize()
		m.verses.GotoTop()
		m.answers.GotoTop()
		return m, tea.Batch(m.setFocus(bibleEditor), m.save(), esvCmd)
	case bibleESVLoaded:
		if msg.generation != m.esvGeneration {
			return m, nil
		}
		m.esvLoading = false
		m.esv = msg.reading
		if m.readingESV {
			if msg.err != nil {
				m.readingESV = false
				m.status = "Showing WEB · " + msg.err.Error()
			}
			m.refreshVerses()
			m.verses.GotoTop()
		}
		return m, nil
	case bibleSaved:
		m.saving = false
		saveAgain := m.saveAgain
		m.saveAgain = false
		if msg.err != nil {
			m.afterSave = bibleStay
			m.status = resultStatus(msg.err, "")
			return m, nil
		}
		m.created, m.savedDraft, m.savedChatCount = true, msg.draft, msg.chatCount
		m.study.updatedAt, m.study.meta = msg.row.UpdatedAt, msg.row.Metadata
		if (saveAgain || m.afterSave != bibleStay) && m.dirty() {
			return m, m.save()
		}
		return m, m.finishAction()
	case bibleAnswered:
		if msg.studyID != m.study.id {
			return m, nil
		}
		m.asking = false
		m.status = resultStatus(msg.err, "Answer ready.")
		if msg.err != nil {
			return m, m.finishAction()
		}
		m.study.chat = append(m.study.chat, msg.answer)
		m.showAnswer = true
		m.resize()
		m.answers.GotoTop()
		return m, m.save()
	case tea.KeyMsg:
		if handled, cmd := m.key(msg); handled {
			return m, cmd
		}
	}
	var cmd tea.Cmd
	switch m.focus {
	case bibleReferenceInput, bibleQuestionInput:
		m.input, cmd = m.input.Update(msg)
	case bibleEditor:
		m.editor, cmd = m.editor.Update(msg)
	case bibleReader:
		if m.showAnswer {
			m.answers, cmd = m.answers.Update(msg)
		} else {
			m.verses, cmd = m.verses.Update(msg)
		}
	}
	return m, cmd
}

func (m *bibleModel) sizes() (readWidth, writeWidth, readRows, writeRows int) {
	if m.width < 78 {
		rows := max(2, m.height-9-len(m.studyHints()))
		return max(1, m.width-4), max(1, m.width-4), rows / 2, rows - rows/2
	}
	readWidth = (m.width - 8) / 2
	rows := max(1, m.height-6-len(m.studyHints()))
	return readWidth, m.width - 8 - readWidth, rows, rows
}

func wrapBibleText(value string, width int) string {
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		lines[i] = ansi.Wrap(safeText(line), max(1, width), "")
	}
	return strings.Join(lines, "\n")
}

func (m *bibleModel) refreshVerses() {
	text := "Loading ESV…"
	switch {
	case !m.readingESV:
		text = strings.Join(m.study.lines(), "\n\n")
	case m.esv.text != "":
		text = esvSource + "\n\n" + m.esv.text
	}
	m.verses.SetContent(wrapBibleText(text, m.verses.Width))
}

func (m *bibleModel) refreshReaders() {
	m.refreshVerses()
	var turns []string
	for i, turn := range slices.All(m.study.chat) {
		turns = append(turns, fmt.Sprintf("Question %d · %s\n\n%s", i+1, turn.Question, turn.Text))
	}
	slices.Reverse(turns)
	m.answers.SetContent(wrapBibleText(strings.Join(turns, "\n\n────────────────\n\n"), m.answers.Width))
}

func (m *bibleModel) resize() {
	rw, ww, rr, wr := m.sizes()
	m.input.Width = max(1, m.width-12)
	m.verses.Width, m.verses.Height = rw, rr
	m.answers.Width, m.answers.Height = rw, rr
	m.editor.SetWidth(ww)
	m.editor.SetHeight(wr)
	m.refreshReaders()
}

func (m *bibleModel) View() string {
	if m.width < 36 || m.height < 15 || (m.loaded && m.width < 78 && m.height < 11+len(m.studyHints())) {
		return "Lake Bible Study · enlarge terminal"
	}
	line := func(s string) string { return ansi.Truncate(s, m.width, "…") }
	heading := accent.Render("Lake Bible Study")
	if m.focus == bibleHistoryView {
		return m.historyView(heading)
	}
	prompt := ""
	if m.focus == bibleReferenceInput || m.focus == bibleQuestionInput {
		prompt = line(m.input.View())
	}
	if !m.loaded {
		hints := ansi.Wrap("Enter opens passage  Ctrl+O history  Ctrl+Q quits", m.width, "")
		return heading + "\n\n" + prompt + "\n\n" + line(safeText(m.status)) + "\n" + muted.Render(hints)
	}
	rw, ww, _, _ := m.sizes()
	readTitle, reader := m.study.label(), m.verses.View()
	switch {
	case m.showAnswer:
		readTitle, reader = "Study chat · "+m.study.label(), m.answers.View()
	case m.readingESV:
		readTitle = cmp.Or(m.esv.reference, m.study.Reference) + " (ESV)"
	}
	state := "Saved"
	switch {
	case m.saving:
		state = "Saving…"
	case m.dirty():
		state = "Unsaved"
	}
	pane := func(title, content string, width int, active bool) string {
		border := lipgloss.Color("#525252")
		if active {
			border = lipgloss.Color("#FE5000")
		}
		return lipgloss.NewStyle().Width(width+2).Padding(0, 1).Border(lipgloss.NormalBorder()).BorderForeground(border).
			Render(accent.Render(ansi.Truncate(safeText(title), width, "…")) + "\n" + content)
	}
	readPane := pane(readTitle, reader, rw, m.focus == bibleReader)
	writePane := pane("Study notes · "+state, m.editor.View(), ww, m.focus == bibleEditor)
	body := readPane + "\n" + writePane
	if m.width >= 78 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, readPane, writePane)
	}
	lines := []string{heading, prompt, body, line(safeText(m.status))}
	for _, hint := range m.hints() {
		lines = append(lines, muted.Render(hint))
	}
	return strings.Join(lines, "\n")
}

func (m *bibleModel) studyHints() []string {
	hints := "Ctrl+N passage  Ctrl+O history  Ctrl+S save  Ctrl+X ask  Ctrl+Q quit\nTab switches panes  ↑/↓ scroll  e switches WEB/ESV in reader"
	if len(m.study.chat) > 0 {
		hints += "  Ctrl+T verses/chat  Ctrl+Y insert latest"
	}
	return strings.Split(ansi.Wrap(hints, max(36, m.width), ""), "\n")
}

func (m *bibleModel) hints() []string {
	if m.focus == bibleReferenceInput || m.focus == bibleQuestionInput {
		return strings.Split(ansi.Wrap("Enter submit  Esc return to notes  "+exitHint("Ctrl+Q"), max(36, m.width), ""), "\n")
	}
	return m.studyHints()
}

func (m *bibleModel) historyView(heading string) string {
	heading += muted.Render(" · Saved studies")
	hints := ansi.Wrap("↑/↓ select  Enter reopen  Esc back  "+exitHint("Ctrl+Q"), m.width, "")
	capacity := max(1, m.height-5-lipgloss.Height(hints))
	start := startRow(m.historyIndex, capacity)
	lines := []string{heading, ""}
	for i := start; i < len(m.history) && i < start+capacity; i++ {
		item := m.history[i]
		label := item.Reference + " (" + strings.ToUpper(item.Translation) + ")"
		if !item.UpdatedAt.IsZero() {
			label += " · " + item.UpdatedAt.Local().Format("Jan 2, 2006")
		}
		lines = append(lines, row(safeText(label), i, m.historyIndex, m.width))
	}
	if len(m.history) == 0 && m.status == "" {
		lines = append(lines, "No saved Bible studies yet.")
	}
	return strings.Join(append(lines, "", ansi.Truncate(safeText(m.status), m.width, "…"), muted.Render(hints)), "\n")
}
