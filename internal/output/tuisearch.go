// SPDX-FileCopyrightText: Copyright (C) 2026  Dinko Korunic
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package output

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// matchStyle marks the part of a description or key that matches the search.
var matchStyle = lipgloss.NewStyle().Background(lipgloss.Color("3")).Foreground(lipgloss.Color("0"))

// search is the "/" search: a case-insensitive substring of a row's
// description or key, across every category.
type search struct {
	query   string
	cursors []int
	offsets []int
	// Where "/" was pressed: each keystroke searches again from here, so a
	// longer query never skips past an earlier match, and esc returns here.
	active  int
	typing  bool // the prompt is open; keys edit the query
	noMatch bool // the last search found nothing
}

// noSearch is the state with no search.
var noSearch = search{query: "", typing: false, noMatch: false, active: 0, cursors: nil, offsets: nil}

// matches reports whether row r's description or key contains q, which is
// lower case.
func matches(r []string, q string) bool {
	return strings.Contains(strings.ToLower(r[0]), q) || strings.Contains(strings.ToLower(r[1]), q)
}

// startSearch opens the prompt with an empty query at the current position.
func (m tuiModel) startSearch() tuiModel {
	m.search = search{query: "", typing: true, noMatch: false, active: m.active, cursors: m.cursors, offsets: m.offsets}

	return m
}

// searchKey handles a key while the prompt is open: text edits the query and
// jumps to its first match from where the search began, enter keeps the
// position, esc returns to where "/" was pressed.
func (m tuiModel) searchKey(msg tea.KeyPressMsg) (tuiModel, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		return m.restored(), nil
	case "enter":
		m.search.typing = false
		if m.search.query == "" {
			m.search = noSearch
		}

		return m, nil
	case "backspace":
		q := []rune(m.search.query)
		m.search.query = string(q[:max(len(q)-1, 0)])
	default:
		if msg.Text == "" {
			return m, nil // a key with no text (an arrow) leaves the query alone
		}

		m.search.query += msg.Text
	}

	return m.searched(), nil
}

// searchPaste appends pasted text to the query, as if typed; a paste ends at
// its first line break, since enter is not part of a query.
func (m tuiModel) searchPaste(text string) tuiModel {
	text, _, _ = strings.Cut(text, "\n")
	m.search.query += strings.TrimRight(text, "\r")

	return m.searched()
}

// searched returns m at the query's first match from where the search began,
// or back there with noMatch set when nothing matches.
func (m tuiModel) searched() tuiModel {
	s := m.search
	m = m.restored()
	m.search = s

	if t, r, ok := m.find(m.active, m.cursors[m.active], 1, false); ok {
		return m.jumped(t, r)
	}

	m.search.noMatch = m.search.query != ""

	return m
}

// restored returns m back where the search began, with the search cleared.
// After a refresh changed the categories the position is kept instead; a
// refresh that dropped rows clamps the saved cursors, which would otherwise
// point past the end (enter pins the cursor row).
func (m tuiModel) restored() tuiModel {
	s := m.search
	if len(s.cursors) == len(m.secs) {
		m.active, m.cursors, m.offsets = s.active, slices.Clone(s.cursors), slices.Clone(s.offsets)

		for i, sec := range m.secs {
			m.cursors[i] = min(m.cursors[i], max(len(sec.rows)-1, 0))
		}
	}

	m.search = noSearch

	return m
}

// next jumps to the next match after the cursor (dir 1) or before it (-1).
func (m tuiModel) next(dir int) tuiModel {
	t, r, ok := m.find(m.active, m.cursors[m.active], dir, true)

	m.search.noMatch = !ok
	if ok {
		m = m.jumped(t, r)
	}

	return m
}

// find returns the first row matching the query, walking every category's
// rows in order from row of category tab in direction dir and wrapping around;
// skip starts the walk one row past the start, so n moves on from a match.
func (m tuiModel) find(tab, row, dir int, skip bool) (int, int, bool) {
	q := strings.ToLower(m.search.query)

	total, start := 0, 0

	for i, s := range m.secs {
		if i == tab {
			start = total + row
		}

		total += len(s.rows)
	}

	if q == "" || total == 0 {
		return 0, 0, false
	}

	first := 0
	if skip {
		first = 1
	}

	for i := first; i < total+first; i++ {
		idx := ((start+dir*i)%total + total) % total

		for t, s := range m.secs {
			if idx < len(s.rows) {
				if matches(s.rows[idx], q) {
					return t, idx, true
				}

				break
			}

			idx -= len(s.rows)
		}
	}

	return 0, 0, false
}

// jumped returns m showing row r of category t at the top of the page, with
// the cursor on it.
func (m tuiModel) jumped(t, r int) tuiModel {
	m.active = t
	m.cursors = slices.Clone(m.cursors)
	m.offsets = slices.Clone(m.offsets)
	m.cursors[t], m.offsets[t] = r, r // offset() clamps it to the last page
	m.search.noMatch = false

	return m
}

// highlighted returns field with the part matching q (lower case) marked.
func highlighted(field, q string) string {
	lower := strings.ToLower(field)

	i := strings.Index(lower, q)
	if q == "" || i < 0 || len(lower) != len(field) { // byte offsets differ when case folding resized it
		return field
	}

	return field[:i] + matchStyle.Render(field[i:i+len(q)]) + field[i+len(q):]
}

// searchHelp returns the help line's search part: while typing, the prompt
// and pos (the visible rows) as the whole line; else how to step through the
// matches, or "/ search" with no query.
func (m tuiModel) searchHelp(pos string) string {
	s := m.search

	switch {
	case s.typing:
		line := "/" + titleStyle.Render(s.query) + "▏"
		if s.noMatch {
			line += helpStyle.Render(" · no match")
		}

		return line + helpStyle.Render(" · "+pos+" · enter done · esc cancel")
	case s.query != "":
		line := " · /" + s.query + " · n/N next/prev · esc clear"
		if s.noMatch {
			line += " · no match"
		}

		return line
	default:
		return " · / search"
	}
}
