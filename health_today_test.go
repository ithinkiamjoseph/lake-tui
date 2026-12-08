package main

import (
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestHealthTodayLoadsAirAndReadiness(t *testing.T) {
	today := time.Date(2026, 12, 7, 23, 0, 0, 0, time.Local)
	sawView := false
	c := testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Header.Get("Accept-Profile") != "core" || q.Get("person_id") != "is.null" || q.Get("metric_date") != "gte.2026-08-10" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		switch r.URL.Path {
		case "/rest/v1/daily_metrics":
			if q.Get("source") != "eq.google_health" || q.Get("deleted_at") != "is.null" ||
				!strings.Contains(q.Get("metric"), "hrv_rmssd_ms") || !strings.Contains(q.Get("select"), "metadata") {
				t.Fatalf("unexpected metrics request %s", r.URL)
			}
			return response(200, `[
				{"metric_date":"2026-12-07","metric":"sleep_hours","value":5.48,"updated_at":"2026-12-07T12:00:00Z",
				 "metadata":{"start":"2026-12-07T05:55:00Z","end":"2026-12-07T11:28:00Z","main_sleep":true}},
				{"metric_date":"2026-12-07","metric":"steps","value":4223,"updated_at":"2026-12-08T04:20:00Z","metadata":null}]`)
		case "/rest/v1/v_daily_readiness":
			sawView = true
			if q.Has("deleted_at") {
				t.Fatalf("the view has no deleted_at: %s", r.URL)
			}
			return response(200, `[{"metric_date":"2026-12-07","readiness":51,"label":"Steady","hrv_score":36,"rhr_score":31,
				"sleep_score":73,"temp_score":100,"baseline_days":7}]`)
		}
		t.Fatalf("unexpected path %s", r.URL.Path)
		return nil, nil
	})
	loaded := c.loadHealthToday(today)
	if loaded.err != nil || !sawView {
		t.Fatalf("err %v, view read %v", loaded.err, sawView)
	}
	d := loaded.data
	if d.value("steps", "2026-12-07") != 4223 || d.meta["sleep_hours"]["2026-12-07"].Start != "2026-12-07T05:55:00Z" {
		t.Fatalf("values %v meta %v", d.values, d.meta)
	}
	if !d.lastNew.Equal(time.Date(2026, 12, 8, 4, 20, 0, 0, time.UTC)) {
		t.Fatalf("lastNew = %v", d.lastNew)
	}
	r := d.readiness["2026-12-07"]
	if readinessText(&r) != "51 Steady" || *r.Baseline != 7 {
		t.Fatalf("readiness = %+v", r)
	}
}

func TestHealthTodayKeepsDataWhenScoreFails(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/rest/v1/v_daily_readiness" {
			return response(404, `{"message":"relation does not exist"}`)
		}
		return response(200, `[{"metric_date":"2026-12-07","metric":"steps","value":10}]`)
	})
	loaded := c.loadHealthToday(time.Date(2026, 12, 7, 9, 0, 0, 0, time.Local))
	if loaded.err != nil || loaded.data.readinessErr == "" || loaded.data.value("steps", "2026-12-07") != 10 {
		t.Fatalf("loaded = %+v", loaded)
	}
}

func TestReadinessHelpers(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, tc := range []struct {
		r    readinessDay
		want string
	}{
		{readinessDay{HRV: f(36), RHR: f(31), Sleep: f(73), Temp: f(100)}, "Held back by low HRV, a high resting HR and short sleep."},
		{readinessDay{HRV: f(80), RHR: f(70), Sleep: f(97), Temp: f(100)}, "Helped by strong HRV, a low resting HR and a full night's sleep."},
		{readinessDay{HRV: f(80), RHR: f(50), Sleep: f(85), Temp: f(40)}, "Held back by skin temp off your baseline. Helped by strong HRV."},
		{readinessDay{HRV: f(55), RHR: f(55), Sleep: f(85)}, "Everything is near your usual."},
	} {
		if got := readinessWhy(tc.r); got != tc.want {
			t.Errorf("readinessWhy = %q, want %q", got, tc.want)
		}
	}
	if readinessText(nil) != "" || readinessText(&readinessDay{}) != "" {
		t.Fatal("readinessText without a score")
	}
	for _, n := range []int{0, 7, 51, 100} {
		rows := bigDigits(n)
		for _, row := range rows {
			if lipgloss.Width(row) != lipgloss.Width(rows[0]) || row == "" {
				t.Fatalf("bigDigits(%d) rows %q", n, rows)
			}
		}
	}
	if hoursMinutes(5.48) != "5h 29m" || hoursMinutes(0.5) != "30m" {
		t.Fatalf("hoursMinutes = %q %q", hoursMinutes(5.48), hoursMinutes(0.5))
	}
	if got := flow([]string{"aaaa", "bbbb", "cc"}, "  ", 10); len(got) != 2 || got[0] != "aaaa  bbbb" || got[1] != "cc" {
		t.Fatalf("flow = %q", got)
	}
	if got := ansi.Strip(recent([]float64{math.NaN(), math.NaN(), 1, 2}, 4, muted)); got != "  ▁█" {
		t.Fatalf("recent = %q", got)
	}
}

