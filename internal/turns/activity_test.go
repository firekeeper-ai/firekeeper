package turns

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

func activityOf(events []transcript.Event) *Activity {
	a := &Activity{}
	for _, e := range events {
		a.Observe(e)
	}
	return a
}

func TestActivityByProvider(t *testing.T) {
	used := transcript.Tokens{Input: 10, Output: 1}
	type ev struct {
		role   transcript.Role
		tokens transcript.Tokens
		raw    string
	}
	call, meta, reply := transcript.RoleToolCall, transcript.RoleMeta, transcript.RoleAssistant
	tests := []struct {
		name     string
		provider transcript.Provider
		events   []ev
		turns    int
		noTurns  bool
		calls    int
	}{
		{name: "claude: several calls in a record, a subagent's call, and a repeated line", provider: transcript.ProviderClaude, events: []ev{
			{call, used, `{"type":"assistant","message":{"content":[{"type":"text"},{"type":"tool_use"},{"type":"tool_use"}]}}`},
			{reply, transcript.Tokens{}, `{"type":"assistant","message":{"content":[{"type":"text"}]}}`},
			{meta, used, `{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"tool_use"}]}}`},
			{meta, transcript.Tokens{}, `{"type":"user","isSidechain":true,"message":{"content":[{"type":"tool_result"}]}}`},
		}, turns: 2, calls: 3},
		{name: "claude without the original record", provider: transcript.ProviderClaude, events: []ev{
			{call, used, ``}, {call, transcript.Tokens{}, `null`},
		}, turns: 1, calls: 2},
		{name: "codex: a repeated token_count is one turn", provider: transcript.ProviderCodex, events: []ev{
			{call, transcript.Tokens{}, `{}`},
			{meta, used, `{"payload":{"info":{"total_token_usage":{"total_tokens":11}}}}`},
			{meta, used, `{"payload":{"info":{"total_token_usage":{"total_tokens":11}}}}`},
			{meta, used, `{"payload":{"info":{"total_token_usage":{"total_tokens":22}}}}`},
		}, turns: 2, calls: 1},
		{name: "codex without running totals", provider: transcript.ProviderCodex, events: []ev{
			{meta, used, `{}`}, {meta, used, ``},
		}, turns: 2},
		{name: "copilot: replies, not the run's token total", provider: transcript.ProviderCopilot, events: []ev{
			{reply, transcript.Tokens{}, `{}`}, {call, transcript.Tokens{}, `{}`}, {reply, transcript.Tokens{}, `{}`}, {meta, used, `{}`},
		}, turns: 2, calls: 1},
		{name: "opencode: calls beside a reply", provider: transcript.ProviderOpenCode, events: []ev{
			{reply, used, `{"type":"assistant","data":{"content":[{"type":"text"},{"type":"tool"},{"type":"tool"}]}}`},
		}, turns: 1, calls: 2},
		{name: "gemini: a message written again", provider: transcript.ProviderGemini, events: []ev{
			{call, used, `{"id":"m1","toolCalls":[{"id":"a"}]}`},
			{call, transcript.Tokens{}, `{"id":"m1","toolCalls":[{"id":"a"},{"id":"b"}]}`},
			{meta, transcript.Tokens{}, `{"id":"m1","toolCalls":[{"id":"a"},{"id":"b"}]}`},
		}, turns: 1, calls: 2},
		{name: "kimi: live and migrated records", provider: transcript.ProviderKimi, events: []ev{
			{call, transcript.Tokens{}, `{"type":"context.append_loop_event","event":{"type":"tool.call"}}`},
			{call, transcript.Tokens{}, `{"message":{"toolCalls":[{},{}]}}`},
			{meta, used, `{"type":"usage.record"}`},
		}, turns: 1, calls: 3},
		{name: "cursor records no turns", provider: transcript.ProviderCursor, events: []ev{
			{call, transcript.Tokens{}, `{"role":"assistant","message":{"content":[{"type":"tool-call"},{"type":"tool_use"}]}}`},
		}, noTurns: true, calls: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var events []transcript.Event
			for _, e := range tt.events {
				events = append(events, transcript.Event{Provider: tt.provider, Role: e.role, Tokens: e.tokens, Raw: json.RawMessage(e.raw)})
			}
			a := activityOf(events)
			turns, ok := a.Turns()
			if ok == tt.noTurns || (ok && turns != tt.turns) || a.ToolCalls != tt.calls {
				t.Fatalf("turns %d (%v), tool calls %d; want %d (%v), %d", turns, ok, a.ToolCalls, tt.turns, !tt.noTurns, tt.calls)
			}
			if _, ok := a.AgentTime(); ok {
				t.Fatal("agent time without timestamps")
			}
		})
	}
}

func TestActivityPromptsAndAgentTime(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	at := func(role transcript.Role, minutes int, text string) transcript.Event {
		ts := start.Add(time.Duration(minutes) * time.Minute)
		return transcript.Event{Provider: transcript.ProviderClaude, Role: role, TS: &ts, Text: text}
	}
	events := []transcript.Event{
		at(transcript.RoleAssistant, 0, "before any prompt"),
		at(transcript.RoleUser, 0, "<environment_context>x</environment_context>"),
		at(transcript.RoleUser, 0, "fix it"),
		at(transcript.RoleToolCall, 4, ""),
		at(transcript.RoleToolResult, 40, ""), // a pause over the limit
		at(transcript.RoleAssistant, 45, "done"),
		at(transcript.RoleMeta, 60, ""),
		at(transcript.RoleUser, 120, "[Request interrupted by user]"),
		at(transcript.RoleUser, 121, "again"),
		at(transcript.RoleAssistant, 122, "ok"),
	}
	a := activityOf(events)
	if d, ok := a.AgentTime(); !ok || d != 10*time.Minute || a.Prompts != 2 {
		t.Fatalf("agent time %v (%v), prompts %d; want 10m and 2", d, ok, a.Prompts)
	}
}

// The TUI reads a transcript in steps, each from a copy of the last count.
func TestActivityCloneIsIndependent(t *testing.T) {
	e := transcript.Event{Provider: transcript.ProviderGemini, Role: transcript.RoleToolCall, Raw: json.RawMessage(`{"id":"m","toolCalls":[{"id":"a"}]}`)}
	next := e
	next.Raw = json.RawMessage(`{"id":"m","toolCalls":[{"id":"a"},{"id":"b"}]}`)
	a := activityOf([]transcript.Event{e})
	b := a.Clone()
	b.Observe(next)
	a.Observe(next)
	if a.ToolCalls != 2 || b.ToolCalls != 2 {
		t.Fatalf("tool calls %d and %d, want 2 and 2", a.ToolCalls, b.ToolCalls)
	}
}
