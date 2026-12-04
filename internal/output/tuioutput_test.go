// SPDX-FileCopyrightText: Copyright (C) 2026  Dinko Korunic
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package output

import (
	"bytes"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/assert"
)

func sensor(key, value string) map[string]any {
	return map[string]any{"key": key, "value": value, "type": "flt"}
}

// A non-terminal writer gets static tables: natural row order, numeric values
// right-aligned and text left-aligned, empty categories skipped, no ANSI escapes.
func TestTableOutput_Static(t *testing.T) {
	GetAll = func() map[string]any {
		return map[string]any{
			"Fans":    map[string]any{"Fan 1": sensor("F0Ac", "1200 rpm"), "Fan Mode": sensor("F0Md", "auto")},
			"Battery": map[string]any{},
			"Temperature": map[string]any{
				"CPU Core 10": sensor("Tp0c", "45.5 °C"),
				"CPU Core 2":  sensor("Tp01", "112.25 °C"),
			},
		}
	}

	var out bytes.Buffer

	TableOutput{writer: &out}.All()

	// Temperature precedes Fans per categoryOrder, though Fans sorts first.
	want := `               Temperature
╭─────────────┬──────┬───────────┬──────╮
│ Description │ Key  │ Value     │ Type │
├─────────────┼──────┼───────────┼──────┤
│ CPU Core 2  │ Tp01 │ 112.25 °C │ flt  │
│ CPU Core 10 │ Tp0c │   45.5 °C │ flt  │
╰─────────────┴──────┴───────────┴──────╯

                  Fans
╭─────────────┬──────┬──────────┬──────╮
│ Description │ Key  │ Value    │ Type │
├─────────────┼──────┼──────────┼──────┤
│ Fan 1       │ F0Ac │ 1200 rpm │ flt  │
│ Fan Mode    │ F0Md │ auto     │ flt  │
╰─────────────┴──────┴──────────┴──────╯

`
	assert.Equal(t, want, out.String())
}

func TestTableOutput_Empty(t *testing.T) {
	GetFans = func() map[string]any { return map[string]any{} }

	var out bytes.Buffer

	TableOutput{writer: &out}.Fans()
	assert.Empty(t, out.String())
}

// press sends one key to m.
func press(m tea.Model, code rune) tea.Model {
	m, _ = m.Update(tea.KeyPressMsg{Code: code})

	return m
}

// sized returns a model for secs in a width×height window, checking that its
// view never overflows the window (a listing that fits draws a shorter frame).
func sized(t *testing.T, secs []section, width, height int) tea.Model {
	t.Helper()

	m, _ := tea.Model(newTUIModel(secs, nil, 0)).Update(tea.WindowSizeMsg{Width: width, Height: height})
	lines := strings.Split(m.View().Content, "\n")

	assert.LessOrEqual(t, len(lines), height-1, "view must fit the window but its last line")

	for _, l := range lines {
		assert.LessOrEqual(t, lipgloss.Width(l), width, "line overflows the window: %q", l)
	}

	return m
}

// nineRows is a category of nine rows; with the test's headers one row group
// is 31 columns wide, so an 80-column window fits two groups side by side, and
// an 11-line window holds four rows per group.
func nineRows() []section {
	rows := map[string]any{}
	for _, k := range []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9"} {
		rows[k] = sensor(k, "1")
	}

	secs := appendSection(nil, "One", rows)

	return appendSection(secs, "Two", map[string]any{"b": sensor("b", "2")})
}

// Rows flow into as many columns as the width fits, but no more than needed.
func TestTUIModel_Columns(t *testing.T) {
	for _, tc := range []struct {
		width int
		want  string
	}{
		{40, "1-4/9"},  // one column of four rows
		{80, "1-8/9"},  // two columns
		{200, "1-9/9"}, // room for six, three hold every row
	} {
		assert.Contains(t, sized(t, nineRows(), tc.width, 11).View().Content, tc.want, "width %d", tc.width)
	}
}

// Without history (no refresh) there is no cursor: the arrows scroll a row,
// scrolling is clamped to the last page, paging moves a whole page, and each
// category keeps its own offset across tab switches.
func TestTUIModel_Scroll(t *testing.T) {
	m := sized(t, nineRows(), 40, 11)

	m = press(m, tea.KeyPgDown)
	assert.Contains(t, m.View().Content, "5-8/9")
	m = press(m, tea.KeyEnd)
	assert.Contains(t, m.View().Content, "6-9/9")
	m = press(m, tea.KeyDown)
	assert.Contains(t, m.View().Content, "6-9/9", "scroll stops at the last page")

	m = press(m, tea.KeyUp)
	assert.Contains(t, m.View().Content, "5-8/9")
	assert.NotContains(t, m.View().Content, "\x1b[7m", "no row is selected without history")

	m = press(m, tea.KeyTab)
	assert.Contains(t, m.View().Content, "1-1/1")
	m = press(m, tea.KeyTab)
	assert.Contains(t, m.View().Content, "5-8/9", "offset is kept per category")

	m = press(m, tea.KeyHome)
	assert.Contains(t, m.View().Content, "1-4/9")

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	assert.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd())
}

