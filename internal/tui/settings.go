package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/firekeeper-ai/firekeeper/internal/config"
)

type settingsState struct {
	open, busy    bool
	confirm       bool
	confirmScroll int
	draft         config.TUI
	cursor        int
	status        string
}

type preferencesLoadedMsg struct {
	preferences config.TUI
	path        string
	err         error
}

type preferencesSavedMsg struct{ err error }

var preferencesSource = func() preferencesLoadedMsg {
	path, err := config.ResolvePath("", nil)
	if err != nil {
		return preferencesLoadedMsg{err: err}
	}
	c, err := config.Load(config.Options{})
	return preferencesLoadedMsg{preferences: c.TUI, path: path, err: err}
}

func loadPreferences() tea.Msg { return preferencesSource() }

func (m model) preferences() config.TUI {
	if m.tuiPreferences == nil {
		return config.DefaultTUI()
	}
	return *m.tuiPreferences
}

var configTabs = []config.Tab{config.TabProcesses, config.TabOverview, config.TabUsage}

func (m model) visibleTabs() []tab {
	var tabs []tab
	for _, name := range m.preferences().Tabs {
		tabs = append(tabs, tab(slices.Index(configTabs, name)))
	}
	return tabs
}

func (m model) visibleTabLabels() []string {
	var labels []string
	for _, t := range m.visibleTabs() {
		labels = append(labels, tabLabels[t])
	}
	return labels
}

func (m *model) cycleTab(delta int) tea.Cmd {
	tabs := m.visibleTabs()
	index := slices.Index(tabs, m.activeTab)
	return m.switchTab(tabs[(index+delta+len(tabs))%len(tabs)])
}

func (m *model) applyPreferences(c config.TUI, startup bool) tea.Cmd {
	c = c.Clone()
	m.tuiPreferences = &c
	if startup {
		m.usageProvider = usageProvider(slices.Index(usageProviderNames, c.UsageProvider))
		m.preferredUsagePending = true
	}
	m.ensureSelectedProcessVisible()
	if startup || !slices.Contains(m.visibleTabs(), m.activeTab) {
		return m.switchTab(tab(slices.Index(configTabs, c.StartupTab)))
	}
	return nil
}

func (m *model) openSettings() {
	m.clearSelection()
	m.menu = nil
	m.settings = settingsState{open: true, draft: m.preferences().Clone()}
}

func (m model) updatePreferencesLoaded(msg preferencesLoadedMsg) (tea.Model, tea.Cmd) {
	startup := !m.preferencesLoaded
	m.preferencesLoaded = true
	m.settings.busy = false
	m.preferencesPath = msg.path
	if msg.err != nil {
		if !m.settings.open {
			m.openSettings()
		}
		m.settings.status = sanitizeProcessCommand(msg.err.Error())
		return m, nil
	}
	if err := msg.preferences.Validate(); err != nil {
		m.openSettings()
		m.settings.status = err.Error()
		return m, nil
	}
	cmd := m.applyPreferences(msg.preferences, startup)
	if m.settings.open {
		m.settings.draft = msg.preferences.Clone()
		m.settings.status = "Loaded from file."
	}
	return m, cmd
}

type settingRow struct {
	label, value string
	change       func(*config.TUI, int) error
	action       string
	tab          config.Tab
}

