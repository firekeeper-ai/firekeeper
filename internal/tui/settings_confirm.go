package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type settingChange struct {
	label, before, after string
}

// Compare by label, not position: hiding or moving a tab reorders its row.
// The same changes drive the row highlights and the save confirmation.
func (m model) settingsChanges() []settingChange {
	before := map[string]string{}
	for _, row := range settingsRows(m.preferences()) {
		before[row.label] = row.value
	}
	var changes []settingChange
	for _, row := range settingsRows(m.settings.draft) {
		if row.value != "" && row.value != before[row.label] {
			changes = append(changes, settingChange{row.label, before[row.label], row.value})
		}
	}
	return changes
}

func (m model) settingsConfirmLines() []string {
	var lines []string
	for _, change := range m.settingsChanges() {
		text := fmt.Sprintf("* %s: %s -> %s", change.label, change.before, change.after)
		lines = append(lines, chatWrap(text, max(1, m.width-2))...)
	}
	return lines
}

func (m model) settingsConfirmCapacity() int { return max(1, m.height-chromeRows-3) }

func (m model) settingsConfirmMaxScroll() int {
	return max(0, len(m.settingsConfirmLines())-m.settingsConfirmCapacity())
}

func (m model) updateSettingsConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if action := m.settingsKeyAction(msg.String()); action != "" {
		return m.settingsAction(action)
	}
	switch msg.String() {
	case "up", "k":
		m.settings.confirmScroll = max(0, min(m.settings.confirmScroll, m.settingsConfirmMaxScroll())-1)
	case "down", "j":
		m.settings.confirmScroll = min(m.settingsConfirmMaxScroll(), m.settings.confirmScroll+1)
	case "pgup":
		m.settings.confirmScroll = max(0, m.settings.confirmScroll-m.settingsConfirmCapacity())
	case "pgdown":
		m.settings.confirmScroll = min(m.settingsConfirmMaxScroll(), m.settings.confirmScroll+m.settingsConfirmCapacity())
	case "home":
		m.settings.confirmScroll = 0
	case "end":
		m.settings.confirmScroll = m.settingsConfirmMaxScroll()
	}
	return m, nil
}

const settingsYesLabel = "[Y] Yes"
const settingsNoLabel = "[N] No"

func (m model) viewSettingsConfirm(contentRows int) string {
	preview := m.settingsConfirmLines()
	start := min(m.settings.confirmScroll, m.settingsConfirmMaxScroll())
	lines := []string{dashPaint(" Save changes?", dashOrange, true)}
	for _, line := range preview[start:min(len(preview), start+m.settingsConfirmCapacity())] {
		lines = append(lines, dashPaint(" "+line, dashYellow, true))
	}
	for len(lines) < contentRows-2 {
		lines = append(lines, "")
	}
	lines = append(lines, " "+dashPaint(settingsYesLabel, dashGreen, true)+"  "+dashPaint(settingsNoLabel, dashRed, true))
	status := m.settings.status
	if status == "" {
		status = "Yes saves; No discards. Esc returns to editing."
		if m.settingsConfirmMaxScroll() > 0 {
			status = fmt.Sprintf("Changes %d-%d/%d; Up/Down scroll. Esc: edit.", start+1, min(len(preview), start+m.settingsConfirmCapacity()), len(preview))
		}
	}
	lines = append(lines, dashPaint(" "+status, dashYellow, false))
	for index := range lines {
		lines[index] = dashFit(lines[index], m.width, usagePanelColor)
	}
	return strings.Join(lines[:min(contentRows, len(lines))], "\n")
}

func (m model) updateSettingsConfirmMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return m.updateSettingsConfirmKey(tea.KeyMsg{Type: tea.KeyUp})
	case tea.MouseButtonWheelDown:
		return m.updateSettingsConfirmKey(tea.KeyMsg{Type: tea.KeyDown})
	case tea.MouseButtonLeft:
		if msg.Y != m.height-3 || msg.X < 0 || msg.X >= m.width {
			return m, nil
		}
		if msg.X >= 1 && msg.X < 1+len(settingsYesLabel) {
			return m.updateSettingsConfirmKey(keyRunes('y'))
		}
		start := 3 + len(settingsYesLabel)
		if msg.X >= start && msg.X < start+len(settingsNoLabel) {
			return m.updateSettingsConfirmKey(keyRunes('n'))
		}
	}
	return m, nil
}
