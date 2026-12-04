// SPDX-FileCopyrightText: Copyright (C) 2026  Dinko Korunic
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package output

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/NimbleMarkets/ntcharts/v2/linechart/timeserieslinechart"
	"github.com/dkorunic/iSMC/smc"
)

// histCap is the fewest refreshes the history keeps: 34 minutes at the
// default 2 s, and more samples than any terminal is wide (the chart plots two
// per column).
const histCap = 1024

// histTrim is how many of the oldest samples are dropped at once when the
// history reaches histCap+histTrim, so trimming copies each row once per
// histTrim refreshes rather than on every one.
const histTrim = histCap / 4

// history holds every row's readings over time, keyed by section title and
// description (histKey), aligned with times; NaN marks a missing or text
// reading. It is shared by pointer between model copies and written only in
// Update, on Bubble Tea's single goroutine.
type history struct {
	vals  map[string][]float64
	units map[string]string // unit of the row's last numeric reading
	live  map[string]int    // how many of the row's vals are not NaN
	times []time.Time
}

func newHistory() *history {
	return &history{vals: map[string][]float64{}, units: map[string]string{}, live: map[string]int{}, times: nil}
}

func histKey(title, desc string) string { return title + "\x00" + desc }

// has reports whether the row k has any reading in the history.
func (h *history) has(k string) bool { return h.live[k] > 0 }

// record appends one reading of every row in secs, taken at t; rows not in
// secs are missing at t, so record(nil, t) breaks every line at t. Parked M4
// Pro/Max banks need no filtering here: smc.keepReading already keeps a parked
// 40.0 °C read from replacing a live one, so a row reads 40.0 only when all its
// keys are parked, as the table shows it.
func (h *history) record(secs []section, t time.Time) {
	if len(h.times) == histCap+histTrim {
		h.times = append(h.times[:0], h.times[histTrim:]...)

		for k, s := range h.vals {
			for _, v := range s[:histTrim] {
				if !math.IsNaN(v) {
					h.live[k]--
				}
			}

			h.vals[k] = append(s[:0], s[histTrim:]...)
		}
	}

	h.times = append(h.times, t)

	for k, s := range h.vals {
		h.vals[k] = append(s, math.NaN())
	}

	for _, s := range secs {
		for i, r := range s.rows {
			k := histKey(s.title, r[0])

			old, ok := h.vals[k]
			if !ok {
				// A row seen for the first time is missing in every earlier read.
				old = slices.Repeat([]float64{math.NaN()}, len(h.times))
			}

			h.vals[k] = old

			if v := s.vals[i]; !math.IsNaN(v) {
				old[len(old)-1] = v
				h.units[k] = s.units[i] // one text read must not blank the unit
				h.live[k]++
			}
		}
	}
}

// sparkLen is the fewest readings the Trend column draws, and how many recent
// readings its arrow compares; the view widens the sparkline into spare width.
const sparkLen = 8

// trendWidth is the narrowest Trend column: the sparkline, a space and the arrow.
const trendWidth = sparkLen + 2

var sparkRunes = []rune("▁▂▃▄▅▆▇█")

// minSpan is the smallest range a sparkline or trend arrow resolves per unit,
// so sensor noise (a 0.1 °C wobble) does not draw as a full-height swing.
var minSpan = map[string]float64{"°C": 5, "rpm": 500, "W": 2, "V": 0.5, "A": 0.5, "%": 5}

// spanFor returns minSpan for unit, or 1 for units it does not list.
func spanFor(unit string) float64 {
	if s, ok := minSpan[unit]; ok {
		return s
	}

	return 1
}

