// SPDX-FileCopyrightText: Copyright (C) 2026  Dinko Korunic
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package output

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/assert"
)

func TestTrend(t *testing.T) {
	nan := math.NaN()

	for _, tc := range []struct {
		want string
		vals []float64
	}{
		{"", nil},
		{"", []float64{nan, nan}},
		{"      ▅▅ →", []float64{50, 50}}, // flat: centred
		{"▅▅▅▅▅▅▅▅ →", []float64{50, 50.1, 50, 50.1, 50, 50, 50, 50.1}}, // noise under the 5 °C span
		{"▁▂▃▄▅▆▇█ ↑", []float64{40, 45, 50, 55, 60, 65, 70, 75}},
		{"      █▁ ↓", []float64{60, 40}},
		{"  ▅ ▅ ▅▅ →", []float64{nan, 50, nan, 50, nan, 50, 50}},
	} {
		got := trend(tc.vals, "°C", sparkLen)
		assert.Equal(t, tc.want, got, "%v", tc.vals)
	}
}

func tempSection(cpuP string) []section {
	return appendSection(nil, "Temperature", map[string]any{
		"CPU Performance Core 1": sensor("Tp01", cpuP),
		"CPU Performance Core 2": sensor("Tp05", "50.0 °C"),
		"CPU Efficiency Core 1":  sensor("Te05", "45.0 °C"),
		"GPU 1":                  sensor("Tg05", "55.0 °C"),
		"Airflow Left":           sensor("TaLP", "30.0 °C"),
	})
}

// A row absent from a read or new to the history is recorded as missing, a
// real 40.0 °C reading is kept (smc.keepReading already drops parked banks),
// and the history never holds more than histCap reads.
func TestHistory_Record(t *testing.T) {
	h := newHistory()
	t0 := time.Unix(1000, 0)

	h.record(appendSection(nil, "Temperature", map[string]any{"CPU": sensor("Tp01", "40.0 °C")}), t0)
	h.record(tempSection("60.0 °C"), t0.Add(time.Second))

	cpu := h.vals[histKey("Temperature", "CPU")]
	assert.InDelta(t, 40.0, cpu[0], 1e-9, "a 40.0 °C reading is a reading")
	assert.True(t, math.IsNaN(cpu[1]), "row absent from a read must be missing")

	gpu := h.vals[histKey("Temperature", "GPU 1")]
	assert.Len(t, gpu, 2)
	assert.True(t, math.IsNaN(gpu[0]), "row new in the second read is padded")
	assert.InDelta(t, 55.0, gpu[1], 1e-9)

	for i := range histCap + histTrim {
		h.record(tempSection("60.0 °C"), t0.Add(time.Duration(i+2)*time.Second))
	}

	// Trimmed once, by histTrim: never below histCap, never above histCap+histTrim.
	assert.Len(t, h.times, histCap+2)

	gpu = h.vals[histKey("Temperature", "GPU 1")]
	assert.Len(t, gpu, len(h.times))

	live := 0

	for _, v := range gpu {
		if !math.IsNaN(v) {
			live++
		}
	}

	assert.Equal(t, live, h.live[histKey("Temperature", "GPU 1")], "live counts the readings kept")
}

// A text read keeps the row's last numeric unit, and record(nil, t) marks
// every row missing at t, which the view uses to break lines across a pause.
func TestHistory_UnitAndGap(t *testing.T) {
	h := newHistory()
	k := histKey("Temperature", "CPU Performance Core 1")

	h.record(tempSection("60.0 °C"), time.Unix(1000, 0))
	h.record(tempSection("n/a"), time.Unix(1001, 0))
	assert.Equal(t, "°C", h.units[k], "a text read must not blank the unit")

	h.record(nil, time.Unix(1002, 0))
	assert.True(t, math.IsNaN(h.vals[k][2]))
	assert.Equal(t, 1, h.live[k])
}

// The cursor stays on its sensor when rows before it come or go.
func TestCursorRow(t *testing.T) {
	old := tempSection("60.0 °C") // Airflow, CPU E, CPU P 1, CPU P 2, GPU
	short := appendSection(nil, "Temperature", map[string]any{
		"CPU Performance Core 2": sensor("Tp05", "50.0 °C"),
		"GPU 1":                  sensor("Tg05", "55.0 °C"),
	})[0]

	assert.Equal(t, "GPU 1", old[0].rows[4][0])
	assert.Equal(t, 1, cursorRow(old[0], 4, short), "follows GPU 1 to its new index")
	assert.Equal(t, 1, cursorRow(old[0], 2, short), "a vanished row keeps the index, clamped")
}

