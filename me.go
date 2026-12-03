package main

// lake me: Woody's portrait, for him and for agents. It prints the three
// core.context rows the portrait lives in and what he has hearted:
//
//   me.who          who he is, in his words (only he edits it)
//   me.corrections  his fixes to the portrait; they override me.now
//   me.now          how life looks right now, rebuilt each morning from the
//                   last 30 days of the lake (inferred, with refs)
//   hearts          records with metadata.significance 1-3
//
// Like search and get, it only reads, through RLS as the signed-in user.

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const meUsage = `Usage: lake me [--part who|fixes|now|hearts] [--refs] [--json]

Prints your portrait: who you are (your words), your fixes to it, how life
looks right now (rebuilt each morning from the last 30 days, inferred), and
what you've hearted. Agents: read who and fixes first; fixes override now.

  --part   only one part: who, fixes, now or hearts
  --refs   keep the [T1, N2] source refs in "now" and list them (text output)
  --json   print {"who", "fixes", "now", "hearts"}`

var meKeys = map[string]string{"who": "me.who", "fixes": "me.corrections", "now": "me.now"}

// heartTables are read for hearts, with the column that names each record.
// Portrait records (core.records) are left out on purpose.
var heartTables = []struct{ table, name string }{
	{"tasks", "title"}, {"notes", "title"}, {"entries", "title"}, {"people", "name"}, {"places", "name"},
	{"library", "title"}, {"projects", "name"}, {"calendar_events", "title"},
}

type contextRow struct {
	Key       string     `json:"key"`
	Content   string     `json:"content"`
	UpdatedAt *time.Time `json:"updated_at"`
}

type mePart struct {
	Content   string     `json:"content"`
	UpdatedAt *time.Time `json:"updated_at"`
}

type heart struct {
	Table string `json:"table"`
	ID    string `json:"id"`
	Title string `json:"title"`
	Level int    `json:"level"`
	Why   string `json:"why,omitempty"`
}

var portraitRefs = regexp.MustCompile(`\s*\[(?:[A-Z][A-Za-z]*\d*)(?:,\s*[A-Z][A-Za-z]*\d*)*\]`)

// stripRefs drops the bracketed refs and the "## Refs" list from me.now.
func stripRefs(text string) string {
	if i := strings.Index(text, "\n## Refs"); i >= 0 {
		text = text[:i]
	}
	return strings.TrimRight(portraitRefs.ReplaceAllString(text, ""), "\n ")
}

func heartLevel(value any) int {
	var s string
	switch v := value.(type) {
	case float64:
		s = strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		s = strings.TrimSpace(v)
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 3 {
		return n
	}
	return 0
}

func readHearts(c *client) ([]heart, error) {
	var hearts []heart
	for _, t := range heartTables {
		var rows []map[string]any
		query := url.Values{
			"select":                  {"id," + t.name + ",metadata"},
			"deleted_at":              {"is.null"},
			"metadata->>significance": {"in.(1,2,3)"},
			"limit":                   {"200"},
		}
		if _, err := c.rest(http.MethodGet, t.table, query, "", nil, &rows); err != nil {
			return nil, fmt.Errorf("read hearts in %s: %w", t.table, err)
		}
		for _, row := range rows {
			meta, _ := row["metadata"].(map[string]any)
			level := heartLevel(meta["significance"])
			if level == 0 {
				continue
			}
			id, _ := row["id"].(string)
			title, _ := row[t.name].(string)
			why, _ := meta["significance_why"].(string)
			hearts = append(hearts, heart{Table: t.table, ID: id, Title: oneLine(title), Level: level, Why: oneLine(why)})
		}
	}
	sort.SliceStable(hearts, func(a, b int) bool {
		if hearts[a].Level != hearts[b].Level {
			return hearts[a].Level > hearts[b].Level
		}
		return hearts[a].Title < hearts[b].Title
	})
	return hearts, nil
}

func meCommand(c *client, args []string, out io.Writer) error {
	words, flags, err := parseFlags(args, "json", "refs", "help")
	if err != nil {
		return err
	}
	if flags["help"] != "" || len(args) == 1 && args[0] == "-h" {
		fmt.Fprintln(out, meUsage)
		return nil
	}
	if err := checkFlags(flags, "part", "refs", "json"); err != nil {
		return err
	}
	if len(words) > 0 {
		return errors.New(meUsage)
	}
	part := strings.ToLower(strings.TrimSpace(flags["part"]))
	if part == "corrections" {
		part = "fixes"
	}
	if part != "" && !slices.Contains([]string{"who", "fixes", "now", "hearts"}, part) {
		return fmt.Errorf("--part takes who, fixes, now or hearts, not %q", flags["part"])
	}

	parts := map[string]*mePart{}
	if part != "hearts" {
		var rows []contextRow
		query := url.Values{"key": {"in.(me.who,me.corrections,me.now)"}, "select": {"key,content,updated_at"}}
		if _, err := c.rest(http.MethodGet, "context", query, "", nil, &rows); err != nil {
			return err
		}
		for _, r := range rows {
			for name, key := range meKeys {
				if r.Key == key {
					parts[name] = &mePart{Content: strings.TrimSpace(r.Content), UpdatedAt: r.UpdatedAt}
				}
			}
		}
	}
	var hearts []heart
	if part == "" || part == "hearts" {
		if hearts, err = readHearts(c); err != nil {
			return err
		}
	}

	if flags["json"] != "" {
		result := map[string]any{}
		for _, name := range []string{"who", "fixes", "now"} {
			if part == "" || part == name {
				result[name] = parts[name] // null when missing
			}
		}
		if part == "" || part == "hearts" {
			if hearts == nil {
				hearts = []heart{}
			}
			result["hearts"] = hearts
		}
		return writeJSON(out, result)
	}

	keepRefs := flags["refs"] != ""
	section := func(title string, p *mePart, empty string) {
		if part == "" {
			fmt.Fprintln(out, "# "+title)
		}
		if p == nil || p.Content == "" {
			fmt.Fprintln(out, empty)
		} else {
			fmt.Fprintln(out, p.Content)
		}
		if part == "" {
			fmt.Fprintln(out)
		}
	}
	if part == "" || part == "who" {
		section("Who you are (your words)", parts["who"], "Not written yet.")
	}
	if part == "" || part == "fixes" {
		section("Your fixes (these override Right now)", parts["fixes"], "None yet.")
	}
	if part == "" || part == "now" {
		now := parts["now"]
		title := "Right now (inferred"
		if now != nil && now.UpdatedAt != nil {
			title += ", rebuilt " + now.UpdatedAt.Local().Format("Mon Jan 2 3:04 PM")
		}
		title += ")"
		if now != nil && !keepRefs {
			now = &mePart{Content: stripRefs(now.Content), UpdatedAt: now.UpdatedAt}
		}
		section(title, now, "Not built yet.")
	}
	if part == "" || part == "hearts" {
		if part == "" {
			fmt.Fprintln(out, "# Hearted")
		}
		if len(hearts) == 0 {
			fmt.Fprintln(out, "Nothing hearted yet.")
		}
		for _, h := range hearts {
			line := strings.Repeat("♥", h.Level) + " " + tableLabel(h.Table) + ": " + h.Title
			if h.Why != "" {
				line += " · " + h.Why
			}
			fmt.Fprintln(out, line)
			fmt.Fprintln(out, "  id "+h.ID)
		}
	}
	return nil
}