// trend renders the last n readings as a sparkline, and an arrow for the
// change across the last sparkLen of them: a wide sparkline shows a longer
// stretch, while the arrow keeps meaning the recent direction. It returns ""
// when the row has no numeric reading.
func trend(vals []float64, unit string, n int) string {
	vals = vals[max(len(vals)-n, 0):]

	lo, hi, first, last := math.Inf(1), math.Inf(-1), math.NaN(), math.NaN()

	for i, v := range vals {
		if math.IsNaN(v) {
			continue
		}

		lo, hi = min(lo, v), max(hi, v)
		if math.IsNaN(first) && i >= len(vals)-sparkLen {
			first = v
		}

		last = v
	}

	if math.IsNaN(first) {
		return "" // nothing recent to show, however long ago a reading was
	}

	// Readings spanning less than the unit's minimum are drawn on that span,
	// their midpoint on a level's centre (4 of 0–7), not on the boundary
	// between two levels, where sensor noise would flicker.
	span, base := hi-lo, lo
	if top := float64(len(sparkRunes) - 1); span < spanFor(unit) {
		span = spanFor(unit)
		base = (lo+hi)/2 - span*math.Ceil(top/2)/top
	}

	var b strings.Builder

	b.WriteString(strings.Repeat(" ", n-len(vals)))

	for _, v := range vals {
		if math.IsNaN(v) {
			b.WriteByte(' ')

			continue
		}

		// Round to the nearest level: truncating would flicker noise that
		// sits on a level boundary.
		i := int(math.Round((v - base) / span * float64(len(sparkRunes)-1)))
		b.WriteRune(sparkRunes[min(max(i, 0), len(sparkRunes)-1)])
	}

	switch d := last - first; {
	case d > spanFor(unit)/5:
		b.WriteString(" ↑")
	case d < -spanFor(unit)/5:
		b.WriteString(" ↓")
	default:
		b.WriteString(" →")
	}

	return b.String()
}

// chartGroup is one plotted line: the maximum of every row whose description
// starts with one of prefixes. The maximum, not the mean, because throttling
// follows the hottest probe and an average of 18 core probes hides it.
type chartGroup struct {
	name     string
	prefixes []string
}

// chartGroups lists each category's groups; a row joins the first that
// matches, so "CPU Super" must precede "CPU". Fans are grouped per fan in
// groupOf; categories not listed (Battery, Hardware) chart only pinned rows.
var chartGroups = map[string][]chartGroup{
	"Temperature": {
		{"CPU Super", []string{"CPU Super"}},
		{"CPU P", []string{"CPU Performance"}},
		{"CPU E", []string{"CPU Efficiency"}},
		{"CPU", []string{"CPU"}},
		{"GPU", []string{"GPU"}},
		{"SoC", []string{"SoC"}},
		{"SSD", []string{"SSD", "NAND"}},
		{"Battery", []string{"Battery"}},
	},
	"Power": {
		{"System", []string{"System Total"}},
		{"DC In", []string{"DC In"}},
		{"CPU", []string{"CPU"}},
		{"GPU", []string{"GPU"}},
	},
	// Rails differ by an order of magnitude (12 V in, ~1 V core), so a low
	// rail sits flat beside DC In on the shared axis; pinning it alone fits
	// the axis to it. PMU buck/LDO rails are the Apple Silicon HID sensors.
	"Voltage": {
		{"DC In", []string{"DC In"}},
		{"Battery", []string{"Battery"}},
		{"CPU Core", []string{"CPU Core"}},
		{"GPU", []string{"GPU"}},
		{"Memory", []string{"Memory"}},
		{"PMU buck", []string{"PMU vbuck"}},
		{"PMU LDO", []string{"PMU vldo"}},
	},
	"Current": {
		{"DC In", []string{"Mainboard S0 Rail (DC In)", "DC In"}},
		{"Battery", []string{"Battery", "Discrete Battery"}},
		{"CPU", []string{"CPU"}},
		{"GPU", []string{"GPU"}},
		{"Memory", []string{"Memory"}},
		{"PMU buck", []string{"PMU ibuck"}},
		{"PMU LDO", []string{"PMU ildo"}},
	},
}

// groupOf returns the chart group of the row desc in the category title.
func groupOf(title, desc string) (string, bool) {
	if title == "Fans" {
		fan, ok := strings.CutSuffix(desc, " Current Speed")

		return fan, ok
	}

	for _, g := range chartGroups[title] {
		for _, p := range g.prefixes {
			if strings.HasPrefix(desc, p) {
				return g.name, true
			}
		}
	}

	return "", false
}

