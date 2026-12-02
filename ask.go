package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Ask sends questions to the ask-lake edge function, the same one behind Ask on
// the Lake page and the lake-ask script. Fast mode streams the answer as
// server-sent events; careful mode plans first and replies once.

const askPath = "/functions/v1/ask-lake"

type askSource struct {
	Table string `json:"table"`
	Title string `json:"title"`
}

type askResult struct {
	Status        string      `json:"status"`
	Answer        string      `json:"answer"`
	Sources       []askSource `json:"sources"`
	AddSuggestion string      `json:"add_suggestion"`
	Error         string      `json:"error"`
	Timing        struct {
		Planner any `json:"planner"`
	} `json:"timing"`
}

// askTurn is one question and its answer, which fills in while streaming.
type askTurn struct {
	question       string
	fast           bool
	answer         string
	result         *askResult
	err            string
	started        time.Time
	firstWords     time.Duration
	took           time.Duration
	restarted, end bool
}

// askEvent carries one step of an answer back to the UI.
type askEvent struct {
	turn   int
	kind   string // delta, reset, done, error
	text   string
	result *askResult
	err    error
	events <-chan askEvent
}

type askModel struct {
	frame
	api      *client
	turns    []*askTurn
	selected int
	input    textinput.Model
	fast     bool
	asking   bool
	scroll   int
}

func newAsk(c *client) *askModel {
	input := textinput.New()
	input.Prompt = "› "
	input.Placeholder = "Ask your lake…"
	input.Focus()
	return &askModel{frame: frame{right: true}, api: c, input: input, fast: true}
}

func (m *askModel) Init() tea.Cmd { return textinput.Blink }

func askURL(c *client) string {
	if u := strings.TrimSpace(os.Getenv("LAKE_ASK_URL")); u != "" {
		return u
	}
	return c.URL + askPath
}

// askRequest builds the POST. Ask runs in the database's region unless
// LAKE_ASK_REGION says otherwise; set it empty to let Supabase choose.
func askRequest(c *client, question string, fast bool) (*http.Request, error) {
	if c.CaptureSecret == "" {
		return nil, errors.New("set CAPTURE_SECRET in config.json or LAKE_CAPTURE_SECRET")
	}
	body := map[string]any{"question": question}
	if fast {
		body["fast"], body["effort"] = true, "medium"
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, askURL(c), bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-capture-secret", c.CaptureSecret)
	if fast {
		req.Header.Set("Accept", "text/event-stream")
	}
	region, set := os.LookupEnv("LAKE_ASK_REGION")
	if !set {
		region = "us-west-2"
	}
	if region != "" {
		req.Header.Set("x-region", region)
	}
	return req, nil
}

// askStream runs one question and reports its progress on the returned channel.
func askStream(c *client, turn int, question string, fast bool) <-chan askEvent {
	events := make(chan askEvent, 64)
	go func() {
		defer close(events)
		fail := func(err error) { events <- askEvent{turn: turn, kind: "error", err: err} }
		req, err := askRequest(c, question, fast)
		if err != nil {
			fail(err)
			return
		}
		httpClient := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if c.http != nil {
			httpClient.Transport = c.http.Transport
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			fail(fmt.Errorf("couldn't reach Ask: %w", err))
			return
		}
		defer resp.Body.Close()
		if !fast || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			var result askResult
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			if err := json.Unmarshal(data, &result); err != nil {
				fail(fmt.Errorf("couldn't reach Ask (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(data[:min(len(data), 200)]))))
				return
			}
			if result.Error != "" || resp.StatusCode/100 != 2 {
				if result.Error == "" {
					result.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
				}
				fail(errors.New(result.Error))
				return
			}
			events <- askEvent{turn: turn, kind: "done", result: &result}
			return
		}
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 4<<20)
		var event, data string
		for scanner.Scan() {
			line := strings.TrimSuffix(scanner.Text(), "\r")
			switch {
			case strings.HasPrefix(line, "event:"):
				event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				data = strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			case line == "":
				switch event {
				case "delta":
					var chunk struct{ Text string }
					if json.Unmarshal([]byte(data), &chunk) == nil {
						events <- askEvent{turn: turn, kind: "delta", text: chunk.Text}
					}
				case "reset":
					events <- askEvent{turn: turn, kind: "reset"}
				case "done":
					var result askResult
					if err := json.Unmarshal([]byte(data), &result); err != nil {
						fail(fmt.Errorf("unreadable answer: %w", err))
					} else {
						events <- askEvent{turn: turn, kind: "done", result: &result}
					}
					return
				case "error":
					var problem struct{ Error string }
					_ = json.Unmarshal([]byte(data), &problem)
					if problem.Error == "" {
						problem.Error = data
					}
					fail(errors.New(problem.Error))
					return
				}
				event, data = "", ""
			}
		}
		if err := scanner.Err(); err != nil {
			fail(fmt.Errorf("answer cut off: %w", err))
			return
		}
		fail(errors.New("Ask closed the connection before answering"))
	}()
	return events
}

func nextAskEvent(events <-chan askEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-events
		if !ok {
			return nil
		}
		ev.events = events
		return ev
	}
}