// Pinning a row with no numeric reading keeps the group chart.
func TestChartSeries_TextPin(t *testing.T) {
	h := newHistory()
	secs := appendSection(nil, "Temperature", map[string]any{
		"CPU Performance Core 1": sensor("Tp01", "60.0 °C"),
		"Thermal Pressure":       sensor("", "Nominal"),
	})
	h.record(secs, time.Unix(1000, 0))

	pinned := map[string]bool{histKey("Temperature", "Thermal Pressure"): true}
	lines, _ := chartSeries(h, secs[0], pinned)

	assert.Len(t, lines, 1)
	assert.Equal(t, "CPU P", lines[0].name)
	assert.True(t, chartable(h, secs[0], pinned))
}

// Groups plot the maximum of their rows in chartGroups order and skip rows of
// no group; pinned rows replace the groups.
func TestChartSeries(t *testing.T) {
	h := newHistory()
	secs := tempSection("70.0 °C")
	h.record(secs, time.Unix(1000, 0))

	lines, _ := chartSeries(h, secs[0], nil)

	names := make([]string, len(lines))
	for i, l := range lines {
		names[i] = l.name
	}

	assert.Equal(t, []string{"CPU P", "CPU E", "GPU"}, names)
	assert.InDelta(t, 70.0, lines[0].vals[0], 1e-9, "CPU P is the hotter core")

	pinned := map[string]bool{histKey("Temperature", "Airflow Left"): true}
	lines, _ = chartSeries(h, secs[0], pinned)
	assert.Len(t, lines, 1)
	assert.Equal(t, "Airflow Left", lines[0].name)

	fans := appendSection(nil, "Fans", map[string]any{
		"Fan 1 Current Speed": sensor("F0Ac", "1200 rpm"),
		"Fan 1 Maximum Speed": sensor("F0Mx", "5000 rpm"),
	})
	h.record(fans, time.Unix(1001, 0))

	lines, _ = chartSeries(h, fans[0], nil)
	assert.Equal(t, "Fan 1", lines[0].name)
}

// Pinned rows in another unit than the first are left off the shared axis
// and counted, so the legend can say so.
func TestChartSeries_MixedUnits(t *testing.T) {
	h := newHistory()
	secs := appendSection(nil, "Battery", map[string]any{
		"Battery Charge":  sensor("BRSC", "85 %"),
		"Battery Voltage": sensor("B0AV", "12000 mV"),
	})
	h.record(secs, time.Unix(1000, 0))

	pinned := map[string]bool{histKey("Battery", "Battery Charge"): true, histKey("Battery", "Battery Voltage"): true}
	lines, hidden := chartSeries(h, secs[0], pinned)

	assert.Len(t, lines, 1)
	assert.Equal(t, "Battery Charge", lines[0].name, "the first pinned row sets the unit")
	assert.Equal(t, 1, hidden)

	m := newTUIModel(secs, func() []section { return secs }, time.Second)
	m.pinned, m.width, m.height = pinned, 100, 30
	assert.Contains(t, m.View().Content, "1 in another unit hidden")
}

// A terminal too narrow for the chart's graph area drops the chart rather
// than panicking in renderChart (graph width 0 indexed past the history).
func TestTUIModel_NarrowChart(t *testing.T) {
	for _, width := range []int{1, 3, 5, minChartWidth, minChartWidth + 1, 40} {
		var m tea.Model = newTUIModel(tempSection("60.0 °C"), func() []section { return tempSection("61.0 °C") }, time.Second)

		m, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		m, _ = m.Update(refreshMsg{secs: tempSection("62.0 °C"), gen: 0, at: time.Now().Add(time.Second)})

		var v string

		assert.NotPanics(t, func() { v = m.View().Content }, "width %d", width)
		assert.Equal(t, width-1 >= minChartWidth, strings.Contains(v, "└"), "chart shown at width %d", width)
	}
}

