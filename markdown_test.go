package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestContinueList(t *testing.T) {
	for _, tc := range []struct {
		line, insert string
		ok           bool
	}{
		{"- milk", "\n- ", true},
		{"  * eggs", "\n  * ", true},
		{"- [x] done", "\n- [ ] ", true},
		{"9. nine", "\n10. ", true},
		{"3) three", "\n4) ", true},
		{"plain text", "", false},
		{"---", "", false},
		{"-dash", "", false},
	} {
		insert, ok := continueList(tc.line, len(tc.line))
		if insert != tc.insert || ok != tc.ok {
			t.Errorf("continueList(%q) = %q, %v; want %q, %v", tc.line, insert, ok, tc.insert, tc.ok)
		}
	}
	if _, ok := continueList("- [ ] task", 1); ok {
		t.Error("Enter inside the marker continued the list")
	}
}

func TestToggleTask(t *testing.T) {
	for _, tc := range []struct{ in, out string }{
		{"buy milk", "- [ ] buy milk"},
		{"  - buy milk", "  - [ ] buy milk"},
		{"- [ ] buy milk", "- [x] buy milk"},
		{"1. [X] buy milk", "1. [ ] buy milk"},
		{"", "- [ ] "},
	} {
		if got := toggleTask(tc.in); got != tc.out {
			t.Errorf("toggleTask(%q) = %q, want %q", tc.in, got, tc.out)
		}
	}
}

func TestRenderMarkdownLine(t *testing.T) {
	for _, tc := range []struct{ in, out string }{
		{"# Today", "Today"},
		{"- [ ] call **mom**", "☐ call mom"},
		{"- [x] laundry", "☑ laundry"},
		{"- item", "• item"},
		{"  - nested", "  ◦ nested"},
		{"1. first", "1. first"},
		{"> quoted `code`", "▌ quoted code"},
		{"see [docs](https://x.y) and [[Inbox]]", "see docs and Inbox"},
		{"snake_case and 2*3*4", "snake_case and 2*3*4"},
	} {
		rows := renderMarkdownLine(tc.in, 40, false)
		if got := ansi.Strip(strings.Join(rows, "\n")); got != tc.out {
			t.Errorf("renderMarkdownLine(%q) = %q, want %q", tc.in, got, tc.out)
		}
	}
	rows := renderMarkdownLine("- [ ] "+strings.Repeat("word ", 10), 20, false)
	for i, row := range rows {
		if w := ansi.StringWidth(row); w > 20 {
			t.Errorf("row %d is %d wide", i, w)
		}
		if i > 0 && !strings.HasPrefix(row, "  ") {
			t.Errorf("continuation row %q does not hang under the checkbox", row)
		}
	}
	if got := renderMarkdownLine(strings.Repeat("x", 25), 10, false); len(got) != 3 {
		t.Errorf("long word split into %d rows, want 3", len(got))
	}
}

func TestNoteEditorMarkdownKeys(t *testing.T) {
	m := newNotes(testClient(nil))
	m.today = "2026-12-01"
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	m.Update(notesLoaded{dailyID: "today", notes: []note{{ID: "today", Metadata: metadataWith(nil, "daily_date", m.today)}}})
	if !m.editor.Focused() {
		t.Fatal("daily note did not open in the editor")
	}
	type step struct {
		key  tea.KeyMsg
		text string
	}
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	for _, s := range []step{
		{runes("- [ ] milk"), "- [ ] milk"},
		{tea.KeyMsg{Type: tea.KeyEnter}, "- [ ] milk\n- [ ] "},
		{runes("eggs"), "- [ ] milk\n- [ ] eggs"},
		{tea.KeyMsg{Type: tea.KeyTab}, "- [ ] milk\n  - [ ] eggs"},
		{tea.KeyMsg{Type: tea.KeyCtrlX}, "- [ ] milk\n  - [x] eggs"},
		{tea.KeyMsg{Type: tea.KeyShiftTab}, "- [ ] milk\n- [x] eggs"},
		{tea.KeyMsg{Type: tea.KeyEnter}, "- [ ] milk\n- [x] eggs\n- [ ] "},
		{tea.KeyMsg{Type: tea.KeyEnter}, "- [ ] milk\n- [x] eggs\n"},
		{runes("done"), "- [ ] milk\n- [x] eggs\ndone"},
	} {
		m.Update(s.key)
		if got := m.editor.Value(); got != s.text {
			t.Fatalf("after %v: %q, want %q", s.key, got, s.text)
		}
	}
	if m.active.Content != m.editor.Value() || !m.active.dirty() {
		t.Fatal("list edits were not recorded on the draft")
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"☐ milk", "☑ eggs", "done"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view is missing %q:\n%s", want, view)
		}
	}
	lines := strings.Split(m.View(), "\n")
	if len(lines) != 24 || ansi.StringWidth(lines[0]) != 90 {
		t.Fatalf("unexpected canvas dimensions: %d x %d", ansi.StringWidth(lines[0]), len(lines))
	}
}
