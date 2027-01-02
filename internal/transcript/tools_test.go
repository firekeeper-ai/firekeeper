package transcript

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func toolEvent(provider Provider, role Role, name, text, raw string) Event {
	e := Event{Provider: provider, Role: role, Text: text, Raw: json.RawMessage(raw)}
	if name != "" {
		e.ToolName = &name
	}
	return e
}

func describe(tools ToolEvent) string {
	var out []string
	if tools.Reply != "" {
		out = append(out, "reply "+tools.Reply)
	}
	for _, c := range tools.Calls {
		out = append(out, fmt.Sprintf("call %s %s %s", c.ID, c.Name, c.Input))
	}
	for _, r := range tools.Results {
		out = append(out, fmt.Sprintf("result %s %s %q %d", r.ID, r.Name, r.Text, r.ExitCode))
	}
	return strings.Join(out, "; ")
}

func TestTools(t *testing.T) {
	tests := []struct {
		name string
		e    Event
		want string
	}{
		{"claude call", toolEvent(ProviderClaude, RoleToolCall, "Bash", `{"command":"ls"}`,
			`{"message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command": "ls"}}]}}`),
			`call t1 Bash {"command":"ls"}`},
		{"claude results", toolEvent(ProviderClaude, RoleToolResult, "Bash", "a\nb",
			`{"message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"a"},{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":"b"},{"type":"image","source":{}}]}]}}`),
			`result t1  "a" 0; result t2  "b" 0`},
		{"cursor reply and calls", toolEvent(ProviderCursor, RoleToolCall, "Shell", "Listing.\n"+`{"command":"ls"}`+"\n"+`{"path":"a"}`,
			`{"message":{"content":[{"type":"text","text":"Listing."},{"type":"tool_use","id":"t1","name":"Shell","input":{"command":"ls"}},{"type":"tool-call","name":"read_file","input":{"path":"a"}}]}}`),
			`reply Listing.; call t1 Shell {"command":"ls"}; call  read_file {"path":"a"}`},
		{"codex patch", toolEvent(ProviderCodex, RoleToolCall, "apply_patch", "*** Begin Patch\n*** End Patch",
			`{"payload":{"type":"custom_tool_call","call_id":"c1","name":"apply_patch","input":"*** Begin Patch\n*** End Patch"}}`),
			"call c1 apply_patch *** Begin Patch\n*** End Patch"},
		{"codex header exit code", toolEvent(ProviderCodex, RoleToolResult, "exec_command", "Wall time: 1s\nProcess exited with code 2\nOutput:\nboom",
			`{"payload":{"type":"function_call_output","call_id":"c1","output":"x"}}`),
			`result c1 exec_command "Wall time: 1s\nProcess exited with code 2\nOutput:\nboom" 2`},
		{"codex output quoting an exit code", toolEvent(ProviderCodex, RoleToolResult, "exec_command", "Exit code: 0\nOutput:\nExit code: 2\nOutput:",
			`{"payload":{"type":"function_call_output","call_id":"c1","output":"x"}}`),
			`result c1 exec_command "Exit code: 0\nOutput:\nExit code: 2\nOutput:" 0`},
		{"codex JSON exit code", toolEvent(ProviderCodex, RoleToolResult, "shell", `{"output":"no","metadata":{"exit_code":1}}`,
			`{"payload":{"type":"function_call_output","call_id":"c1","output":"x"}}`),
			`result c1 shell "{\"output\":\"no\",\"metadata\":{\"exit_code\":1}}" 1`},
		{"copilot", toolEvent(ProviderCopilot, RoleToolResult, "bash", "no",
			`{"type":"tool.execution_complete","data":{"toolCallId":"c1","success":true,"shellExecution":{"exitCode":3}}}`),
			`result c1 bash "no" 3`},
		{"opencode step with reply", toolEvent(ProviderOpenCode, RoleAssistant, "read", "Done.",
			`{"type":"assistant","data":{"content":[{"type":"text","text":"Done."},{"type":"tool","id":"c1","name":"read","state":{"status":"completed","input":{"path":"a"},"content":[{"type":"text","text":"x"}]}},{"type":"tool","id":"c2","name":"patch","state":{"status":"error","input":{},"error":{"message":"denied"}}},{"type":"tool","id":"c3","name":"bash","state":{"status":"running"}}]}}`),
			`reply Done.; call c1 read {"path":"a"}; call c2 patch {}; call c3 bash ; result c1 read "x" 0; result c2 patch "denied" 0`},
		{"kimi migrated calls", toolEvent(ProviderKimi, RoleToolCall, "Bash", "Look.\n"+`{"command": "ls"}`,
			`{"message":{"role":"assistant","toolCalls":[{"id":"k1","name":"Bash","arguments":"{\"command\": \"ls\"}"}]}}`),
			`reply Look.; call k1 Bash {"command": "ls"}`},
		{"kimi result", toolEvent(ProviderKimi, RoleToolResult, "Bash", "ok", `{"event":{"type":"tool.result","toolCallId":"k1","result":{"output":"ok"}}}`),
			`result k1 Bash "ok" 0`},
		{"gemini repeated call", toolEvent(ProviderGemini, RoleToolCall, "b", "Next.\n"+`{"y":2}`,
			`{"toolCalls":[{"id":"1","name":"a","args":{"x":1},"result":[{"functionResponse":{"id":"1","response":{"output":"one"}}}]},{"id":"2","name":"b","args":{"y":2}}]}`),
			`reply Next.; call 1 a {"x":1}; call 2 b {"y":2}; result 1 a "one" 0`},
		{"grok update", toolEvent(ProviderGrok, RoleToolResult, "run", "hi", `{"params":{"update":{"sessionUpdate":"tool_call_update","toolCallId":"g1","rawOutput":{"exit_code":1}}}}`),
			`result g1 run "hi" 1`},
		{"grok store", toolEvent(ProviderGrok, RoleToolCall, "Shell", `{"command":"ls"}`, `{"role":"assistant","content":[{"type":"tool-call","toolCallId":"g1","toolName":"Shell","args":{"command":"ls"}}]}`),
			`call g1 Shell {"command":"ls"}`},
		{"unknown shape", toolEvent(ProviderClaude, RoleToolCall, "Bash", "text", `"not an object"`), `call  Bash text`},
		{"no raw", toolEvent(ProviderCodex, RoleToolResult, "x", "text", ""), `result  x "text" 0`},
		{"plain reply", toolEvent(ProviderClaude, RoleAssistant, "", "hello", `{}`), ""},
		{"sidechain", toolEvent(ProviderClaude, RoleMeta, "Grep", `{}`, `{"message":{"content":[{"type":"tool_use","id":"t1","name":"Grep"}]}}`), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := describe(Tools(tt.e)); got != tt.want {
				t.Fatalf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func FuzzTools(f *testing.F) {
	f.Add(`{"message":{"content":[{"type":"tool_use","id":"t","name":"n","input":{}}]}}`, "text\n{}")
	f.Add(`{"payload":{"type":"function_call_output","output":[{"text":1}]}}`, "Exit code: 99999999999\nOutput:")
	f.Add(`{"toolCalls":[null,{"result":[null]}]}`, "")
	f.Fuzz(func(t *testing.T, raw, text string) {
		for _, provider := range Providers() {
			for _, role := range Roles() {
				tools := Tools(toolEvent(provider, role, "tool", text, raw))
				switch role {
				case RoleToolCall:
					if len(tools.Calls) == 0 {
						t.Fatalf("%s lost a tool call", provider)
					}
				case RoleToolResult:
					if len(tools.Results) == 0 {
						t.Fatalf("%s lost a tool result", provider)
					}
				case RoleUser, RoleSystem, RoleMeta:
					if describe(tools) != "" {
						t.Fatalf("%s %s yields tools", provider, role)
					}
				case RoleAssistant:
				}
				if !strings.Contains(text, tools.Reply) {
					t.Fatalf("%s %s reply is not from the text", provider, role)
				}
			}
		}
	})
}
