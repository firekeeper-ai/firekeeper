package tui

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

func TestResumeArgs(t *testing.T) {
	cases := map[transcript.Provider][]string{
		transcript.ProviderCodex:    {"codex", "resume", "abc-123"},
		transcript.ProviderCopilot:  {"copilot", "--resume=abc-123"},
		transcript.ProviderClaude:   {"claude", "--resume", "abc-123"},
		transcript.ProviderKimi:     {"kimi", "--session", "abc-123"},
		transcript.ProviderOpenCode: {"opencode", "--session", "abc-123"},
		transcript.ProviderGemini:   {"gemini", "--resume", "abc-123"},
		transcript.ProviderCursor:   {"cursor-agent", "--resume", "abc-123"},
		transcript.ProviderGrok:     {"grok", "--resume", "abc-123"},
	}
	for _, provider := range transcript.Providers() {
		want, ok := cases[provider]
		if !ok {
			t.Fatalf("no resume case for provider %q", provider)
		}
		got, err := resumeArgs(provider, "abc-123")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, %v", provider, got, err)
		}
	}
	if _, err := resumeArgs("unknown", "abc"); err == nil {
		t.Error("unknown provider accepted")
	}
	for _, id := range []string{"", "-rf", "a b", "a;rm -rf /", "a$(x)", "a'b", "a\nb"} {
		if _, err := resumeArgs(transcript.ProviderClaude, id); err == nil {
			t.Errorf("id %q accepted", id)
		}
	}
}

func TestResumeShellLineQuotes(t *testing.T) {
	got := resumeShellLine([]string{"claude", "--resume", "abc"}, "/work/it's here")
	want := `cd '/work/it'\''s here' && 'claude' '--resume' 'abc'`
	if got != want {
		t.Fatalf("got %s", got)
	}
	if got := resumeShellLine([]string{"codex"}, ""); strings.Contains(got, "cd ") {
		t.Fatalf("cd without cwd: %s", got)
	}
}

func TestOpenResumeTab(t *testing.T) {
	var scripts, calls [][]string
	run := func(script string, args ...string) (string, error) {
		scripts = append(scripts, []string{script})
		calls = append(calls, args)
		return "ok", nil
	}
	for _, c := range []struct{ term, app string }{{"ghostty", "Ghostty"}, {"iTerm.app", "iTerm2"}, {"Apple_Terminal", "Terminal.app"}} {
		got, err := openResumeTab("darwin", c.term, "LINE", "/cwd", run)
		if err != nil || got != c.app {
			t.Fatalf("%s: %q, %v", c.term, got, err)
		}
		last := len(calls) - 1
		if calls[last][0] != "LINE" || calls[last][1] != "/cwd" || scripts[last][0] != resumeTerminalScripts[c.app] {
			t.Fatalf("%s: script not run with line and cwd: %v", c.app, calls[last])
		}
	}
	for _, c := range []struct{ goos, term string }{{"darwin", "tmux"}, {"darwin", ""}, {"linux", "ghostty"}, {"windows", ""}} {
		_, err := openResumeTab(c.goos, c.term, "LINE", "/cwd", run)
		if err == nil || !strings.Contains(err.Error(), "run: LINE") || len(calls) != 3 {
			t.Errorf("%v: unsupported terminal ran script or hid the command: %v", c, err)
		}
	}
	_, err := openResumeTab("darwin", "ghostty", "LINE", "/cwd", func(string, ...string) (string, error) { return "", errors.New("denied") })
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("runner error lost: %v", err)
	}
}

func TestResumeKeyOnIdleList(t *testing.T) {
	m := idleRecentModel(90, 22)
	m.idleRecent.sessions[0].provider = transcript.ProviderClaude
	m.idleRecent.sessions[0].id = "abc-123"
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	if cmd == nil || !strings.Contains(next.(model).terminalStatus, "resuming Claude") {
		t.Fatalf("R did not start a resume: %q", next.(model).terminalStatus)
	}
	m.idleRecent.sessions[0].id = "bad id"
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	if cmd == nil || !strings.Contains(next.(model).terminalStatus, "resume failed") {
		t.Fatalf("bad id resumed: %q", next.(model).terminalStatus)
	}
	next, _ = next.(model).Update(resumeResultMsg{app: "Ghostty"})
	if got := next.(model).terminalStatus; got != "resumed in a new Ghostty tab" {
		t.Fatalf("status = %q", got)
	}
}

// Run as a stand-in for the CLI. Compare complete arguments, including
// boundaries, without invoking a shell or opening real terminals.
func runRexHelper() {
	if want := os.Getenv("FIREKEEPER_TEST_REX_ARGS"); want != "" && len(os.Args) > 1 && os.Args[1] == "run" {
		if strings.Join(os.Args[1:], "\n") != want {
			os.Stderr.WriteString("private diagnostic")
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func TestResumeThroughRex(t *testing.T) {
	installTestExecutable(t, "rex")
	t.Setenv("REX_BLOCK", "block:abc")
	t.Setenv("TERM_PROGRAM", "ghostty")
	m := idleRecentModel(80, 24)
	row := recentSession{provider: transcript.ProviderClaude, id: "chosen", cwd: "/work/it's here; echo hello"}
	m.activeTab = recentTab
	m.applyRecentSessions(recentSessionsMsg{tab: recentTab, sessions: []recentSession{m.idleRecent.sessions[0], row}})
	m.setRecentFilter("chosen")
	opts := []string{"run", "--autostart=false", "--interactive", "-s", "block:abc"}
	t.Setenv("FIREKEEPER_TEST_REX_ARGS", strings.Join(append(opts, "-c", row.cwd, "--", "claude", "--resume", row.id), "\n"))
	next, cmd := m.update(keyRunes('R'))
	if cmd == nil {
		t.Fatal("R did not launch a command")
	}
	result := cmd().(resumeResultMsg)
	updated, _ := next.(model).Update(result)
	if result.err != nil || !strings.Contains(updated.View(), "resumed in a new Rex tab") {
		t.Fatalf("recent resume: %v", result.err)
	}
	m.activeTab = processesTab
	t.Setenv("TERM_PROGRAM", "rex")
	t.Setenv("FIREKEEPER_TEST_REX_ARGS", strings.Join(append(opts, "--", "copilot", "--resume="+m.idleRecent.sessions[0].id), "\n"))
	if got := m.resumeRecent()().(resumeResultMsg); got.err != nil || got.app != "Rex" {
		t.Fatalf("idle resume: %v", got.err)
	}
	t.Setenv("FIREKEEPER_TEST_REX_ARGS", "reject")
	if got := m.resumeRecent()().(resumeResultMsg); got.err == nil || strings.Contains(got.status(), "private") {
		t.Fatal("failed launcher exposed diagnostics or returned success")
	}
	t.Setenv("PATH", t.TempDir())
	if got := m.resumeRecent()().(resumeResultMsg); got.err == nil || !strings.Contains(got.status(), "PATH") {
		t.Fatal("missing Rex CLI was not reported")
	}
	t.Setenv("REX_BLOCK", "")
	if got := m.resumeRecent()().(resumeResultMsg); got.err == nil || !strings.Contains(got.status(), "REX_BLOCK") {
		t.Fatal("missing pane was not reported")
	}
}
