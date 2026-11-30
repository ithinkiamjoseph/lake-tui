package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const bibleAPI = "https://bible-api.com/"
const openAIResponses = "https://api.openai.com/v1/responses"
const defaultBibleModel = "gpt-6-luna"

// The passage service resolves book names and aliases. Insert the separator it
// expects before the chapter while preserving the prefix on numbered books.
var bibleRefPattern = regexp.MustCompile(`(?i)^([1-3]?\s*[a-z][a-z .]*?)\s*([1-9][0-9]*)(?:\s*:\s*([1-9][0-9]*)(?:\s*[-–—]\s*([1-9][0-9]*))?)?$`)

func bibleReference(input string) (string, error) {
	parts := bibleRefPattern.FindStringSubmatch(strings.TrimSpace(input))
	if parts == nil {
		return "", errors.New("enter a chapter or verse range, like proverbs30 or prov30:1-15")
	}
	book := strings.ToLower(strings.Join(strings.Fields(parts[1]), " "))
	if book[0] >= '1' && book[0] <= '3' {
		book = book[:1] + " " + strings.TrimSpace(book[1:])
	}
	ref := book + " " + parts[2]
	if parts[3] != "" {
		ref += ":" + parts[3]
	}
	if parts[4] != "" {
		ref += "-" + parts[4]
	}
	return ref, nil
}

type bibleVerse struct {
	Number int    `json:"verse"`
	Text   string `json:"text"`
}

type biblePassage struct {
	Reference   string       `json:"reference"`
	Translation string       `json:"translation_id"`
	Verses      []bibleVerse `json:"verses"`
}

func (p biblePassage) label() string {
	return p.Reference + " (" + strings.ToUpper(p.Translation) + ")"
}

func (p biblePassage) lines() []string {
	lines := make([]string, 0, len(p.Verses))
	for _, v := range p.Verses {
		lines = append(lines, fmt.Sprintf("%d  %s", v.Number, strings.Join(strings.Fields(v.Text), " ")))
	}
	return lines
}

