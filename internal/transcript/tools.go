package transcript

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// ToolCall is one tool the agent ran, as the provider recorded it.
type ToolCall struct {
	// ID pairs the call with its result. It is empty when the provider
	// recorded none.
	ID   string
	Name string
	// Input is the arguments as compact JSON, or the text itself for a tool
	// that takes free text, such as Codex's apply_patch.
	Input string
}

// ToolResult is the outcome of one tool call.
type ToolResult struct {
	ID   string
	Name string
	Text string
	// Raw is the provider's record of this result alone, where it says
	// whether the call failed.
	Raw json.RawMessage
	// ExitCode is the command's exit code, or 0 when none was recorded.
	ExitCode int
}

// ToolEvent is what one transcript event holds besides the tool inputs and
// outputs that the readers join into Event.Text.
type ToolEvent struct {
	// Reply is the assistant text recorded in the same event as the calls.
	Reply   string
	Calls   []ToolCall
	Results []ToolResult
}

// Tools splits e into its tool calls, its tool results, and the reply around
// them. Event.Text joins all of them and names one tool only, so the parts
// are read from e.Raw. An event whose Raw does not have a known shape still
// yields one call or result from its Text and ToolName, so nothing the
// readers recognized as tool use is lost.
func Tools(e Event) ToolEvent {
	var out ToolEvent
	if e.Role != RoleToolCall && e.Role != RoleToolResult && (e.Role != RoleAssistant || e.ToolName == nil) {
		return out
	}
	switch e.Provider {
	case ProviderClaude, ProviderCursor:
		out.Calls, out.Results = messageTools(e.Raw)
	case ProviderCodex:
		out.Calls, out.Results = codexTools(e.Raw)
	case ProviderCopilot:
		out.Calls, out.Results = copilotTools(e.Raw)
	case ProviderOpenCode:
		out.Calls, out.Results = openCodeTools(e.Raw)
	case ProviderKimi:
		out.Calls, out.Results = kimiTools(e.Raw)
	case ProviderGemini:
		out.Calls, out.Results = geminiTools(e.Raw)
	case ProviderGrok:
		out.Calls, out.Results = grokTools(e.Raw)
	}
	name := ""
	if e.ToolName != nil {
		name = *e.ToolName
	}
	switch e.Role {
	case RoleAssistant:
		out.Reply = e.Text
	case RoleToolCall:
		if len(out.Calls) == 0 {
			out.Calls = []ToolCall{{Name: name, Input: e.Text}}
		} else {
			out.Reply = replyText(e, out)
		}
	case RoleToolResult:
		switch len(out.Results) {
		case 0:
			out.Results = []ToolResult{{Name: name, Text: e.Text, Raw: e.Raw}}
		case 1:
			out.Results[0].Text = e.Text
			if out.Results[0].Name == "" {
				out.Results[0].Name = name
			}
		}
	}
	for i := range out.Results {
		out.Results[i].ExitCode = exitCode(e.Provider, out.Results[i])
	}
	return out
}

// replyText is the part of a tool call event's text that comes before the
// tool inputs.
func replyText(e Event, tools ToolEvent) string {
	switch e.Provider {
	case ProviderCodex, ProviderCopilot, ProviderOpenCode:
		return "" // these record a reply as an event of its own
	}
	var inputs []string
	for _, call := range tools.Calls {
		if call.Input != "" {
			inputs = append(inputs, call.Input)
		}
	}
	if len(inputs) == 0 {
		if len(tools.Results) > 0 {
			return ""
		}
		return e.Text
	}
	if reply, ok := strings.CutSuffix(e.Text, strings.Join(inputs, "\n")); ok {
		return strings.TrimSpace(reply)
	}
	// Gemini CLI repeats earlier calls in Raw but not in Text.
	first := -1
	for _, input := range inputs {
		if i := strings.Index("\n"+e.Text, "\n"+input); i >= 0 && (first < 0 || i < first) {
			first = i
		}
	}
	if first < 0 {
		return ""
	}
	return strings.TrimSpace(e.Text[:first])
}

type toolBlock struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	ToolCallID string          `json:"toolCallId"`
	ToolUseID  string          `json:"tool_use_id"`
	Name       string          `json:"name"`
	Tool       string          `json:"tool"`
	ToolName   string          `json:"toolName"`
	Input      json.RawMessage `json:"input"`
	Args       json.RawMessage `json:"args"`
	Content    json.RawMessage `json:"content"`
	Output     json.RawMessage `json:"output"`
	Result     json.RawMessage `json:"result"`
}

// messageTools reads the content blocks of a Claude Code or Cursor CLI
// message.
func messageTools(raw json.RawMessage) ([]ToolCall, []ToolResult) {
	var rec struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return nil, nil
	}
	return blockTools(rec.Message.Content)
}

