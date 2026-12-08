package main

import (
	"math"
	"net/url"
	"strings"
	"time"
)

const dailyMetricsTable = "core.daily_metrics"

// healthMetrics are the core.daily_metrics keys the dashboard reads.
var healthMetrics = []string{
	"weight_kg", "steps", "hrv_ms", "resting_hr",
	"protein_g", "carbs_g", "fat_g", "fiber_g", "sugar_g", "sodium_mg", "water_ml",
}

// healthHistoryDays is how far back the dashboard loads; every range is a slice of it.
const healthHistoryDays = 365

type dailyMetric struct {
	Date   string  `json:"metric_date"`
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
	Source string  `json:"source"`
}

// sourceRank settles a day when two sources log the same metric, such as
// steps from both the iPhone and the Fitbit Air: the Air is worn day and
// night, so its google_health numbers win.
func sourceRank(source string) int {
	if source == airSource {
		return 1
	}
	return 0
}

// put records a row unless the day already holds a better-ranked source's value.
func (d healthData) put(sources map[string]string, r dailyMetric) {
	key := r.Metric + "|" + r.Date
	if prev, ok := sources[key]; ok && sourceRank(prev) > sourceRank(r.Source) {
		return
	}
	sources[key] = r.Source
	if d[r.Metric] == nil {
		d[r.Metric] = map[string]float64{}
	}
	d[r.Metric][r.Date] = r.Value
}

// healthData maps metric -> date (YYYY-MM-DD) -> value.
type healthData map[string]map[string]float64

type healthLoaded struct {
	data healthData
	at   time.Time
	err  error
}

func (c *client) loadHealth(today time.Time) healthLoaded {
	since := today.AddDate(0, 0, -(healthHistoryDays - 1)).Format(time.DateOnly)
	filters := url.Values{
		// person_id null is the account owner; other people's metrics stay out of this view.
		"person_id":   {"is.null"},
		"metric":      {"in.(" + strings.Join(healthMetrics, ",") + ")"},
		"metric_date": {"gte." + since},
	}
	rows, err := listRows[dailyMetric](c, dailyMetricsTable, "metric_date,metric,value,source", "metric_date.asc,metric.asc,id.asc", filters)
	if err != nil {
		return healthLoaded{err: err}
	}
	data, sources := healthData{}, map[string]string{}
	for _, r := range rows {
		data.put(sources, r)
	}
	return healthLoaded{data: data, at: time.Now()}
}

// daily returns one value per day ending at today, NaN where nothing was logged.
func (d healthData) daily(metric string, today time.Time, days int) []float64 {
	values := make([]float64, days)
	for i := range values {
		date := today.AddDate(0, 0, i-days+1).Format(time.DateOnly)
		if v, ok := d[metric][date]; ok {
			values[i] = v
		} else {
			values[i] = math.NaN()
		}
	}
	return values
}

// latest returns the most recent logged value at or before today, and its date.
func (d healthData) latest(metric string, today time.Time) (float64, string, bool) {
	for i := range healthHistoryDays {
		date := today.AddDate(0, 0, -i).Format(time.DateOnly)
		if v, ok := d[metric][date]; ok {
			return v, date, true
		}
	}
	return 0, "", false
}

// latestNutritionDay is the newest date with any macro logged.
func (d healthData) latestNutritionDay(today time.Time) string {
	best := ""
	for _, m := range []string{"protein_g", "carbs_g", "fat_g"} {
		if _, date, ok := d.latest(m, today); ok && date > best {
			best = date
		}
	}
	return best
}

func stats(values []float64) (avg, first, last float64, n int) {
	first, last = math.NaN(), math.NaN()
	sum := 0.0
	for _, v := range values {
		if math.IsNaN(v) {
			continue
		}
		if n == 0 {
			first = v
		}
		last = v
		sum += v
		n++
	}
	if n == 0 {
		return math.NaN(), first, last, 0
	}
	return sum / float64(n), first, last, n
}

// rollingMean averages each day with the logged days in the window before it.
func rollingMean(values []float64, window int) []float64 {
	out := make([]float64, len(values))
	for i := range values {
		avg, _, _, n := stats(values[max(0, i-window+1) : i+1])
		out[i] = avg
		if n == 0 {
			out[i] = math.NaN()
		}
	}
	return out
}

// resample averages values into n equal buckets, ignoring NaN.
func resample(values []float64, n int) []float64 {
	if n <= 0 || len(values) <= n {
		return values
	}
	out := make([]float64, n)
	for i := range out {
		lo, hi := i*len(values)/n, (i+1)*len(values)/n
		out[i], _, _, _ = stats(values[lo:max(hi, lo+1)])
	}
	return out
}

// estimatedKcal uses 4/4/9 kcal per gram for protein, carbs and fat.
func estimatedKcal(protein, carbs, fat float64) float64 {
	return protein*4 + carbs*4 + fat*9
}
