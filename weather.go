package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Weather comes from Open-Meteo, an open-source weather API that needs no
// key, for the place a US zip code names (looked up on Zippopotam.us).

const defaultWeatherZip = "30534"

// weatherHosts are the services weather is read from; tests point them elsewhere.
var weatherHosts = struct{ zip, forecast, archive string }{
	"https://api.zippopotam.us/us/",
	"https://api.open-meteo.com/v1/forecast",
	"https://archive-api.open-meteo.com/v1/archive",
}

const (
	weatherPastDays   = 92 // the most the forecast API reaches back
	weatherFutureDays = 16 // the most it reaches ahead, today included
	weatherFresh      = 30 * time.Minute
	weatherRetry      = 2 * time.Minute
)

type dayWeather struct {
	Code             int
	High, Low        float64
	RainChance       int // percent, or -1 when the source has none (past days)
	Rain             float64
	Sunrise, Sunset  time.Time
	hasHigh, hasCode bool
}

type weatherNow struct {
	Temp float64
	Code int
}

type weatherPlace struct {
	Name     string
	Lat, Lon float64
}

// weatherStore caches days by date, each window (the forecast, or one archive
// month) fetched at most once per weatherFresh.
type weatherStore struct {
	mu      sync.Mutex
	place   *weatherPlace
	days    map[string]dayWeather
	now     *weatherNow
	fetched map[string]time.Time
	failed  map[string]time.Time
	lastErr error
}

// weatherLoaded carries one day's weather to a view.
type weatherLoaded struct {
	day   time.Time
	w     *dayWeather // nil when no source covers the day
	now   *weatherNow // current conditions, for today only
	place string
	err   error
}

func weatherZip() string {
	return cmp.Or(strings.TrimSpace(os.Getenv("LAKE_WEATHER_ZIP")), defaultWeatherZip)
}

// getJSON reads JSON from a public API outside Supabase.
func (c *client) getJSON(raw string, out any) error {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "lake-tui/1.0 (personal terminal app)")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned HTTP %d", req.URL.Host, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}

// loadWeather fetches a day's weather in the background.
func loadWeather(api *client, day time.Time) tea.Cmd {
	return func() tea.Msg { return api.weatherFor(day) }
}

func (c *client) weatherFor(day time.Time) weatherLoaded {
	day = dateOf(day)
	today := dateOf(time.Now())
	window, fresh := "forecast", weatherFresh
	switch {
	case !day.Before(today.AddDate(0, 0, weatherFutureDays)):
		return weatherLoaded{day: day} // beyond any forecast
	case day.Before(today.AddDate(0, 0, -weatherPastDays)):
		window, fresh = day.Format("2006-01"), 100*365*24*time.Hour // the past doesn't change
	}

	s := &c.weather
	s.mu.Lock() // held through the fetch, so quick day changes share one request
	defer s.mu.Unlock()
	if s.days == nil {
		s.days, s.fetched, s.failed = map[string]dayWeather{}, map[string]time.Time{}, map[string]time.Time{}
	}
	var err error
	if time.Since(s.fetched[window]) > fresh {
		if time.Since(s.failed[window]) < weatherRetry {
			err = s.lastErr
		} else if err = s.fetch(c, window, today); err != nil {
			s.failed[window], s.lastErr = time.Now(), err
		} else {
			s.fetched[window] = time.Now()
		}
	}
	loaded := weatherLoaded{day: day, err: err}
	if s.place != nil {
		loaded.place = s.place.Name
	}
	if w, ok := s.days[day.Format(time.DateOnly)]; ok {
		loaded.w, loaded.err = &w, nil
	}
	if day.Equal(today) && s.now != nil {
		now := *s.now
		loaded.now = &now
	}
	return loaded
}