// Widening the window after scrolling to the end clamps the stored offset,
// and the first page key scrolls from the clamped position.
func TestTUIModel_ResizeClamps(t *testing.T) {
	m := press(sized(t, nineRows(), 40, 11), tea.KeyEnd)
	assert.Contains(t, m.View().Content, "6-9/9")

	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 11})
	assert.Contains(t, m.View().Content, "2-9/9")

	m = press(m, tea.KeyPgUp)
	assert.Contains(t, m.View().Content, "1-8/9", "first page up after a resize must move")

	m, _ = m.Update(tea.WindowSizeMsg{Width: 200, Height: 11})
	assert.Contains(t, m.View().Content, "1-9/9")
}

// With history the arrows move a cursor that scrolls only at the page edge.
// Paging moves the cursor as far as the page turned, so it keeps its place on
// screen; where the page cannot turn, it moves the cursor by a page.
func TestTUIModel_PageKeepsCursor(t *testing.T) {
	// One group of eight rows per page; "One" has no chart groups, so no chart.
	var m tea.Model = newTUIModel(nineRows(), nineRows, time.Second)

	m, _ = m.Update(tea.WindowSizeMsg{Width: 60, Height: 15})

	cursor := func(m tea.Model) int {
		t.Helper()

		r, ok := m.(tuiModel)
		assert.True(t, ok)

		return r.cursors[r.active]
	}

	assert.Contains(t, m.View().Content, "\x1b[7m", "the selected row is highlighted")

	for range 7 {
		m = press(m, tea.KeyDown)
	}

	assert.Contains(t, m.View().Content, "1-8/9", "the cursor moves inside the page first")
	m = press(m, tea.KeyDown)
	assert.Contains(t, m.View().Content, "2-9/9", "and scrolls at its bottom edge")
	m = press(m, tea.KeyHome)

	m = press(m, tea.KeyPgDown)
	assert.Contains(t, m.View().Content, "2-9/9")
	assert.Equal(t, 1, cursor(m), "the page turned by one row, so does the cursor")

	m = press(m, tea.KeyPgDown)
	assert.Equal(t, 8, cursor(m), "on the last page the cursor moves to the end")

	m = press(m, tea.KeyPgUp)
	assert.Contains(t, m.View().Content, "1-8/9")
	assert.Equal(t, 7, cursor(m), "the page turned back by one row")

	m = press(m, tea.KeyEnd)
	assert.Equal(t, 8, cursor(m), "end selects the last row")
	m = press(m, tea.KeyHome)
	assert.Equal(t, 0, cursor(m), "home selects the first row")
}

func TestIsNumeric(t *testing.T) {
	for v, want := range map[string]bool{
		"45.5 °C": true, "-1.2 A": true, "20": true, " 900 rpm": true,
		"M1 Ultra": false, "auto": false, "": false, " ": false, "-": false,
	} {
		assert.Equal(t, want, isNumeric(v), "%q", v)
	}
}

// All shows categories in categoryOrder, with unlisted ones (Battery) last.
func TestTableOutput_CategoryOrder(t *testing.T) {
	GetAll = func() map[string]any {
		all := map[string]any{}
		for _, c := range []string{"Battery", "Current", "Fans", "Power", "Temperature", "Voltage"} {
			all[c] = map[string]any{"s": sensor("k", "1")}
		}

		return all
	}

	var out bytes.Buffer

	TableOutput{writer: &out}.All()

	var titles []string

	for line := range strings.Lines(out.String()) {
		if s := strings.TrimSpace(line); s != "" && !strings.ContainsAny(s, "│╭╰├") {
			titles = append(titles, s)
		}
	}

	assert.Equal(t, []string{"Temperature", "Power", "Fans", "Voltage", "Current", "Battery"}, titles)
}