func settingsRows(c config.TUI) []settingRow {
	rows := []settingRow{
		{label: "Startup tab", value: string(c.StartupTab), change: func(c *config.TUI, delta int) error {
			index := slices.Index(c.Tabs, c.StartupTab)
			c.StartupTab = c.Tabs[(index+delta+len(c.Tabs))%len(c.Tabs)]
			return nil
		}},
		{label: "Default Usage provider", value: string(c.UsageProvider), change: func(c *config.TUI, delta int) error {
			index := slices.Index(usageProviderNames, c.UsageProvider)
			c.UsageProvider = usageProviderNames[(index+delta+len(usageProviderNames))%len(usageProviderNames)]
			return nil
		}},
	}
	// Visible tabs come first, in their configured order; hidden ones follow.
	tabs := slices.Clone(c.Tabs)
	for _, t := range configTabs {
		if !slices.Contains(tabs, t) {
			tabs = append(tabs, t)
		}
	}
	for _, t := range tabs {
		value := settingsVisibility(slices.Index(c.Tabs, t))
		rows = append(rows, settingRow{label: "Tab: " + string(t), value: value, tab: t, change: func(c *config.TUI, _ int) error {
			if index := slices.Index(c.Tabs, t); index >= 0 {
				if len(c.Tabs) == 1 {
					return fmt.Errorf("Keep at least one tab visible.")
				}
				c.Tabs = slices.Delete(c.Tabs, index, index+1)
				if c.StartupTab == t {
					c.StartupTab = c.Tabs[0]
				}
			} else {
				c.Tabs = append(c.Tabs, t)
			}
			return nil
		}})
	}
	for _, p := range config.DefaultTUI().OverviewProviders {
		rows = append(rows, settingRow{label: "Overview: " + providerName(p), value: settingsVisibility(slices.Index(c.OverviewProviders, p)), change: func(c *config.TUI, _ int) error {
			if index := slices.Index(c.OverviewProviders, p); index >= 0 {
				c.OverviewProviders = slices.Delete(c.OverviewProviders, index, index+1)
			} else {
				c.OverviewProviders = append(c.OverviewProviders, p)
			}
			return nil
		}})
	}
	for _, field := range []struct {
		label string
		ptr   func(*config.TUI) *bool
	}{
		{"Processes: summary", func(c *config.TUI) *bool { return &c.ProcessesSummary }},
		{"Processes: session details", func(c *config.TUI) *bool { return &c.ProcessesDetails }},
		{"Processes: recent sessions", func(c *config.TUI) *bool { return &c.ProcessesRecent }},
		{"Usage: summary cards", func(c *config.TUI) *bool { return &c.UsageCards }},
		{"Usage: daily chart", func(c *config.TUI) *bool { return &c.UsageDays }},
		{"Usage: session details", func(c *config.TUI) *bool { return &c.UsageDetails }},
		{"Usage: projects", func(c *config.TUI) *bool { return &c.UsageProjects }},
	} {
		rows = append(rows, settingRow{label: field.label, value: onOff(*field.ptr(&c)), change: func(c *config.TUI, _ int) error {
			p := field.ptr(c)
			*p = !*p
			return nil
		}})
	}
	return append(rows,
		settingRow{label: "Save and apply", action: "save"},
		settingRow{label: "Cancel", action: "cancel"},
		settingRow{label: "Reset to defaults (save to keep)", action: "reset"},
		settingRow{label: "Reload file (discard edits)", action: "reload"},
	)
}

func settingsVisibility(index int) string {
	if index < 0 {
		return "hidden"
	}
	return fmt.Sprintf("shown (%d)", index+1)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (m model) settingsAction(action string) (tea.Model, tea.Cmd) {
	switch action {
	case "cancel":
		if len(m.settingsChanges()) > 0 {
			m.settings.confirm = true
			m.settings.confirmScroll = 0
			m.settings.status = ""
			return m, nil
		}
		m.settings.open = false
	case "discard":
		m.settings.confirm = false
		m.settings.open = false
	case "edit":
		m.settings.confirm = false
	case "reset":
		m.settings.draft = config.DefaultTUI()
		m.settings.status = "Defaults selected. Save to keep, Esc to review."
	case "reload":
		m.settings.busy = true
		m.settings.status = "Reloading..."
		return m, loadPreferences
	case "save":
		if m.preferencesPath == "" {
			m.settings.status = "Config path unavailable; reload before saving."
			return m, nil
		}
		m.settings.busy = true
		m.settings.status = "Saving..."
		path, draft := m.preferencesPath, m.settings.draft.Clone()
		return m, func() tea.Msg { return preferencesSavedMsg{err: config.SaveTUI(path, draft)} }
	}
	return m, nil
}

func (m model) settingsKeyAction(key string) string {
	if m.settings.confirm {
		switch key {
		case "y", "Y":
			return "save"
		case "n", "N":
			return "discard"
		case "esc":
			return "edit"
		}
		return ""
	}
	switch key {
	case "esc", "q":
		return "cancel"
	case "s":
		return "save"
	case "d":
		return "reset"
	case "r":
		return "reload"
	case "enter", " ":
		return settingsRows(m.settings.draft)[m.settings.cursor].action
	}
	return ""
}

func (m model) updateSettingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.settings.busy {
		return m, nil
	}
	if action := m.settingsKeyAction(key); action != "" {
		return m.settingsAction(action)
	}
	if m.settings.confirm {
		return m.updateSettingsConfirmKey(msg)
	}
	rows := settingsRows(m.settings.draft)
	switch key {
	case "up", "k", "shift+tab":
		m.settings.cursor = (m.settings.cursor + len(rows) - 1) % len(rows)
	case "down", "j", "tab":
		m.settings.cursor = (m.settings.cursor + 1) % len(rows)
	case "home":
		m.settings.cursor = 0
	case "end":
		m.settings.cursor = len(rows) - 1
	case "pgup":
		m.settings.cursor = max(0, m.settings.cursor-m.settingsCapacity())
	case "pgdown":
		m.settings.cursor = min(len(rows)-1, m.settings.cursor+m.settingsCapacity())
	case "1", "2", "3", "4", "5", "6", "7", "8", "9", "0", "+", "-":
		t := rows[m.settings.cursor].tab
		c := m.settings.draft.Clone()
		index := slices.Index(c.Tabs, t)
		if t == "" {
			return m, nil
		}
		if index < 0 {
			m.settings.status = "Show this tab with Space before choosing its position."
			return m, nil
		}
		target := int(key[0]) - int('1')
		switch key {
		case "+":
			target = index + 1
		case "-":
			target = index - 1
		}
		if target < 0 || target >= len(c.Tabs) {
			m.settings.status = fmt.Sprintf("Choose a position from 1 to %d.", len(c.Tabs))
			return m, nil
		}
		c.Tabs = slices.Delete(c.Tabs, index, index+1)
		c.Tabs = slices.Insert(c.Tabs, target, t)
		m.settings.draft = c
		m.settings.cursor += target - index
		m.settings.status = ""
	case "enter", " ", "left", "right", "h", "l":
		row := rows[m.settings.cursor]
		if row.action != "" {
			return m, nil
		}
		delta := 1
		if key == "left" || key == "h" {
			delta = -1
		}
		c := m.settings.draft.Clone()
		if err := row.change(&c, delta); err != nil {
			m.settings.status = err.Error()
		} else {
			m.settings.draft = c
			if row.tab != "" {
				for index, candidate := range settingsRows(c) {
					if candidate.tab == row.tab {
						m.settings.cursor = index
						break
					}
				}
			}
			m.settings.status = ""
		}
	}
	return m, nil
}

