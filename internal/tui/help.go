package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// help.go renders the ? overlay listing every hotkey. While it is open it
// takes over the content area. Page keys scroll; other keys close it without
// running their action. Ctrl+C still quits so the app is never stuck.

type helpKey struct{ key, action string }

type helpSection struct {
	title string
	keys  []helpKey
}

var helpSections = []helpSection{
	{"Global", []helpKey{
		{"Tab / Shift+Tab", "Next / previous visible tab"},
		{", / click Settings", "Configure startup, visible tabs, and panels"},
		{"?", "Show or hide this help"},
		{"q / Ctrl+C", "Quit"},
	}},
	{"Processes", []helpKey{
		{"↑ ↓ / j k", "Select runtime"},
		{"PgUp / PgDn", "Move half a page"},
		{"Home / End", "Jump to first or last runtime"},
		{"Enter", "Expand details inline when the bottom session panel is hidden"},
		{"s", "Switch to the runtime's terminal"},
		{"c", "Open the session's chat history"},
		{"Enter", "With nothing running, open the selected recent session's chat"},
		{"R", "With nothing running, resume the selected recent session in a new tab (Ghostty, iTerm2, Terminal.app)"},
		{"r", "Refresh now"},
	}},
	{"Chat", []helpKey{
		{"↑ ↓ / j k", "Scroll a line"},
		{"PgUp / PgDn", "Scroll a page"},
		{"g / G", "Jump to the first or latest message"},
		{"r / e / o", "Reload / save as HTML / open the saved page"},
		{"Esc / c / q", "Back"},
	}},
	{"Mouse", []helpKey{
		{"Click", "Switch tabs and provider chips; select a session row; sort by a Usage column header; show one project"},
		{"Double-click", "On a row: switch terminal or open chat. Elsewhere: select a token"},
		{"Right-click", "Context menu for the row, chat, or view under the pointer"},
		{"Wheel", "Scroll the list or chat"},
		{"Drag", "Select text; it is copied on release (hold Shift to use the terminal's own selection)"},
		{"Double-click + drag", "Extend the selection by whole words"},
	}},
	{"Overview", []helpKey{
		{"r", "Refresh every provider"},
	}},
	{"Usage", []helpKey{
		{"← → / h l", "Switch provider"},
		{"Enter", "Open the selected session's chat"},
		{"↑ ↓ / j k", "Select a session (PgUp/PgDn/Home/End also work)"},
		{"/", "Filter sessions: title matches first, then project or branch"},
		{"project:NAME", "In the filter: only that project, e.g. /project:firekeeper session"},
		{"Enter / Esc", "Keep the filter / clear it"},
		{"t / a", "Sort by tokens / age (or click TOKENS / AGO); again to reverse, a third time to reset"},
		{"p", "Add or remove project: for the selected session's project (or click one in projects)"},
		{"Esc", "Clear the filter"},
		{"r", "Refresh selected provider"},
	}},
	{"Settings", []helpKey{
		{"↑↓ / Tab", "Select a setting; Shift+Tab goes back"},
		{"←→ / Space / Enter", "Change a value or activate an action"},
		{"1-3 / + / -", "Set visible tab position / move later / earlier"},
		{"s / Esc", "Save and apply / review changes before closing"},
		{"Y / N / Esc", "In save prompt: save / discard / keep editing"},
		{"↑↓ / PgUp/PgDn", "Scroll the save prompt's highlighted changes"},
		{"d / r", "Stage defaults / reload file and discard edits"},
	}},
}

func (m model) updateHelp(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := max(1, m.height-chromeRows-2)
	end := max(0, len(helpLines())-page)
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "pgdown":
		m.helpScroll = min(end, m.helpScroll+page)
		return m, nil
	case "pgup":
		m.helpScroll = max(0, m.helpScroll-page)
		return m, nil
	case "home":
		m.helpScroll = 0
		return m, nil
	case "end":
		m.helpScroll = end
		return m, nil
	}
	m.helpOpen = false
	return m, nil
}

func helpLines() []string {
	keyWidth := 0
	for _, section := range helpSections {
		for _, key := range section.keys {
			keyWidth = max(keyWidth, ansi.StringWidth(key.key))
		}
	}
	var lines []string
	for index, section := range helpSections {
		if index > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, dashPaint(section.title, dashOrange, true))
		for _, key := range section.keys {
			lines = append(lines,
				dashPaint("  "+dashCell(key.key, keyWidth, false)+"  ", dashBlue, true)+
					dashPaint(key.action, usageTextColor, false),
			)
		}
	}
	return lines
}

func (m model) viewHelp(contentRows int) string {
	if contentRows < 1 {
		return ""
	}
	body := helpLines()
	width := min(m.width, 64)
	height := min(contentRows, len(body)+2)
	start := min(m.helpScroll, max(0, len(body)-max(1, height-2)))
	body = body[start:]
	box := dashBox("Keys", body, width, height, dashBlue)
	left := (m.width - width) / 2
	top := (contentRows - height) / 2
	lines := make([]string, 0, contentRows)
	for len(lines) < top {
		lines = append(lines, dashFit("", m.width, usagePanelColor))
	}
	for _, row := range box {
		lines = append(lines, dashFit(dashPaint(strings.Repeat(" ", left), usageTextColor, false)+row, m.width, usagePanelColor))
	}
	for len(lines) < contentRows {
		lines = append(lines, dashFit("", m.width, usagePanelColor))
	}
	return strings.Join(lines[:contentRows], "\n")
}

func (m model) helpFooter() string {
	keys := []footerKey{{"esc", "close"}, {"PgUp/PgDn", "scroll"}}
	_, available := footerVersion(m.width)
	if footerKeysWidth(keys, 1) > available {
		keys[0].action = "back"
	}
	return renderFooterKeys(keys, m.width)
}
