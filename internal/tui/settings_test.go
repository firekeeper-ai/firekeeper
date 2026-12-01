package tui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/config"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

func settingsKey(m model, key tea.KeyMsg) (model, tea.Cmd) {
	next, cmd := m.Update(key)
	return next.(model), cmd
}

func TestPreferencesStartupAndVisibleNavigation(t *testing.T) {
	for _, start := range configTabs {
		t.Run(string(start), func(t *testing.T) {
			m := NewModel()
			c := config.DefaultTUI()
			c.StartupTab = start
			c.Tabs = []config.Tab{config.TabUsage, config.TabProcesses, config.TabOverview}
			next, cmd := m.Update(preferencesLoadedMsg{preferences: c})
			m = next.(model)
			if m.activeTab != tab(slices.Index(configTabs, start)) || cmd == nil {
				t.Fatal("startup preference not applied or tab not refreshed")
			}
			if start != config.TabProcesses && (!m.codexUsageLoading || !m.claudeUsageLoading) {
				t.Fatal("startup usage view did not refresh providers")
			}
			m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyTab})
			want := c.Tabs[(slices.Index(c.Tabs, start)+1)%len(c.Tabs)]
			if configTabs[m.activeTab] != want {
				t.Fatal("tab order not applied")
			}
		})
	}
	m := NewModel()
	c := config.DefaultTUI()
	c.Tabs = []config.Tab{config.TabUsage, config.TabProcesses}
	m.applyPreferences(c, false)
	for _, key := range []tea.KeyType{tea.KeyTab, tea.KeyShiftTab} {
		m.activeTab = processesTab
		m, _ = settingsKey(m, tea.KeyMsg{Type: key})
		if m.activeTab != usageTab {
			t.Fatal("navigation visited a hidden tab")
		}
	}
	labels := m.visibleTabLabels()
	for index, span := range chipSpans(labels) {
		if got := m.hitTest(span[0], 0); got.kind != hitTab || tab(got.index) != m.visibleTabs()[index] {
			t.Fatal("mouse tabs do not match rendered order")
		}
	}
	if strings.Contains(ansi.Strip(m.dashHeaderLine()), "Overview") {
		t.Fatal("hidden tab still rendered")
	}
}

func TestPreferredProviderWaitsForRefreshAndFallsBack(t *testing.T) {
	m := NewModel()
	c := config.DefaultTUI()
	c.StartupTab, c.UsageProvider = config.TabUsage, event.ProviderClaude
	m.applyPreferences(c, true)
	m.codexUsageLoading = false
	withUsageData(&m, codexProvider)
	m.normalizeUsageProvider()
	if m.usageProvider != claudeProvider {
		t.Fatal("faster provider stole the configured selection")
	}
	withUsageData(&m, claudeProvider)
	m.normalizeUsageProvider()
	if m.usageProvider != claudeProvider || m.preferredUsagePending {
		t.Fatal("preferred provider was not selected when its data arrived")
	}
	m = NewModel()
	m.applyPreferences(c, true)
	withUsageData(&m, copilotProvider)
	m.codexUsageLoading, m.copilotUsageLoading, m.claudeUsageLoading, m.kimiUsageLoading = false, false, false, false
	m.normalizeUsageProvider()
	if m.usageProvider != copilotProvider {
		t.Fatal("unavailable preferred provider did not fall back")
	}
}