func (m *askModel) ask() tea.Cmd {
	question := strings.TrimSpace(m.input.Value())
	if question == "" {
		return nil
	}
	if m.asking {
		m.status = "Still answering the last question…"
		return nil
	}
	m.input.Reset()
	m.turns = append(m.turns, &askTurn{question: question, fast: m.fast, started: time.Now()})
	m.selected, m.scroll, m.asking, m.status = len(m.turns)-1, 0, true, ""
	return nextAskEvent(askStream(m.api, len(m.turns)-1, question, m.fast))
}

func (m *askModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.Width = max(10, m.width-m.leftWidth()-12)
		return m, nil
	case askEvent:
		if msg.turn >= len(m.turns) {
			return m, nil
		}
		t := m.turns[msg.turn]
		switch msg.kind {
		case "delta":
			if t.answer == "" {
				t.firstWords = time.Since(t.started)
			}
			t.answer += msg.text
		case "reset":
			t.answer, t.restarted = "", true
		case "done":
			t.result, t.end, t.took = msg.result, true, time.Since(t.started)
			if strings.TrimSpace(t.answer) == "" || !t.fast {
				t.answer = msg.result.Answer
			}
		case "error":
			t.err, t.end, t.took = msg.err.Error(), true, time.Since(t.started)
		}
		if t.end {
			m.asking = false
			return m, nil
		}
		return m, nextAskEvent(msg.events)
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "ctrl+q", "esc":
			return m, tea.Quit
		case "enter":
			return m, m.ask()
		case "ctrl+t":
			m.fast = !m.fast
			m.status = "Careful mode: plans first, then answers"
			if m.fast {
				m.status = "Fast mode: streams the answer as it's written"
			}
			return m, nil
		case "up", "down":
			if len(m.turns) > 0 {
				// The list shows newest first, so up moves to a newer question.
				m.selected = min(len(m.turns)-1, max(0, m.selected-direction(msg.String())))
				m.scroll = 0
			}
			return m, nil
		case "pgdown", "ctrl+d":
			m.scroll += max(1, m.height/2)
			return m, nil
		case "pgup", "ctrl+u":
			m.scroll = max(0, m.scroll-max(1, m.height/2))
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *askModel) leftWidth() int { lw, _, _ := m.sizes(); return lw }

func askStatusLine(status string) string {
	switch status {
	case "answered":
		return "From your lake"
	case "partial":
		return "Partly in your lake"
	}
	return "Not in your lake"
}

func seconds(d time.Duration) string { return fmt.Sprintf("%.1fs", d.Seconds()) }