// With refresh on, the view adds a Trend column and a chart with a legend,
// still filling the window exactly; c hides the chart and gives its lines
// to the rows, and enter pins the cursor row to the chart.
func TestTUIModel_Chart(t *testing.T) {
	cpu := 50.0
	read := func() []section {
		cpu += 5

		return tempSection(trimFloat(cpu) + " °C")
	}

	var m tea.Model = newTUIModel(read(), read, time.Second)

	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	for i := range 5 {
		m, _ = m.Update(refreshMsg{secs: read(), gen: 0, at: time.Now().Add(time.Duration(i+1) * time.Second)})
	}

	// Five rows take five lines, not the window's spare ones: the tab bar,
	// the table (rows plus four border lines), the chart (half of 30 lines)
	// and its legend, and the help line.
	const withChart, withoutChart = 1 + 5 + 4 + 15 + 1 + 1, 1 + 5 + 4 + 1

	check := func(m tea.Model, want int) string {
		t.Helper()

		v := m.View().Content
		lines := strings.Split(v, "\n")
		assert.Len(t, lines, want, "a short listing draws no blank filler rows")

		for _, l := range lines {
			assert.LessOrEqual(t, lipgloss.Width(l), 120, "line overflows: %q", l)
		}

		return v
	}

	v := check(m, withChart)
	assert.Contains(t, v, "Trend")
	assert.Contains(t, v, "↑", "the rising CPU core trends up")
	assert.Contains(t, v, "CPU P 80 °C", "legend shows the latest group maximum")
	assert.Contains(t, v, "GPU 55 °C")
	assert.Contains(t, v, "enter pin")

	off := check(press(m, 'c'), withoutChart)
	assert.NotContains(t, off, "CPU P 80", "c hides the chart")

	pinned := check(press(m, tea.KeyEnter), withChart) // the cursor is on the first row
	assert.Contains(t, pinned, "Airflow Left 30 °C")
	assert.NotContains(t, pinned, "GPU 55 °C", "pins replace the groups")

	unpinned := check(press(press(m, tea.KeyEnter), tea.KeyEnter), withChart)
	assert.Contains(t, unpinned, "GPU 55 °C", "enter again unpins")
}

// The chart's range fits the readings on screen, widened to whole steps of
// the unit, so a few degrees of change span the graph instead of a 90 °C axis.
func TestYRange(t *testing.T) {
	nan := math.NaN()

	for _, tc := range []struct {
		unit   string
		vals   []float64
		start  int
		lo, hi float64
	}{
		{"°C", []float64{46, 51.3, 48}, 0, 45, 55},
		{"°C", []float64{45, 50}, 0, 40, 55},     // margin off step boundaries
		{"°C", []float64{99, 46, 47}, 1, 45, 50}, // only the samples on screen
		{"rpm", []float64{1180, 1420}, 0, 1000, 1500},
		{"W", []float64{nan, nan}, 0, 0, 2}, // nothing on screen
	} {
		lo, hi := yRange([]series{{name: "x", unit: tc.unit, vals: tc.vals}}, tc.start)
		assert.InDelta(t, tc.lo, lo, 1e-9, "%v", tc)
		assert.InDelta(t, tc.hi, hi, 1e-9, "%v", tc)
	}
}

// With history the table spans the terminal, as the chart below it does, its
// spare columns widening the Trend sparklines; with the chart hidden too.
func TestTUIModel_TableMatchesChart(t *testing.T) {
	var m tea.Model = newTUIModel(tempSection("60.0 °C"), func() []section { return tempSection("61.0 °C") }, time.Second)

	m, _ = m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	m, _ = m.Update(refreshMsg{secs: tempSection("62.0 °C"), gen: 0, at: time.Now().Add(time.Second)})

	lines := strings.Split(m.View().Content, "\n")
	assert.Equal(t, 149, lipgloss.Width(lines[1]), "table top border spans the chart's width")

	chart := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "└") })
	assert.Positive(t, chart)
	assert.Equal(t, 149, lipgloss.Width(strings.TrimRight(lines[chart], " ")), "chart X axis")

	off := press(m, 'c')
	assert.Equal(t, 149, lipgloss.Width(strings.Split(off.View().Content, "\n")[1]), "without the chart too")

	var spark int

	for _, l := range lines {
		if strings.Contains(l, "Tp01") { // two reads, so two runes in a row wider than sparkLen
			spark = lipgloss.Width(l[strings.LastIndex(l, "flt")+len("flt"):])
		}
	}

	assert.Greater(t, spark, trendWidth+cellStyle.GetHorizontalPadding()+1, "the Trend column took the spare width")
}

// A sparkline wider than sparkLen shows the longer stretch, but its arrow
// still compares only the last sparkLen readings.
func TestTrend_Wide(t *testing.T) {
	vals := []float64{40, 45, 50, 55, 60, 65, 70, 75, 75, 75, 75, 75, 75, 75, 75, 75}

	assert.Equal(t, "    ▁▂▃▄▅▆▇█████████ →", trend(vals, "°C", 20), "flat for the last 8: no arrow")
	assert.Equal(t, "  ▁█ ↑", trend([]float64{40, 75}, "°C", 4), "a short history is padded to the width")
}

