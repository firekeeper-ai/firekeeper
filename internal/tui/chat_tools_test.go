package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

func claudeCallLine(id, name, input string) string {
	return `{"type":"assistant","timestamp":"2026-10-13T09:00:06Z","message":{"id":"msg_` + id + `","role":"assistant","content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}` + "\n"
}

func claudeResultLine(id, text string, failed bool) string {
	return fmt.Sprintf(`{"type":"user","timestamp":"2026-10-13T09:00:07Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"%s","content":%s,"is_error":%t}]}}`+"\n", id, jsonQuote(text), failed)
}

func toolChat(t *testing.T, content string) (model, string) {
	t.Helper()
	m, path := chatTestModel(t)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return openTestChat(t, m), path
}

func wantView(t *testing.T, m model, present, absent []string) {
	t.Helper()
	view := ansi.Strip(m.View())
	for _, want := range present {
		if !strings.Contains(view, want) {
			t.Fatalf("view is missing %q:\n%s", want, view)
		}
	}
	for _, unwanted := range absent {
		if strings.Contains(view, unwanted) {
			t.Fatalf("view shows %q:\n%s", unwanted, view)
		}
	}
}

func TestChatToolViews(t *testing.T) {
	var output []string
	for i := range 10 {
		output = append(output, fmt.Sprintf("out %d", i))
	}
	m, _ := toolChat(t, chatClaudeLine("user", "Run the tests")+
		claudeCallLine("t1", "Read", `{"file_path":"/work/main.go","limit":5}`)+
		claudeResultLine("t1", "package main", false)+
		claudeCallLine("t2", "Bash", `{"command":"go test ./...\ngo vet","description":"Test"}`)+
		claudeResultLine("t2", strings.Join(output, "\n"), true)+
		chatClaudeLine("assistant", "They fail."))
	if got := chatShape(m.chat.messages); got != "user:Run the tests|tool:Read|tool:Bash|assistant:They fail." {
		t.Fatalf("messages = %s", got)
	}
	// Brief: one line per call, and the end of the output that failed.
	wantView(t, m,
		[]string{"✓ Read  /work/main.go", "✗ Bash (failed)  go test ./... …", "… 4 more lines above", "out 4", "out 9", "full tools"},
		[]string{"package main", "out 3", "go vet"})
	m, _ = sendKeys(t, m, keyRunes('t'))
	wantView(t, m, []string{"limit: 5", "package main", "go vet", "out 0", "out 9", "hide tools"}, nil)
	m, _ = sendKeys(t, m, keyRunes('t'))
	wantView(t, m, []string{"Run the tests", "They fail.", "show tools"}, []string{"Bash", "Read", "out 9"})

	// The choice holds for the next chat, and t comes back around.
	m, _ = sendKeys(t, m, keyRunes('q'))
	m = openTestChat(t, m)
	wantView(t, m, []string{"They fail."}, []string{"Bash"})
	m, _ = sendKeys(t, m, keyRunes('t'))
	wantView(t, m, []string{"✗ Bash"}, []string{"package main"})
}

func TestChatShowsOnlyHiddenTools(t *testing.T) {
	m, _ := toolChat(t, claudeCallLine("t1", "Read", `{}`))
	m.toolView = toolsHidden
	wantView(t, m, []string{"Press t to show them"}, []string{"Read"})
}

// A result read on a later poll belongs to the call already on screen.
func TestChatPairsResultAcrossPolls(t *testing.T) {
	m, path := toolChat(t, claudeCallLine("t1", "Bash", `{"command":"make"}`))
	wantView(t, m, []string{"○ Bash  make"}, nil)
	appendChatFixture(t, path, claudeResultLine("t1", "no rule", true)+claudeResultLine("lost", "orphan", false))
	m = runChatCmd(t, m, m.refreshChat())
	wantView(t, m, []string{"✗ Bash (failed)  make", "no rule", "✓ tool  orphan"}, []string{"○"})
	if len(m.chat.messages) != 2 {
		t.Fatalf("messages = %s", chatShape(m.chat.messages))
	}
}

