package tui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

const chatTestSessionID = "0199c3d4-e5f6-7a8b-9c0d-0000000000c4"

func chatClaudeLine(role, text string) string {
	if role == "user" {
		return `{"type":"user","timestamp":"2026-10-13T09:00:00Z","sessionId":"` + chatTestSessionID +
			`","message":{"role":"user","content":` + jsonQuote(text) + `}}` + "\n"
	}
	return `{"type":"assistant","timestamp":"2026-10-13T09:00:05Z","sessionId":"` + chatTestSessionID +
		`","message":{"id":"msg_` + text[:3] + `","role":"assistant","content":[{"type":"text","text":` + jsonQuote(text) + `}]}}` + "\n"
}

func jsonQuote(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(value) + `"`
}

func chatTestModel(t *testing.T) (model, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), chatTestSessionID+".jsonl")
	content := chatClaudeLine("user", "<command-name>/usage</command-name>") +
		chatClaudeLine("user", "Please add a chat view") +
		`{"type":"assistant","message":{"id":"msg_tool","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]}}` + "\n" +
		chatClaudeLine("assistant", "Sure, adding the chat view now.")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel()
	m.width, m.height = 100, 30
	m.processGroups = []processGroup{{
		provider:  event.ProviderClaude,
		root:      processInfo{pid: 42, tty: "ttys009", elapsed: "00:10"},
		processes: []processInfo{{pid: 42, ppid: 1, command: "claude"}},
		sessions:  []sessionInfo{{id: chatTestSessionID, name: "Chat test", cwd: "/workspace/demo", rolloutPath: path}},
	}}
	return m, path
}

// openTestChat opens the chat for the selected runtime and applies its load.
func openTestChat(t *testing.T, m model) model {
	t.Helper()
	cmd := m.openChat()
	return runChatCmd(t, m, cmd)
}

func runChatCmd(t *testing.T, m model, cmd tea.Cmd) model {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a chat command")
	}
	updated, _ := m.Update(cmd())
	return updated.(model)
}

func TestChatOpensWithUserAndAssistantMessages(t *testing.T) {
	m, _ := chatTestModel(t)
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	m = updated.(model)
	if !m.chat.open || !m.chat.loading {
		t.Fatal("c did not open the chat view")
	}
	m = runChatCmd(t, m, cmd)
	if m.chat.err != "" {
		t.Fatalf("chat error: %s", m.chat.err)
	}
	if got := chatShape(m.chat.messages); got != "user:Please add a chat view|tool:Read|assistant:Sure, adding the chat view now." {
		t.Fatalf("messages = %s", got)
	}
	view := ansi.Strip(m.View())
	for _, expected := range []string{"Chat (demo/0199c3d4)", "You", "Please add a chat view", "○ Read", "Claude", "Sure, adding the chat view now."} {
		if !strings.Contains(view, expected) {
			t.Fatalf("chat view missing %q:\n%s", expected, view)
		}
	}
	if strings.Contains(view, "command-name") {
		t.Fatal("chat view shows injected command context")
	}
}

func TestChatPicksUpNewMessagesOnPoll(t *testing.T) {
	m, path := chatTestModel(t)
	m = openTestChat(t, m)
	appendChatFixture(t, path, chatClaudeLine("user", "Thanks, one more change")+chatClaudeLine("assistant", "Done with the change."))

	cmd := m.refreshChat()
	m = runChatCmd(t, m, cmd)
	if len(m.chat.messages) != 5 {
		t.Fatalf("messages = %d, want 5 after the poll", len(m.chat.messages))
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Done with the change.") {
		t.Fatalf("followed chat does not show the newest message:\n%s", view)
	}
}

