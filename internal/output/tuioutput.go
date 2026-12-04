// SPDX-FileCopyrightText: Copyright (C) 2026  Dinko Korunic
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package output

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var (
	activeTab   = lipgloss.NewStyle().Bold(true).Reverse(true).Foreground(accentColor).Padding(0, 1)
	inactiveTab = lipgloss.NewStyle().Foreground(mutedColor).Padding(0, 1)
	helpStyle   = lipgloss.NewStyle().Foreground(mutedColor)
	cursorStyle = lipgloss.NewStyle().Reverse(true)
	pinStyle    = lipgloss.NewStyle().Bold(true).Underline(true)
)

// gapSlack is added to three refresh intervals to tell a sleep or suspend
// from a slow read: a full read takes ~0.5 s, longer than a short --watch.
const gapSlack = 5 * time.Second

// minTableRows is the fewest sensor rows the view keeps; the chart is hidden
// on terminals too short to leave that many below it.
const minTableRows = 4

// tuiChrome is the number of terminal lines that are not sensor rows: the tab
// bar, the table's top border, header, header rule and bottom border, the help
// line, and one spare line. The view draws inline rather than on the alternate
// screen, so the last frame stays in scrollback after quitting; the spare line
// keeps a full-height frame from scrolling the terminal.
const tuiChrome = 7

// fieldGap separates the fields inside one row group, matching the two spaces
// of cell padding between the columns of the static tables.
const fieldGap = "  "

// tuiModel is the Bubble Tea model of the scrollable view. The active
// category's rows flow newspaper-style into as many side-by-side columns as
// the terminal width fits, so wide terminals show more rows at once; each
// category keeps its own scroll offset and cursor. With refresh on, the view
// also keeps a history of every reading: a Trend column (sparkline and arrow)
// per row, and a chart below the rows of the category's groups or pinned rows.
type tuiModel struct {
	load    func() []section // re-reads the sensors; nil disables refresh
	hist    *history         // nil without refresh: no Trend column, no chart
	pinned  map[string]bool  // histKey of the rows pinned to the chart; copied on change
	secs    []section
	widths  [][]int // per section: fixed column widths, so scrolling never reflows them
	offsets []int   // per section: index of the first visible row
	cursors []int   // per section: index of the selected row
	search  search  // the "/" search (tuisearch.go)
	active  int
	width   int
	height  int
	every   time.Duration // refresh interval; <= 0 disables refresh
	gen     int           // bumped on every toggle so in-flight reads are dropped
	paused  bool          // refresh toggled off with "p"
	noChart bool          // chart toggled off with "c"
}

// refreshMsg carries a fresh sensor read into the model, tagged with the
// generation of the tick that produced it and the time it was read.
type refreshMsg struct {
	at   time.Time
	secs []section
	gen  int
}

// newTUIModel returns the view of secs; with load and a refresh interval it
// starts the history with secs, read now.
func newTUIModel(secs []section, load func() []section, every time.Duration) tuiModel {
	m := baseModel(secs, load, every)

	if load != nil && every > 0 {
		m.hist = newHistory()
		m.hist.record(secs, time.Now())
	}

	return m
}

// baseModel returns the view of secs with no history or pins.
func baseModel(secs []section, load func() []section, every time.Duration) tuiModel {
	m := tuiModel{
		secs:    secs,
		widths:  make([][]int, len(secs)),
		offsets: make([]int, len(secs)),
		cursors: make([]int, len(secs)),
		active:  0,
		width:   0,
		height:  0,
		load:    load,
		hist:    nil,
		pinned:  nil,
		every:   every,
		paused:  false,
		noChart: false,
		gen:     0,
		search:  noSearch,
	}

	for i, s := range secs {
		m.widths[i] = columnWidths(s.rows)
	}

	return m
}

// columnWidths sizes each column to its widest cell or header.
func columnWidths(rows [][]string) []int {
	w := make([]int, len(tableHeaders))

	for i, h := range tableHeaders {
		w[i] = lipgloss.Width(h)
		for _, r := range rows {
			w[i] = max(w[i], lipgloss.Width(r[i]))
		}
	}

	return w
}

func (m tuiModel) Init() tea.Cmd { return m.tick() }

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case refreshMsg:
		// A read started before the last pause/resume is stale: drop it
		// without rescheduling, or resuming would run two tick chains.
		if msg.gen != m.gen || m.paused {
			return m, nil
		}

		m = m.refreshed(msg.secs, msg.at)

		return m, m.tick()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.PasteMsg:
		if m.search.typing {
			return m.searchPaste(msg.Content), nil
		}
	case tea.KeyPressMsg:
		if m.search.typing {
			return m.searchKey(msg)
		}

		return m.keyPressed(msg)
	}

	return m, nil
}

