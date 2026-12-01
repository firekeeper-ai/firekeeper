package tui

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/config"
)

func changedSettingsModel() model {
	m := NewModel()
	m.width, m.height = 100, 30
	m.preferencesLoaded = true
	m.openSettings()
	m.settings.draft.StartupTab = config.TabUsage
	m.settings.draft.UsageDays = false
	return m
}

func TestSettingsNumberKeysMoveSelectedTab(t *testing.T) {
	for _, tt := range []struct {
		selected int
		key      rune
		want     []config.Tab
	}{
		{0, '3', []config.Tab{config.TabOverview, config.TabUsage, config.TabProcesses}},
		{2, '1', []config.Tab{config.TabUsage, config.TabProcesses, config.TabOverview}},
		{0, '2', []config.Tab{config.TabOverview, config.TabProcesses, config.TabUsage}},
		{1, '2', []config.Tab{config.TabProcesses, config.TabOverview, config.TabUsage}},
	} {
		m := NewModel()
		m.openSettings()
		m.settings.cursor = 2 + tt.selected
		next, cmd := settingsKey(m, keyRunes(tt.key))
		if cmd != nil || !slices.Equal(next.settings.draft.Tabs, tt.want) {
			t.Fatal("number key did not move the selected tab to the requested position")
		}
		if settingsRows(next.settings.draft)[next.settings.cursor].tab != configTabs[tt.selected] {
			t.Fatal("reordering lost the selected tab")
		}
		if !slices.Equal(m.settings.draft.Tabs, config.DefaultTUI().Tabs) ||
			!slices.Equal(next.preferences().Tabs, config.DefaultTUI().Tabs) {
			t.Fatal("reordering mutated the previous draft or applied before saving")
		}
		if err := next.settings.draft.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSettingsNumbersDoNotShowHiddenTabsOrAcceptInvalidPositions(t *testing.T) {
	m := NewModel()
	m.openSettings()
	m.settings.draft.Tabs = []config.Tab{config.TabProcesses, config.TabOverview}
	for _, tt := range []struct {
		cursor int
		key    rune
	}{
		{2, '0'}, {2, '3'}, {2, '9'}, {4, '1'},
	} {
		m.settings.cursor = tt.cursor
		next, cmd := settingsKey(m, keyRunes(tt.key))
		if cmd != nil || !slices.Equal(next.settings.draft.Tabs, m.settings.draft.Tabs) || next.settings.status == "" {
			t.Fatal("invalid position or hidden tab changed the order without an error")
		}
	}
	m.settings.cursor = 0
	next, _ := settingsKey(m, keyRunes('2'))
	if !reflect.DeepEqual(next.settings.draft, m.settings.draft) {
		t.Fatal("number key reordered tabs when another setting was selected")
	}
}

func TestSettingsHighlightsAndConfirmationUseSameChanges(t *testing.T) {
	m := changedSettingsModel()
	m.settings.draft.Tabs = []config.Tab{config.TabUsage, config.TabProcesses, config.TabOverview}
	changes := m.settingsChanges()
	if len(changes) != 5 {
		t.Fatalf("want startup, chart, and three tab positions; got %d changes", len(changes))
	}
	for _, change := range changes {
		found := false
		for _, line := range strings.Split(m.View(), "\n") {
			if strings.Contains(ansi.Strip(line), change.label) {
				found = strings.Contains(line, dashYellow) && strings.Contains(ansi.Strip(line), "*")
				break
			}
		}
		if !found {
			t.Fatalf("changed setting %s lacks color and a non-color marker", change.label)
		}
	}
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m.settings.confirm {
		t.Fatal("changed settings did not open save confirmation")
	}
	view := ansi.Strip(m.View())
	for _, change := range changes {
		if !strings.Contains(view, change.label+": "+change.before+" -> "+change.after) {
			t.Fatalf("confirmation omits before/after for %s", change.label)
		}
	}
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	m.settings.draft = m.preferences().Clone()
	if len(m.settingsChanges()) != 0 || strings.Contains(ansi.Strip(m.View()), "*") {
		t.Fatal("reverting changes left dirty highlights")
	}
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.settings.open {
		t.Fatal("unchanged settings prompted instead of closing")
	}
}

func TestOverviewOrderOnlyChangeIsNotLost(t *testing.T) {
	m := NewModel()
	m.openSettings()
	providers := m.settings.draft.OverviewProviders
	providers[0], providers[1] = providers[1], providers[0]
	changes := m.settingsChanges()
	if len(changes) != 2 || !strings.HasPrefix(changes[0].label, "Overview: ") {
		t.Fatal("provider order changes were not highlighted and included in confirmation")
	}
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m.settings.confirm {
		t.Fatal("Escape discarded an order-only change")
	}
}

func TestSettingsExitConfirmationDecisions(t *testing.T) {
	for _, exit := range []string{"esc", "q", "cancel"} {
		m := changedSettingsModel()
		if exit == "cancel" {
			for index, row := range settingsRows(m.settings.draft) {
				if row.action == "cancel" {
					m.settings.cursor = index
				}
			}
			exit = "enter"
		}
		m, cmd := settingsKey(m, demoKey(exit))
		if cmd != nil || !m.settings.open || !m.settings.confirm {
			t.Fatal("leaving settings bypassed the confirmation")
		}
		draft := m.settings.draft.Clone()
		for _, key := range []string{"s", "r", "d", "enter", "1", "q"} {
			m, cmd = settingsKey(m, demoKey(key))
			if cmd != nil || !m.settings.confirm || !reflect.DeepEqual(m.settings.draft, draft) {
				t.Fatal("confirmation accepted an ambiguous choice or edited settings")
			}
		}
		m, _ = settingsKey(m, demoKey("esc"))
		if m.settings.confirm || !m.settings.open || !reflect.DeepEqual(m.settings.draft, draft) {
			t.Fatal("Escape from confirmation did not preserve edits")
		}
		m, _ = settingsKey(m, demoKey("esc"))
		m, cmd = settingsKey(m, keyRunes('N'))
		if cmd != nil || m.settings.open || !reflect.DeepEqual(m.preferences(), config.DefaultTUI()) {
			t.Fatal("No saved changes or failed to close")
		}
	}
}

func TestSettingsConfirmationSaveFailureKeepsDraft(t *testing.T) {
	m := changedSettingsModel()
	m.preferencesPath = t.TempDir() // a directory cannot be used as the config file
	m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	m, cmd := settingsKey(m, keyRunes('Y'))
	if cmd == nil || !m.settings.busy {
		t.Fatal("Yes did not start a save command")
	}
	before := m.settings.draft.Clone()
	next, blocked := settingsKey(m, keyRunes('n'))
	if blocked != nil || !next.settings.open || !next.settings.confirm {
		t.Fatal("a choice interrupted an in-flight save")
	}
	result, _ := m.Update(cmd())
	m = result.(model)
	if m.settings.busy || !m.settings.confirm || m.settings.status == "" ||
		!reflect.DeepEqual(m.settings.draft, before) || len(m.settingsChanges()) == 0 {
		t.Fatal("failed save lost the draft, confirmation, or error")
	}
}

func TestSettingsConfirmationFitsScrollsAndMouseChoices(t *testing.T) {
	for _, size := range [][2]int{{20, 6}, {60, 12}, {100, 30}} {
		m := changedSettingsModel()
		m.width, m.height = size[0], size[1]
		m, _ = settingsKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		for _, key := range []tea.KeyType{tea.KeyEnd, tea.KeyPgUp, tea.KeyHome, tea.KeyPgDown} {
			m, _ = settingsKey(m, tea.KeyMsg{Type: key})
			lines := strings.Split(m.View(), "\n")
			if len(lines) != m.height {
				t.Fatal("confirmation does not fit the terminal height")
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > m.width {
					t.Fatal("confirmation exceeds terminal width")
				}
			}
			if !strings.Contains(ansi.Strip(lines[m.height-3]), settingsNoLabel) {
				t.Fatal("decision buttons scrolled out of view")
			}
		}
		before := m.settings.draft.Clone()
		next, _ := m.Update(tea.MouseMsg{X: 2, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		if !next.(model).settings.confirm || !reflect.DeepEqual(next.(model).settings.draft, before) {
			t.Fatal("clicking the change list edited the draft")
		}
		next, cmd := m.Update(tea.MouseMsg{X: 3 + len(settingsYesLabel), Y: m.height - 3, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		if cmd != nil || next.(model).settings.open {
			t.Fatal("No button did not discard and close")
		}
		m.preferencesPath = t.TempDir()
		next, cmd = m.Update(tea.MouseMsg{X: 2, Y: m.height - 3, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		if cmd == nil || !next.(model).settings.busy {
			t.Fatal("Yes button did not start saving")
		}
	}
}
