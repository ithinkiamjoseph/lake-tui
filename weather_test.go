package main

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestCalendarShowsSelectedDayWeather(t *testing.T) {
	today := dateOf(time.Now())
	var forecasts atomic.Int32
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if resp, ok := weatherFixture(r, today); ok {
			if r.URL.Host == "api.open-meteo.com" {
				forecasts.Add(1)
			}
			return resp, nil
		}
		return response(200, `[]`)
	})
	m := newCalendar(c)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	settle(t, m, m.Init())
	if view := m.View(); !strings.Contains(view, "Partly cloudy · 52° now · 60° / 36° · 40% rain (0.3 in)") {
		t.Fatalf("today's weather missing:\n%s", view)
	}

	// h selects yesterday: the rain that fell, no current conditions, no new request.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	if m.weather != nil {
		t.Fatal("the previous day's weather stayed up while loading")
	}
	settle(t, m, cmd)
	view := m.View()
	if !strings.Contains(view, "Light rain · 56° / 40° · 0.42 in rain · sun 7:24am–5:26pm") || strings.Contains(view, "now") {
		t.Fatalf("yesterday's weather wrong:\n%s", view)
	}
	if n := forecasts.Load(); n != 1 {
		t.Fatalf("forecast fetched %d times, want 1 (cached)", n)
	}

	// A day with no data in range shows nothing rather than an error.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	settle(t, m, cmd)
	if strings.Contains(m.View(), "Weather") {
		t.Fatalf("a day without data shows a weather error:\n%s", m.View())
	}
}

func TestWeatherArchiveAndLimits(t *testing.T) {
	today := dateOf(time.Now())
	old := today.AddDate(-1, 0, 0)
	var archived string
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "archive-api.open-meteo.com" {
			q := r.URL.Query()
			archived = q.Get("start_date") + ".." + q.Get("end_date")
			return response(200, `{"daily":{"time":["`+old.Format(time.DateOnly)+`"],"weather_code":[73],
				"temperature_2m_max":[31],"temperature_2m_min":[20],"precipitation_sum":[0.8],"sunrise":[null],"sunset":[null]}}`)
		}
		resp, _ := weatherFixture(r, today)
		return resp, nil
	})
	got := c.weatherFor(old)
	first := time.Date(old.Year(), old.Month(), 1, 0, 0, 0, 0, time.Local)
	if want := first.Format(time.DateOnly) + ".." + first.AddDate(0, 1, -1).Format(time.DateOnly); archived != want {
		t.Fatalf("archive asked for %s, want %s", archived, want)
	}
	if line := weatherLine(&got); !strings.Contains(line, "Snow · 31° / 20° · 0.8 in rain") || strings.Contains(line, "sun") {
		t.Fatalf("archive day line = %q", line)
	}

	// Beyond the 16-day forecast there's nothing to show and nothing to fetch.
	if far := c.weatherFor(today.AddDate(0, 0, 30)); far.w != nil || far.err != nil || weatherLine(&far) != "" {
		t.Fatalf("far future = %+v", far)
	}
}

func TestWeatherFailureIsShownAndRetriedLater(t *testing.T) {
	t.Setenv("LAKE_WEATHER_ZIP", "00000")
	calls := 0
	c := testClient(func(r *http.Request) (*http.Response, error) {
		calls++
		return response(404, `{}`)
	})
	got := c.weatherFor(time.Now())
	if line := weatherLine(&got); !strings.Contains(line, "Weather unavailable · find zip 00000") {
		t.Fatalf("failure line = %q", line)
	}
	c.weatherFor(time.Now())
	if calls != 1 {
		t.Fatalf("failed fetch retried immediately: %d calls", calls)
	}
}