func blockTools(content json.RawMessage) (calls []ToolCall, results []ToolResult) {
	for _, raw := range rawList(content) {
		var b toolBlock
		if json.Unmarshal(raw, &b) != nil {
			continue
		}
		name := firstText(b.Name, b.Tool, b.ToolName)
		switch strings.ReplaceAll(strings.ToLower(b.Type), "-", "_") {
		case "tool_use", "tool_call":
			calls = append(calls, ToolCall{firstText(b.ID, b.ToolCallID), name, inputText(firstRaw(b.Input, b.Args))})
		case "tool_result":
			results = append(results, ToolResult{
				ID: firstText(b.ToolUseID, b.ToolCallID), Name: name,
				Text: outputText(firstRaw(b.Content, b.Output, b.Result)), Raw: raw,
			})
		}
	}
	return calls, results
}

func codexTools(raw json.RawMessage) ([]ToolCall, []ToolResult) {
	var rec struct {
		Payload struct {
			Type      string          `json:"type"`
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Input     json.RawMessage `json:"input"`
			Output    json.RawMessage `json:"output"`
		} `json:"payload"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return nil, nil
	}
	p := rec.Payload
	switch p.Type {
	case "function_call", "custom_tool_call":
		return []ToolCall{{p.CallID, p.Name, inputText(firstRaw(p.Arguments, p.Input))}}, nil
	case "function_call_output", "custom_tool_call_output":
		return nil, []ToolResult{{ID: p.CallID, Text: outputText(p.Output), Raw: raw}}
	}
	return nil, nil
}

func copilotTools(raw json.RawMessage) ([]ToolCall, []ToolResult) {
	var rec struct {
		Type string `json:"type"`
		Data struct {
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			Arguments  json.RawMessage `json:"arguments"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return nil, nil
	}
	switch rec.Type {
	case "tool.execution_start":
		return []ToolCall{{rec.Data.ToolCallID, rec.Data.ToolName, inputText(rec.Data.Arguments)}}, nil
	case "tool.execution_complete":
		return nil, []ToolResult{{ID: rec.Data.ToolCallID, Raw: raw}}
	}
	return nil, nil
}