// series is one line of the chart, aligned with history.times.
type series struct {
	name string
	unit string
	vals []float64
}

// chartable reports whether chartSeries has a line for s, without building
// the lines: the view's layout asks on every key press.
func chartable(h *history, s section, pinned map[string]bool) bool {
	for _, r := range s.rows {
		if k := histKey(s.title, r[0]); h.has(k) {
			if _, ok := groupOf(s.title, r[0]); ok || pinned[k] {
				return true
			}
		}
	}

	return false
}

// chartSeries returns the lines to plot for s: its pinned rows when any of
// them has a reading, else its groups in chartGroups order (fans in row
// order). Rows with no reading in the history are left out, so pinning a text
// row (Thermal Pressure) keeps the groups. Lines in another unit than the
// first, in row order, are left out too, since they share one axis (Battery
// pins mix mV and %); the int counts those.
func chartSeries(h *history, s section, pinned map[string]bool) ([]series, int) {
	var out []series

	for _, r := range s.rows {
		if k := histKey(s.title, r[0]); pinned[k] && h.has(k) {
			out = append(out, series{name: r[0], unit: h.units[k], vals: h.vals[k]})
		}
	}

	if len(out) == 0 {
		byName := map[string]int{}

		for _, r := range s.rows {
			g, ok := groupOf(s.title, r[0])
			if !ok {
				continue
			}

			k := histKey(s.title, r[0])
			if !h.has(k) {
				continue // a text or never-read row must not set the group's unit
			}

			i, seen := byName[g]
			if !seen {
				i = len(out)
				byName[g] = i
				out = append(out, series{name: g, unit: h.units[k], vals: slices.Repeat([]float64{math.NaN()}, len(h.times))})
			}

			for j, v := range h.vals[k] {
				if !math.IsNaN(v) && (math.IsNaN(out[i].vals[j]) || v > out[i].vals[j]) {
					out[i].vals[j] = v
				}
			}
		}

		order := map[string]int{}
		for i, g := range chartGroups[s.title] {
			order[g.name] = i
		}

		slices.SortStableFunc(out, func(a, b series) int { return order[a.name] - order[b.name] })
	}

	if len(out) == 0 {
		return nil, 0
	}

	n := len(out)
	out = slices.DeleteFunc(out, func(l series) bool { return l.unit != out[0].unit })

	return out, n - len(out)
}

// chartColors are the lines' colours; yellow and red are left to the
// temperature reference lines.
var chartColors = []string{"4", "2", "5", "6", "12", "10", "13", "14"}

func lineStyle(i int) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(chartColors[i%len(chartColors)]))
}

// minChartHeight is the chart's smallest height in lines, axis labels
// included; the legend below it takes one more.
const minChartHeight = 9

// yRange returns the chart's value range: the samples on screen, from start,
// widened outward to whole steps of the unit's minimum span (5 °C, 500 rpm,
// 2 W). A fitted range is what makes a few degrees of change visible; the
// rounding keeps it from rescaling until a reading crosses a step.
func yRange(lines []series, start int) (float64, float64) {
	step := spanFor(lines[0].unit)
	lo, hi := math.Inf(1), math.Inf(-1)

	for _, l := range lines {
		for _, v := range l.vals[start:] {
			if !math.IsNaN(v) {
				lo, hi = min(lo, v), max(hi, v)
			}
		}
	}

	if lo > hi {
		return 0, step // no reading on screen: lines skip their empty data sets
	}

	// A tenth of a step of margin keeps a line off the axis at a step boundary.
	lo = math.Floor((lo-step/10)/step) * step
	hi = math.Ceil((hi+step/10)/step) * step

	return lo, hi
}

// minChartWidth is the narrowest terminal the chart is drawn in: below it
// ntcharts leaves no graph columns beside the Y labels.
const minChartWidth = 20

