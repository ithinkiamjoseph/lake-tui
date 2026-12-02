package main

import (
	"cmp"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Library lookups read open, keyless sources: Open Library for books, TVmaze
// for TV, and Wikipedia's summaries and infoboxes for everything.

var lookupHosts = struct{ openLibrary, covers, tvmaze, wikipedia string }{
	"https://openlibrary.org", "https://covers.openlibrary.org", "https://api.tvmaze.com", "https://en.wikipedia.org",
}

type libraryDetail struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// libraryMatch is one candidate found online for a library item.
type libraryMatch struct {
	Source      string
	Title       string
	Creator     string
	Year        int
	Description string
	URL         string
	Image       string // a link to a cover or poster
	Details     []libraryDetail
}

func (m *libraryMatch) detail(label, value string) {
	if value = strings.TrimSpace(value); value != "" {
		m.Details = append(m.Details, libraryDetail{label, value})
	}
}

var yearPattern = regexp.MustCompile(`\b(1[5-9]\d\d|20\d\d)\b`)

func firstYear(s string) int {
	year, _ := strconv.Atoi(yearPattern.FindString(s))
	return year
}

// lookupLibrary finds candidates for an item, the type's own source first.
func lookupLibrary(c *client, it libraryItem) ([]libraryMatch, error) {
	var matches []libraryMatch
	var errs []error
	add := func(found []libraryMatch, err error) {
		// Drop matches that don't resemble the title; an exact match comes first.
		found = slices.DeleteFunc(found, func(m libraryMatch) bool { return !similarTitle(m.Title, it) })
		slices.SortStableFunc(found, func(a, b libraryMatch) int {
			return boolRank(sameTitle(b.Title, it)) - boolRank(sameTitle(a.Title, it))
		})
		matches = append(matches, found[:min(3, len(found))]...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	switch it.MediaType {
	case "book":
		add(openLibraryMatches(c, it))
	case "tv_show":
		add(tvmazeMatches(c, it))
	}
	add(wikipediaMatches(c, it))
	if len(matches) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return matches, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

var romanNumerals = map[string]string{
	"ii": "2", "iii": "3", "iv": "4", "v": "5", "vi": "6", "vii": "7", "viii": "8", "ix": "9", "x": "10",
	"xi": "11", "xii": "12", "xiii": "13", "xiv": "14", "xv": "15", "xvi": "16",
}

// titleWords normalizes a title: lowercase, no punctuation or leading
// article, and Roman numerals as digits, so "Grand Theft Auto VI" and
// "grand theft auto 6" agree.
func titleWords(title string) []string {
	words := strings.FieldsFunc(sortTitle(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		if digits, ok := romanNumerals[w]; ok {
			words[i] = digits
		}
	}
	return words
}

func itemTitles(it libraryItem) []string { return append([]string{it.Title}, it.aliases()...) }

// sameTitle compares titles loosely: case, punctuation, a leading article and numerals don't count.
func sameTitle(title string, it libraryItem) bool {
	found := titleWords(title)
	return slices.ContainsFunc(itemTitles(it), func(t string) bool { return slices.Equal(titleWords(t), found) })
}

// similarTitle holds when every word of one title appears in the other, so
// "Elf" finds "Elf-Man" but a search can't wander off to an unrelated game.
func similarTitle(title string, it libraryItem) bool {
	found := titleWords(title)
	within := func(small, big []string) bool {
		return len(small) > 0 && !slices.ContainsFunc(small, func(w string) bool { return !slices.Contains(big, w) })
	}
	return slices.ContainsFunc(itemTitles(it), func(t string) bool {
		words := titleWords(t)
		return within(words, found) || within(found, words)
	})
}

func openLibraryMatches(c *client, it libraryItem) ([]libraryMatch, error) {
	query := url.Values{"title": {it.Title}, "limit": {"3"},
		"fields": {"key,title,author_name,first_publish_year,number_of_pages_median,subject,cover_i"}}
	if it.Creator != "" {
		query.Set("author", it.Creator)
	}
	var reply struct {
		Docs []struct {
			Key     string   `json:"key"`
			Title   string   `json:"title"`
			Authors []string `json:"author_name"`
			Year    int      `json:"first_publish_year"`
			Pages   int      `json:"number_of_pages_median"`
			Subject []string `json:"subject"`
			Cover   int      `json:"cover_i"`
		} `json:"docs"`
	}
	if err := c.getJSON(lookupHosts.openLibrary+"/search.json?"+query.Encode(), &reply); err != nil {
		return nil, fmt.Errorf("Open Library: %w", err)
	}
	var matches []libraryMatch
	for _, d := range reply.Docs {
		m := libraryMatch{Source: "Open Library", Title: d.Title, Year: d.Year, URL: lookupHosts.openLibrary + d.Key}
		m.Creator = strings.Join(d.Authors[:min(2, len(d.Authors))], ", ")
		if d.Cover > 0 {
			m.Image = fmt.Sprintf("%s/b/id/%d-L.jpg", lookupHosts.covers, d.Cover)
		}
		if d.Pages > 0 {
			m.detail("Pages", strconv.Itoa(d.Pages))
		}
		var subjects []string
		for _, s := range d.Subject {
			if len(subjects) < 4 && len(s) < 24 && !strings.ContainsAny(s, ":=") {
				subjects = append(subjects, s)
			}
		}
		m.detail("Subjects", strings.Join(subjects, ", "))
		var work struct {
			Description any `json:"description"` // a string, or {"value": string}
		}
		if strings.HasPrefix(d.Key, "/works/") && c.getJSON(lookupHosts.openLibrary+d.Key+".json", &work) == nil {
			switch v := work.Description.(type) {
			case string:
				m.Description = v
			case map[string]any:
				m.Description, _ = v["value"].(string)
			}
			// Descriptions often end with a rule and source links.
			m.Description, _, _ = strings.Cut(m.Description, "----------")
			m.Description = shorten(plainMarkdown(m.Description), 700)
		}
		matches = append(matches, m)
	}
	return matches, nil
}

func tvmazeMatches(c *client, it libraryItem) ([]libraryMatch, error) {
	var reply []struct {
		Show struct {
			Name      string   `json:"name"`
			URL       string   `json:"url"`
			Genres    []string `json:"genres"`
			Status    string   `json:"status"`
			Runtime   int      `json:"averageRuntime"`
			Premiered string   `json:"premiered"`
			Ended     string   `json:"ended"`
			Official  string   `json:"officialSite"`
			Summary   string   `json:"summary"`
			Image     *struct {
				Medium   string `json:"medium"`
				Original string `json:"original"`
			} `json:"image"`
			Network *struct {
				Name string `json:"name"`
			} `json:"network"`
			WebChannel *struct {
				Name string `json:"name"`
			} `json:"webChannel"`
		} `json:"show"`
	}
	if err := c.getJSON(lookupHosts.tvmaze+"/search/shows?"+url.Values{"q": {it.Title}}.Encode(), &reply); err != nil {
		return nil, fmt.Errorf("TVmaze: %w", err)
	}
	var matches []libraryMatch
	for _, r := range reply[:min(3, len(reply))] {
		s := r.Show
		m := libraryMatch{Source: "TVmaze", Title: s.Name, Year: firstYear(s.Premiered), URL: s.URL,
			Description: shorten(stripTags(s.Summary), 700)}
		if s.Official != "" {
			m.URL = s.Official
		}
		if s.Image != nil {
			m.Image = cmp.Or(s.Image.Original, s.Image.Medium)
		}
		if s.Network != nil {
			m.detail("Network", s.Network.Name)
		} else if s.WebChannel != nil {
			m.detail("Network", s.WebChannel.Name)
		}
		if m.Year > 0 {
			end := ""
			switch {
			case s.Status == "Running":
				end = "present"
			case firstYear(s.Ended) > 0:
				end = strconv.Itoa(firstYear(s.Ended))
			}
			if aired := strconv.Itoa(m.Year); end != "" && end != aired {
				m.detail("Aired", aired+"–"+end)
			}
		}
		m.detail("Genre", strings.Join(s.Genres, ", "))
		if s.Runtime > 0 {
			m.detail("Runtime", fmt.Sprintf("%d min", s.Runtime))
		}
		matches = append(matches, m)
	}
	return matches, nil
}

// wikiKinds are the search hint and infobox names for each media type.
var wikiKinds = map[string]struct {
	hint    string
	infobox []string
	creator []string
}{
	"book":    {"book", []string{"book", "novel"}, []string{"author"}},
	"movie":   {"film", []string{"film"}, []string{"director"}},
	"game":    {"video game", []string{"video game"}, []string{"developer"}},
	"tv_show": {"television", []string{"television", "film"}, []string{"creator", "created_by", "director"}},
}

// wikiFields are the infobox fields shown for each type, in order.
var wikiFields = map[string][]struct{ key, label string }{
	"book":    {{"series", "Series"}, {"genre", "Genre"}, {"publisher", "Publisher"}, {"pages", "Pages"}},
	"movie":   {{"starring", "Starring"}, {"runtime", "Runtime"}, {"studio", "Studio"}, {"distributor", "Distributor"}},
	"game":    {{"publisher", "Publisher"}, {"series", "Series"}, {"genre", "Genre"}, {"platforms", "Platforms"}},
	"tv_show": {{"starring", "Starring"}, {"network", "Network"}, {"num_seasons", "Seasons"}, {"num_episodes", "Episodes"}, {"runtime", "Runtime"}},
}

type wikiPage struct {
	Index       int    `json:"index"`
	Title       string `json:"title"`
	Extract     string `json:"extract"`
	Description string `json:"description"`
	URL         string `json:"fullurl"`
	Thumbnail   struct {
		Source string `json:"source"`
	} `json:"thumbnail"`
	PageProps map[string]string `json:"pageprops"`
	Revisions []struct {
		Slots struct {
			Main struct {
				Content string `json:"content"`
			} `json:"main"`
		} `json:"slots"`
	} `json:"revisions"`
}

func wikipediaMatches(c *client, it libraryItem) ([]libraryMatch, error) {
	kind := wikiKinds[it.MediaType]
	search := it.Title + " " + kind.hint
	if it.Creator != "" {
		search += " " + it.Creator
	}
	query := url.Values{
		"action": {"query"}, "format": {"json"}, "formatversion": {"2"}, "redirects": {"1"},
		"generator": {"search"}, "gsrsearch": {search}, "gsrlimit": {"8"},
		"prop": {"extracts|description|pageprops|info|revisions|pageimages"},
		// Posters and covers are usually non-free images, so ask for any license.
		"piprop": {"thumbnail"}, "pithumbsize": {"500"}, "pilicense": {"any"}, "pilimit": {"max"},
		"exintro": {"1"}, "explaintext": {"1"}, "exlimit": {"max"}, "ppprop": {"disambiguation"},
		"inprop": {"url"}, "rvprop": {"content"}, "rvslots": {"main"},
	}
	var reply struct {
		Query struct {
			Pages []wikiPage `json:"pages"`
		} `json:"query"`
	}
	if err := c.getJSON(lookupHosts.wikipedia+"/w/api.php?"+query.Encode(), &reply); err != nil {
		return nil, fmt.Errorf("Wikipedia: %w", err)
	}
	pages := reply.Query.Pages
	slices.SortFunc(pages, func(a, b wikiPage) int { return a.Index - b.Index })
	var fits, others []libraryMatch
	for _, p := range pages {
		if _, ambiguous := p.PageProps["disambiguation"]; ambiguous {
			continue
		}
		content := ""
		if len(p.Revisions) > 0 {
			content = p.Revisions[0].Slots.Main.Content
		}
		name, fields := infobox(content)
		m := libraryMatch{Source: "Wikipedia", Title: strings.TrimSpace(parenthetical.ReplaceAllString(p.Title, "")),
			URL: p.URL, Image: withoutTracking(p.Thumbnail.Source), Description: shorten(p.Extract, 700)}
		for _, key := range kind.creator {
			if m.Creator = listHead(fields[key], 2); m.Creator != "" {
				break
			}
		}
		m.Year = firstYear(p.Description)
		for _, key := range []string{"released", "release_date", "first_aired", "pub_date", "published", "airdate"} {
			if m.Year == 0 {
				m.Year = firstYear(fields[key])
			}
		}
		for _, f := range wikiFields[it.MediaType] {
			m.detail(f.label, listHead(fields[f.key], 4))
		}
		if strings.Contains(name, "episode") || strings.Contains(name, "character") {
			continue // part of a work, not the work
		}
		if slices.ContainsFunc(kind.infobox, func(k string) bool { return strings.HasPrefix(name, k) }) {
			fits = append(fits, m)
		} else if name != "" {
			others = append(others, m)
		}
	}
	if len(fits) > 0 {
		return fits, nil
	}
	return others, nil
}

// withoutTracking drops utm_ parameters from a link.
func withoutTracking(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.RawQuery == "" {
		return link
	}
	q := u.Query()
	for key := range q {
		if strings.HasPrefix(key, "utm_") {
			q.Del(key)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

var parenthetical = regexp.MustCompile(`\s*\([^)]*\)$`)

// listHead keeps the first n items of a comma-separated list.
func listHead(s string, n int) string {
	items := strings.Split(s, ", ")
	if len(items) > n {
		return strings.Join(items[:n], ", ") + ", …"
	}
	return s
}

// shorten trims text to about n bytes, ending on a sentence when it can.
func shorten(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	if i := strings.LastIndex(cut, ". "); i > n/3 {
		return cut[:i+1]
	}
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return cut + "…"
}

var (
	tagPattern      = regexp.MustCompile(`<[^>]*>`)
	markdownLink    = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	markdownRefLink = regexp.MustCompile(`\[([^\]]*)\]\[[^\]]*\]`)
)

// plainMarkdown drops emphasis and link targets from Markdown text.
func plainMarkdown(s string) string {
	s = markdownLink.ReplaceAllString(s, "$1")
	s = markdownRefLink.ReplaceAllString(s, "$1")
	return strings.NewReplacer("**", "", "__", "").Replace(s)
}

func stripTags(s string) string {
	return strings.TrimSpace(html.UnescapeString(tagPattern.ReplaceAllString(s, "")))
}

// infobox finds a page's first infobox and returns its type ("film", "video
// game") and its fields as plain text.
func infobox(wikitext string) (string, map[string]string) {
	start := strings.Index(strings.ToLower(wikitext), "{{infobox")
	if start < 0 {
		return "", nil
	}
	// Split the template's parameters on | at the top level, to its closing }}.
	var params []string
	depth, last := 0, start+2
	for i := start; i < len(wikitext)-1; i++ {
		switch wikitext[i : i+2] {
		case "{{", "[[":
			depth++
			i++
			continue
		case "}}", "]]":
			depth--
			if depth == 0 {
				params = append(params, wikitext[last:i])
				i = len(wikitext)
			}
			i++
			continue
		}
		if wikitext[i] == '|' && depth == 1 {
			params = append(params, wikitext[last:i])
			last = i + 1
		}
	}
	if len(params) == 0 {
		return "", nil
	}
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(params[0]), "Infobox")))
	name = strings.TrimSpace(strings.TrimPrefix(name, "infobox"))
	fields := map[string]string{}
	for _, p := range params[1:] {
		key, value, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		if value = wikiText(value); value != "" {
			fields[strings.ToLower(strings.TrimSpace(key))] = value
		}
	}
	return name, fields
}

var (
	wikiComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
	wikiRef      = regexp.MustCompile(`(?s)<ref[^>/]*/>|<ref[^>]*>.*?</ref>`)
	wikiBreak    = regexp.MustCompile(`(?i)<br\s*/?>`)
	infoboxLink  = regexp.MustCompile(`\[\[(?:[^\]|]*\|)?([^\]|]*)\]\]`)
	wikiTemplate = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
	wikiSpaces   = regexp.MustCompile(`[ \t]+`)
)

// wikiText turns an infobox value into a plain, comma-separated string.
func wikiText(s string) string {
	s = wikiComment.ReplaceAllString(s, "")
	s = wikiRef.ReplaceAllString(s, "")
	s = wikiBreak.ReplaceAllString(s, "\n")
	s = infoboxLink.ReplaceAllString(s, "$1")
	for range 5 { // innermost templates first
		next := wikiTemplate.ReplaceAllStringFunc(s, func(t string) string {
			parts := strings.Split(t[2:len(t)-2], "|")
			name := strings.ToLower(strings.TrimSpace(parts[0]))
			var args []string
			for _, a := range parts[1:] {
				if a = strings.TrimSpace(a); a != "" && !strings.Contains(a, "=") {
					args = append(args, a)
				}
			}
			switch {
			case slices.Contains([]string{"plainlist", "plain list", "ubl", "unbulleted list", "hlist", "flatlist", "flat list", "collapsible list", "nowrap", "nobr", "small", "based on"}, name):
				return strings.Join(args, "\n")
			case strings.Contains(name, "date"):
				for _, a := range args {
					if firstYear(a) > 0 {
						return strconv.Itoa(firstYear(a))
					}
				}
			case name == "video game release" || name == "vgrelease":
				var dates []string
				for i := 1; i < len(args); i += 2 {
					dates = append(dates, args[i])
				}
				return strings.Join(dates, "\n")
			}
			return ""
		})
		if next == s {
			break
		}
		s = next
	}
	s = tagPattern.ReplaceAllString(s, "")
	s = strings.NewReplacer("'''", "", "''", "", "&nbsp;", " ").Replace(html.UnescapeString(s))
	var items []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "*#"))
		if line = wikiSpaces.ReplaceAllString(line, " "); line != "" {
			items = append(items, line)
		}
	}
	return strings.Join(items, ", ")
}
