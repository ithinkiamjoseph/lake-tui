package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const esvAPI = "https://api.esv.org/v3/passage/text/"
const esvSource = "https://www.esv.org/"

// This response is display text. It never becomes a biblePassage or a bibleStudy.
type esvReading struct {
	reference string
	text      string
}

func fetchESVReading(httpClient *http.Client, endpoint, key, reference string) (esvReading, error) {
	query := url.Values{
		"q":                          {reference},
		"include-passage-references": {"false"},
		"include-copyright":          {"true"},
		"include-short-copyright":    {"false"},
	}
	req, err := http.NewRequest(http.MethodGet, endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return esvReading{}, err
	}
	req.Header.Set("Authorization", "Token "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return esvReading{}, fmt.Errorf("look up ESV: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return esvReading{}, errors.New("Crossway rejected LAKE_ESV_API_KEY")
	case http.StatusTooManyRequests:
		return esvReading{}, errors.New("Crossway rate limit reached. Try again later")
	default:
		return esvReading{}, fmt.Errorf("Crossway returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Canonical string   `json:"canonical"`
		Passages  []string `json:"passages"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return esvReading{}, fmt.Errorf("read ESV passage: %w", err)
	}
	text := strings.TrimSpace(strings.Join(result.Passages, "\n\n"))
	if strings.TrimSpace(result.Canonical) == "" || text == "" {
		return esvReading{}, fmt.Errorf("Crossway did not find ESV text for %s", reference)
	}
	return esvReading{reference: result.Canonical, text: text}, nil
}
