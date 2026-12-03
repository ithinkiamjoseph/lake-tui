package main

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	accent        = lipgloss.NewStyle().Foreground(lipgloss.Color("#FE5000"))
	muted         = lipgloss.NewStyle().Foreground(lipgloss.Color("#929292"))
	area          = lipgloss.NewStyle().Foreground(lipgloss.Color("#6FA8DC"))
	areaHeader    = area.Bold(true)
	projectHeader = accent.Bold(true)
)

type frame struct {
	width, height int
	right, busy   bool
	// borderless draws the panes without a border, keeping the same footprint.
	borderless bool
	status     string
}

func (f frame) sizes() (left, right, rows int) {
	left = min(36, max(12, f.width/3))
	return left, max(12, f.width-left-8), max(1, f.height-6)
}

func (f frame) draw(left, right, footer string) string {
	if f.width < 36 || f.height < 11 {
		return "Lake · enlarge terminal"
	}
	lw, rw, rows := f.sizes()
	pane := func(content string, width int, active bool) string {
		if f.borderless {
			return borderlessPane(content, width, rows, active)
		}
		border := lipgloss.Color("#525252")
		if active {
			border = lipgloss.Color("#FE5000")
		}
		return lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(border).
			Padding(0, 1).Width(width).Height(rows + 1).Render(content)
	}
	status := muted.Render(safeText(f.status))
	return lipgloss.JoinHorizontal(lipgloss.Top, pane(left, lw, !f.right), pane(right, rw, f.right)) +
		"\n" + clip(status, f.width) + "\n" + muted.Render(clip(footer, f.width))
}

// borderlessPane pads content to the same outer size a bordered pane would take.
// An inactive pane is drawn in one dim grey so the active side stands out.
func borderlessPane(content string, width, rows int, active bool) string {
	style := lipgloss.NewStyle().Padding(1, 2).Width(width + 2).Height(rows + 3)
	if !active {
		content = ansi.Strip(content)
		style = style.Foreground(lipgloss.Color("#5A5A5A"))
	}
	return style.Render(content)
}

func clip(s string, width int) string {
	return lipgloss.NewStyle().MaxWidth(max(1, width)).Render(s)
}

func safeText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func row(s string, index, selected, width int) string {
	prefix := "  "
	if selected == index {
		prefix = accent.Render("› ")
	}
	return prefix + clip(s, width-2)
}

func startRow(selected, rows int) int { return max(0, selected-rows+1) }

func moveCursor(current, delta, count int) int {
	return min(max(0, count-1), max(0, current+delta))
}

func direction(key string) int {
	switch key {
	case "up", "k":
		return -1
	case "down", "j":
		return 1
	}
	return 0
}

type form struct {
	kind, title   string
	fields        []textinput.Model
	choices       []string
	focus, choice int
	message, hint string
	choiceLabel   string // shown before the choice, such as "Role"
}

func newForm(kind, title string, choices []string, labels ...string) *form {
	f := &form{kind: kind, title: title, choices: choices}
	for _, label := range labels {
		input := textinput.New()
		input.Prompt = label + ": "
		input.Width = 30
		f.fields = append(f.fields, input)
	}
	if len(f.fields) > 0 {
		f.fields[0].Focus()
	}
	return f
}

func (f *form) update(msg tea.Msg) tea.Cmd {
	if key, ok := msg.(tea.KeyMsg); ok {
		switch key.String() {
		case "tab", "shift+tab":
			count := len(f.fields)
			if len(f.choices) > 0 {
				count++
			}
			if count == 0 {
				return nil
			}
			step := 1
			if key.String() == "shift+tab" {
				step = -1
			}
			if f.focus < len(f.fields) {
				f.fields[f.focus].Blur()
			}
			f.focus = (f.focus + step + count) % count
			if f.focus < len(f.fields) {
				return f.fields[f.focus].Focus()
			}
			return nil
		}
		if f.focus == len(f.fields) && len(f.choices) > 0 {
			step := direction(key.String())
			switch key.String() {
			case "left":
				step = -1
			case "right":
				step = 1
			}
			f.choice = moveCursor(f.choice, step, len(f.choices))
			return nil
		}
	}
	if f.focus < len(f.fields) {
		var cmd tea.Cmd
		f.fields[f.focus], cmd = f.fields[f.focus].Update(msg)
		return cmd
	}
	return nil
}

func (f *form) view(width int) string {
	lines := []string{accent.Render(f.title)}
	for _, input := range f.fields {
		lines = append(lines, clip(input.View(), width))
	}
	if len(f.choices) > 0 {
		label := ""
		if f.choiceLabel != "" {
			label = f.choiceLabel + ": "
		}
		if f.focus == len(f.fields) {
			lines = append(lines, clip(label+accent.Render("‹ "+safeText(f.choices[f.choice])+" ›"), width))
		} else {
			lines = append(lines, clip(label+safeText(f.choices[f.choice]), width))
		}
	}
	if f.message != "" {
		lines = append(lines, clip(safeText(f.message), width))
	}
	if f.kind != "delete" {
		hint := "Tab field · Enter save · Esc cancel"
		if len(f.fields) == 0 {
			hint = "←/→ choose · Enter move · Esc cancel"
		} else if len(f.choices) > 0 {
			hint = "Tab field · ←/→ type · Enter edit"
		} else if len(f.fields) == 1 {
			hint = "Enter save · Esc cancel"
		}
		if f.hint != "" {
			hint = f.hint
		}
		lines = append(lines, muted.Render(clip(hint, width)))
	}
	return strings.Join(lines, "\n")
}

func resultStatus(err error, success string) string {
	if err != nil {
		return fmt.Sprintf("Error · %v", err)
	}
	return success
}

func lipWidth(s string) int { return lipgloss.Width(s) }
func textBlink() tea.Cmd    { return textinput.Blink }