func (m *askModel) answerLines(t *askTurn, width int) []string {
	mode := "FAST"
	if !t.fast {
		mode = "CAREFUL"
	}
	lines := []string{muted.Render(mode) + "  " + accent.Bold(true).Render(clip(safeText(t.question), width-len(mode)-2)), ""}
	if t.restarted && !t.end {
		lines = append(lines, muted.Render("(another model is answering instead)"))
	}
	if t.answer == "" && !t.end {
		lines = append(lines, muted.Render("Looking in your lake… "+seconds(time.Since(t.started))))
	}
	code := false
	for _, line := range strings.Split(strings.TrimRight(t.answer, "\n"), "\n") {
		if t.answer == "" {
			break
		}
		fence := strings.HasPrefix(strings.TrimSpace(line), "```")
		lines = append(lines, renderMarkdownLine(line, width, code || fence)...)
		if fence {
			code = !code
		}
	}
	if t.err != "" {
		lines = append(lines, "", accent.Render(ansi.Wrap("Error · "+safeText(t.err), width, "")))
	}
	if r := t.result; r != nil {
		lines = append(lines, "", area.Render(askStatusLine(r.Status)))
		for _, s := range r.Sources {
			title := s.Title
			if title == "" {
				title = "untitled"
			}
			lines = append(lines, muted.Render(clip("  · "+safeText(s.Table)+": "+safeText(title), width)))
		}
		if r.AddSuggestion != "" {
			lines = append(lines, muted.Render(ansi.Wrap("To add it, capture: "+safeText(r.AddSuggestion), width, "")))
		}
	}
	if t.end && t.err == "" {
		timing := "careful · done " + seconds(t.took)
		if t.fast {
			timing = "fast · done " + seconds(t.took)
			if t.firstWords > 0 {
				timing = "fast · first words " + seconds(t.firstWords) + " · done " + seconds(t.took)
			}
			if t.result != nil && t.result.Timing.Planner != nil && t.result.Timing.Planner != false {
				timing += " · used planner"
			}
		}
		lines = append(lines, "", muted.Render(timing))
	}
	return lines
}

func (m *askModel) View() string {
	lw, rw, rows := m.sizes()
	cw := rw - 2

	left := []string{muted.Render("ASKED")}
	if len(m.turns) == 0 {
		left = append(left, muted.Render("Nothing yet"))
	}
	// Newest first, so the selected turn sits at row len-1-selected.
	var items []string
	cursor := len(m.turns) - 1 - m.selected
	for i := len(m.turns) - 1; i >= 0; i-- {
		label := safeText(m.turns[i].question)
		if !m.turns[i].end {
			label = accent.Render("● ") + label
		} else if m.turns[i].err != "" {
			label = accent.Render("! ") + label
		}
		items = append(items, row(label, len(items), cursor, lw))
	}
	start := startRow(cursor, rows)
	left = append(left, items[start:min(len(items), start+rows)]...)

	var body []string
	if len(m.turns) == 0 {
		body = []string{
			accent.Bold(true).Render("Ask your lake"), "",
			ansi.Wrap("Ask anything about what's in Lake: people, tasks, notes, places. Answers come from the same Ask as the Lake page.", cw, ""), "",
			muted.Render("Fast mode streams the answer as it's written."),
			muted.Render("Careful mode plans which records to read first."),
		}
	} else {
		body = m.answerLines(m.turns[m.selected], cw)
	}
	room := max(1, rows-1)
	m.scroll = min(m.scroll, max(0, len(body)-room))
	body = body[m.scroll:min(len(body), m.scroll+room)]
	for len(body) < room {
		body = append(body, "")
	}
	mode := "fast"
	if !m.fast {
		mode = "careful"
	}
	body = append(body, "", clip(m.input.View(), cw-len(mode)-3)+" "+muted.Render(mode))

	footer := "Enter ask · ↑/↓ earlier questions · PgUp/PgDn scroll · ^T fast/careful · " + exitHint("Esc")
	return m.draw(strings.Join(left, "\n"), strings.Join(body, "\n"), footer)
}