func TestSettingsSaveCancelReloadIntegration(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.toml")
	const original = "# reporting\nproviders = []\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	old := preferencesSource
	preferencesSource = func() preferencesLoadedMsg {
		c, err := config.Load(config.Options{Home: home, Getenv: func(key string) string {
			if key == config.EnvConfig {
				return path
			}
			return ""
		}})
		return preferencesLoadedMsg{preferences: c.TUI, path: path, err: err}
	}
	t.Cleanup(func() { preferencesSource = old })
	next, _ := NewModel().Update(loadPreferences())
	m := next.(model)
	m, _ = settingsKey(m, keyRunes(','))
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyRight})
	if m.settings.draft.StartupTab != config.TabOverview || m.activeTab != processesTab {
		t.Fatal("edit applied before save")
	}
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m.settings.confirm {
		t.Fatal("Escape did not ask to save the changed preferences")
	}
	m, _ = settingsKey(m, keyRunes('n'))
	data, err := os.ReadFile(path)
	if err != nil || string(data) != original {
		t.Fatal("cancel changed the config file")
	}
	m, _ = settingsKey(m, keyRunes(','))
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyRight})
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	m, cmd := settingsKey(m, keyRunes('y'))
	if !m.settings.busy || cmd == nil {
		t.Fatal("save did not use a command")
	}
	next, _ = m.Update(cmd())
	m = next.(model)
	if m.settings.open || m.preferences().StartupTab != config.TabOverview || m.activeTab != processesTab {
		t.Fatal("save did not apply preferences while keeping the current view")
	}
	loaded := preferencesSource()
	if loaded.err != nil || loaded.preferences.StartupTab != config.TabOverview {
		t.Fatal("saved preferences not persisted")
	}
	m, _ = settingsKey(m, keyRunes(','))
	m, _ = settingsKey(m, keyRunes('d'))
	if m.settings.draft.StartupTab != config.TabProcesses {
		t.Fatal("reset did not stage defaults")
	}
	m, cmd = settingsKey(m, keyRunes('r'))
	next, _ = m.Update(cmd())
	m = next.(model)
	if m.settings.draft.StartupTab != config.TabOverview || m.activeTab != processesTab {
		t.Fatal("reload did not discard draft or changed active tab")
	}
	m, _ = settingsKey(m, keyRunes('d'))
	m, cmd = settingsKey(m, keyRunes('s'))
	next, _ = m.Update(cmd())
	if next.(model).preferences().StartupTab != config.TabProcesses || preferencesSource().preferences.StartupTab != config.TabProcesses {
		t.Fatal("reset defaults were not saved")
	}
}

func TestSettingsFailuresKeepWorkingPreferences(t *testing.T) {
	m := NewModel()
	m.preferencesLoaded = true
	m.openSettings()
	m.settings.draft.UsageCards = false
	for _, msg := range []tea.Msg{
		preferencesLoadedMsg{err: errors.New("cannot read config")},
		preferencesSavedMsg{err: errors.New("cannot write config")},
		preferencesLoadedMsg{preferences: config.TUI{}},
	} {
		next, _ := m.Update(msg)
		got := next.(model)
		if !got.settings.open || got.settings.status == "" || !got.preferences().UsageCards {
			t.Fatal("failed load/save changed working settings or hid the error")
		}
	}
}

func TestSettingsTabConstraintsAndDraftIsolation(t *testing.T) {
	m := NewModel()
	m.openSettings()
	m.settings.cursor = 2
	moved, _ := settingsKey(m, keyRunes('+'))
	if !reflect.DeepEqual(m.preferences(), config.DefaultTUI()) || m.settings.draft.Tabs[0] != config.TabProcesses {
		t.Fatal("draft reorder mutated live settings or previous model")
	}
	if moved.settings.draft.Tabs[0] != config.TabOverview {
		t.Fatal("tab was not reordered")
	}
	hidden, _ := settingsKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if settingsRows(hidden.settings.draft)[hidden.settings.cursor].tab != config.TabProcesses ||
		hidden.settings.draft.StartupTab != config.TabOverview {
		t.Fatal("hiding a tab lost the selected row or left an invalid startup tab")
	}
	m.settings.draft.Tabs = []config.Tab{config.TabProcesses}
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.settings.draft.Tabs) != 1 || m.settings.status == "" {
		t.Fatal("last tab was hidden without an error")
	}
}

func TestSettingsMouseAndSizeSafety(t *testing.T) {
	for _, size := range [][2]int{{20, 6}, {60, 16}, {100, 35}} {
		m := NewModel()
		m.width, m.height = size[0], size[1]
		next, _ := m.Update(tea.MouseMsg{X: m.width - 3, Y: 0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		m = next.(model)
		if !m.settings.open {
			t.Fatal("Settings button did not open settings")
		}
		next, _ = m.Update(tea.MouseMsg{X: 2, Y: 3, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		m = next.(model)
		if m.settings.draft.StartupTab != config.TabOverview {
			t.Fatal("click did not change the visible setting")
		}
		for range len(settingsRows(m.settings.draft)) {
			m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyDown})
			lines := strings.Split(m.View(), "\n")
			if len(lines) != m.height {
				t.Fatal("settings height exceeds terminal")
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > m.width {
					t.Fatal("settings width exceeds terminal")
				}
			}
		}
	}
}

func TestHelpCanPageToSettingsControls(t *testing.T) {
	m := NewModel()
	m, _ = settingsKey(m, keyRunes('?'))
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEnd})
	if !m.helpOpen || !strings.Contains(ansi.Strip(m.View()), "Stage defaults") {
		t.Fatal("settings controls cannot be reached in help")
	}
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyHome})
	if !m.helpOpen || m.helpScroll != 0 || !strings.Contains(ansi.Strip(m.View()), "Global") {
		t.Fatal("help did not return to the first page")
	}
}