// Coloured values keep every line of the scrollable view the same width:
// column sizing must ignore the ANSI codes colorize adds.
func TestTUIModel_ColoredAlignment(t *testing.T) {
	secs := appendSection(nil, "Temperature", map[string]any{
		"CPU Core 1": sensor("Tp01", "112.25 °C"),
		"CPU Core 2": sensor("Tp05", "45.5 °C"),
		"GPU 1":      sensor("Tg05", "88.0 °C"),
	})
	colorize(secs)

	assert.Contains(t, secs[0].rows[0][2], "\x1b[", "112.25 °C must be coloured")
	assert.NotContains(t, secs[0].rows[1][2], "\x1b[", "45.5 °C must stay plain")

	m, _ := newTUIModel(secs, nil, 0).Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	lines := strings.Split(m.View().Content, "\n")
	table := lines[1 : len(lines)-1] // between the tab bar and the help line

	for _, l := range table {
		assert.Equal(t, lipgloss.Width(table[0]), lipgloss.Width(l), "misaligned line %q", l)
	}
}

// A refresh shows the new reading and keeps the active tab, its scroll offset
// and its column widths (which only grow, so values never make columns jitter).
func TestTUIModel_Refresh(t *testing.T) {
	read := func(cpu string) []section {
		secs := appendSection(nil, "Temperature", map[string]any{"CPU": sensor("Tp01", cpu), "GPU": sensor("Tg05", "40.0 °C")})

		return appendSection(secs, "Fans", map[string]any{"Fan 1": sensor("F0Ac", "1200 rpm")})
	}

	m := newTUIModel(read("100.25 °C"), func() []section { return read("50.0 °C") }, time.Second)
	m.active, m.offsets[1] = 1, 0
	m.offsets[0] = 1
	wide := m.widths[0][2]

	assert.NotNil(t, m.Init(), "a refresh interval must schedule a tick")

	next, cmd := m.Update(refreshMsg{secs: m.load(), gen: m.gen, at: time.Now()})
	r, ok := next.(tuiModel)
	assert.True(t, ok)

	assert.NotNil(t, cmd, "each refresh schedules the next")
	assert.Equal(t, 1, r.active, "active tab kept")
	assert.Equal(t, 1, r.offsets[0], "scroll offset kept")
	assert.Equal(t, wide, r.widths[0][2], "value column must not shrink")
	assert.Contains(t, r.secs[0].rows[0][2], "50.0 °C", "new reading shown")

	assert.Nil(t, newTUIModel(read("1 °C"), nil, 0).Init(), "no refresh without an interval")
	assert.Nil(t, newTUIModel(read("1 °C"), m.load, NoRefresh).Init(), "--watch 0 disables refresh")
}

func TestTUIModel_PauseToggle(t *testing.T) {
	read := func(v string) []section {
		return appendSection(nil, "Temperature", map[string]any{"CPU": sensor("Tp01", v)})
	}

	update := func(m tuiModel, msg tea.Msg) (tuiModel, tea.Cmd) {
		next, cmd := m.Update(msg)
		r, ok := next.(tuiModel)
		assert.True(t, ok)

		return r, cmd
	}

	p := tea.KeyPressMsg{Code: 'p', Text: "p"}
	m := newTUIModel(read("40.0 °C"), func() []section { return read("50.0 °C") }, time.Second)
	m.width, m.height = 200, 20
	inflight := refreshMsg{secs: m.load(), gen: m.gen, at: time.Now()}

	m, cmd := update(m, p)
	assert.True(t, m.paused)
	assert.Nil(t, cmd, "pausing schedules nothing")
	assert.Contains(t, m.View().Content, "p resume")

	m, cmd = update(m, inflight)
	assert.Nil(t, cmd, "a read in flight at pause time is dropped")
	assert.Contains(t, m.secs[0].rows[0][2], "40.0 °C", "paused view keeps its values")

	m, cmd = update(m, p)
	assert.False(t, m.paused)
	assert.NotNil(t, cmd, "resuming schedules a tick")

	_, cmd = update(m, inflight)
	assert.Nil(t, cmd, "a pre-pause read must not start a second tick chain")

	off, cmd := update(newTUIModel(read("40.0 °C"), nil, 0), p)
	assert.False(t, off.paused, "p is a no-op without refresh")
	assert.Nil(t, cmd)
}

