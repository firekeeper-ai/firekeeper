package grokcloud

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
)

// transcriptFile is a cached transcript: lines of the shape Grok Build 1.x
// writes to updates.jsonl.
type transcriptFile struct {
	body  []byte
	lines int
	// runs holds the ids of the runs the transcript has in full.
	runs map[string]bool
}

// line is one record of the transcript.
type line struct {
	TimestampUS int64 `json:"timestamp_us,omitempty"`
	// RunDone is on the last line of a run.
	RunDone string `json:"cloud_run_done,omitempty"`
	Params  params `json:"params"`
}

type params struct {
	SessionID string `json:"sessionId"`
	Update    update `json:"update"`
}

type update struct {
	Type       string          `json:"sessionUpdate"`
	Content    *text           `json:"content,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      string          `json:"title,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage `json:"rawOutput,omitempty"`
	StopReason string          `json:"stopReason,omitempty"`
	Usage      *turnUsage      `json:"usage,omitempty"`
}

type text struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type turnUsage struct {
	session.GrokTokens
	Turns int `json:"numTurns,omitempty"`
}

// add downloads run r and appends it. On an error the transcript is as it was
// before.
func (t *transcriptFile) add(ctx context.Context, c *Client, agent string, r apiRun, usage map[string]apiTokens) error {
	rec := recorder{agent: agent, run: r, at: r.CreatedAt}
	err := c.stream(ctx, agent, r, rec.handle)
	if errors.Is(err, errExpired) {
		// What is left is the final reply.
		rec = recorder{agent: agent, run: r, at: r.CreatedAt}
	} else if err != nil {
		return err
	}
	rec.flush()
	if !rec.replied {
		full, err := c.run(ctx, agent, r.ID)
		if err != nil {
			return err
		}
		if full.Result != "" {
			rec.at = r.UpdatedAt
			rec.emit(update{Type: "agent_message_chunk", Content: &text{"text", full.Result}})
		}
	}
	counts := turnUsage{GrokTokens: rec.tokens, Turns: rec.turns}
	if u, ok := usage[r.ID]; ok && u != (apiTokens{}) {
		// Grok's own files count cached tokens as input too.
		counts.GrokTokens = session.GrokTokens{
			Input: u.Input + u.CacheRead + u.CacheWrite, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
		}
	}
	rec.at = r.UpdatedAt
	rec.emit(update{Type: "turn_completed", StopReason: strings.ToLower(r.Status), Usage: &counts})
	rec.lines[len(rec.lines)-1].RunDone = r.ID

	var body []byte
	for _, l := range rec.lines {
		data, err := json.Marshal(l)
		if err != nil {
			return errors.New("grokcloud: encode transcript")
		}
		body = append(append(body, data...), '\n')
	}
	t.body = append(t.body, body...)
	t.lines += len(rec.lines)
	t.runs[r.ID] = true
	return nil
}

// recorder turns the events of one run into transcript lines.
type recorder struct {
	agent string
	run   apiRun
	lines []line
	// at is the time of the latest event.
	at time.Time
	// block collects text deltas of one kind; blockAt is when it began.
	kind    string
	block   strings.Builder
	blockAt time.Time
	replied bool
	// called and answered hold the ids of the tool calls and results so far.
	called, answered map[string]bool
	// tokens and turns come from the optional detailed events.
	tokens session.GrokTokens
	turns  int
}

// handle reads one event. Text and tool calls come from the simplified events,
// which every stream has. The detailed interaction_update events repeat them;
// only what the simplified ones lack is taken from there.
func (r *recorder) handle(f frame) {
	if at := eventTime(f.id, r.run); !at.IsZero() && at.After(r.at) {
		r.at = at
	}
	switch f.event {
	case "assistant", "thinking":
		var e struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(f.data, &e) != nil || e.Text == "" {
			return
		}
		kind := "agent_message_chunk"
		if f.event == "thinking" {
			kind = "agent_thought_chunk"
		}
		if r.kind != kind {
			r.flush()
			r.kind, r.blockAt = kind, r.at
		}
		r.block.WriteString(e.Text)
	case "tool_call":
		r.toolCall(f.data)
	case "interaction_update":
		r.detail(f.data)
	}
}

