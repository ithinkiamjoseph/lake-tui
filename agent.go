package main

// lake search and lake get: plain, non-interactive commands for scripts and
// agents. Text output by default, --json for structure. Both read through
// Lake's own search index and RLS as the signed-in user, and change nothing.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const searchUsage = `Usage: lake search <words> [--type T[,T]] [--area A] [--since D] [--limit N] [--json]

Full-text search across tasks, notes, journal entries, events, people,
places, projects and library, ranked best match first.

  --type   tasks, notes, entries (journal), events, people, places,
           projects, library; comma-separated for several
  --area   personal, homelife or perimeter
  --since  only results from this date on: YYYY-MM-DD, or 7d, 2w
  --limit  most results to return (default 20, up to 100)
  --json   print a JSON array instead of text

Words follow web search rules: "exact phrase", -exclude, or.
Open a result with: lake get <id>`

const getUsage = `Usage: lake get <id> [--type T] [--json]

Prints one record with its fields, body and links to other records.
--type names its table when it isn't in search (for example comments).
--json prints {"table", "record", "links"}.`

// tableAliases maps what a person or agent types to Lake's table names.
var tableAliases = map[string]string{
	"task": "tasks", "tasks": "tasks",
	"note": "notes", "notes": "notes",
	"entry": "entries", "entries": "entries", "journal": "entries", "journals": "entries",
	"event": "calendar_events", "events": "calendar_events", "calendar": "calendar_events", "calendar_events": "calendar_events",
	"person": "people", "people": "people",
	"place": "places", "places": "places",
	"project": "projects", "projects": "projects",
	"book": "library", "books": "library", "library": "library",
	"comment": "task_comments", "comments": "task_comments", "task_comments": "task_comments",
}

var tableLabels = map[string]string{
	"tasks": "Task", "notes": "Note", "entries": "Journal", "calendar_events": "Event",
	"people": "Person", "places": "Place", "projects": "Project", "library": "Library",
	"task_comments": "Comment",
}

func tableLabel(table string) string {
	if label, ok := tableLabels[table]; ok {
		return label
	}
	return table
}

// flags splits arguments into words and --name value / --name=value flags.
// Boolean flags are listed in bools.
func parseFlags(args []string, bools ...string) (words []string, flags map[string]string, err error) {
	flags = map[string]string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		name, ok := strings.CutPrefix(arg, "--")
		if !ok || name == "" {
			words = append(words, arg)
			continue
		}
		if key, value, has := strings.Cut(name, "="); has {
			flags[key] = value
			continue
		}
		if slices.Contains(bools, name) {
			flags[name] = "true"
			continue
		}
		if i+1 >= len(args) {
			return nil, nil, fmt.Errorf("--%s needs a value", name)
		}
		flags[name] = args[i+1]
		i++
	}
	return words, flags, nil
}

func checkFlags(flags map[string]string, allowed ...string) error {
	for name := range flags {
		if !slices.Contains(allowed, name) {
			return fmt.Errorf("unknown option --%s", name)
		}
	}
	return nil
}

func resolveTable(input string) (string, error) {
	if table, ok := tableAliases[strings.ToLower(strings.TrimSpace(input))]; ok {
		return table, nil
	}
	return "", fmt.Errorf("unknown type %q", input)
}

// parseSince reads YYYY-MM-DD, Nd or Nw into the start of that day.
func parseSince(input string, now time.Time) (time.Time, error) {
	s := strings.ToLower(strings.TrimSpace(input))
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for suffix, unit := range map[string]int{"d": 1, "w": 7} {
		if rest, ok := strings.CutSuffix(s, suffix); ok {
			if n, err := strconv.Atoi(rest); err == nil && n >= 0 && n < 100000 {
				return today.AddDate(0, 0, -n*unit), nil
			}
		}
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, now.Location()); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--since takes YYYY-MM-DD, 7d or 2w, not %q", input)
}

type searchHit struct {
	Table      string     `json:"table"`
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Snippet    string     `json:"snippet"`
	Areas      []string   `json:"areas"`
	Topics     []string   `json:"topics"`
	RelevantAt *time.Time `json:"relevant_at"`
	Rank       float64    `json:"rank"`
}

func (h *searchHit) UnmarshalJSON(data []byte) error {
	type raw searchHit
	var r struct {
		raw
		SourceTable string `json:"source_table"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*h = searchHit(r.raw)
	if h.Table == "" {
		h.Table = r.SourceTable
	}
	return nil
}