func TestConfiguredPanelsAndHitTargets(t *testing.T) {
	m := dashboardTestModel()
	m.width, m.height = 120, 45
	c := config.DefaultTUI()
	c.ProcessesSummary, c.ProcessesDetails, c.ProcessesRecent = false, false, false
	c.UsageCards, c.UsageDays, c.UsageDetails, c.UsageProjects = false, false, false, false
	c.OverviewProviders = []event.Provider{event.ProviderClaude}
	m.applyPreferences(c, false)
	layout := m.dashboardLayout()
	if layout.summary != 0 || layout.detail != 0 || layout.sessions != m.height-chromeRows {
		t.Fatal("hidden Processes panels still consume space")
	}

	m.activeTab = usageTab
	withUsageData(&m, copilotProvider)
	m.usageProvider = copilotProvider
	m.copilotUsage.History = []copilotHistoricalSession{{ID: "fixture", Title: "fixture session", WorkDir: "/work/example"}}
	page := m.usagePage()
	g := m.usageGeometry(page, m.height-chromeRows-1)
	if g.cards != 0 || g.days != 0 || g.sessions != m.height-chromeRows-1 {
		t.Fatal("hidden Usage panels still consume space")
	}
	list, ok := m.usageSessionListAt(m.height - chromeRows - 1)
	if !ok || list.width != m.width-4 {
		t.Fatal("session hit target did not expand with the list")
	}
	if _, ok := m.usageSessionIndexAt(m.width-5, list.rowTop, m.height-chromeRows-1); !ok {
		t.Fatal("expanded session row is not clickable")
	}
	if _, ok := m.usageProjectAt(m.width-5, list.rowTop, m.height-chromeRows-1); ok {
		t.Fatal("hidden projects panel remains clickable")
	}
	providers := m.overviewProviders(time.Now())
	if len(providers) != 1 || providers[0].Provider != event.ProviderClaude {
		t.Fatal("Overview ignores chosen provider panels")
	}
	for _, details := range []bool{false, true} {
		for _, projects := range []bool{false, true} {
			c.UsageDetails, c.UsageProjects = details, projects
			m.applyPreferences(c, false)
			for _, size := range [][2]int{{20, 6}, {80, 24}, {120, 45}} {
				m.width, m.height = size[0], size[1]
				for _, line := range strings.Split(m.View(), "\n") {
					if ansi.StringWidth(line) > m.width {
						t.Fatal("customized usage exceeds terminal width")
					}
				}
			}
		}
	}
}

func TestHiddenPanelsKeepErrorsVisibleWithoutDuplicateNotices(t *testing.T) {
	for _, cards := range []bool{false, true} {
		for _, days := range []bool{false, true} {
			for _, height := range []int{8, 12, 19, 30} {
				m := NewModel()
				m.width, m.height = 120, height
				m.activeTab, m.usageProvider = usageTab, copilotProvider
				withUsageData(&m, copilotProvider)
				m.copilotHistoryErr = "fixture history unavailable"
				c := config.DefaultTUI()
				c.UsageCards, c.UsageDays = cards, days
				m.applyPreferences(c, false)
				if count := strings.Count(ansi.Strip(m.View()), "fixture history unavailable"); count != 1 {
					t.Fatalf("cards=%v days=%v height=%d: error appears %d times", cards, days, height, count)
				}
			}
		}
	}
}

func TestHiddenRecentSessionsHaveNoActions(t *testing.T) {
	m := NewModel()
	m.recentSessions = []recentSession{{id: "fixture"}}
	c := config.DefaultTUI()
	c.ProcessesRecent = false
	m.applyPreferences(c, false)
	if m.idleListActive() || len(m.recentLines(10)) != 0 || strings.Contains(m.processFooter(), "resume") {
		t.Fatal("hidden recent sessions still have rows or action hints")
	}
	for row := range m.height {
		if hit := m.hitTest(2, row); hit.kind == hitRecent {
			t.Fatal("hidden recent session is clickable")
		}
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("Enter opened a hidden session")
	}
}