func (r *recorder) toolCall(data []byte) {
	var e struct {
		ID        string          `json:"callId"`
		Name      string          `json:"name"`
		Status    string          `json:"status"`
		Args      json.RawMessage `json:"args"`
		Result    json.RawMessage `json:"result"`
		Truncated struct {
			Args   bool `json:"args"`
			Result bool `json:"result"`
		} `json:"truncated"`
	}
	if json.Unmarshal(data, &e) != nil || e.ID == "" {
		return
	}
	r.flush()
	omitted := json.RawMessage(`"[too large; left out by the API]"`)
	if e.Truncated.Args {
		e.Args = omitted
	}
	if e.Truncated.Result {
		e.Result = omitted
	}
	if r.called == nil {
		r.called, r.answered = map[string]bool{}, map[string]bool{}
	}
	if !r.called[e.ID] {
		r.called[e.ID] = true
		r.emit(update{Type: "tool_call", ToolCallID: e.ID, Title: e.Name, RawInput: e.Args})
	}
	if e.Status == "running" || r.answered[e.ID] {
		return
	}
	r.answered[e.ID] = true
	status := "completed"
	if e.Status == "error" {
		status = "failed"
	}
	r.emit(update{Type: "tool_call_update", ToolCallID: e.ID, Status: status, RawOutput: e.Result})
}

func (r *recorder) detail(data []byte) {
	var e struct {
		Type    string `json:"type"`
		Message struct {
			Text string `json:"text"`
		} `json:"userMessage"`
		Usage struct {
			Input      int64 `json:"inputTokens"`
			Output     int64 `json:"outputTokens"`
			CacheRead  int64 `json:"cacheReadTokens"`
			CacheWrite int64 `json:"cacheWriteTokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &e) != nil {
		return
	}
	switch e.Type {
	case "user-message-appended":
		if e.Message.Text != "" {
			r.flush()
			r.emit(update{Type: "user_message_chunk", Content: &text{"text", e.Message.Text}})
		}
	case "step-completed":
		r.turns++
	case "turn-ended":
		// Here the input includes cached tokens, as in Grok's own files.
		r.tokens.Input += e.Usage.Input
		r.tokens.Output += e.Usage.Output
		r.tokens.CacheRead += e.Usage.CacheRead
		r.tokens.CacheWrite += e.Usage.CacheWrite
	}
}

// flush ends the text block in progress.
func (r *recorder) flush() {
	if r.block.Len() > 0 {
		at := r.at
		r.at = r.blockAt
		r.emit(update{Type: r.kind, Content: &text{"text", r.block.String()}})
		r.at = at
	}
	r.block.Reset()
	r.kind = ""
}

func (r *recorder) emit(u update) {
	if u.Type == "agent_message_chunk" {
		r.replied = true
	}
	l := line{Params: params{SessionID: r.agent, Update: u}}
	if !r.at.IsZero() {
		l.TimestampUS = r.at.UnixMicro()
	}
	r.lines = append(r.lines, l)
}

// eventTime reads the time in an event id. The API calls ids opaque, but they
// look like "<Unix ms>-<n>". One that falls outside its run is not a time.
func eventTime(id string, run apiRun) time.Time {
	ms, _, ok := strings.Cut(id, "-")
	n, err := strconv.ParseInt(ms, 10, 64)
	if !ok || err != nil {
		return time.Time{}
	}
	at := time.UnixMilli(n)
	const slack = time.Minute
	if at.Before(run.CreatedAt.Add(-slack)) || at.After(run.UpdatedAt.Add(slack)) {
		return time.Time{}
	}
	return at
}

// repoName reduces a repository URL to owner/name, or "" when it has neither.
func repoName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), "/")
	if len(parts) < 2 {
		return ""
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return ""
		}
	}
	return strings.Join(parts, "/")
}