func TestAirUsualNeedsThreeNightsAndUsesGeometricHRV(t *testing.T) {
	d := airData{values: healthData{"hrv_rmssd_ms": {}, "resting_hr": {}}}
	d.values["hrv_rmssd_ms"]["2026-12-05"], d.values["hrv_rmssd_ms"]["2026-12-06"] = 20, 80
	d.values["hrv_rmssd_ms"]["2026-12-07"] = 999 // the day itself isn't part of its usual
	if !math.IsNaN(d.usual("hrv_rmssd_ms", "2026-12-07")) {
		t.Fatal("usual from two nights")
	}
	d.values["hrv_rmssd_ms"]["2026-12-04"] = 40
	if got := d.usual("hrv_rmssd_ms", "2026-12-07"); math.Abs(got-40) > 0.01 {
		t.Fatalf("geometric usual = %v, want 40", got)
	}
	for i, v := range []float64{60, 70, 80} {
		d.values["resting_hr"][time.Date(2026, 12, 4+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)] = v
	}
	if got := d.usual("resting_hr", "2026-12-07"); got != 70 {
		t.Fatalf("usual = %v", got)
	}
}

// airFixture is 40 days of Air data ending on today, scored from the 8th night on.
func airFixture(today time.Time) airData {
	d := airData{values: healthData{}, meta: map[string]map[string]airMeta{}, readiness: map[string]readinessDay{},
		lastNew: today.Add(-20 * time.Minute)}
	put := func(metric, date string, v float64) {
		if d.values[metric] == nil {
			d.values[metric], d.meta[metric] = map[string]float64{}, map[string]airMeta{}
		}
		d.values[metric][date] = v
	}
	f := func(v float64) *float64 { return &v }
	for i := range 40 {
		date := today.AddDate(0, 0, -i).Format(time.DateOnly)
		put("hrv_rmssd_ms", date, 20+float64(i%9))
		put("resting_hr", date, 78+float64(i%5))
		put("sleep_hours", date, 5+float64(i%4)*0.8)
		put("sleep_deep_min", date, 80)
		put("sleep_rem_min", date, 60)
		put("sleep_light_min", date, 180)
		put("sleep_awake_min", date, 10)
		put("spo2_pct", date, 97)
		put("respiratory_rate", date, 12.4)
		put("skin_temp_delta_c", date, 0.2)
		put("steps", date, 3000+float64(i*517%6000))
		put("active_zone_minutes", date, 12)
		put("total_calories_kcal", date, 2500)
		put("hr_avg_bpm", date, 90)
		d.meta["sleep_hours"][date] = airMeta{Start: date + "T05:00:00Z", End: date + "T11:00:00Z"}
		d.meta["active_zone_minutes"][date] = airMeta{FatBurn: f(8), Cardio: f(2), Peak: f(0)}
		d.meta["spo2_pct"][date] = airMeta{Lower: f(94), Upper: f(99)}
		d.meta["hr_avg_bpm"][date] = airMeta{MinBPM: f(60), MaxBPM: f(140)}
		if i < 33 {
			label := []string{"Ready", "Steady", "Easy"}[i%3]
			d.readiness[date] = readinessDay{Date: date, Readiness: f(40 + float64(i%5)*10), Label: &label,
				HRV: f(50), RHR: f(40), Sleep: f(90), Temp: f(100), Baseline: f(30)}
		}
	}
	return d
}

func newTodayPage(today time.Time, w, h int, data airData) *healthModel {
	m := newHealth(nil)
	m.now = func() time.Time { return today }
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.Update(healthTodayLoaded{data: data, at: today})
	return m
}

func TestHealthTodayRendersAndFits(t *testing.T) {
	today := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	data := airFixture(today)
	for _, size := range [][2]int{{140, 44}, {100, 32}, {80, 40}, {60, 20}, {50, 16}} {
		for _, offset := range []int{0, -1, -20} {
			m := newTodayPage(today, size[0], size[1], data)
			m.dayOffset = offset
			view := m.View()
			lines := strings.Split(view, "\n")
			if len(lines) != size[1] {
				t.Fatalf("%v day %d: %d lines, want %d", size, offset, len(lines), size[1])
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > size[0] {
					t.Fatalf("%v day %d line %d is %d wide: %q", size, offset, i, w, ansi.Strip(line))
				}
			}
			plain := ansi.Strip(view)
			for _, want := range []string{"READINESS", "SLEEP", "VITALS", "ACTIVITY", "[Today]"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("%v day %d missing %s:\n%s", size, offset, want, plain)
				}
			}
		}
	}
	plain := ansi.Strip(newTodayPage(today, 140, 44, data).View())
	for _, want := range []string{"READY", "5h 00m asleep of 7h 30m", " → ", "14 nights of HRV",
		"14 days of steps", "fat burn 8 · cardio 2 · peak 0", "range 94–99%", "Air data last changed 2:40 PM"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
}

