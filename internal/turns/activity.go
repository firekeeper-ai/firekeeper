package turns

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// MaxPause is the longest pause inside a prompt's work that still counts as
// agent time. A longer one is the agent waiting on the user, such as an
// unanswered permission prompt. The dashboard server uses the same limit.
const MaxPause = 30 * time.Minute

// Activity counts what an agent did in one session, for comparing harnesses
// and models on the same task. Observe takes the session's events in order.
// The zero value is ready to use.
//
// The dashboard server shows the same figures on its session page and counts
// them by the same rules (docs/reference.md, "Session activity"). Change both
// together.
type Activity struct {
	// Prompts counts what the user sent, without context the harness adds.
	Prompts int
	// ToolCalls counts every call, including several in one record and those
	// of subagents recorded in the same transcript.
	ToolCalls int

	responses int
	noTurns   bool
	agentTime time.Duration
	timed     bool
	inPrompt  bool
	last      time.Time
	// codexTotal is the running token total of the latest token_count.
	codexTotal int64
	// geminiCalls holds the calls already counted: Gemini CLI writes a
	// message again as it gains tool calls.
	geminiCalls map[string]bool
}

// Turns is the number of model responses, and false when the provider's
// transcript does not say (Cursor CLI).
func (a *Activity) Turns() (int, bool) { return a.responses, !a.noTurns }

// AgentTime is the time from each prompt to its last reply, tool call or tool
// result, without pauses over MaxPause. It is false when the transcript has
// no prompt with a timestamp.
func (a *Activity) AgentTime() (time.Duration, bool) { return a.agentTime, a.timed }

// TurnsText is Turns for display, a dash when it is not known.
func (a *Activity) TurnsText() string {
	n, ok := a.Turns()
	if !ok {
		return "—"
	}
	return strconv.Itoa(n)
}

// AgentTimeText is AgentTime for display, a dash when it is not known.
func (a *Activity) AgentTimeText() string {
	d, ok := a.AgentTime()
	if !ok {
		return "—"
	}
	return DurationText(d)
}

// DurationText is an agent time for display, such as "4m 54s".
func DurationText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// Clone returns a copy that can observe further events on its own.
func (a Activity) Clone() Activity {
	a.geminiCalls = maps.Clone(a.geminiCalls)
	return a
}

// Observe adds the session's next event.
func (a *Activity) Observe(e transcript.Event) {
	if e.Role == transcript.RoleUser && !InjectedContext(e.Text) && !interruptNotice(e.Text) {
		a.Prompts++
	}
	a.ToolCalls += a.toolCalls(e)
	a.response(e)
	a.clock(e)
}