func (m tuiModel) View() tea.View {
	tabs := make([]string, len(m.secs))

	for i, s := range m.secs {
		if i == m.active {
			tabs[i] = activeTab.Render(s.title)
		} else {
			tabs[i] = inactiveTab.Render(s.title)
		}
	}

	s, widths := m.secs[m.active], m.colWidths()
	cols, rows := m.layout()
	off := m.offset()

	// layout fits whole row groups in the width; with history each group's
	// share of the columns left over widens its Trend sparkline, so the table
	// fills the terminal (and matches the chart) with readings, not blanks.
	// A terminal narrower than one group has nothing left over: the table
	// keeps its width and MaxWidth below truncates it.
	spark, groupWidth := sparkLen, lipgloss.Width(joinFields(m.headers(), widths))+cellStyle.GetHorizontalPadding()+1
	stretch := m.hist != nil && cols*groupWidth+1 <= m.width-1

	if stretch {
		extra := (m.width - 1 - cols*groupWidth - 1) / cols
		spark += extra
		widths[len(widths)-1] += extra
	}

	// One table, one cell per row group, so lipgloss draws every junction.
	header := make([]string, cols)
	data := make([][]string, rows)

	for c := range cols {
		header[c] = joinFields(m.headers(), widths)
	}

	for i := range data {
		data[i] = make([]string, cols)

		for c := range cols {
			data[i][c] = joinFields(m.rowFields(off+c*rows+i, spark), widths)
		}
	}

	table := newTable(lipgloss.RoundedBorder(), borderStyle, headerStyle).Headers(header...).Rows(data...)

	// The wider sparklines leave fewer columns than there are groups; the
	// table spreads those over its groups to span the terminal exactly, as
	// the chart does. Only a table that fits may be given the width: a
	// narrower one would wrap its cells onto extra lines and overflow the view.
	if stretch {
		table = table.Width(m.width - 1)
	}

	chart := m.showChart()

	page := table.String()

	pos := fmt.Sprintf("%d-%d/%d", off+1, min(off+cols*rows, len(s.rows)), len(s.rows))
	help := pos + " · ↑/↓ move · pgup/pgdn page · g/G top/bottom"

	if len(m.secs) > 1 {
		help += " · ←/→ category"
	}

	if m.load != nil && m.every > 0 {
		if m.paused {
			help += " · paused · p resume"
		} else {
			help += " · every " + m.every.String() + " · p pause"
		}
	}

	if m.hist != nil {
		help += " · enter pin · c chart"
	}

	help = helpStyle.Render(help + m.searchHelp(pos) + " · q quit")
	if m.search.typing {
		help = m.searchHelp(pos) // keys edit the query, so only the prompt's own keys apply
	}

	parts := []string{lipgloss.JoinHorizontal(lipgloss.Top, tabs...), page}

	if chart {
		lines, hidden := chartSeries(m.hist, s, m.pinned)
		parts = append(parts, renderChart(m.hist, lines, hidden, m.width-1, m.chartHeight()))
	}

	parts = append(parts, help)

	// Narrow windows truncate the tab bar and help line instead of wrapping.
	return tea.NewView(lipgloss.NewStyle().MaxWidth(max(m.width, 1)).Render(lipgloss.JoinVertical(lipgloss.Left, parts...)))
}