// openCodeTools reads the tool parts of an assistant step, each holding both
// the call and its outcome.
func openCodeTools(raw json.RawMessage) (calls []ToolCall, results []ToolResult) {
	var rec struct {
		Type string `json:"type"`
		Data struct {
			Content json.RawMessage `json:"content"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &rec) != nil || rec.Type != "assistant" {
		return nil, nil
	}
	for _, raw := range rawList(rec.Data.Content) {
		var part struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			State json.RawMessage `json:"state"`
		}
		if json.Unmarshal(raw, &part) != nil || part.Type != "tool" {
			continue
		}
		var state struct {
			Status  string          `json:"status"`
			Input   json.RawMessage `json:"input"`
			Content json.RawMessage `json:"content"`
			Error   json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal(part.State, &state) // a call without a usable state still shows
		calls = append(calls, ToolCall{part.ID, part.Name, inputText(state.Input)})
		if state.Status == "completed" || state.Status == "error" {
			results = append(results, ToolResult{
				ID: part.ID, Name: part.Name,
				Text: joinLines(outputText(state.Content), outputText(state.Error)), Raw: part.State,
			})
		}
	}
	return calls, results
}

func kimiTools(raw json.RawMessage) (calls []ToolCall, results []ToolResult) {
	var rec struct {
		Event struct {
			Type       string          `json:"type"`
			ToolCallID string          `json:"toolCallId"`
			Name       string          `json:"name"`
			Args       json.RawMessage `json:"args"`
			Result     json.RawMessage `json:"result"`
		} `json:"event"`
		Message struct {
			Role       string `json:"role"`
			ToolCallID string `json:"toolCallId"`
			ToolCalls  []struct {
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"toolCalls"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return nil, nil
	}
	switch rec.Event.Type {
	case "tool.call":
		return []ToolCall{{rec.Event.ToolCallID, rec.Event.Name, inputText(rec.Event.Args)}}, nil
	case "tool.result":
		return nil, []ToolResult{{ID: rec.Event.ToolCallID, Raw: rec.Event.Result}}
	}
	if rec.Message.Role == "tool" {
		return nil, []ToolResult{{ID: rec.Message.ToolCallID, Raw: raw}}
	}
	for _, call := range rec.Message.ToolCalls {
		calls = append(calls, ToolCall{call.ID, call.Name, inputText(call.Arguments)})
	}
	return calls, nil
}

// geminiTools reads a model message's calls, which hold their results once
// they finish, or a user message of functionResponse parts. Gemini CLI writes
// a message again as it grows, so a later copy repeats earlier calls.
func geminiTools(raw json.RawMessage) (calls []ToolCall, results []ToolResult) {
	var rec struct {
		ToolCalls json.RawMessage `json:"toolCalls"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return nil, nil
	}
	for _, raw := range rawList(rec.ToolCalls) {
		var call struct {
			ID     string          `json:"id"`
			Name   string          `json:"name"`
			Args   json.RawMessage `json:"args"`
			Status string          `json:"status"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(raw, &call) != nil {
			continue
		}
		calls = append(calls, ToolCall{call.ID, call.Name, inputText(call.Args)})
		if firstRaw(call.Result) != nil {
			results = append(results, ToolResult{ID: call.ID, Name: call.Name, Text: outputText(call.Result), Raw: raw})
		}
	}
	for _, raw := range rawList(rec.Content) {
		var part struct {
			Response *struct {
				ID       string          `json:"id"`
				Name     string          `json:"name"`
				Response json.RawMessage `json:"response"`
			} `json:"functionResponse"`
		}
		if json.Unmarshal(raw, &part) == nil && part.Response != nil {
			r := part.Response
			results = append(results, ToolResult{ID: r.ID, Name: r.Name, Text: outputText(r.Response), Raw: raw})
		}
	}
	return calls, results
}

// grokTools reads an update of the 1.x log or a message of the 2.x store.
func grokTools(raw json.RawMessage) ([]ToolCall, []ToolResult) {
	var rec struct {
		Params struct {
			Update struct {
				Type       string          `json:"sessionUpdate"`
				ToolCallID string          `json:"toolCallId"`
				Title      string          `json:"title"`
				RawInput   json.RawMessage `json:"rawInput"`
				Meta       struct {
					Tool struct {
						Name string `json:"name"`
					} `json:"x.ai/tool"`
				} `json:"_meta"`
			} `json:"update"`
		} `json:"params"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return nil, nil
	}
	u := rec.Params.Update
	switch u.Type {
	case "tool_call":
		return []ToolCall{{u.ToolCallID, firstText(u.Meta.Tool.Name, u.Title), inputText(u.RawInput)}}, nil
	case "tool_call_update":
		return nil, []ToolResult{{ID: u.ToolCallID, Raw: raw}}
	}
	return blockTools(rec.Content)
}

// codexExit matches the exit code line in the header Codex puts above a
// command's output.
var codexExit = regexp.MustCompile(`(?m)^(?:Exit code:|Process exited with code) (-?\d{1,9})\r?$`)

// exitCode finds a command's exit code. Only structured fields and Codex's
// own header are read, never the output, which can quote any other command.
func exitCode(provider Provider, result ToolResult) int {
	var code int
	var value any
	if json.Unmarshal(result.Raw, &value) == nil {
		code = exitField(value, 0)
	}
	if code != 0 || provider != ProviderCodex {
		return code
	}
	if json.Unmarshal([]byte(result.Text), &value) == nil {
		return exitField(value, 0)
	}
	header, _, found := strings.Cut(result.Text, "\nOutput:")
	if !found {
		return 0
	}
	if match := codexExit.FindStringSubmatch(header); match != nil {
		_ = json.Unmarshal([]byte(match[1]), &code) // the pattern only admits an integer
	}
	return code
}

func exitField(value any, depth int) int {
	if depth > 8 {
		return 0
	}
	switch value := value.(type) {
	case map[string]any:
		for _, key := range []string{"exitCode", "exit_code"} {
			if code, ok := value[key].(float64); ok {
				return int(code)
			}
		}
		for _, child := range value {
			if code := exitField(child, depth+1); code != 0 {
				return code
			}
		}
	case []any:
		for _, child := range value {
			if code := exitField(child, depth+1); code != 0 {
				return code
			}
		}
	}
	return 0
}

// inputText is a tool input as compact JSON, or the text of a JSON string.
func inputText(raw json.RawMessage) string {
	if firstRaw(raw) == nil {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var out bytes.Buffer
	if json.Compact(&out, raw) != nil {
		return ""
	}
	return out.String()
}

// outputText collects the readable text of a tool output: a string, a text
// part, or a list of them. Any other object reads as JSON.
func outputText(raw json.RawMessage) string {
	if firstRaw(raw) == nil {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	if list := rawList(raw); list != nil {
		texts := make([]string, len(list))
		for i, item := range list {
			texts[i] = outputText(item)
		}
		return joinLines(texts...)
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return inputText(raw)
	}
	for _, key := range []string{"text", "output", "error", "message", "functionResponse", "response"} {
		if value := outputText(object[key]); value != "" {
			return value
		}
	}
	if _, typed := object["type"]; typed {
		return "" // an image or another part without text
	}
	return inputText(raw)
}

func rawList(raw json.RawMessage) []json.RawMessage {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

func firstRaw(values ...json.RawMessage) json.RawMessage {
	for _, raw := range values {
		if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			return raw
		}
	}
	return nil
}

func firstText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func joinLines(texts ...string) string {
	kept := make([]string, 0, len(texts))
	for _, text := range texts {
		if text != "" {
			kept = append(kept, text)
		}
	}
	return strings.Join(kept, "\n")
}