// typed sends text to m one key at a time, as typing into the search prompt.
func typed(m tea.Model, text string) tea.Model {
	for _, r := range text {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	return m
}

// "/" searches descriptions and keys across categories as the query is typed,
// jumping to the first match from where the search began and putting it at the
// top of the page; n/N step through the matches, esc in the prompt returns to
// where "/" was pressed, and esc after enter clears the search.
func TestTUIModel_Search(t *testing.T) {
	model := func(m tea.Model) tuiModel {
		t.Helper()

		r, ok := m.(tuiModel)
		assert.True(t, ok)

		return r
	}

	m := typed(sized(t, nineRows(), 40, 12), "/a") // five rows per page
	assert.Contains(t, m.View().Content, "1-5/9", "a1 matches where the search began")
	assert.Contains(t, m.View().Content, "enter done")

	m = typed(m, "7")
	assert.Contains(t, m.View().Content, "5-9/9", "a7 is shown, the page clamped to the last full one")
	assert.Equal(t, 6, model(m).cursors[0])

	m = press(m, tea.KeyBackspace)
	m = typed(m, "5")
	assert.Contains(t, m.View().Content, "5-9/9", "editing the query searches again from the start")
	assert.Equal(t, 4, model(m).cursors[0])

	m = typed(m, "x")
	assert.Contains(t, m.View().Content, "no match")
	assert.Contains(t, m.View().Content, "1-5/9", "no match returns to where the search began")

	m = press(m, tea.KeyEscape)
	assert.Equal(t, noSearch, model(m).search, "esc closes the prompt and clears the search")
	assert.Equal(t, 0, model(m).cursors[0])

	// Keys match too, and matches in other categories switch to them.
	m = press(typed(m, "/b"), tea.KeyEnter)
	assert.Equal(t, 1, model(m).active, "b is only in category Two")
	assert.Equal(t, "b", model(m).search.query, "enter keeps the query for n/N")
	assert.False(t, model(m).search.typing)

	m = typed(m, "n")
	assert.Equal(t, 1, model(m).active, "n wraps around to the only match")

	m = press(typed(m, "/a9"), tea.KeyEnter)
	assert.Equal(t, 0, model(m).active)
	assert.Equal(t, 8, model(m).cursors[0])

	m = typed(m, "N")
	assert.Equal(t, 8, model(m).cursors[0], "N finds the only match again")

	m = press(m, tea.KeyEscape)
	assert.Empty(t, model(m).search.query, "esc after a search clears it")

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	assert.IsType(t, tea.QuitMsg{}, cmd(), "esc with no search still quits")
}

func TestHighlighted(t *testing.T) {
	assert.Equal(t, "CPU "+matchStyle.Render("Core")+" 1", highlighted("CPU Core 1", "core"))
	assert.Equal(t, "GPU 1", highlighted("GPU 1", "core"))
	assert.Equal(t, "GPU 1", highlighted("GPU 1", ""))
}

// Cancelling a search after a refresh dropped rows clamps the restored cursor:
// it pointed past the end, and enter (pin) then indexed out of range.
func TestTUIModel_SearchRestoreClamps(t *testing.T) {
	var m tea.Model = newTUIModel(nineRows(), nineRows, time.Second)

	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	m = typed(press(m, tea.KeyEnd), "/a") // cursor on the ninth row

	short := appendSection(nil, "One", map[string]any{"a1": sensor("a1", "1")})
	short = appendSection(short, "Two", map[string]any{"b": sensor("b", "2")})
	m, _ = m.Update(refreshMsg{secs: short, gen: 0, at: time.Now()})
	m = press(m, tea.KeyEscape)

	r, ok := m.(tuiModel)
	assert.True(t, ok)
	assert.Equal(t, 0, r.cursors[0], "clamped to the only row left")

	assert.NotPanics(t, func() { _ = press(m, tea.KeyEnter).View() })
}

// Pasted text joins the search query as if typed, up to its first line break.
func TestTUIModel_SearchPaste(t *testing.T) {
	m := typed(sized(t, nineRows(), 40, 12), "/")

	m, _ = m.Update(tea.PasteMsg{Content: "A7\nignored"})

	r, ok := m.(tuiModel)
	assert.True(t, ok)
	assert.Equal(t, "A7", r.search.query)
	assert.True(t, r.search.typing, "a paste does not end the search")
	assert.Equal(t, 6, r.cursors[0], "jumped to a7, case-insensitively")

	m, _ = press(m, tea.KeyEscape).Update(tea.PasteMsg{Content: "a1"})
	r, ok = m.(tuiModel)
	assert.True(t, ok)
	assert.Empty(t, r.search.query, "outside the prompt a paste is ignored")
}

// A listing shorter than the window draws only its rows; one taller than the
// window fills it exactly and scrolls.
func TestTUIModel_ShortFrame(t *testing.T) {
	short := appendSection(nil, "Hardware", map[string]any{
		"Model": sensor("hw", "Mac16,10"), "CPU": sensor("hw", "Apple M4"), "Memory": sensor("hw", "16 GB"),
	})

	lines := strings.Split(sized(t, short, 80, 40).View().Content, "\n")
	assert.Len(t, lines, 1+3+4+1, "tab bar, three rows in their borders, help line")

	lines = strings.Split(sized(t, nineRows(), 40, 11).View().Content, "\n")
	assert.Len(t, lines, 10, "nine rows in an 11-line window fill it but its last line")
}