func (s *weatherStore) fetch(c *client, window string, today time.Time) error {
	if s.place == nil {
		var reply struct {
			Places []struct {
				Name  string `json:"place name"`
				State string `json:"state abbreviation"`
				Lat   string `json:"latitude"`
				Lon   string `json:"longitude"`
			} `json:"places"`
		}
		zip := weatherZip()
		if err := c.getJSON(weatherHosts.zip+url.PathEscape(zip), &reply); err != nil {
			return fmt.Errorf("find zip %s: %w", zip, err)
		}
		if len(reply.Places) == 0 {
			return fmt.Errorf("zip %s not found", zip)
		}
		p := reply.Places[0]
		lat, errLat := strconv.ParseFloat(p.Lat, 64)
		lon, errLon := strconv.ParseFloat(p.Lon, 64)
		if errLat != nil || errLon != nil {
			return fmt.Errorf("zip %s has no coordinates", zip)
		}
		s.place = &weatherPlace{strings.TrimSuffix(p.Name+", "+p.State, ", "), lat, lon}
	}
	query := url.Values{
		"latitude": {strconv.FormatFloat(s.place.Lat, 'f', 4, 64)}, "longitude": {strconv.FormatFloat(s.place.Lon, 'f', 4, 64)},
		"daily":            {"weather_code,temperature_2m_max,temperature_2m_min,precipitation_sum,sunrise,sunset"},
		"temperature_unit": {"fahrenheit"}, "precipitation_unit": {"inch"}, "timezone": {"auto"},
	}
	endpoint := weatherHosts.forecast
	if window == "forecast" {
		query.Set("daily", query.Get("daily")+",precipitation_probability_max")
		query.Set("current", "temperature_2m,weather_code")
		query.Set("past_days", strconv.Itoa(weatherPastDays))
		query.Set("forecast_days", strconv.Itoa(weatherFutureDays))
	} else {
		first, err := time.ParseInLocation("2006-01", window, time.Local)
		if err != nil {
			return err
		}
		endpoint = weatherHosts.archive
		query.Set("start_date", first.Format(time.DateOnly))
		query.Set("end_date", first.AddDate(0, 1, -1).Format(time.DateOnly))
	}
	var reply struct {
		Current *struct {
			Temp *float64 `json:"temperature_2m"`
			Code *int     `json:"weather_code"`
		} `json:"current"`
		Daily struct {
			Time       []string   `json:"time"`
			Code       []*int     `json:"weather_code"`
			High       []*float64 `json:"temperature_2m_max"`
			Low        []*float64 `json:"temperature_2m_min"`
			Rain       []*float64 `json:"precipitation_sum"`
			RainChance []*int     `json:"precipitation_probability_max"`
			Sunrise    []string   `json:"sunrise"`
			Sunset     []string   `json:"sunset"`
		} `json:"daily"`
	}
	if err := c.getJSON(endpoint+"?"+query.Encode(), &reply); err != nil {
		return fmt.Errorf("weather: %w", err)
	}
	d := reply.Daily
	if len(d.Time) == 0 {
		return errors.New("weather: no days returned")
	}
	at := func(values []string, i int) time.Time {
		if i >= len(values) {
			return time.Time{}
		}
		t, _ := time.ParseInLocation("2006-01-02T15:04", values[i], time.Local)
		return t
	}
	for i, date := range d.Time {
		w := dayWeather{RainChance: -1, Sunrise: at(d.Sunrise, i), Sunset: at(d.Sunset, i)}
		if i < len(d.Code) && d.Code[i] != nil {
			w.Code, w.hasCode = *d.Code[i], true
		}
		if i < len(d.High) && d.High[i] != nil && i < len(d.Low) && d.Low[i] != nil {
			w.High, w.Low, w.hasHigh = *d.High[i], *d.Low[i], true
		}
		if i < len(d.Rain) && d.Rain[i] != nil {
			w.Rain = *d.Rain[i]
		}
		if i < len(d.RainChance) && d.RainChance[i] != nil {
			w.RainChance = *d.RainChance[i]
		}
		if !w.hasCode && !w.hasHigh {
			continue // not measured yet
		}
		s.days[date] = w
	}
	if window == "forecast" {
		s.now = nil
		if cur := reply.Current; cur != nil && cur.Temp != nil && cur.Code != nil {
			s.now = &weatherNow{*cur.Temp, *cur.Code}
		}
	}
	return nil
}

// weatherKinds describes WMO weather codes with Material Design Nerd Font glyphs.
func weatherKind(code int) (icon, label string) {
	const (
		sunny, partly, cloudy, fog = "\U000F0599", "\U000F0595", "\U000F0590", "\U000F0591"
		rainy, pouring, snowy      = "\U000F0597", "\U000F0596", "\U000F0598"
		sleet, storm               = "\U000F067F", "\U000F0593"
	)
	switch code {
	case 0:
		return sunny, "Clear"
	case 1:
		return sunny, "Mostly clear"
	case 2:
		return partly, "Partly cloudy"
	case 3:
		return cloudy, "Overcast"
	case 45, 48:
		return fog, "Fog"
	case 51, 53, 55:
		return rainy, "Drizzle"
	case 56, 57:
		return sleet, "Freezing drizzle"
	case 61:
		return rainy, "Light rain"
	case 63:
		return rainy, "Rain"
	case 65:
		return pouring, "Heavy rain"
	case 66, 67:
		return sleet, "Freezing rain"
	case 71:
		return snowy, "Light snow"
	case 73, 77:
		return snowy, "Snow"
	case 75:
		return snowy, "Heavy snow"
	case 80:
		return rainy, "Light showers"
	case 81:
		return rainy, "Showers"
	case 82:
		return pouring, "Heavy showers"
	case 85, 86:
		return snowy, "Snow showers"
	case 95:
		return storm, "Thunderstorms"
	case 96, 99:
		return storm, "Thunderstorms and hail"
	}
	return cloudy, "Weather code " + strconv.Itoa(code)
}

// weatherLine summarizes a day's weather on one line, or "" when there's nothing to say.
func weatherLine(l *weatherLoaded) string {
	if l == nil {
		return ""
	}
	if l.w == nil {
		if l.err != nil {
			return muted.Render("Weather unavailable · " + l.err.Error())
		}
		return ""
	}
	w := *l.w
	icon, label := weatherKind(w.Code)
	var parts []string
	if l.now != nil {
		parts = append(parts, fmt.Sprintf("%.0f° now", l.now.Temp))
		icon, label = weatherKind(l.now.Code)
	}
	if w.hasCode {
		parts = append([]string{label}, parts...)
	}
	if w.hasHigh {
		parts = append(parts, fmt.Sprintf("%.0f° / %.0f°", w.High, w.Low))
	}
	// Past days report the rain that fell; today and later, the chance of it.
	past := l.day.Before(dateOf(time.Now()))
	switch {
	case !past && w.RainChance >= 0 && w.Rain >= 0.05:
		parts = append(parts, fmt.Sprintf("%d%% rain (%.2g in)", w.RainChance, w.Rain))
	case !past && w.RainChance >= 0:
		parts = append(parts, fmt.Sprintf("%d%% rain", w.RainChance))
	case w.Rain >= 0.01:
		parts = append(parts, fmt.Sprintf("%.2g in rain", w.Rain))
	default:
		parts = append(parts, "dry")
	}
	if !w.Sunrise.IsZero() && !w.Sunset.IsZero() {
		parts = append(parts, "sun "+clock(w.Sunrise)+"–"+clock(w.Sunset))
	}
	return area.Render(icon+" ") + safeText(strings.Join(parts, " · "))
}
