package main

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// The notes canvas is a live Markdown preview: every line is rendered except
// the one holding the cursor, which shows its raw text so it stays editable.

var (
	mdPlain   = lipgloss.NewStyle()
	mdH1      = accent.Bold(true).Underline(true)
	mdH2      = accent.Bold(true)
	mdH3      = lipgloss.NewStyle().Bold(true)
	mdBold    = lipgloss.NewStyle().Bold(true)
	mdItalic  = lipgloss.NewStyle().Italic(true)
	mdStrike  = lipgloss.NewStyle().Strikethrough(true)
	mdCode    = lipgloss.NewStyle().Foreground(lipgloss.Color("#E5C07B"))
	mdLink    = area.Underline(true)
	mdDone    = muted.Strikethrough(true)
	mdQuote   = muted.Italic(true)
	mdBullets = []string{"•", "◦", "▪"}

	mdHeading = regexp.MustCompile(`^ {0,3}(#{1,6})(?:\s+(.*?))?\s*$`)
	mdRule    = regexp.MustCompile(`^ {0,3}(?:(?:- *){3,}|(?:\* *){3,}|(?:_ *){3,})$`)
	mdListRe  = regexp.MustCompile(`^(\s*)([-*+]|\d{1,9}[.)])(?: +|$)(?:\[([ xX])\](?: +|$))?`)
	mdQuoteRe = regexp.MustCompile(`^\s*>\s?`)
	mdInline  = regexp.MustCompile("`([^`]+)`" +
		`|\*\*([^*]+)\*\*` +
		`|__([^_]+)__` +
		`|~~([^~]+)~~` +
		`|\*([^*\s](?:[^*]*[^*\s])?)\*` +
		`|\[\[([^\]]+)\]\]` +
		`|\[([^\]]+)\]\([^)\s]+\)`)
)

type listItem struct {
	indent, marker, check, text string
	prefix                      int // runes before the item text
}

func parseListItem(line string) (listItem, bool) {
	m := mdListRe.FindStringSubmatchIndex(line)
	if m == nil || mdRule.MatchString(line) {
		return listItem{}, false
	}
	item := listItem{indent: line[m[2]:m[3]], marker: line[m[4]:m[5]], text: line[m[1]:]}
	if m[6] >= 0 {
		item.check = line[m[6]:m[7]]
	}
	item.prefix = len([]rune(line[:m[1]]))
	return item, true
}

func (i listItem) task() bool { return i.check != "" }
func (i listItem) done() bool { return i.check == "x" || i.check == "X" }

// continueList returns the text Enter should insert after a list item, so
// bullets, numbers and checkboxes carry on to the next line.
func continueList(line string, col int) (insert string, ok bool) {
	item, ok := parseListItem(line)
	if !ok || col < item.prefix {
		return "", false
	}
	marker := item.marker
	if n, err := strconv.Atoi(strings.TrimRight(marker, ".)")); err == nil {
		marker = strconv.Itoa(n+1) + marker[len(marker)-1:]
	}
	insert = "\n" + item.indent + marker + " "
	if item.task() {
		insert += "[ ] "
	}
	return insert, true
}

// toggleTask cycles a line through task states: plain text or a bullet becomes
// an open task, and an existing task is checked or unchecked.
func toggleTask(line string) string {
	item, ok := parseListItem(line)
	switch {
	case !ok:
		trimmed := strings.TrimLeft(line, " \t")
		return line[:len(line)-len(trimmed)] + "- [ ] " + trimmed
	case !item.task():
		return item.indent + item.marker + " [ ] " + item.text
	case item.done():
		return item.indent + item.marker + " [ ] " + item.text
	default:
		return item.indent + item.marker + " [x] " + item.text
	}
}

type span struct {
	text  string
	style lipgloss.Style
}

