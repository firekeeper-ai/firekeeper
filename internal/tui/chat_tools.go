package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/turns"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

// chat_tools.go shows the tools a session ran inside the chat view: one line
// per call by default, with the end of the output under a call that failed.

// toolView is how much of each tool call the chat shows.
type toolView int

const (
	toolsBrief toolView = iota
	toolsFull
	toolsHidden
)

func (v toolView) next() toolView {
	switch v {
	case toolsBrief:
		return toolsFull
	case toolsFull:
		return toolsHidden
	case toolsHidden:
		return toolsBrief
	default:
		return toolsBrief
	}
}

// nextAction names what t does next, for the footer.
func (v toolView) nextAction() string {
	switch v.next() {
	case toolsFull:
		return "full tools"
	case toolsHidden:
		return "hide tools"
	case toolsBrief:
		return "show tools"
	default:
		return "show tools"
	}
}

// nextLabel is nextAction for the right-click menu.
func (v toolView) nextLabel() string {
	action := v.nextAction()
	return strings.ToUpper(action[:1]) + action[1:]
}

const (
	// toolMaxText bounds the input and the output kept for one call. The
	// HTML export has all of it.
	toolMaxText = 8 << 10
	// toolErrorLines is how much of a failed call's output the brief view
	// shows, from the end, where commands print what went wrong.
	toolErrorLines = 6
)

// chatTool is a tool call paired with its result.
type chatTool struct {
	id     string
	name   string
	input  string
	output string
	// called is false for a result whose call is not in the transcript, and
	// done is false for a call with no result so far.
	called   bool
	done     bool
	failed   bool
	exitCode int
}

func toolMessages(ts *time.Time, tools transcript.ToolEvent) []chatMessage {
	messages := make([]chatMessage, 0, len(tools.Calls)+len(tools.Results))
	for _, call := range tools.Calls {
		messages = append(messages, chatMessage{role: transcript.RoleToolCall, ts: ts, tool: &chatTool{
			id: call.ID, name: call.Name, input: call.Input, called: true,
		}})
	}
	for _, result := range tools.Results {
		messages = append(messages, chatMessage{role: transcript.RoleToolResult, ts: ts, tool: &chatTool{
			id: result.ID, name: result.Name, output: clipMiddle(strings.TrimRight(ansi.Strip(result.Text), "\r\n\t "), toolMaxText),
			done: true, failed: turns.ToolError(result.Raw) || result.ExitCode != 0, exitCode: result.ExitCode,
		}})
	}
	return messages
}

// addChatMessages appends added to messages, folding each tool result into
// its call, which an earlier read may have found.
func addChatMessages(messages, added []chatMessage, provider event.Provider) []chatMessage {
	byID := map[string]int{}
	waiting := map[string][]int{} // calls without an id, by tool name
	note := func(i int) {
		tool := messages[i].tool
		switch {
		case tool == nil || !tool.called:
		case tool.id != "":
			byID[tool.id] = i
		case !tool.done:
			waiting[tool.name] = append(waiting[tool.name], i)
		}
	}
	for i := range messages {
		note(i)
	}
	for _, message := range added {
		tool := message.tool
		if tool == nil {
			messages = append(messages, message)
			continue
		}
		at, known := byID[tool.id]
		if tool.called {
			// Gemini CLI writes a message again as it grows, repeating the
			// calls it already listed. Elsewhere a call is recorded once, and
			// an id seen again is a new call.
			if known && provider == event.ProviderGemini {
				continue
			}
			messages = append(messages, message)
			note(len(messages) - 1)
			continue
		}
		if queue := waiting[tool.name]; !known && tool.id == "" && len(queue) > 0 {
			at, known = queue[0], true
			waiting[tool.name] = queue[1:]
		}
		if !known {
			messages = append(messages, message)
			continue
		}
		if messages[at].tool.done {
			continue // the same result, recorded twice
		}
		// A copy, because earlier models share the old value.
		paired := *messages[at].tool
		paired.output, paired.done, paired.failed, paired.exitCode = tool.output, true, tool.failed, tool.exitCode
		messages[at].tool = &paired
	}
	return messages
}

// trimChat drops the oldest messages and tool calls past their limits.
func trimChat(messages []chatMessage) []chatMessage {
	texts, tools, start, over := 0, 0, 0, false
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].tool != nil {
			tools++
			over = over || tools > chatMaxTools
			continue
		}
		if texts++; texts > chatMaxMessages {
			start, over = i+1, true
			break
		}
	}
	if !over {
		return messages
	}
	kept := make([]chatMessage, 0, len(messages)-start)
	for _, message := range messages[start:] {
		// tools counts what is left from here on.
		if message.tool != nil {
			if tools--; tools >= chatMaxTools {
				continue
			}
		}
		kept = append(kept, message)
	}
	return kept
}

// cycleToolView changes how tool calls show and keeps the message at the top
// of the view in place.
func (m *model) cycleToolView() {
	width := m.chatInnerWidth()
	_, starts := m.renderChat(width)
	top := 0
	for top+1 < len(starts) && starts[top+1] <= m.chat.scroll {
		top++
	}
	m.toolView = m.toolView.next()
	if _, starts = m.renderChat(width); top < len(starts) && !m.chat.follow {
		m.chat.scroll = starts[top]
	}
	m.clampChatScroll()
}