func (m model) settingsCapacity() int { return max(1, m.height-chromeRows-3) }

func (m model) settingsStart() int {
	return max(0, m.settings.cursor-m.settingsCapacity()+1)
}

func (m model) viewSettings(contentRows int) string {
	if m.settings.confirm {
		return m.viewSettingsConfirm(contentRows)
	}
	rows := settingsRows(m.settings.draft)
	changes := m.settingsChanges()
	changed := make(map[string]bool, len(changes))
	for _, change := range changes {
		changed[change.label] = true
	}
	title := " Settings - display only; reporting is unchanged"
	if len(changes) > 0 {
		title = fmt.Sprintf(" Settings - %d unsaved changes (* highlighted)", len(changes))
	}
	lines := []string{
		dashPaint(title, dashOrange, true),
		dashPaint(" "+sanitizeProcessCommand(m.preferencesPath), usageMutedColor, false),
	}
	start := m.settingsStart()
	for index := start; index < min(start+m.settingsCapacity(), len(rows)); index++ {
		row := rows[index]
		label := row.label
		if row.value != "" {
			label = dashCell(label, max(0, m.width-5-len(row.value)), false) + ": " + row.value
		}
		marker, color := " ", usageTextColor
		if changed[row.label] {
			marker, color = "*", dashYellow
		}
		line := " " + marker + " " + label
		if index == m.settings.cursor {
			line = ">" + marker + " " + label
			if !changed[row.label] {
				color = dashOrange
			}
			lines = append(lines, usagePaint(line, color, true, usageHighlightColor))
		} else {
			lines = append(lines, dashPaint(line, color, changed[row.label]))
		}
	}
	for len(lines) < contentRows-1 {
		lines = append(lines, "")
	}
	status := m.settings.status
	if status == "" {
		status = "Choose a row; Enter changes it. Startup defaults apply next launch."
	}
	if rows[m.settings.cursor].tab != "" && m.settings.status == "" {
		status = fmt.Sprintf("1-%d: set tab position. Space: show/hide. +/- also reorder.", len(m.settings.draft.Tabs))
	}
	lines = append(lines, dashPaint(" "+status, dashYellow, false))
	for index := range lines {
		lines[index] = dashFit(lines[index], m.width, usagePanelColor)
	}
	return strings.Join(lines[:min(contentRows, len(lines))], "\n")
}

func (m model) settingsFooter() string {
	if m.settings.confirm {
		return renderFooterKeys([]footerKey{{"y", "save"}, {"n", "discard"}, {"esc", "edit"}, {"↑↓", "scroll"}}, m.width)
	}
	return renderFooterKeys([]footerKey{{"s", "save"}, {"esc", "back"}, {"r", "reload"}, {"d", "defaults"}, {"↑↓", "select"}, {"enter", "change"}}, m.width)
}

func (m model) updateSettingsMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.settings.busy || msg.Action != tea.MouseActionPress {
		return m, nil
	}
	if m.settings.confirm {
		return m.updateSettingsConfirmMouse(msg)
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return m.updateSettingsKey(tea.KeyMsg{Type: tea.KeyUp})
	case tea.MouseButtonWheelDown:
		return m.updateSettingsKey(tea.KeyMsg{Type: tea.KeyDown})
	case tea.MouseButtonLeft:
		index := m.settingsStart() + msg.Y - 3
		if msg.X >= 0 && msg.X < m.width && msg.Y >= 3 && msg.Y < m.height-2 && index < len(settingsRows(m.settings.draft)) {
			m.settings.cursor = index
			return m.updateSettingsKey(tea.KeyMsg{Type: tea.KeyEnter})
		}
	}
	return m, nil
}