func searchCommand(c *client, args []string, out io.Writer) error {
	words, flags, err := parseFlags(args, "json", "help")
	if err != nil {
		return err
	}
	if flags["help"] != "" || len(args) == 1 && (args[0] == "-h") {
		fmt.Fprintln(out, searchUsage)
		return nil
	}
	if err := checkFlags(flags, "type", "area", "since", "limit", "json"); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(words, " "))
	if query == "" {
		return errors.New(searchUsage)
	}
	limit := 20
	if value := flags["limit"]; value != "" {
		if limit, err = strconv.Atoi(value); err != nil || limit < 1 || limit > 100 {
			return errors.New("--limit takes a number from 1 to 100")
		}
	}
	body := map[string]any{"q": query, "max_results": limit}
	if value := flags["type"]; value != "" {
		var tables []string
		for _, part := range strings.Split(value, ",") {
			table, err := resolveTable(part)
			if err != nil {
				return err
			}
			tables = append(tables, table)
		}
		body["in_tables"] = tables
	}
	if value := strings.ToLower(strings.TrimSpace(flags["area"])); value != "" {
		if !slices.Contains([]string{"personal", "homelife", "perimeter"}, value) {
			return fmt.Errorf("--area takes personal, homelife or perimeter, not %q", flags["area"])
		}
		body["in_areas"] = []string{value}
	}
	var since time.Time
	if value := flags["since"]; value != "" {
		if since, err = parseSince(value, time.Now()); err != nil {
			return err
		}
		// Ask for more so filtering by date still leaves enough results.
		body["max_results"] = min(limit*5, 500)
	}
	var hits []searchHit
	if _, err := c.rest(http.MethodPost, "rpc/search", nil, "", body, &hits); err != nil {
		return err
	}
	if !since.IsZero() {
		hits = slices.DeleteFunc(hits, func(h searchHit) bool { return h.RelevantAt == nil || h.RelevantAt.Before(since) })
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if flags["json"] != "" {
		if hits == nil {
			hits = []searchHit{}
		}
		return writeJSON(out, hits)
	}
	if len(hits) == 0 {
		fmt.Fprintf(out, "No results for %q.\n", query)
		return nil
	}
	for i, h := range hits {
		if i > 0 {
			fmt.Fprintln(out)
		}
		line := tableLabel(h.Table) + ": " + oneLine(h.Title)
		if h.RelevantAt != nil {
			line += " · " + h.RelevantAt.Local().Format("Jan 2, 2006")
		}
		fmt.Fprintln(out, line)
		if snippet := oneLine(h.Snippet); snippet != "" && snippet != oneLine(h.Title) {
			fmt.Fprintln(out, "  "+snippet)
		}
		fmt.Fprintln(out, "  id "+h.ID)
	}
	return nil
}

type linkRow struct {
	FromTable string `json:"from_table"`
	FromID    string `json:"from_id"`
	Relation  string `json:"relation"`
	ToTable   string `json:"to_table"`
	ToID      string `json:"to_id"`
}

type recordLink struct {
	Direction string `json:"direction"` // "to" this record points at the other, "from" the other points here
	Relation  string `json:"relation"`
	Table     string `json:"table"`
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
}

func validID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, r := range id {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return false
			}
		}
	}
	return true
}

func getCommand(c *client, args []string, out io.Writer) error {
	words, flags, err := parseFlags(args, "json", "help")
	if err != nil {
		return err
	}
	if flags["help"] != "" || len(args) == 1 && args[0] == "-h" {
		fmt.Fprintln(out, getUsage)
		return nil
	}
	if err := checkFlags(flags, "type", "json"); err != nil {
		return err
	}
	if len(words) != 1 {
		return errors.New(getUsage)
	}
	id := strings.ToLower(strings.TrimSpace(words[0]))
	if !validID(id) {
		return fmt.Errorf("%q isn't a record id; ids look like the ones lake search prints", words[0])
	}
	table := ""
	if value := flags["type"]; value != "" {
		if table, err = resolveTable(value); err != nil {
			return err
		}
	}
	table, record, links, err := fetchRecord(c, table, id)
	if err != nil {
		return err
	}
	if flags["json"] != "" {
		if links == nil {
			links = []recordLink{}
		}
		return writeJSON(out, map[string]any{"table": table, "record": record, "links": links})
	}
	printRecord(out, table, record, links)
	return nil
}