func inlineSpans(s string, base lipgloss.Style) []span {
	var spans []span
	at := 0
	wordAt := func(i int) bool {
		if i < 0 || i >= len(s) {
			return false
		}
		r := rune(s[i])
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	for _, m := range mdInline.FindAllStringSubmatchIndex(s, -1) {
		// Keep intraword asterisks such as 2*3*4 literal.
		if m[10] >= 0 && (wordAt(m[0]-1) || wordAt(m[1])) {
			continue
		}
		if m[0] > at {
			spans = append(spans, span{s[at:m[0]], base})
		}
		for group, style := range []lipgloss.Style{mdCode, mdBold, mdBold, mdStrike, mdItalic, mdLink, mdLink} {
			if start := m[2+group*2]; start >= 0 {
				spans = append(spans, span{s[start:m[3+group*2]], style.Inherit(base)})
				break
			}
		}
		at = m[1]
	}
	if at < len(s) {
		spans = append(spans, span{s[at:], base})
	}
	return spans
}

// renderMarkdownLine renders one source line as one or more styled rows,
// with list and quote text hanging under its marker when it wraps.
func renderMarkdownLine(line string, width int, code bool) []string {
	line = safeText(line)
	var prefix string
	var spans []span
	switch item, isItem := parseListItem(line); {
	case code:
		spans = []span{{line, mdCode}}
	case strings.TrimSpace(line) == "":
		return []string{""}
	case mdRule.MatchString(line):
		return []string{muted.Render(strings.Repeat("─", width))}
	case mdHeading.MatchString(line):
		m := mdHeading.FindStringSubmatch(line)
		style := []lipgloss.Style{mdH1, mdH2, mdH3}[min(len(m[1]), 3)-1]
		spans = inlineSpans(m[2], style)
	case isItem:
		base := mdPlain
		switch {
		case item.done():
			prefix, base = muted.Render("☑")+" ", mdDone
		case item.task():
			prefix = accent.Render("☐") + " "
		case item.marker[0] >= '0' && item.marker[0] <= '9':
			prefix = muted.Render(item.marker) + " "
		default:
			depth := len(strings.ReplaceAll(item.indent, "\t", "  ")) / 2
			prefix = accent.Render(mdBullets[depth%len(mdBullets)]) + " "
		}
		prefix = item.indent + prefix
		spans = inlineSpans(item.text, base)
	case mdQuoteRe.MatchString(line):
		prefix = muted.Render("▌") + " "
		spans = inlineSpans(mdQuoteRe.ReplaceAllString(line, ""), mdQuote)
	default:
		spans = inlineSpans(line, mdPlain)
	}
	hang := lipgloss.Width(prefix)
	if width-hang < 8 {
		hang = 0
	}
	rows := wrapSpans(spans, width-lipgloss.Width(prefix), width-hang)
	out := make([]string, len(rows))
	for i, row := range rows {
		var b strings.Builder
		if i == 0 {
			b.WriteString(prefix)
		} else {
			b.WriteString(strings.Repeat(" ", hang))
		}
		for _, s := range row {
			b.WriteString(s.style.Render(s.text))
		}
		out[i] = b.String()
	}
	return out
}

// wrapSpans word-wraps styled text, keeping each piece's style on every row
// it lands on. The first row may be narrower than the rest.
func wrapSpans(spans []span, first, rest int) [][]span {
	rows, used := [][]span{nil}, 0
	room := func() int {
		if len(rows) == 1 {
			return max(1, first)
		}
		return max(1, rest)
	}
	add := func(text string, style lipgloss.Style) {
		rows[len(rows)-1] = append(rows[len(rows)-1], span{text, style})
		used += ansi.StringWidth(text)
	}
	next := func() { rows, used = append(rows, nil), 0 }
	for _, s := range spans {
		for _, token := range wordTokens(s.text) {
			width := ansi.StringWidth(token)
			if strings.TrimSpace(token) == "" {
				if used+width > room() {
					next()
				} else if used > 0 || len(rows) == 1 {
					add(token, s.style)
				}
				continue
			}
			if used > 0 && used+width > room() {
				next()
			}
			for token != "" {
				if ansi.StringWidth(token) <= room()-used {
					add(token, s.style)
					break
				}
				head, tail := splitAtWidth(token, room()-used)
				if head == "" && used > 0 {
					next()
					continue
				}
				if head == "" {
					r := []rune(token)
					head, tail = string(r[0]), string(r[1:])
				}
				add(head, s.style)
				if token = tail; token != "" {
					next()
				}
			}
		}
	}
	return rows
}

func wordTokens(s string) []string {
	var tokens []string
	start := 0
	for i, r := range s {
		if i > start && (r == ' ') != (s[i-1] == ' ') {
			tokens = append(tokens, s[start:i])
			start = i
		}
	}
	if start < len(s) {
		tokens = append(tokens, s[start:])
	}
	return tokens
}

func splitAtWidth(s string, width int) (string, string) {
	used := 0
	for i, r := range s {
		if used += runewidth.RuneWidth(r); used > width {
			return s[:i], s[i:]
		}
	}
	return s, ""
}

// renderNoteEditor draws the editor buffer as live Markdown, scrolling so the
// cursor stays in view. The cursor line keeps textarea's own wrapping so its
// rows line up with how the textarea moves the cursor.
func renderNoteEditor(editor textarea.Model, width, height int, scroll *int) string {
	lines := strings.Split(editor.Value(), "\n")
	front, _ := splitFrontMatter(editor.Value())
	focused, cursorLine, info := editor.Focused(), editor.Line(), editor.LineInfo()
	var rows []string
	cursorRow, code := -1, false
	for i, line := range lines {
		fence := strings.HasPrefix(strings.TrimSpace(line), "```")
		if focused && i == cursorLine {
			for r, wrapped := range editorWrap([]rune(line), width) {
				text := []rune(safeText(string(wrapped)))
				if r != info.RowOffset {
					rows = append(rows, ansi.Truncate(string(text), width, ""))
					continue
				}
				cursorRow = len(rows)
				cursor := editor.Cursor
				cursor.TextStyle = mdPlain
				col := min(info.ColumnOffset, len(text))
				after := ""
				if col < len(text) {
					cursor.SetChar(string(text[col]))
					after = string(text[col+1:])
				} else {
					cursor.SetChar(" ")
				}
				rows = append(rows, ansi.Truncate(string(text[:col])+cursor.View()+after, width, ""))
			}
		} else if i < front.lines {
			rows = append(rows, ansi.Truncate(renderFrontLine(safeText(line)), width, ""))
			continue
		} else {
			rows = append(rows, renderMarkdownLine(line, width, code || fence)...)
		}
		if fence {
			code = !code
		}
	}
	if cursorRow >= 0 {
		*scroll = min(*scroll, cursorRow)
		*scroll = max(*scroll, cursorRow-height+1)
	}
	*scroll = max(0, min(*scroll, len(rows)-height))
	rows = rows[*scroll:min(len(rows), *scroll+height)]
	for len(rows) < height {
		rows = append(rows, "")
	}
	return strings.Join(rows, "\n")
}

// editorWrap matches the soft wrapping in bubbles' textarea (v0.21).
func editorWrap(runes []rune, width int) [][]rune {
	var (
		lines  = [][]rune{{}}
		word   = []rune{}
		row    int
		spaces int
	)
	for _, r := range runes {
		if unicode.IsSpace(r) {
			spaces++
		} else {
			word = append(word, r)
		}
		if spaces > 0 {
			if uniseg.StringWidth(string(lines[row]))+uniseg.StringWidth(string(word))+spaces > width {
				row++
				lines = append(lines, []rune{})
			}
			lines[row] = append(lines[row], word...)
			lines[row] = append(lines[row], []rune(strings.Repeat(" ", spaces))...)
			spaces, word = 0, nil
		} else if uniseg.StringWidth(string(word))+runewidth.RuneWidth(word[len(word)-1]) > width {
			if len(lines[row]) > 0 {
				row++
				lines = append(lines, []rune{})
			}
			lines[row] = append(lines[row], word...)
			word = nil
		}
	}
	if uniseg.StringWidth(string(lines[row]))+uniseg.StringWidth(string(word))+spaces >= width {
		lines = append(lines, append(word, []rune(strings.Repeat(" ", spaces+1))...))
	} else {
		lines[row] = append(lines[row], word...)
		lines[row] = append(lines[row], []rune(strings.Repeat(" ", spaces+1))...)
	}
	return lines
}

// renderFrontLine dims front matter so it reads as fields, not note text.
func renderFrontLine(line string) string {
	key, value, ok := strings.Cut(line, ":")
	if !ok {
		return muted.Render(line)
	}
	return area.Render(key+":") + mdPlain.Render(value)
}