func TestChatToolTogglePreservesPlace(t *testing.T) {
	var content strings.Builder
	for i := range 30 {
		id := fmt.Sprintf("t%d", i)
		content.WriteString(chatClaudeLine("user", fmt.Sprintf("Prompt number %d", i)))
		content.WriteString(claudeCallLine(id, "Bash", `{"command":"a\nb\nc"}`) + claudeResultLine(id, "x\ny\nz", false))
	}
	m, _ := toolChat(t, content.String())
	m, _ = sendKeys(t, m, keyRunes('g'))
	_, starts := m.renderChat(m.chatInnerWidth())
	m.chat.scroll = starts[20] // "Prompt number 10"
	for range 3 {
		m, _ = sendKeys(t, m, keyRunes('t'))
		if first := strings.Split(ansi.Strip(m.View()), "\n")[3]; !strings.Contains(first, "Prompt number 10") {
			t.Fatalf("view %d moved to %q", m.toolView, first)
		}
	}
}

func TestChatToolsFitTerminal(t *testing.T) {
	content := claudeCallLine("t1", "mcp__a_server_with_a_long_name__and_a_long_tool", `{"command":"`+strings.Repeat("界 wide ", 40)+`"}`) +
		claudeResultLine("t1", strings.Repeat("long ", 100)+"\n\x1b[31mred\x1b[0m\ttab", true)
	for _, size := range [][2]int{{20, 6}, {40, 12}, {100, 30}} {
		for _, view := range []toolView{toolsBrief, toolsFull, toolsHidden} {
			m, _ := toolChat(t, strings.ReplaceAll(content, "\x1b", `\u001b`))
			m.width, m.height, m.toolView = size[0], size[1], view
			lines := strings.Split(m.View(), "\n")
			if len(lines) != m.height {
				t.Fatalf("%v: rows = %d", size, len(lines))
			}
			for _, line := range m.chatLines(m.chatInnerWidth()) {
				if width := ansi.StringWidth(line); width > m.chatInnerWidth() {
					t.Fatalf("%v view %d: line width %d", size, view, width)
				}
				if strings.Contains(ansi.Strip(line), "[31m") {
					t.Fatalf("escape sequence left in %q", ansi.Strip(line))
				}
			}
		}
	}
}

func TestAddChatMessagesPairing(t *testing.T) {
	call := func(id, name string) chatMessage {
		return chatMessage{tool: &chatTool{id: id, name: name, called: true}}
	}
	result := func(id, name, output string) chatMessage {
		return chatMessage{tool: &chatTool{id: id, name: name, output: output, done: true}}
	}
	tests := []struct {
		name     string
		provider event.Provider
		messages []chatMessage
		want     string
	}{
		{"parallel calls", event.ProviderClaude, []chatMessage{call("a", "x"), call("b", "y"), result("b", "", "2"), result("a", "", "1")}, "x=1 y=2"},
		{"no ids", event.ProviderCursor, []chatMessage{call("", "x"), call("", "x"), result("", "x", "1"), result("", "x", "2")}, "x=1 x=2"},
		{"id used again", event.ProviderKimi, []chatMessage{call("a", "x"), result("a", "", "1"), call("a", "x"), result("a", "", "2")}, "x=1 x=2"},
		{"gemini repeats", event.ProviderGemini, []chatMessage{call("a", "x"), result("a", "x", "1"), call("a", "x"), result("a", "x", "1"), call("b", "y")}, "x=1 y="},
		{"result alone", event.ProviderClaude, []chatMessage{call("a", "x"), result("z", "q", "1"), result("", "x", "2")}, "x= q=1 x=2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			show := func(messages []chatMessage) string {
				var out []string
				for _, message := range messages {
					out = append(out, message.tool.name+"="+message.tool.output)
				}
				return strings.Join(out, " ")
			}
			if got := show(addChatMessages(nil, tt.messages, tt.provider)); got != tt.want {
				t.Fatalf("at once: %q, want %q", got, tt.want)
			}
			var split []chatMessage
			for _, message := range tt.messages {
				split = addChatMessages(split, []chatMessage{message}, tt.provider)
			}
			if got := show(split); got != tt.want {
				t.Fatalf("one at a time: %q, want %q", got, tt.want)
			}
		})
	}
}