// keyPressed handles a key outside the search prompt.
func (m tuiModel) keyPressed(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	cols, rows := m.layout()
	page := cols * rows
	n := len(m.secs[m.active].rows)

	switch msg.String() {
	case "esc":
		if m.search.query != "" {
			m.search = noSearch

			break
		}

		return m, tea.Quit
	case "q", "ctrl+c":
		return m, tea.Quit
	case "/":
		m = m.startSearch()
	case "n":
		m = m.next(1)
	case "N":
		m = m.next(-1)
	case "p":
		if m.load == nil || m.every <= 0 {
			break
		}

		m.paused = !m.paused
		m.gen++

		// Nothing is read while paused: a missing sample at resume breaks
		// the chart's lines rather than drawing a straight one across the pause.
		if !m.paused && m.hist != nil {
			m.hist.record(nil, time.Now())
		}

		return m, m.tick()
	case "tab", "right", "l":
		m.active = (m.active + 1) % len(m.secs)
	case "shift+tab", "left", "h":
		m.active = (m.active + len(m.secs) - 1) % len(m.secs)
	case "c":
		m.noChart = !m.noChart
	case "enter":
		if m.hist != nil && n > 0 {
			k := histKey(m.secs[m.active].title, m.secs[m.active].rows[m.cursors[m.active]][0])
			m.pinned = maps.Clone(m.pinned)

			if m.pinned == nil {
				m.pinned = map[string]bool{}
			}

			if m.pinned[k] {
				delete(m.pinned, k)
			} else {
				m.pinned[k] = true
			}
		}
	case "up", "k":
		m = m.moved(-1, m.hist == nil)
	case "down", "j":
		m = m.moved(1, m.hist == nil)
	case "pgup", "b", "u":
		m = m.moved(-page, true)
	case "pgdown", "f", "d", "space":
		m = m.moved(page, true)
	case "home", "g":
		m = m.moved(-n, false)
	case "end", "G":
		m = m.moved(n, false)
	}

	return m, nil
}

// headers returns the view's column headers: the table's, plus Trend with history.
func (m tuiModel) headers() []string {
	if m.hist == nil {
		return tableHeaders
	}

	return append(slices.Clone(tableHeaders), "Trend")
}

// colWidths returns the active category's column widths, Trend included.
func (m tuiModel) colWidths() []int {
	w := m.widths[m.active]
	if m.hist == nil {
		return w
	}

	return append(slices.Clone(w), trendWidth)
}

// rowFields returns the fields of the active category's row j: its cells,
// the Trend sparkline of spark readings, the cursor and pin marks on the
// description; blanks past the last row.
func (m tuiModel) rowFields(j, spark int) []string {
	s := m.secs[m.active]
	if j >= len(s.rows) {
		return make([]string, len(m.headers()))
	}

	r := slices.Clone(s.rows[j])
	k := histKey(s.title, r[0])

	if m.hist != nil {
		r = append(r, trend(m.hist.vals[k], m.hist.units[k], spark))
	}

	selected := m.hist != nil && j == m.cursors[m.active]

	// The selected row needs no match marks: its own highlight shows it, and
	// nested styles would end the highlight early.
	if q := strings.ToLower(m.search.query); q != "" && !selected {
		r[0], r[1] = highlighted(r[0], q), highlighted(r[1], q)
	}

	if m.pinned[k] {
		r[0] = pinStyle.Render(r[0])
	}

	// Without history there is nothing to pin: the arrows scroll and no row
	// is selected.
	if selected {
		r[0] = cursorStyle.Render(r[0])
	}

	return r
}

// chartHeight returns the chart's height in lines: half the terminal, at
// least minChartHeight, and no more than leaves minTableRows rows and the
// legend. Below minChartHeight the chart is not drawn.
func (m tuiModel) chartHeight() int {
	return min(max(m.height/2, minChartHeight), m.height-tuiChrome-1-minTableRows)
}

// showChart reports whether the active category's chart is drawn: it is on,
// there is history with something to plot, and the terminal is tall and wide
// enough. It never builds the lines, since layout asks on every key press.
func (m tuiModel) showChart() bool {
	return m.hist != nil && !m.noChart && len(m.hist.times) > 0 &&
		m.chartHeight() >= minChartHeight && m.width-1 >= minChartWidth &&
		chartable(m.hist, m.secs[m.active], m.pinned)
}

// tick schedules the next refresh. The read runs in the timer's goroutine, so a
// slow SMC sweep (about 0.5 s for all sensors) never stalls key handling.
func (m tuiModel) tick() tea.Cmd {
	if m.load == nil || m.every <= 0 || m.paused {
		return nil
	}

	load, gen := m.load, m.gen

	return tea.Tick(m.every, func(time.Time) tea.Msg {
		secs := load()

		return refreshMsg{secs: secs, gen: gen, at: time.Now()}
	})
}