func TestHealthTodayWithoutAScore(t *testing.T) {
	today := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	f := func(v float64) *float64 { return &v }
	key := today.Format(time.DateOnly)
	for _, tc := range []struct {
		name string
		edit func(*airData)
		want []string
	}{
		{"learning", func(d *airData) {
			d.readiness = map[string]readinessDay{key: {Date: key, Baseline: f(4)}}
		}, []string{"Learning your usual", "4 of 7 nights"}},
		{"not yet", func(d *airData) { delete(d.readiness, key) }, []string{"No score yet today", "yesterday: "}},
		{"error", func(d *airData) {
			d.readiness, d.readinessErr = map[string]readinessDay{}, "relation does not exist"
		}, []string{"The score didn't load: relation does not exist"}},
	} {
		data := airFixture(today)
		tc.edit(&data)
		plain := ansi.Strip(newTodayPage(today, 100, 32, data).View())
		for _, want := range tc.want {
			if !strings.Contains(plain, want) {
				t.Fatalf("%s: missing %q:\n%s", tc.name, want, plain)
			}
		}
	}
}

func TestHealthTodayStaleDataWarns(t *testing.T) {
	today := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	data := airFixture(today)
	data.lastNew = today.Add(-5 * time.Hour)
	plain := ansi.Strip(newTodayPage(today, 140, 44, data).View())
	if !strings.Contains(plain, "No new Air data since Mon 10:00 AM") {
		t.Fatalf("no stale warning:\n%s", plain)
	}
}

func TestHealthTodayKeys(t *testing.T) {
	today := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	m := newTodayPage(today, 100, 32, airFixture(today))
	press := func(k string) {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		switch k {
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "left":
			msg = tea.KeyMsg{Type: tea.KeyLeft}
		case "right":
			msg = tea.KeyMsg{Type: tea.KeyRight}
		}
		m.Update(msg)
	}
	press("right")
	if m.dayOffset != 0 {
		t.Fatal("moved past today")
	}
	press("left")
	press("left")
	if m.dayOffset != -2 || !strings.Contains(ansi.Strip(m.View()), "READINESS Sat") {
		t.Fatalf("offset %d:\n%s", m.dayOffset, ansi.Strip(m.View()))
	}
	press("t")
	if m.dayOffset != 0 {
		t.Fatal("t didn't come back to today")
	}
	press("tab")
	if m.todayPage || !strings.Contains(ansi.Strip(m.View()), "Today │") {
		t.Fatal("tab didn't switch to trends")
	}
	press("tab")
	if !m.todayPage {
		t.Fatal("tab didn't switch back")
	}
	press("3")
	if m.todayPage || m.rangeIdx != 2 {
		t.Fatalf("3 left todayPage=%v range=%d", m.todayPage, m.rangeIdx)
	}
}

func TestHealthTickIgnoresStaleTimers(t *testing.T) {
	m := newHealth(nil)
	m.airBusy = false
	if _, cmd := m.Update(healthTick{gen: m.tickGen + 1}); cmd != nil || m.airBusy {
		t.Fatal("a stale tick reloaded")
	}
	if _, cmd := m.Update(healthTick{gen: m.tickGen}); cmd == nil || !m.airBusy {
		t.Fatal("the live tick didn't reload")
	}
}

func TestHealthPrefersTheAirOverAppleHealth(t *testing.T) {
	for _, body := range []string{
		`[{"metric_date":"2026-12-07","metric":"steps","value":4223,"source":"google_health"},
		  {"metric_date":"2026-12-07","metric":"steps","value":3900,"source":"apple_health"}]`,
		`[{"metric_date":"2026-12-07","metric":"steps","value":3900,"source":"apple_health"},
		  {"metric_date":"2026-12-07","metric":"steps","value":4223,"source":"google_health"}]`,
	} {
		c := testClient(func(r *http.Request) (*http.Response, error) {
			if !strings.Contains(r.URL.Query().Get("select"), "source") {
				t.Fatalf("source not selected: %s", r.URL)
			}
			return response(200, body)
		})
		loaded := c.loadHealth(time.Date(2026, 12, 7, 9, 0, 0, 0, time.Local))
		if loaded.err != nil || loaded.data["steps"]["2026-12-07"] != 4223 {
			t.Fatalf("steps = %v, err %v", loaded.data["steps"], loaded.err)
		}
	}
}
