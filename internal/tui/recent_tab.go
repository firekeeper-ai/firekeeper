package tui

import (
	"fmt"
	"strings"
	"time"
)

// The Recent tab keeps chronological order even while searching.
func filterRecent(rows []recentSession, raw string) []recentSession {
	query := parseUsageQuery(raw)
	if query.empty() {
		return rows
	}
	text := strings.ToLower(query.Text)
	var matches []recentSession
	for _, row := range rows {
		if len(query.Projects) > 0 && !usageProjectIn(row.project, query.Projects) {
			continue
		}
		for _, value := range []string{row.title, row.project, providerName(row.provider), row.id} {
			if strings.Contains(strings.ToLower(value), text) {
				matches = append(matches, row)
				break
			}
		}
	}
	return matches
}

func (m *model) setRecentFilter(raw string) {
	if raw == m.recentFilter {
		return
	}
	m.recentFilter = raw
	m.history.replace(filterRecent(m.historyAll, raw))
}

type recentLayout struct {
	first, capacity, start, end, detail int
	header, filter                      bool
}

// Share the row geometry with mouse hit testing and page navigation.
func (m model) recentLayout(rows int) recentLayout {
	l := recentLayout{first: 1, filter: m.recentFilterEditing || m.recentFilter != ""}
	if rows >= 12 {
		l.detail = 4
	}
	if l.filter {
		l.first++
	}
	if rows-l.first-l.detail >= 3 {
		l.header = true
		l.first++
	}
	l.capacity = max(rows-l.detail-l.first-1, 1)
	l.start, l.end = usageSessionWindow(len(m.history.sessions), m.history.cursor, l.capacity)
	return l
}

func (m model) recentPageSize() int {
	if m.activeTab == recentTab {
		return m.recentLayout(m.height - chromeRows).capacity
	}
	return recentPage
}

func (m model) viewRecent(rows int) string {
	l := m.recentLayout(rows)
	sessions := m.history.sessions
	selected, ok := m.history.selected()
	title := "Recent sessions"
	if ok {
		title += fmt.Sprintf(" · %d/%d", m.history.cursor+1, len(sessions))
	}
	if m.history.loading {
		title += " · refreshing"
	}
	title += " · last 30 days"
	inner := m.width - 4
	var body []string
	if l.filter {
		body = append(body, sessionFilterLine(m.recentFilter, m.recentFilterEditing, inner))
	}
	if ok {
		now := time.Now()
		if l.header {
			body = append(body, recentRow(nil, false, inner, now))
		}
		for i := l.start; i < l.end; i++ {
			body = append(body, recentRow(&sessions[i], i == m.history.cursor, inner, now))
		}
	} else {
		message := "No recent sessions found."
		if m.history.err != nil {
			message = m.history.err.Error()
		} else if len(m.historyAll) > 0 {
			message = "No matches. Press Esc to clear the filter."
		} else if m.history.loading {
			message = "Loading local sessions…"
		}
		body = append(body, usageNote(message))
		l.detail = 0
	}
	lines := dashBox(title, body, m.width, rows-l.detail, dashOrange)
	if l.detail > 0 {
		info := sanitizeProcessCommand(emptyFallback(selected.cwd, selected.project))
		if selected.meta.Model != "" {
			info += " · " + sanitizeProcessCommand(selected.meta.Model)
		}
		heading := providerName(selected.provider) + " · " + sanitizeProcessCommand(selected.id)
		lines = append(lines, dashBox(heading, []string{dashPaint(recentTitle(selected), usageBrightColor, true), usageNote(info)}, m.width, l.detail, dashBlue)...)
	}
	return strings.Join(lines, "\n")
}

// A nil session draws the column labels with exactly the same widths.
func recentRow(row *recentSession, selected bool, width int, now time.Time) string {
	marker, tool, project, title, age := "  ", "AGENT", "PROJECT", "SESSION", "AGO"
	bg, color, toolColor := usagePanelColor, usageMutedColor, usageMutedColor
	if row != nil {
		tool, toolColor = toolLabel(row.provider), providerColor(row.provider)
		project = sanitizeProcessCommand(emptyFallback(row.project, "—"))
		title, age = recentTitle(*row), usageAgo(row.last, now)
		color = usageTextColor
	}
	if selected {
		marker, bg, color = "▸ ", usageHighlightColor, usageBrightColor
	}
	line := usagePaint(marker, dashOrange, true, bg)
	remaining := width - 2 - 5 // marker and age
	if width >= 28 {
		n := 8 + toolIconWidth()
		line += usagePaint(dashCell(tool, n, false)+" ", toolColor, true, bg)
		remaining -= n + 1
	}
	if width >= 46 {
		n := min(width/4, 28)
		line += usagePaint(dashCell(project, n, false)+" ", color, false, bg)
		remaining -= n + 1
	}
	return line + usagePaint(dashCell(title, remaining, false), color, selected, bg) + usagePaint(dashCell(age, 5, true), usageMutedColor, false, bg)
}

func (m model) recentFooter() string {
	if m.terminalStatus != "" {
		return statusFooter(m.terminalStatus, m.width)
	}
	if m.recentFilterEditing {
		return renderFooterKeys([]footerKey{{"enter", "keep"}, {"esc", "clear"}, {"↑↓", "select"}}, m.width)
	}
	return renderFooterKeys([]footerKey{{"↑↓", "select"}, {"enter", "chat"}, {"R", "resume"}, {"/", "filter"}, {"r", "refresh"}, {"tab", "switch"}, {"?", "help"}, {"q", "quit"}}, m.width)
}