// renderChart draws lines over the last two samples per column of history as
// a braille time-series chart width columns wide, with the legend below it:
// each line's colour, name and latest reading, and how many lines in another
// unit were hidden.
func renderChart(h *history, lines []series, hidden, width, height int) string {
	c := timeserieslinechart.New(width, height,
		timeserieslinechart.WithXYSteps(4, 2),
		timeserieslinechart.WithAxesStyles(borderStyle, helpStyle),
		timeserieslinechart.WithXLabelFormatter(func(_ int, v float64) string {
			return time.UnixMilli(int64(math.Round(v * 1e3))).Format("15:04:05")
		}),
		timeserieslinechart.WithYLabelFormatter(func(_ int, v float64) string { return yLabel(v) }),
	)

	// Fixed ranges: the chart must not grow them as it auto-adjusts by default.
	start := max(len(h.times)-2*c.GraphWidth(), 0)
	lo, hi := yRange(lines, start)
	t0, t1 := h.times[start], h.times[len(h.times)-1]

	if !t1.After(t0) {
		t0 = t1.Add(-time.Second)
	}

	c.SetTimeRange(t0, t1)
	c.SetViewTimeRange(t0, t1)
	c.SetYRange(lo, hi)
	c.SetViewYRange(lo, hi)

	names := make([]string, 0, len(lines)+2)

	if lines[0].unit == smc.TempUnit {
		for _, ref := range []struct {
			v  float64
			st lipgloss.Style
		}{{tempWarm, warmStyle}, {tempHot, hotStyle}} {
			if ref.v <= lo || ref.v >= hi {
				continue // off the fitted range
			}

			n := fmt.Sprintf("\x00ref%.0f", ref.v) // drawn first, so the lines cover it
			c.SetDataSetStyle(n, ref.st)
			c.PushDataSet(n, timeserieslinechart.TimePoint{Time: t0, Value: ref.v})
			c.PushDataSet(n, timeserieslinechart.TimePoint{Time: t1, Value: ref.v})
			names = append(names, n)
		}
	}

	legend := make([]string, 0, len(lines)+1)

	for i, l := range lines {
		// ntcharts joins every point of a data set, so each run of readings is
		// its own data set: a missing sample (a pause, a sensor that skipped a
		// read) breaks the line instead of bridging it. Only runs with points
		// are named, since ntcharts stops drawing at the first empty data set.
		seg, latest := "", math.NaN()

		for j := start; j < len(l.vals); j++ {
			v := l.vals[j]
			if math.IsNaN(v) {
				seg = ""

				continue
			}

			if seg == "" {
				seg = fmt.Sprintf("%s\x00%d", l.name, j)
				c.SetDataSetStyle(seg, lineStyle(i))
				names = append(names, seg)
			}

			c.PushDataSet(seg, timeserieslinechart.TimePoint{Time: h.times[j], Value: v})
			latest = v
		}

		if !math.IsNaN(latest) {
			legend = append(legend, lineStyle(i).Render("━━")+" "+l.name+" "+trimFloat(latest)+" "+l.unit)
		}
	}

	c.DrawBrailleDataSets(names)

	span := t1.Sub(h.times[start]).Round(time.Second)
	note := "last " + span.String()

	if hidden > 0 {
		note += fmt.Sprintf(" · %d in another unit hidden", hidden)
	}

	legend = append(legend, helpStyle.Render(note))

	return lipgloss.JoinVertical(lipgloss.Left, c.View(), strings.Join(legend, "  "))
}

// trimFloat formats a legend reading: none when it is whole (fan rpm), three
// significant digits below 10 (a 0.85 V rail, not "0.8"), else one decimal.
func trimFloat(v float64) string {
	switch {
	case v == math.Trunc(v):
		return fmt.Sprintf("%.0f", v)
	case math.Abs(v) < 10:
		return strconv.FormatFloat(v, 'g', 3, 64)
	default:
		return fmt.Sprintf("%.1f", v)
	}
}

// yLabel formats a Y axis label: whole numbers from 1000 up, where %g would
// switch to an exponent (12000 mV as "1.2e+04"), else four significant digits.
func yLabel(v float64) string {
	if math.Abs(v) >= 1000 {
		return fmt.Sprintf("%.0f", v)
	}

	return fmt.Sprintf("%.4g", v)
}