// response counts a model response. Readers attach token counts once per
// response, except where noted.
func (a *Activity) response(e transcript.Event) {
	switch e.Provider {
	case transcript.ProviderCursor:
		a.noTurns = true
	case transcript.ProviderCopilot:
		// Copilot logs its main agent's tokens once per run.
		if e.Role == transcript.RoleAssistant {
			a.responses++
		}
	case transcript.ProviderCodex:
		if transcript.TotalTokens(e.Tokens) == 0 {
			return
		}
		// Codex can write a token_count again, with only its rate limits
		// changed. The running total then stays the same.
		var rec struct {
			Payload struct {
				Info struct {
					Total struct {
						Tokens int64 `json:"total_tokens"`
					} `json:"total_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		_ = json.Unmarshal(e.Raw, &rec) // no total: count the event
		total := rec.Payload.Info.Total.Tokens
		if total > 0 && total == a.codexTotal {
			return
		}
		a.codexTotal = total
		a.responses++
	case transcript.ProviderClaude, transcript.ProviderKimi, transcript.ProviderOpenCode, transcript.ProviderGemini:
		if transcript.TotalTokens(e.Tokens) > 0 {
			a.responses++
		}
	default:
		a.noTurns = true
	}
}

func (a *Activity) clock(e transcript.Event) {
	if e.TS == nil {
		return
	}
	switch e.Role {
	case transcript.RoleUser:
		a.inPrompt, a.timed, a.last = true, true, *e.TS
	case transcript.RoleAssistant, transcript.RoleToolCall, transcript.RoleToolResult:
		if !a.inPrompt || !e.TS.After(a.last) {
			return
		}
		if pause := e.TS.Sub(a.last); pause <= MaxPause {
			a.agentTime += pause
		}
		a.last = *e.TS
	case transcript.RoleSystem, transcript.RoleMeta:
	}
}

// toolCalls is the number of tool calls e records. Some providers put several
// in one record, or a reply and calls together, so it reads the original
// record and falls back to the role when there is none.
func (a *Activity) toolCalls(e transcript.Event) int {
	fallback := 0
	if e.Role == transcript.RoleToolCall {
		fallback = 1
	}
	switch e.Role {
	case transcript.RoleUser, transcript.RoleSystem, transcript.RoleToolResult:
		return 0
	case transcript.RoleAssistant, transcript.RoleToolCall, transcript.RoleMeta:
	}
	n := 0
	switch e.Provider {
	case transcript.ProviderClaude, transcript.ProviderCursor:
		if !bytes.Contains(e.Raw, []byte("tool")) {
			return fallback
		}
		var rec struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(e.Raw, &rec) != nil || (rec.Type != "assistant" && rec.Role != "assistant") {
			return fallback
		}
		n = countTypes(rec.Message.Content, "tool_use", "tool-call")
	case transcript.ProviderOpenCode:
		var rec struct {
			Type string `json:"type"`
			Data struct {
				Content json.RawMessage `json:"content"`
			} `json:"data"`
		}
		if json.Unmarshal(e.Raw, &rec) != nil || rec.Type != "assistant" {
			return fallback
		}
		n = countTypes(rec.Data.Content, "tool")
	case transcript.ProviderKimi:
		// Live sessions write one record per call; migrated ones a list.
		var rec struct {
			Message struct {
				ToolCalls []json.RawMessage `json:"toolCalls"`
			} `json:"message"`
		}
		if json.Unmarshal(e.Raw, &rec) == nil {
			n = len(rec.Message.ToolCalls)
		}
	case transcript.ProviderGemini:
		var rec struct {
			ID        string `json:"id"`
			ToolCalls []struct {
				ID string `json:"id"`
			} `json:"toolCalls"`
		}
		if json.Unmarshal(e.Raw, &rec) != nil || len(rec.ToolCalls) == 0 {
			return fallback
		}
		if a.geminiCalls == nil {
			a.geminiCalls = map[string]bool{}
		}
		for i, call := range rec.ToolCalls {
			key := rec.ID + "\x00" + call.ID
			if call.ID == "" {
				key += "#" + strconv.Itoa(i)
			}
			if !a.geminiCalls[key] {
				a.geminiCalls[key] = true
				n++
			}
		}
		return n
	case transcript.ProviderCodex, transcript.ProviderCopilot:
		return fallback // one record per call
	}
	return max(n, fallback)
}

// countTypes counts the entries of a content array with one of the types.
func countTypes(content json.RawMessage, types ...string) int {
	var parts []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return 0 // string content holds no calls
	}
	n := 0
	for _, p := range parts {
		for _, t := range types {
			if p.Type == t {
				n++
			}
		}
	}
	return n
}

var tagBlock = regexp.MustCompile(`(?s)^<([A-Za-z][\w-]*)[^>]*>.*</([A-Za-z][\w-]*)>$`)

// InjectedContext reports whether a user-role message is context the harness
// added rather than something the user typed: environment and instruction
// blocks, and command wrappers, each a single tag-wrapped block.
func InjectedContext(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "# AGENTS.md instructions") || tagBlock.MatchString(text)
}

// interruptNotice reports the record Claude Code writes when the user stops
// it, which is not a prompt.
func interruptNotice(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "[Request interrupted by user")
}
