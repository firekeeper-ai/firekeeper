package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

func summaryEvents(provider transcript.Provider) []transcript.Event {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	model := "test-model"
	at := func(role transcript.Role, seconds int, tokens transcript.Tokens) transcript.Event {
		ts := start.Add(time.Duration(seconds) * time.Second)
		return transcript.Event{Provider: provider, Role: role, TS: &ts, Text: "private text", Model: &model, Tokens: tokens}
	}
	return []transcript.Event{
		at(transcript.RoleUser, 0, transcript.Tokens{}),
		at(transcript.RoleToolCall, 30, transcript.Tokens{Input: 10, Output: 2, CacheRead: 90, CacheWrite: 5}),
		at(transcript.RoleToolResult, 60, transcript.Tokens{}),
		at(transcript.RoleAssistant, 75, transcript.Tokens{Input: 1, Output: 3}),
	}
}

func TestSummary(t *testing.T) {
	provider := transcript.ProviderClaude
	meta := session.Meta{ID: "s1", Provider: provider, CWD: "/work/demo", Title: "Fix\x1b[31m it"}
	stubExport(t, provider, meta, summaryEvents(provider))

	var stdout, stderr bytes.Buffer
	if code, _ := RunSubcommand([]string{"summary", "s1", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if err := validateOutputSchema(schemaFor("summary", false), got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"schema_version": "1", "session_id": "s1", "provider": "claude", "project": "demo",
		"prompts": 1.0, "turns": 2.0, "tool_calls": 1.0, "agent_seconds": 75.0, "started_at": nil,
	} {
		if value, ok := got[key]; !ok || value != want {
			t.Errorf("%s = %v, want %v", key, value, want)
		}
	}
	if tokens, _ := got["tokens"].(map[string]any); tokens["input"] != 11.0 || tokens["output"] != 5.0 || tokens["cache_read"] != 90.0 || tokens["cache_write"] != 5.0 {
		t.Errorf("tokens = %v", got["tokens"])
	}

	stdout.Reset()
	if code := runSummary([]string{"s1", "--provider", "claude"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	text := stdout.String()
	for _, want := range []string{"Claude", "Model       test-model\n", "Turns       2\n", "Tool calls  1\n", "Agent time  1m 15s\n", "11 in, 5 out, 90 cache read, 5 cache write"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "By model") {
		t.Errorf("a breakdown for one model in:\n%s", text)
	}
	if strings.Contains(text, "\x1b") || strings.Contains(text, "private text") {
		t.Errorf("control characters or transcript text in:\n%q", text)
	}
}

func TestSummaryByModel(t *testing.T) {
	provider := transcript.ProviderClaude
	second, sub := "second-model", "subagent-model"
	events := summaryEvents(provider)
	events[3].Model = &second // the final reply
	events[2].Model = nil     // the tool result
	task := events[1]
	task.Role, task.Model, task.TS = transcript.RoleMeta, &sub, nil
	unnamed := transcript.Event{Provider: provider, Role: transcript.RoleMeta, Tokens: transcript.Tokens{Input: 7}}
	events = []transcript.Event{events[0], events[1], task, events[2], events[3], unnamed}
	stubExport(t, provider, session.Meta{ID: "s1", Provider: provider, Model: "test-model"}, events)

	var stdout, stderr bytes.Buffer
	if code := runSummary([]string{"s1", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	var got sessionSummary
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// The tool result's wait belongs to the model that called the tool, not
	// to the subagent logged in between.
	want := []struct {
		model   string
		turns   int
		seconds float64
		input   int64
	}{{"test-model", 1, 60, 10}, {sub, 1, 0, 10}, {second, 1, 15, 1}, {"", 0, 0, 7}}
	turnSum, calls, seconds, input := 0, 0, 0.0, int64(0)
	for i, m := range got.Models {
		if i >= len(want) || m.Model != want[i].model || m.AgentSeconds == nil || *m.AgentSeconds != want[i].seconds || m.Tokens.Input != want[i].input {
			t.Fatalf("models[%d] = %+v in %s", i, m, stdout.String())
		}
		turnSum, calls, seconds, input = turnSum+*m.Turns, calls+m.ToolCalls, seconds+*m.AgentSeconds, input+m.Tokens.Input
	}
	// An unnamed usage record counts as a turn of the model in use.
	if len(got.Models) != len(want) || turnSum != *got.Turns || calls != got.ToolCalls || seconds != *got.AgentSeconds || input != got.Tokens.Input {
		t.Fatalf("shares do not add up to the totals: %s", stdout.String())
	}

	stdout.Reset()
	if code := runSummary([]string{"s1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	for _, want := range []string{"Models      test-model, subagent-model, second-model\n", "\nBy model ", "\n(not recorded) "} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("missing %q in:\n%s", want, stdout.String())
		}
	}
}

// What the provider does not record is null or a dash, never zero.
func TestSummaryUnknownCounts(t *testing.T) {
	provider := transcript.ProviderCursor
	stubExport(t, provider, session.Meta{ID: "s1", Provider: provider}, []transcript.Event{
		{Provider: provider, Role: transcript.RoleUser, Text: "hi"}, {Provider: provider, Role: transcript.RoleToolCall},
	})
	var stdout, stderr bytes.Buffer
	if code := runSummary([]string{"--json", "s1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	for _, want := range []string{`"turns":null`, `"agent_seconds":null`, `"tool_calls":1`} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("missing %s in %s", want, stdout.String())
		}
	}
	stdout.Reset()
	if code := runSummary([]string{"s1"}, &stdout, &stderr); code != 0 || strings.Count(stdout.String(), "—") != 3 {
		t.Fatalf("code %d, output:\n%s", code, stdout.String())
	}
}

func TestSummaryErrors(t *testing.T) {
	stubExport(t, transcript.ProviderCodex, session.Meta{ID: "other", Provider: transcript.ProviderCodex}, nil)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "one session id is required"},
		{[]string{"a", "b"}, 2, "one session id is required"},
		{[]string{"a", "--provider", "nope"}, 2, "nope"},
		{[]string{"missing"}, 1, `session "missing" not found`},
	} {
		var stdout, stderr bytes.Buffer
		if code := runSummary(tc.args, &stdout, &stderr); code != tc.code || !strings.Contains(stderr.String(), tc.want) || stdout.Len() != 0 {
			t.Errorf("%v: code %d, stderr %q", tc.args, code, stderr.String())
		}
	}
}
