package main

import (
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestHealthLoadQueriesOwnerMetrics(t *testing.T) {
	today := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	c := testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.URL.Path != "/rest/v1/daily_metrics" || r.Header.Get("Accept-Profile") != "core" ||
			q.Get("person_id") != "is.null" || q.Get("deleted_at") != "is.null" ||
			q.Get("metric_date") != "gte.2025-12-02" || !strings.Contains(q.Get("metric"), "hrv_ms") {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return response(200, `[{"metric_date":"2026-11-30","metric":"weight_kg","value":80.5},
			{"metric_date":"2026-12-01","metric":"steps","value":12000}]`)
	})
	loaded := c.loadHealth(today)
	if loaded.err != nil {
		t.Fatal(loaded.err)
	}
	if v, date, ok := loaded.data.latest("weight_kg", today); !ok || v != 80.5 || date != "2026-11-30" {
		t.Fatalf("latest weight = %v %v %v", v, date, ok)
	}
	if steps := loaded.data.daily("steps", today, 3); !math.IsNaN(steps[0]) || steps[2] != 12000 {
		t.Fatalf("daily steps = %v", steps)
	}
}

func TestHealthHelpers(t *testing.T) {
	nan := math.NaN()
	if got := rollingMean([]float64{2, nan, 4, 6}, 2); got[1] != 2 || got[2] != 4 || got[3] != 5 {
		t.Fatalf("rollingMean = %v", got)
	}
	if got := resample([]float64{1, 3, nan, 5}, 2); got[0] != 2 || got[1] != 5 {
		t.Fatalf("resample = %v", got)
	}
	if commas(1234567) != "1,234,567" || commas(-1200) != "-1,200" || commas(12) != "12" {
		t.Fatal("commas formatting")
	}
	if estimatedKcal(100, 200, 50) != 1650 {
		t.Fatal("kcal estimate")
	}
	l := newDotLayer(2, 4)
	l.line(0, 0, 1, 3)
	if l.cell(0, 0) == 0 {
		t.Fatal("line drew nothing")
	}
}

func TestHealthDashboardRendersAndFits(t *testing.T) {
	today := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	data := healthData{}
	for i := range 365 {
		date := today.AddDate(0, 0, -i).Format(time.DateOnly)
		put := func(metric string, v float64) {
			if data[metric] == nil {
				data[metric] = map[string]float64{}
			}
			data[metric][date] = v
		}
		put("steps", float64(6000+(i*733)%8000))
		put("hrv_ms", 30+float64(i%9))
		if i%3 == 0 {
			put("weight_kg", 85-float64(i)/100)
		}
		if i%4 == 1 {
			put("protein_g", 90)
			put("carbs_g", 150)
			put("fat_g", 60)
		}
	}
	for _, size := range [][2]int{{140, 44}, {80, 40}, {50, 16}} {
		for r := range healthRanges {
			m := &healthModel{now: func() time.Time { return today }, pounds: true}
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m.Update(healthLoaded{data: data, at: today})
			m.rangeIdx = r
			view := m.View()
			lines := strings.Split(view, "\n")
			if len(lines) != size[1] {
				t.Fatalf("%v %s: %d lines, want %d", size, healthRanges[r].label, len(lines), size[1])
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > size[0] {
					t.Fatalf("%v line %d is %d wide: %q", size, i, w, ansi.Strip(line))
				}
			}
			plain := ansi.Strip(view)
			for _, want := range []string{"WEIGHT", "STEPS", "HRV", "NUTRITION"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("%v missing %s", size, want)
				}
			}
		}
	}
	m := &healthModel{now: func() time.Time { return today }, pounds: true}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 44})
	m.Update(healthLoaded{data: data, at: today})
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, fmt.Sprintf("%.1f lb", 85*2.20462)) || !strings.Contains(plain, "≈ 1,500 kcal") {
		t.Fatalf("headline stats missing:\n%s", plain)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u")})
	if !strings.Contains(ansi.Strip(m.View()), "85.0 kg") {
		t.Fatal("unit toggle did not switch to kg")
	}
}