func fetchBiblePassage(httpClient *http.Client, endpoint, ref string) (biblePassage, error) {
	var passage biblePassage
	query := url.Values{"translation": {"web"}, "single_chapter_book_matching": {"indifferent"}}
	resp, err := httpClient.Get(endpoint + url.PathEscape(ref) + "?" + query.Encode())
	if err != nil {
		return passage, fmt.Errorf("look up passage: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return passage, fmt.Errorf("no verses found for %s", ref)
	}
	if resp.StatusCode != http.StatusOK {
		return passage, fmt.Errorf("passage service returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&passage); err != nil {
		return passage, fmt.Errorf("read passage: %w", err)
	}
	if passage.Reference == "" || passage.Translation != "web" || len(passage.Verses) == 0 {
		return passage, errors.New("passage service did not return verses")
	}
	return passage, nil
}

type bibleStudy struct {
	id string
	biblePassage
	chat            []bibleAnswer
	meta            metadata
	updatedAt       time.Time
	passageMarkdown string
}

func newBibleStudy(p biblePassage) bibleStudy {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return bibleStudy{
		id:           fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
		biblePassage: p,
	}
}

const bibleDraftDivider = "\n\n## Study Notes\n\n"
const bibleStudyColumns = "id,content,metadata,updated_at"

type bibleHistoryItem struct {
	ID          string    `json:"id"`
	Reference   string    `json:"reference"`
	Translation string    `json:"translation"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (c *client) bibleHistory() ([]bibleHistoryItem, error) {
	return listRows[bibleHistoryItem](c, "notes", "id,reference:metadata->>bible_reference,translation:metadata->>bible_translation,updated_at",
		noteOrder, url.Values{"metadata->>bible_reference": {"not.is.null"}})
}

func (c *client) bibleNote(id string) (note, error) {
	var rows []note
	_, err := c.rest(http.MethodGet, "notes", url.Values{"id": {"eq." + id}, "deleted_at": {"is.null"},
		"metadata->>bible_reference": {"not.is.null"}, "select": {bibleStudyColumns}}, "", nil, &rows)
	if err != nil {
		return note{}, err
	}
	if len(rows) != 1 {
		return note{}, errors.New("saved study could not be found")
	}
	return rows[0], nil
}

func restoreBibleStudy(row note) (bibleStudy, string, error) {
	study := bibleStudy{
		id: row.ID, meta: row.Metadata, updatedAt: row.UpdatedAt,
		biblePassage: biblePassage{
			Reference:   metadataValue[string](row.Metadata, "bible_reference"),
			Translation: metadataValue[string](row.Metadata, "bible_translation"),
		},
		chat: metadataValue[[]bibleAnswer](row.Metadata, "bible_chat"),
	}
	passage, draft, ok := strings.Cut(strings.ReplaceAll(row.Content, "\r\n", "\n"), bibleDraftDivider)
	if ok {
		for _, line := range strings.Split(passage, "\n") {
			if !strings.HasPrefix(line, "> ") {
				continue
			}
			number, text, _ := strings.Cut(line[2:], "  ")
			if verse, err := strconv.Atoi(number); err == nil && verse > 0 {
				study.Verses = append(study.Verses, bibleVerse{verse, strings.TrimSpace(text)})
			}
		}
	}
	if study.Reference == "" || study.Translation == "" || len(study.Verses) == 0 {
		return bibleStudy{}, "", errors.New("saved study is missing its passage or Study Notes heading")
	}
	study.passageMarkdown = passage
	return study, draft, nil
}

func (s bibleStudy) content(draft string) string {
	if s.passageMarkdown != "" {
		return s.passageMarkdown + bibleDraftDivider + draft
	}
	verses := "> " + strings.Join(s.lines(), "  \n> ")
	return "# " + s.label() + "\n\n" + verses + bibleDraftDivider + draft
}

func (s bibleStudy) saveMetadata() metadata {
	meta := metadataWith(s.meta, "bible_reference", s.Reference)
	meta = metadataWith(meta, "bible_translation", s.Translation)
	if len(s.chat) != 0 {
		meta["bible_chat"], _ = json.Marshal(s.chat)
	}
	return meta
}

func (c *client) saveBibleStudy(s bibleStudy, draft string, created bool) (note, error) {
	content := s.content(draft)
	if !created {
		body := scratchNoteBody(s.label(), content, s.saveMetadata())
		body["id"] = s.id
		// Reuse the study ID after an ambiguous response to avoid duplicates.
		var rows []note
		_, err := c.rest(http.MethodPost, "notes", url.Values{"on_conflict": {"id"}, "select": {bibleStudyColumns}},
			"resolution=ignore-duplicates,return=representation", body, &rows)
		if err != nil {
			return note{}, err
		}
		if len(rows) == 1 && rows[0].ID == s.id {
			return rows[0], nil
		}
		row, err := c.bibleNote(s.id)
		if err != nil {
			return note{}, err
		}
		s.updatedAt, s.meta = row.UpdatedAt, row.Metadata
	}
	version := "is.null"
	if !s.updatedAt.IsZero() {
		version = "eq." + s.updatedAt.Format(time.RFC3339Nano)
	}
	var rows []note
	_, err := c.rest(http.MethodPatch, "notes", url.Values{
		"id": {"eq." + s.id}, "deleted_at": {"is.null"}, "select": {bibleStudyColumns}, "updated_at": {version},
	}, "return=representation", map[string]any{
		"content": content, "metadata": s.saveMetadata(), "updated_at": time.Now().UTC(),
	}, &rows)
	if err != nil {
		return note{}, err
	}
	if len(rows) == 1 && rows[0].ID == s.id {
		return rows[0], nil
	}
	row, err := c.bibleNote(s.id)
	if err != nil {
		return note{}, err
	}
	if row.Content == content && slices.Equal(metadataValue[[]bibleAnswer](row.Metadata, "bible_chat"), s.chat) {
		return row, nil // A retry of a write that already succeeded.
	}
	return note{}, errors.New("the saved study changed elsewhere. Copy your edits before reopening it")
}

type bibleAnswer struct {
	Question string `json:"question"`
	Text     string `json:"answer"`
}

func (a bibleAnswer) callout() string {
	body := "**Question**\n\n" + a.Question + "\n\n" + a.Text
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = "> " + line
	}
	return "\n\n> [!quote] Bible Study Answer\n" + strings.Join(lines, "\n") + "\n\n"
}

const bibleChatContextTurns = 20

type bibleChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func bibleChatInput(p biblePassage, chat []bibleAnswer, question string) []bibleChatMessage {
	input := []bibleChatMessage{{"user", "Study passage: " + p.label() + "\n\n" + strings.Join(p.lines(), "\n")}}
	for _, turn := range chat[max(0, len(chat)-bibleChatContextTurns):] {
		input = append(input, bibleChatMessage{"user", turn.Question}, bibleChatMessage{"assistant", turn.Text})
	}
	return append(input, bibleChatMessage{"user", question})
}

const bibleStudyInstructions = `The reader is a Reformed Presbyterian. Answer directly and concisely from a confessional Reformed Presbyterian perspective, consistent with the Westminster Confession of Faith and the Larger and Shorter Catechisms.
Ground the answer in Scripture. Cite verse numbers from the supplied passage and distinguish what the text says from theological inferences. When the Westminster Standards help explain an answer, name the relevant teaching and cite the chapter or question if you are confident of the reference. Acknowledge meaningful differences among Reformed Presbyterians when relevant.`

func askBibleQuestion(httpClient *http.Client, endpoint, key, model string, p biblePassage, chat []bibleAnswer, question string) (string, error) {
	if p.Translation != "web" {
		return "", errors.New("AI chat requires a World English Bible (WEB) passage")
	}
	body, err := json.Marshal(map[string]any{
		"model": model, "store": false, "max_output_tokens": 1500,
		"instructions": bibleStudyInstructions,
		"input":        bibleChatInput(p, chat, question),
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ask OpenAI: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenAI returned HTTP %d", resp.StatusCode)
	}
	var response struct {
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		} `json:"output"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&response); err != nil {
		return "", fmt.Errorf("read OpenAI response: %w", err)
	}
	var paragraphs []string
	for _, item := range response.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			switch part.Type {
			case "output_text":
				paragraphs = append(paragraphs, part.Text)
			case "refusal":
				return "", errors.New("OpenAI declined to answer: " + part.Refusal)
			}
		}
	}
	answer := strings.TrimSpace(strings.Join(paragraphs, "\n\n"))
	if answer == "" {
		return "", errors.New("OpenAI returned no answer")
	}
	if response.Status == "incomplete" {
		answer += "\n\n[Response was cut short.]"
	}
	return answer, nil
}
