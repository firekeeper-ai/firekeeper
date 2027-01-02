package turns

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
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

	models []ModelActivity
	// model is the one that last replied or called a tool.
	model string
}

// ModelActivity is one model's share of a session. Prompts have no model.
type ModelActivity struct {
	// Model is empty for usage logged without one, such as the run total
	// Copilot CLI writes for several models.
	Model string
	// Turns and AgentTime are zero when the session's are not known.
	Turns     int
	ToolCalls int
	AgentTime time.Duration
	Tokens    Tokens
}

// Models splits the counts by model, in order of first use. The shares add up
// to the session's totals. When no record names a model, all of them are
// under fallback, the model in the session's metadata.
func (a *Activity) Models(fallback string) []ModelActivity {
	out := slices.Clone(a.models)
	if len(out) == 1 && out[0].Model == "" {
		out[0].Model = fallback
	}
	return out
}

// NamedModels is the number of different models the session's records name.
func (a *Activity) NamedModels() int {
	n := 0
	for _, m := range a.models {
		if m.Model != "" {
			n++
		}
	}
	return n
}

func (a *Activity) share(model string) *ModelActivity {
	i := slices.IndexFunc(a.models, func(m ModelActivity) bool { return m.Model == model })
	if i < 0 {
		i = len(a.models)
		a.models = append(a.models, ModelActivity{Model: model})
	}
	return &a.models[i]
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
	a.models = slices.Clone(a.models)
	return a
}

// Observe adds the session's next event.
//
// A record without a model, such as a tool result, belongs to the model that
// last replied or called a tool. Its tokens are not guessed: they go to the
// share without a model.
func (a *Activity) Observe(e transcript.Event) {
	if e.Role == transcript.RoleUser && !InjectedContext(e.Text) && !interruptNotice(e.Text) {
		a.Prompts++
	}
	model := ""
	if e.Model != nil {
		model = *e.Model
	}
	// Subagent records are meta and do not change the main model.
	if model != "" && (e.Role == transcript.RoleAssistant || e.Role == transcript.RoleToolCall) {
		a.model = model
	}
	calls, responses, worked := a.toolCalls(e), a.responses, a.agentTime
	a.ToolCalls += calls
	a.response(e)
	a.clock(e)
	if a.responses > responses || calls > 0 || a.agentTime > worked {
		m := a.share(cmp.Or(model, a.model))
		m.Turns += a.responses - responses
		m.ToolCalls += calls
		m.AgentTime += a.agentTime - worked
	}
	if transcript.TotalTokens(e.Tokens) > 0 {
		a.share(model).Tokens.add(e.Tokens)
	}
}

func (t *Tokens) add(e transcript.Tokens) {
	t.Input += max(e.Input, 0)
	t.Output += max(e.Output, 0)
	t.CacheRead += max(e.CacheRead, 0)
	t.CacheWrite += max(e.CacheWrite, 0)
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
	case transcript.ProviderClaude:
		// A subagent's later records for a response add only its output.
		if e.Tokens.Input+e.Tokens.Cache > 0 {
			a.responses++
		}
	case transcript.ProviderKimi, transcript.ProviderOpenCode, transcript.ProviderGemini:
		if transcript.TotalTokens(e.Tokens) > 0 {
			a.responses++
		}
	case transcript.ProviderGrok:
		// The 1.x log counts a prompt's model calls in the record that ends
		// it; the 2.x store holds one record per reply.
		var rec struct {
			Role   string `json:"role"`
			Params struct {
				Update struct {
					Type  string `json:"sessionUpdate"`
					Usage struct {
						Turns int `json:"numTurns"`
						Calls int `json:"modelCalls"`
					} `json:"usage"`
				} `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal(e.Raw, &rec) != nil {
			return
		}
		if update := rec.Params.Update; update.Type == "turn_completed" {
			// modelCalls counts subagents too, so it is the fallback.
			a.responses += max(cmp.Or(update.Usage.Turns, update.Usage.Calls), 0)
		} else if rec.Role == "assistant" {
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
	case transcript.ProviderGrok:
		// One record per call in the 1.x log; the 2.x store has a list.
		var rec struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(e.Raw, &rec) == nil && rec.Role == "assistant" {
			n = countTypes(rec.Content, "tool-call")
		}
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