// toolLines renders one tool call.
func toolLines(tool chatTool, ts *time.Time, width int, view toolView) []string {
	mark, color := "○", usageMutedColor
	switch {
	case tool.failed:
		mark, color = "✗", dashRed
	case tool.done:
		mark, color = "✓", dashGreen
	}
	name := chatOneLine(emptyFallback(tool.name, "tool"))
	if tool.exitCode != 0 {
		name += fmt.Sprintf(" (exit %d)", tool.exitCode)
	} else if tool.failed {
		name += " (failed)"
	}
	summary := ""
	switch {
	case view == toolsFull && ts != nil:
		summary = ts.Local().Format("2006-01-02 15:04")
	case view == toolsFull:
	case tool.called:
		summary = toolSummary(tool.input)
	case !tool.failed:
		summary = leadLine(tool.output) // no call to describe it
	}
	nameColor := usageTextColor
	if tool.failed {
		nameColor = dashRed
	}
	name = ansi.Truncate(name, max(width-6, 0), "…")
	summary = ansi.Truncate(chatOneLine(summary), max(width-6-ansi.StringWidth(name), 0), "…")
	lines := []string{dashPaint("  "+mark+" ", color, true) + dashPaint(name, nameColor, true) + dashPaint("  "+summary, usageMutedColor, false)}

	indent := "    │ "
	note := func(text string) {
		lines = append(lines, dashPaint(ansi.Truncate(text, width, "…"), usageMutedColor, false))
	}
	block := func(text, textColor string, limit int) {
		wrapped := chatWrap(text, max(width-ansi.StringWidth(indent), 1))
		if limit > 0 && len(wrapped) > limit {
			note(fmt.Sprintf("%s… %d more lines above", indent, len(wrapped)-limit))
			wrapped = wrapped[len(wrapped)-limit:]
		}
		for _, line := range wrapped {
			lines = append(lines, dashPaint(indent, usageMutedColor, false)+dashPaint(line, textColor, false))
		}
	}
	if view != toolsFull {
		if tool.failed && tool.output != "" {
			block(tool.output, usageTextColor, toolErrorLines)
		}
		return lines
	}
	if input := clipMiddle(toolInputText(tool.input), toolMaxText); input != "" {
		block(input, usageBrightColor, 0)
	}
	switch {
	case tool.output != "":
		if tool.input != "" {
			note("    ├ output")
		}
		block(tool.output, usageTextColor, 0)
	case tool.done:
		note("    └ no output recorded")
	default:
		note("    └ no result recorded yet")
	}
	return lines
}

// toolSummaryKeys are the input fields that say most about a call, best
// first.
var toolSummaryKeys = []string{
	"command", "cmd", "file_path", "filePath", "notebook_path", "target_file", "path", "dir_path",
	"pattern", "query", "url", "description", "prompt", "question", "name",
}

// toolSummary describes a tool input in one line.
func toolSummary(input string) string {
	var fields map[string]any
	if json.Unmarshal([]byte(input), &fields) != nil {
		for _, line := range strings.Split(input, "\n") {
			// A patch's first line only says it is a patch.
			if line = strings.TrimSpace(line); line != "" && line != "*** Begin Patch" {
				return line
			}
		}
		return ""
	}
	for _, key := range toolSummaryKeys {
		switch value := fields[key].(type) {
		case string:
			if line := leadLine(value); line != "" {
				return line
			}
		case []any: // a command given as its arguments
			words := make([]string, len(value))
			for i, word := range value {
				words[i] = fmt.Sprint(word)
			}
			if len(words) > 0 {
				return strings.Join(words, " ")
			}
		}
	}
	if len(fields) == 0 {
		return ""
	}
	return input
}

// toolInputText lays out a JSON input as one field per line, in the order
// recorded, so a multi-line command or edit reads as it was written. Other
// input is returned as is.
func toolInputText(input string) string {
	decoder := json.NewDecoder(strings.NewReader(input))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return input
	}
	var lines []string
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return input
		}
		var raw json.RawMessage
		if decoder.Decode(&raw) != nil {
			return input
		}
		value := string(raw)
		var text string
		if json.Unmarshal(raw, &text) == nil {
			value = text
		}
		if strings.Contains(value, "\n") {
			value = "\n" + value
		}
		lines = append(lines, fmt.Sprintf("%v: %s", key, value))
	}
	if _, err := decoder.Token(); err != nil {
		return input
	}
	return strings.Join(lines, "\n")
}

// clipMiddle keeps the start and the longer end of a text over limit bytes.
func clipMiddle(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	head, tail := limit/4, len(text)-limit*3/4
	for head > 0 && !utf8.RuneStart(text[head]) {
		head--
	}
	for tail < len(text) && !utf8.RuneStart(text[tail]) {
		tail++
	}
	return fmt.Sprintf("%s\n… %d bytes not shown …\n%s", text[:head], tail-head, text[tail:])
}

// leadLine is the first line of text, marked when more follow.
func leadLine(text string) string {
	line := firstLine(text)
	if strings.Contains(strings.TrimSpace(text), "\n") {
		line += " …"
	}
	return line
}

func chatOneLine(text string) string {
	return strings.Join(strings.Fields(sanitizeProcessCommand(text)), " ")
}