func TestChatKeysScrollAndClose(t *testing.T) {
	m, path := chatTestModel(t)
	var long strings.Builder
	for index := range 40 {
		long.WriteString(chatClaudeLine("assistant", "Reply number "+strings.Repeat("x", index%5)+" with some text"))
	}
	os.WriteFile(path, []byte(long.String()), 0o600)
	m = openTestChat(t, m)
	if !m.chat.follow || m.chat.scroll == 0 {
		t.Fatalf("chat should open at the latest message: scroll=%d follow=%v", m.chat.scroll, m.chat.follow)
	}
	bottom := m.chat.scroll
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = updated.(model)
	if m.chat.scroll != bottom-1 || m.chat.follow {
		t.Fatalf("up did not scroll: scroll=%d follow=%v", m.chat.scroll, m.chat.follow)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	m = updated.(model)
	if m.chat.scroll != 0 {
		t.Fatalf("g did not jump to the top: %d", m.chat.scroll)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	m = updated.(model)
	if m.chat.scroll != bottom || !m.chat.follow {
		t.Fatal("G did not return to the latest message")
	}
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	m = updated.(model)
	if m.chat.open || cmd != nil {
		t.Fatal("q must close the chat view without quitting")
	}
	if m.processCursor != 0 || m.activeTab != processesTab {
		t.Fatal("closing chat must return to the same Processes selection")
	}
}

func TestChatWithoutSessionMetadataShowsStatus(t *testing.T) {
	m := NewModel()
	m.processGroups = []processGroup{{provider: event.ProviderOpenCode, root: processInfo{pid: 7}}}
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	m = updated.(model)
	if m.chat.open || cmd == nil || !strings.Contains(m.terminalStatus, "no session metadata") {
		t.Fatalf("chat opened without metadata: open=%v status=%q", m.chat.open, m.terminalStatus)
	}
}

func TestChatReportsMissingTranscriptReader(t *testing.T) {
	m := NewModel()
	// Every harness discovery classifies has a reader; the message is for
	// one added without one.
	m.processGroups = []processGroup{{provider: event.Provider("someday"), root: processInfo{pid: 7}, sessions: []sessionInfo{{id: "k1"}}}}
	m = openTestChat(t, m)
	if !strings.Contains(m.chat.err, "no transcript reader for someday") {
		t.Fatalf("chat error = %q", m.chat.err)
	}
}

func TestChatReadsKimiSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "wd_demo", "session_k1", "agents", "main", "wire.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := `{"type":"metadata","protocol_version":"1.5","created_at":1791460800000}` + "\n" +
		`{"type":"turn.prompt","input":[{"type":"text","text":"Fix the build"}],"origin":{"kind":"user"},"time":1791460800010}` + "\n" +
		`{"type":"context.append_message","message":{"role":"user","content":[{"type":"text","text":"Fix the build"}],"toolCalls":[],"origin":{"kind":"user"}},"time":1791460800011}` + "\n" +
		`{"type":"context.append_loop_event","event":{"type":"content.part","stepUuid":"s1","part":{"type":"think","think":"Thinking it over"}},"time":1791460800020}` + "\n" +
		`{"type":"context.append_loop_event","event":{"type":"tool.call","stepUuid":"s1","toolCallId":"Bash:0","name":"Bash","args":{"command":"go build"}},"time":1791460800030}` + "\n" +
		`{"type":"context.append_message","message":{"role":"user","content":[{"type":"text","text":"Injected reminder"}],"toolCalls":[],"origin":{"kind":"injection"}},"time":1791460800035}` + "\n" +
		`{"type":"context.append_loop_event","event":{"type":"content.part","stepUuid":"s1","part":{"type":"text","text":"The build passes now."}},"time":1791460800040}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel()
	m.width, m.height = 100, 30
	m.processGroups = []processGroup{{provider: event.ProviderKimi, root: processInfo{pid: 7}, sessions: []sessionInfo{{id: "session_k1", cwd: "/workspace/demo", rolloutPath: path}}}}
	m = openTestChat(t, m)
	if m.chat.err != "" {
		t.Fatalf("chat error: %s", m.chat.err)
	}
	// The prompt is shown once, and thinking and injected context are left
	// out.
	if got := chatShape(m.chat.messages); got != "user:Fix the build|tool:Bash|assistant:The build passes now." {
		t.Fatalf("messages = %s", got)
	}
	view := ansi.Strip(m.View())
	for _, expected := range []string{"You", "Fix the build", "Kimi", "The build passes now."} {
		if !strings.Contains(view, expected) {
			t.Fatalf("chat view missing %q:\n%s", expected, view)
		}
	}
}

func TestChatReadsGeminiSession(t *testing.T) {
	const id = "0199c3d4-e5f6-7a8b-9c0d-1e2f3a4b5c6d"
	path := filepath.Join(t.TempDir(), "tmp", "demo", "chats", "session-2026-10-08T00-00-0199c3d4.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := `{"sessionId":"` + id + `","projectHash":"h","startTime":"2026-10-08T00:00:00.000Z","lastUpdated":"2026-10-08T00:00:00.000Z","kind":"main"}` + "\n" +
		`{"id":"u1","timestamp":"2026-10-08T00:00:01.000Z","type":"user","content":[{"text":"Fix the build"}]}` + "\n" +
		`{"id":"g1","timestamp":"2026-10-08T00:00:02.000Z","type":"gemini","content":"","thoughts":[{"subject":"Plan","description":"Run it"}],"model":"gemini-test"}` + "\n" +
		`{"id":"g1","timestamp":"2026-10-08T00:00:02.000Z","type":"gemini","content":"","toolCalls":[{"id":"c1","name":"run_shell_command","args":{"command":"go build"},"status":"success"}],"model":"gemini-test"}` + "\n" +
		`{"id":"u2","timestamp":"2026-10-08T00:00:03.000Z","type":"user","content":[{"functionResponse":{"id":"c1","name":"run_shell_command","response":{"output":"ok"}}}]}` + "\n" +
		`{"id":"g2","timestamp":"2026-10-08T00:00:04.000Z","type":"gemini","content":"The build passes now.","model":"gemini-test"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel()
	m.width, m.height = 100, 30
	m.processGroups = []processGroup{{provider: event.ProviderGemini, root: processInfo{pid: 7}, sessions: []sessionInfo{{id: id, cwd: "/workspace/demo", rolloutPath: path}}}}
	m = openTestChat(t, m)
	if m.chat.err != "" {
		t.Fatalf("chat error: %s", m.chat.err)
	}
	// Thinking is left out, and the result is part of its call.
	if got := chatShape(m.chat.messages); got != "user:Fix the build|tool:run_shell_command|assistant:The build passes now." {
		t.Fatalf("messages = %s", got)
	}
	view := ansi.Strip(m.View())
	for _, expected := range []string{"You", "Fix the build", "Gemini", "The build passes now."} {
		if !strings.Contains(view, expected) {
			t.Fatalf("chat view missing %q:\n%s", expected, view)
		}
	}
}

func TestChatReadsCursorSession(t *testing.T) {
	const id = "0199c3d4-e5f6-7a8b-9c0d-1e2f3a4b5c6d"
	path := filepath.Join(t.TempDir(), "projects", "workspace-demo", "agent-transcripts", id, id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := `{"role":"user","message":{"content":[{"type":"text","text":"<user_info>OS: linux</user_info>\n<user_query>\nFix the build\n</user_query>"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"thinking","thinking":"Run it"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Shell","input":{"command":"go build"}}]}}` + "\n" +
		`{"role":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"text","text":"The build passes now."}]}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel()
	m.width, m.height = 100, 30
	m.processGroups = []processGroup{{provider: event.ProviderCursor, root: processInfo{pid: 7}, sessions: []sessionInfo{{id: id, cwd: "/workspace/demo", rolloutPath: path}}}}
	m = openTestChat(t, m)
	if m.chat.err != "" {
		t.Fatalf("chat error: %s", m.chat.err)
	}
	// Context Cursor adds around the prompt and thinking are left out.
	if got := chatShape(m.chat.messages); got != "user:Fix the build|tool:Shell|assistant:The build passes now." {
		t.Fatalf("messages = %s", got)
	}
	view := ansi.Strip(m.View())
	for _, expected := range []string{"You", "Fix the build", "Cursor", "The build passes now."} {
		if !strings.Contains(view, expected) {
			t.Fatalf("chat view missing %q:\n%s", expected, view)
		}
	}
}

func TestChatIgnoresStaleResults(t *testing.T) {
	m, _ := chatTestModel(t)
	result := m.openChat()()
	m.chat = chatState{}
	updated, _ := m.Update(result)
	if updated.(model).chat.open || len(updated.(model).chat.messages) != 0 {
		t.Fatal("a result for a closed chat must be ignored")
	}
}

func TestChatViewFitsTerminal(t *testing.T) {
	for _, size := range [][2]int{{20, 6}, {40, 12}, {100, 30}} {
		m, _ := chatTestModel(t)
		m.width, m.height = size[0], size[1]
		m = openTestChat(t, m)
		lines := strings.Split(m.View(), "\n")
		if len(lines) != m.height {
			t.Fatalf("%v: rows = %d", size, len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) != m.width {
				t.Fatalf("%v: line width = %d", size, ansi.StringWidth(line))
			}
		}
	}
}

func TestChatMessagesFilter(t *testing.T) {
	ts := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
	events := []transcript.Event{
		{Role: transcript.RoleUser, Text: "  real prompt  ", TS: &ts},
		{Role: transcript.RoleUser, Text: "<environment_context>\n<cwd>/x</cwd>\n</environment_context>"},
		{Role: transcript.RoleUser, Text: "# AGENTS.md instructions for /x\n..."},
		{Role: transcript.RoleUser, Text: "<b>bold</b> is how I'd write it"},
		{Role: transcript.RoleAssistant, Text: "reply"},
		{Role: transcript.RoleAssistant, Text: "   "},
		{Role: transcript.RoleToolCall, Text: "Read"},
		{Role: transcript.RoleToolResult, Text: "file contents"},
		{Role: transcript.RoleSystem, Text: "system prompt"},
		{Role: transcript.RoleMeta, Text: "{}"},
	}
	got := chatShape(addChatMessages(nil, chatMessages(events), event.ProviderClaude))
	want := "user:real prompt|user:<b>bold</b> is how I'd write it|assistant:reply|tool:"
	if got != want {
		t.Fatalf("messages = %q, want %q", got, want)
	}
}

// chatShape names each entry of the chat: its role and text, or the tool.
func chatShape(messages []chatMessage) string {
	var out []string
	for _, message := range messages {
		if message.tool != nil {
			out = append(out, "tool:"+message.tool.name)
			continue
		}
		out = append(out, string(message.role)+":"+message.text)
	}
	return strings.Join(out, "|")
}

func TestChatWrapSanitizesAndWraps(t *testing.T) {
	lines := chatWrap("one two three four\x1b[31m red\tTab\n\nlast", 10)
	for _, line := range lines {
		if ansi.StringWidth(line) > 10 || strings.ContainsRune(line, '\x1b') || strings.ContainsRune(line, '\t') {
			t.Fatalf("unsafe wrapped line %q", line)
		}
	}
	if lines[len(lines)-2] != "" || lines[len(lines)-1] != "last" {
		t.Fatalf("blank lines not kept: %q", lines)
	}
}

func appendChatFixture(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(content)
	if closeErr := file.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestSessionDetailsFollowActivityAndOpenChat(t *testing.T) {
	m, path := chatTestModel(t)
	m, cmd := sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(ansi.Strip(m.View()), "Chat test") {
		t.Fatal("metadata missing while loading")
	}
	m = runChatCmd(t, m, cmd)
	appendChatFixture(t, path, `{"type":"assistant","message":{"id":"msg_edit","role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Edit","input":{"file_path":"src/main.go","new_string":"hidden content"}}]}}`+"\n")
	cmd = m.refreshChat()
	m = runChatCmd(t, m, cmd)
	view := ansi.Strip(m.View())
	for _, want := range []string{"Session details", "PID 42", chatTestSessionID, "Read", "Edit", "Recent edit targets", "src/main.go"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in %s", want, view)
		}
	}
	if strings.Contains(view, "hidden content") || strings.Contains(view, "Please add") || strings.Index(view, "Read") < strings.Index(view, "Edit") {
		t.Fatal("unexpected content or tool order")
	}
	m, cmd = sendKeys(t, m, keyRunes('c'))
	if cmd != nil || !strings.Contains(ansi.Strip(m.View()), "Please add") {
		t.Fatal("chat did not reuse loaded messages")
	}
}

func TestSessionDetailsNarrowAndUnavailable(t *testing.T) {
	m, _ := chatTestModel(t)
	m.width, m.height = 30, 10
	m.processGroups[0].sessions[0].rolloutPath = filepath.Join(t.TempDir(), "missing.jsonl")
	m, cmd := sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = runChatCmd(t, m, cmd)
	if !strings.Contains(ansi.Strip(m.View()), "Chat test") {
		t.Fatal("lost title")
	}
	m, _ = sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEnd})
	if !strings.Contains(ansi.Strip(m.View()), "unavailable") {
		t.Fatal("missing error")
	}
	for _, line := range strings.Split(m.View(), "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Fatal("overflow")
		}
	}
	m.processGroups[0].sessions[0] = sessionInfo{id: "other", name: "Wrong session"}
	m, _ = sendKeys(t, m, tea.KeyMsg{Type: tea.KeyHome})
	if view := ansi.Strip(m.View()); strings.Contains(view, "Wrong session") || !strings.Contains(view, "Chat test") {
		t.Fatal(view)
	}
	m, _ = sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.chat.open || m.activeTab != processesTab {
		t.Fatal("Esc did not return to processes")
	}
}

func TestSessionDetailsIgnoreEarlierChatRead(t *testing.T) {
	m, _ := chatTestModel(t)
	earlier := m.openChat()
	m, cmd := sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEsc}, tea.KeyMsg{Type: tea.KeyEnter})
	m = runChatCmd(t, m, cmd)
	m = runChatCmd(t, m, earlier)
	if len(m.chat.activity.tools) != 1 {
		t.Fatal("late chat result cleared activity")
	}
	m, _ = sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.chat.open {
		t.Fatal("Enter did not close details")
	}
}

func TestSessionActivityFollowsTranscript(t *testing.T) {
	m, path := chatTestModel(t)
	m, cmd := sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if strings.Contains(ansi.Strip(m.View()), "Agent time") {
		t.Fatal("counts shown before the transcript was read")
	}
	m = runChatCmd(t, m, cmd)
	before := m.chat.counts.ToolCalls
	appendChatFixture(t, path, `{"type":"assistant","message":{"id":"msg_two","role":"assistant","content":[{"type":"tool_use","id":"t8","name":"Read"},{"type":"tool_use","id":"t9","name":"Read"}],"usage":{"input_tokens":5,"output_tokens":1}}}`+"\n")
	turnsBefore, _ := m.chat.counts.Turns()
	m = runChatCmd(t, m, m.refreshChat())
	turnsNow, _ := m.chat.counts.Turns()
	if m.chat.counts.ToolCalls != before+2 || turnsNow != turnsBefore+1 {
		t.Fatalf("tool calls %d -> %d, turns %d -> %d", before, m.chat.counts.ToolCalls, turnsBefore, turnsNow)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"Activity", "Prompts", "Turns", "Tool calls", "Agent time"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in %s", want, view)
		}
	}
	m, _ = sendKeys(t, m, keyRunes('c'))
	if view := ansi.Strip(m.View()); !strings.Contains(view, "tool calls "+strconv.Itoa(before+2)) {
		t.Fatalf("chat title has no counts: %s", view)
	}
	// A reload counts from the start instead of adding to the last count.
	m, cmd = sendKeys(t, m, keyRunes('r'))
	m = runChatCmd(t, m, cmd)
	if m.chat.counts.ToolCalls != before+2 {
		t.Fatalf("reload: %d tool calls, want %d", m.chat.counts.ToolCalls, before+2)
	}
}

func TestSessionActivityByModel(t *testing.T) {
	m, path := chatTestModel(t)
	reply := func(id, model string) string {
		return `{"type":"assistant","message":{"id":"` + id + `","role":"assistant","model":"` + model + `","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":5,"output_tokens":1}}}` + "\n"
	}
	appendChatFixture(t, path, reply("msg_a", "model-one"))
	m, cmd := sendKeys(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = runChatCmd(t, m, cmd)
	named := m.chat.counts.NamedModels()
	appendChatFixture(t, path, reply("msg_b", "model-two"))
	m = runChatCmd(t, m, m.refreshChat())
	if got := m.chat.counts.NamedModels(); got != named+1 {
		t.Fatalf("%d models -> %d", named, got)
	}
	text := ansi.Strip(strings.Join(m.detailLines(200), "\n"))
	for _, want := range []string{"By model\n", "model-one\n  turns 1 ·", "model-two\n  turns 1 · tool calls 0 ·", "tokens 5 in, 1 out"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	m, _ = sendKeys(t, m, keyRunes('c'))
	if view := ansi.Strip(m.View()); !strings.Contains(view, " models") {
		t.Fatalf("chat title does not say how many models: %s", view)
	}
}