// refreshed returns m showing secs, read at t, keeping each category's tab,
// scroll offset, cursor and column widths by title, and adding secs to the
// history. Widths only grow, so changing values never make the columns jitter.
func (m tuiModel) refreshed(secs []section, t time.Time) tuiModel {
	if len(secs) == 0 {
		// Keep showing the last read, but mark t missing so the chart does not
		// bridge a failed read as if it had been measured.
		if m.hist != nil {
			m.hist.record(nil, t)
		}

		return m
	}

	prev := make(map[string]int, len(m.secs))
	for i, s := range m.secs {
		prev[s.title] = i
	}

	n := baseModel(secs, m.load, m.every)
	n.width, n.height = m.width, m.height
	n.paused, n.gen, n.noChart = m.paused, m.gen, m.noChart
	n.hist, n.pinned, n.search = m.hist, m.pinned, m.search

	if n.hist != nil {
		// A refresh far later than due means the Mac slept or the view was
		// suspended: mark the silence missing so the chart does not bridge it.
		// The slack covers reads slower than a short --watch interval.
		if ts := n.hist.times; len(ts) > 0 && t.Sub(ts[len(ts)-1]) > 3*m.every+gapSlack {
			n.hist.record(nil, ts[len(ts)-1].Add(m.every))
		}

		n.hist.record(secs, t)
	}

	for i, s := range secs {
		j, ok := prev[s.title]
		if !ok {
			continue
		}

		n.offsets[i] = m.offsets[j]

		n.cursors[i] = cursorRow(m.secs[j], m.cursors[j], s)
		for c := range n.widths[i] {
			n.widths[i][c] = max(n.widths[i][c], m.widths[j][c])
		}

		if j == m.active {
			n.active = i
		}
	}

	return n
}

// cursorRow returns where the cursor at row cur of old belongs in s: on the
// same description, since rows come and go between reads (a key whose read
// failed is dropped) and pins are keyed by description; on the same index,
// clamped, when that row is gone.
func cursorRow(old section, cur int, s section) int {
	if cur < len(old.rows) {
		if i := slices.IndexFunc(s.rows, func(r []string) bool { return r[0] == old.rows[cur][0] }); i >= 0 {
			return i
		}
	}

	return min(cur, max(len(s.rows)-1, 0))
}

// layout returns how many row columns fit side by side and how many rows each
// holds. Columns and rows beyond what the active category's rows need are not
// used: a short listing draws a short frame rather than blank filler rows,
// since the view opens for any listing on a terminal.
func (m tuiModel) layout() (int, int) {
	rows := m.height - tuiChrome
	if m.showChart() {
		rows -= m.chartHeight() + 1 // the chart and its legend
	}

	rows = max(rows, 1)

	// Each group is one table cell: its fields, cell padding and one border;
	// the table adds one more border on the right.
	groupWidth := lipgloss.Width(joinFields(m.headers(), m.colWidths())) + cellStyle.GetHorizontalPadding() + 1
	cols := max((m.width-1)/groupWidth, 1)
	n := len(m.secs[m.active].rows)
	cols = min(cols, max((n+rows-1)/rows, 1))
	rows = min(rows, max((n+cols-1)/cols, 1))

	return cols, rows
}

// maxOffset is the largest useful scroll offset: the last page shows the last row.
func (m tuiModel) maxOffset() int {
	cols, rows := m.layout()

	return max(len(m.secs[m.active].rows)-cols*rows, 0)
}

// offset returns the active category's first visible row: the stored offset
// moved just enough to show the cursor, and clamped to its range (a resize may
// have left it past the end).
func (m tuiModel) offset() int {
	cols, rows := m.layout()
	cur := m.cursors[m.active]
	off := min(max(m.offsets[m.active], cur-cols*rows+1), cur)

	return min(max(off, 0), m.maxOffset())
}

// moved returns m with the active category's cursor moved by delta. Paging
// turns the page by delta instead and moves the cursor as far as the page
// turned, so it keeps its place on screen; only on the first or last page,
// where the page cannot turn, does the cursor move by delta.
func (m tuiModel) moved(delta int, paging bool) tuiModel {
	a := m.active
	off := m.offset()
	step := delta

	m.cursors = slices.Clone(m.cursors)
	m.offsets = slices.Clone(m.offsets)

	if paging {
		m.offsets[a] = min(max(off+delta, 0), m.maxOffset())
		if turned := m.offsets[a] - off; turned != 0 {
			step = turned
		}
	}

	m.cursors[a] = min(max(m.cursors[a]+step, 0), max(len(m.secs[a].rows)-1, 0))
	// Store the offset drawn for the new cursor, or the next move would start
	// from a stale one and scroll back while the cursor is still on screen.
	m.offsets[a] = m.offset()

	return m
}

// joinFields pads each field to its column width and joins them into one row
// group, so every group of a page lines up.
func joinFields(fields []string, widths []int) string {
	out := make([]string, len(fields))

	for i, f := range fields {
		out[i] = f + strings.Repeat(" ", max(widths[i]-lipgloss.Width(f), 0))
	}

	return strings.Join(out, fieldGap)
}