// Voltage and Current chart their rails by group: DC In, the CPU, and on Apple
// Silicon the PMU buck and LDO rails, each the maximum of its rows.
func TestChartSeries_Rails(t *testing.T) {
	h := newHistory()
	secs := appendSection(nil, "Voltage", map[string]any{
		"DC In":       sensor("VD0R", "12.1 V"),
		"PMU vbuck0":  sensor("vbuck0", "16.1 V"),
		"PMU vbuck10": sensor("vbuck10", "16.3 V"),
		"PMU vldo1":   sensor("vldo1", "16.4 V"),
		"PMU VP0s":    sensor("VP0s", "16.2 V"),
	})
	secs = appendSection(secs, "Current", map[string]any{
		"Mainboard S0 Rail (DC In)": sensor("ID0R", "1.8 A"),
		"PMU ibuck3":                sensor("ibuck3", "15.8 A"),
		"PMU ildo1":                 sensor("ildo1", "15.4 A"),
	})
	h.record(secs, time.Unix(1000, 0))

	names := func(s section) []string {
		lines, hidden := chartSeries(h, s, nil)
		assert.Zero(t, hidden)

		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = l.name
		}

		return out
	}

	assert.Equal(t, []string{"DC In", "PMU buck", "PMU LDO"}, names(secs[0]))
	assert.Equal(t, []string{"DC In", "PMU buck", "PMU LDO"}, names(secs[1]))

	lines, _ := chartSeries(h, secs[0], nil)
	assert.InDelta(t, 16.3, lines[1].vals[0], 1e-9, "PMU buck is the highest buck rail")
}

// A terminal narrower than one row group keeps the frame at the window's
// height: stretching the table to the width there would shrink it and wrap
// its cells onto extra lines.
func TestTUIModel_NarrowTable(t *testing.T) {
	for _, width := range []int{30, 45, 60, 120} {
		var m tea.Model = newTUIModel(tempSection("60.0 °C"), func() []section { return tempSection("61.0 °C") }, time.Second)

		m, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		lines := strings.Split(m.View().Content, "\n")

		assert.Len(t, lines, 11, "width %d: the view must fill the window but its last line", width)

		for _, l := range lines {
			assert.LessOrEqual(t, lipgloss.Width(l), width, "width %d: line overflows: %q", width, l)
		}
	}
}

// A refresh with no sections (a failed read) keeps the view but marks the
// sample missing, so the chart breaks its lines there.
func TestTUIModel_EmptyRefresh(t *testing.T) {
	m := newTUIModel(tempSection("60.0 °C"), func() []section { return nil }, time.Second)

	next, _ := m.Update(refreshMsg{secs: nil, gen: 0, at: time.Now().Add(time.Second)})
	r, ok := next.(tuiModel)
	assert.True(t, ok)

	assert.Len(t, r.hist.times, 2)
	assert.True(t, math.IsNaN(r.hist.vals[histKey("Temperature", "GPU 1")][1]))
	assert.Len(t, r.secs, 1, "the last read stays on screen")
}

func TestChartLabels(t *testing.T) {
	assert.Equal(t, "12000", yLabel(12000))
	assert.Equal(t, "3500", yLabel(3500))
	assert.Equal(t, "47.5", yLabel(47.5))
	assert.Equal(t, "0.85", yLabel(0.85))

	assert.Equal(t, "0.85", trimFloat(0.85))
	assert.Equal(t, "1.83", trimFloat(1.825111))
	assert.Equal(t, "12.1", trimFloat(12.136902))
	assert.Equal(t, "1325", trimFloat(1325))
}

// A refresh far later than due (the Mac slept, the view was suspended) marks
// the silence missing so the chart breaks its lines; an on-time refresh, or
// one a slow read delayed past a short --watch, does not.
func TestTUIModel_SleepGap(t *testing.T) {
	gaps := func(every, after time.Duration) int {
		t0 := time.Now()
		m := newTUIModel(tempSection("60.0 °C"), func() []section { return nil }, every)
		m.hist = newHistory()
		m.hist.record(tempSection("60.0 °C"), t0)

		next, _ := m.Update(refreshMsg{secs: tempSection("90.0 °C"), gen: 0, at: t0.Add(after)})
		r, ok := next.(tuiModel)
		assert.True(t, ok)

		n := 0

		for _, v := range r.hist.vals[histKey("Temperature", "CPU Performance Core 1")] {
			if math.IsNaN(v) {
				n++
			}
		}

		return n
	}

	assert.Equal(t, 1, gaps(2*time.Second, time.Hour), "an hour asleep breaks the line")
	assert.Equal(t, 0, gaps(2*time.Second, 2*time.Second), "an on-time refresh does not")
	assert.Equal(t, 0, gaps(100*time.Millisecond, 600*time.Millisecond), "a slow read under -w 100ms does not")
}