// Tool calls must not push the conversation out of the view.
func TestTrimChatCountsToolsApart(t *testing.T) {
	messages := []chatMessage{{text: "first"}}
	for i := range chatMaxTools + 5 {
		messages = append(messages, chatMessage{tool: &chatTool{name: fmt.Sprint(i)}})
	}
	got := trimChat(messages)
	if len(got) != chatMaxTools+1 || got[0].text != "first" || got[1].tool.name != "5" {
		t.Fatalf("kept %d, starting %+v", len(got), got[:2])
	}
	if again := trimChat(got); len(again) != len(got) {
		t.Fatalf("a chat within its limits lost %d entries", len(got)-len(again))
	}
	for i := range chatMaxMessages {
		got = append(got, chatMessage{text: fmt.Sprint(i)})
	}
	if got = trimChat(got); got[0].tool == nil || got[len(got)-chatMaxMessages].text != "0" {
		t.Fatalf("kept %d, starting %+v", len(got), got[0])
	}
}

func TestToolSummary(t *testing.T) {
	for input, want := range map[string]string{
		"":                                     "",
		"{}":                                   "",
		`{"command":["bash","-lc","ls"]}`:      "bash -lc ls",
		`{"limit":2,"path":"a.go"}`:            "a.go",
		`{"command":""}`:                       `{"command":""}`,
		`{"other":1}`:                          `{"other":1}`,
		`{"command":"broken`:                   `{"command":"broken`,
		"*** Begin Patch\n*** Add File: a\n+x": "*** Add File: a",
	} {
		if got := toolSummary(input); got != want {
			t.Errorf("toolSummary(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestToolInputText(t *testing.T) {
	for input, want := range map[string]string{
		`{"b":"x\ny","a":{"c":1}}`: "b: \nx\ny\na: {\"c\":1}",
		"plain text":               "plain text",
		`{"a":1`:                   `{"a":1`,
		`[1,2]`:                    `[1,2]`,
		"{}":                       "",
	} {
		if got := toolInputText(input); got != want {
			t.Errorf("toolInputText(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestClipMiddle(t *testing.T) {
	if got := clipMiddle("short", 5); got != "short" {
		t.Fatalf("got %q", got)
	}
	got := clipMiddle("start"+strings.Repeat("界", 100)+"end", 40)
	if !strings.HasPrefix(got, "start") || !strings.HasSuffix(got, "end") || !strings.Contains(got, "bytes not shown") || strings.ToValidUTF8(got, "?") != got {
		t.Fatalf("got %q", got)
	}
}

func TestToolViewCycle(t *testing.T) {
	for view, want := range map[toolView]toolView{toolsBrief: toolsFull, toolsFull: toolsHidden, toolsHidden: toolsBrief, toolView(99): toolsBrief} {
		if got := view.next(); got != want {
			t.Errorf("%d.next() = %d, want %d", view, got, want)
		}
	}
}

func BenchmarkRenderChatFull(b *testing.B) {
	m := NewModel()
	m.toolView = toolsFull
	for range chatMaxTools {
		m.chat.messages = append(m.chat.messages, chatMessage{role: transcript.RoleToolCall, tool: &chatTool{
			name: "Bash", input: `{"command":"x"}`, called: true, done: true, output: strings.Repeat("some output text on a line\n", 300),
		}})
	}
	m.chat.rendered = &chatRender{}
	m.renderChat(100)
	// A poll that found something new.
	for b.Loop() {
		m.chat.rendered = m.chat.rendered.stale()
		m.renderChat(100)
	}
}
