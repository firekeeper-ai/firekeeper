package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

func TestRecentLoadsWhileBusyAndKeepsIdleSeparate(t *testing.T) {
	prev := recentSessionsSource
	t.Cleanup(func() { recentSessionsSource = prev })
	recentSessionsSource = func(ctx context.Context, now time.Time, limit int) ([]recentSession, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing timeout")
		}
		rows := make([]recentSession, limit)
		for i := range rows {
			rows[i] = recentSession{provider: transcript.ProviderCodex, id: fmt.Sprintf("item-%03d", i), last: now.Add(-time.Duration(i) * time.Minute)}
		}
		return rows, nil
	}
	m := NewModel()
	idle := m.maybeLoadRecent()
	m.processGroups = dashboardTestModel().processGroups
	m.processErr = "scan failed"
	m, cmd := sendKeys(t, m, demoKey("shift+tab"))
	if cmd == nil || !m.history.loading || !strings.Contains(m.View(), "Loading local sessions") || m.maybeLoadRecent() != nil {
		t.Fatal("missing or duplicate load while busy")
	}
	m.applyRecentSessions(cmd().(recentSessionsMsg))
	m.applyRecentSessions(idle().(recentSessionsMsg))
	if len(m.history.sessions) != 100 || len(m.idleRecent.sessions) != 10 || m.maybeLoadRecent() != nil {
		t.Fatal("history and idle loads interfered")
	}
	m, _ = sendKeys(t, m, demoKey("pgdown"))
	if m.history.cursor != m.recentPageSize() {
		t.Fatal("page navigation failed")
	}
	m, _ = sendKeys(t, m, demoKey("end"))
	if m.history.cursor != 99 || !strings.Contains(m.View(), "item-099") {
		t.Fatal("last session was not visible")
	}
	m, cmd = sendKeys(t, m, keyRunes('r'))
	if cmd == nil || !m.history.loading || m.history.cursor != 99 {
		t.Fatal("manual refresh lost selection or did not start")
	}
	m, _ = sendKeys(t, m, demoKey("home"))
	if m.history.cursor != 0 {
		t.Fatal("home did not select the first session")
	}
}

func recentTabModel() model {
	m := idleRecentModel(90, 24)
	m.activeTab = recentTab
	m.processGroups = dashboardTestModel().processGroups
	m.applyRecentSessions(recentSessionsMsg{tab: recentTab, sessions: m.idleRecent.sessions, loadedAt: time.Now()})
	return m
}

func TestRecentFilterAndSelection(t *testing.T) {
	m := recentTabModel()
	m.usageFilter = "independent"
	m, _ = sendKeys(t, m, typed("/project:projClaude")...)
	m, _ = sendKeys(t, m, demoKey("enter"))
	if len(m.history.sessions) != 1 || m.recentFilterEditing || m.chat.open || m.usageFilter != "independent" {
		t.Fatal("filter did not stay local to Recent")
	}
	m, _ = sendKeys(t, m, demoKey("esc"))
	if m.history.cursor != 2 {
		t.Fatal("clearing lost selection")
	}
	chosen := m.history.sessions[2]
	other := chosen
	other.provider = transcript.ProviderGemini
	m.applyRecentSessions(recentSessionsMsg{tab: recentTab, sessions: []recentSession{other, chosen}})
	m, cmd := sendKeys(t, m, demoKey("enter"))
	if cmd == nil || !m.chat.open || m.chat.provider != chosen.provider || m.chat.meta.ID != chosen.id {
		t.Fatal("refresh changed the selected provider")
	}
	m, _ = sendKeys(t, m, demoKey("esc"))
	m, _ = sendKeys(t, m, typed("/qRmissing")...)
	if !strings.Contains(m.View(), "No matches") || m.recentFilter != "qRmissing" {
		t.Fatal("filter keys treated as commands")
	}
	for _, key := range []string{"enter", "end", "down", "R", "enter"} {
		var cmd tea.Cmd
		m, cmd = sendKeys(t, m, demoKey(key))
		if cmd != nil || m.chat.open || m.history.cursor != 0 {
			t.Fatalf("empty list acted on %s", key)
		}
	}
	m, _ = sendKeys(t, m, demoKey("esc"))
	if len(m.history.sessions) != 2 {
		t.Fatal("Esc did not clear filter")
	}
}

func TestRecentMouseAndSize(t *testing.T) {
	fakeClock(t)
	m := recentTabModel()
	m.activeTab = processesTab
	m = press(m, strings.Index(ansi.Strip(m.View()), "Recent"), 0)
	if m.activeTab != recentTab {
		t.Fatal("Recent tab click missed")
	}
	m, _ = sendKeys(t, m, typed("/title")...)
	y := rowOf(t, m, "title Gemini")
	menu := rightClick(m, 20, y)
	if menu.menu == nil || menu.history.cursor != 3 || menu.recentFilterEditing || menu.menu.items[1].key.String() != "R" {
		t.Fatal("right click missed session")
	}
	m = press(m, 20, y)
	m, cmd := pressCmd(m, 20, y)
	if cmd == nil || !m.chat.open || m.chat.provider != transcript.ProviderGemini {
		t.Fatal("double click missed session")
	}
	m, _ = sendKeys(t, m, demoKey("esc"))
	m = wheelMsg(m, tea.MouseButtonWheelDown)
	if m.history.cursor != 4 {
		t.Fatal("wheel missed Recent")
	}
	m, _ = sendKeys(t, m, demoKey("end"))
	m.history.sessions[6].title = "界\n\x1b[31m" + strings.Repeat("字", 100)
	for _, size := range [][2]int{{20, 6}, {32, 10}, {50, 14}, {80, 24}, {142, 40}} {
		m.width, m.height = size[0], size[1]
		lines := strings.Split(m.View(), "\n")
		if !strings.Contains(ansi.Strip(lines[0]), "[ Recent ]") {
			t.Fatalf("missing active tab at %v", size)
		}
		if len(lines) != m.height {
			t.Fatalf("height %v", size)
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > m.width || strings.Contains(line, "\x1b[31m") {
				t.Fatalf("unsafe line at %v", size)
			}
		}
		y := rowOf(t, m, "▸")
		if got := m.hitTest(5, y); got != (hit{hitRecent, 6}) {
			t.Fatalf("wrong row at %v: %v", size, got)
		}
	}
}