// fetchRecord reads one record and its links. An empty table is looked up in search.
func fetchRecord(c *client, table, id string) (string, map[string]any, []recordLink, error) {
	if table == "" {
		var found []struct {
			SourceTable string `json:"source_table"`
		}
		if _, err := c.rest(http.MethodGet, "v_search_index", url.Values{"id": {"eq." + id}, "select": {"source_table"}, "limit": {"1"}}, "", nil, &found); err != nil {
			return "", nil, nil, err
		}
		if len(found) == 0 {
			return "", nil, nil, fmt.Errorf("no record %s in search; add --type if you know its kind", id)
		}
		table = found[0].SourceTable
	}
	var rows []map[string]any
	if _, err := c.rest(http.MethodGet, table, url.Values{"id": {"eq." + id}, "select": {"*"}}, "", nil, &rows); err != nil {
		return table, nil, nil, err
	}
	if len(rows) == 0 {
		return table, nil, nil, fmt.Errorf("no %s record %s", tableLabel(table), id)
	}
	links, err := recordLinks(c, id)
	return table, rows[0], links, err
}

func recordLinks(c *client, id string) ([]recordLink, error) {
	var rows []linkRow
	query := url.Values{"or": {"(from_id.eq." + id + ",to_id.eq." + id + ")"}, "select": {"from_table,from_id,relation,to_table,to_id"}, "limit": {"200"}}
	if _, err := c.rest(http.MethodGet, "links", query, "", nil, &rows); err != nil {
		return nil, err
	}
	var links []recordLink
	ids := map[string]bool{}
	for _, l := range rows {
		link := recordLink{Direction: "to", Relation: l.Relation, Table: l.ToTable, ID: l.ToID}
		if l.ToID == id && l.FromID != id {
			link = recordLink{Direction: "from", Relation: l.Relation, Table: l.FromTable, ID: l.FromID}
		}
		links = append(links, link)
		ids[link.ID] = true
	}
	if len(ids) == 0 {
		return links, nil
	}
	var list []string
	for other := range ids {
		if validID(other) {
			list = append(list, other)
		}
	}
	sort.Strings(list)
	var titles []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if len(list) > 0 {
		if _, err := c.rest(http.MethodGet, "v_search_index", url.Values{"id": {"in.(" + strings.Join(list, ",") + ")"}, "select": {"id,title"}}, "", nil, &titles); err != nil {
			return nil, err
		}
	}
	names := map[string]string{}
	for _, t := range titles {
		names[t.ID] = t.Title
	}
	for i := range links {
		links[i].Title = names[links[i].ID]
	}
	sort.SliceStable(links, func(a, b int) bool {
		if links[a].Table != links[b].Table {
			return links[a].Table < links[b].Table
		}
		return links[a].Title < links[b].Title
	})
	return links, nil
}

// bodyFields hold long text, printed after the other fields.
var bodyFields = []string{"content", "body", "description", "notes", "raw_text", "text", "summary"}

// hiddenFields mean nothing to a reader of one record.
var hiddenFields = []string{"id", "owner_id", "fts", "search_vector", "embedding"}

func printRecord(out io.Writer, table string, record map[string]any, links []recordLink) {
	title := ""
	for _, key := range []string{"title", "name"} {
		if s, ok := record[key].(string); ok && s != "" {
			title = s
			break
		}
	}
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintf(out, "%s: %s\n", tableLabel(table), oneLine(title))
	fmt.Fprintf(out, "id %v · table %s\n", record["id"], table)
	var keys []string
	for key := range record {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "title" || key == "name" || key == "metadata" || slices.Contains(hiddenFields, key) || slices.Contains(bodyFields, key) {
			continue
		}
		if value := fieldText(record[key]); value != "" {
			fmt.Fprintf(out, "%s: %s\n", key, value)
		}
	}
	if meta, ok := record["metadata"].(map[string]any); ok && len(meta) > 0 {
		if data, err := json.Marshal(meta); err == nil {
			fmt.Fprintf(out, "metadata: %s\n", data)
		}
	}
	for _, key := range bodyFields {
		if s, ok := record[key].(string); ok && strings.TrimSpace(s) != "" {
			fmt.Fprintf(out, "\n%s:\n%s\n", key, strings.TrimRight(s, "\n"))
		}
	}
	if len(links) > 0 {
		fmt.Fprintln(out, "\nlinks:")
		for _, l := range links {
			arrow := "→"
			if l.Direction == "from" {
				arrow = "←"
			}
			name := oneLine(l.Title)
			if name == "" {
				name = "(no title)"
			}
			fmt.Fprintf(out, "  %s %s %s: %s · id %s\n", arrow, l.Relation, tableLabel(l.Table), name, l.ID)
		}
	}
}

func fieldText(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return oneLine(v)
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case []any:
		if len(v) == 0 {
			return ""
		}
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, fieldText(item))
		}
		return strings.Join(parts, ", ")
	default:
		data, err := json.Marshal(v)
		if err != nil || string(data) == "{}" {
			return ""
		}
		return string(data)
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(safeText(s)), " ")
}

func writeJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}
