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
	dirty bool
	// runs holds the ids of the runs the transcript has in full.
	runs map[string]bool
	// usage is the tokens already written for each finished run, including
	// later corrections.
	usage map[string]cachedRun
	// corrected is true when a later usage line has been appended.
	corrected bool
}

// cachedRun is what the transcript already records for one finished run.
type cachedRun struct {
	tokens  session.GrokTokens
	fromAPI bool
	ended   time.Time
}

// line is one record of the transcript.
type line struct {
	TimestampUS int64 `json:"timestamp_us,omitempty"`
	// RunDone is on the last line of a run.
	RunDone string `json:"cloud_run_done,omitempty"`
	// RunUsage is on a later correction that adds tokens the usage endpoint
	// recorded after the run was first cached.
	RunUsage string `json:"cloud_run_usage,omitempty"`
	// FromAPI is true when the tokens on this line came from the usage
	// endpoint, not from the stream.
	FromAPI bool   `json:"cloud_usage,omitempty"`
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

// grokTokens converts usage-endpoint counts, which leave cached tokens out of
// input, into the counts Grok's own files use.
func grokTokens(u apiTokens) session.GrokTokens {
	return session.GrokTokens{
		Input: u.Input + u.CacheRead + u.CacheWrite, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
	}
}

func tokensZero(t session.GrokTokens) bool {
	return t == (session.GrokTokens{})
}

// add downloads run r and appends it. On an error the transcript is as it was
// before.
func (t *transcriptFile) add(ctx context.Context, c *Client, agent string, r apiRun, usage map[string]runUsage) error {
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
	fromAPI := false
	if u, ok := usage[r.ID]; ok && u.recorded {
		fromAPI = true
		// Grok's own files count cached tokens as input too.
		counts.GrokTokens = grokTokens(u.tokens)
	}
	rec.at = r.UpdatedAt
	rec.emit(update{Type: "turn_completed", StopReason: strings.ToLower(r.Status), Usage: &counts})
	rec.lines[len(rec.lines)-1].RunDone = r.ID
	rec.lines[len(rec.lines)-1].FromAPI = fromAPI

	if err := t.appendLines(rec.lines); err != nil {
		return err
	}
	t.runs[r.ID] = true
	if t.usage == nil {
		t.usage = map[string]cachedRun{}
	}
	t.usage[r.ID] = cachedRun{tokens: counts.GrokTokens, fromAPI: fromAPI, ended: r.UpdatedAt}
	return nil
}

// correct appends a turn_completed line whose tokens are the difference
// between what the transcript already has for run and the usage endpoint.
// Ingest never overwrites a stored seq, so the original line stays and the
// new line carries only the missing counts.
func (t *transcriptFile) correct(agent, run string, at time.Time, delta session.GrokTokens) error {
	if tokensZero(delta) {
		return nil
	}
	l := line{
		RunUsage: run,
		FromAPI:  true,
		Params: params{
			SessionID: agent,
			Update:    update{Type: "turn_completed", Usage: &turnUsage{GrokTokens: delta}},
		},
	}
	if !at.IsZero() {
		l.TimestampUS = at.UnixMicro()
	}
	if err := t.appendLines([]line{l}); err != nil {
		return err
	}
	prev := t.usage[run]
	prev.tokens.Input += delta.Input
	prev.tokens.Output += delta.Output
	prev.tokens.CacheRead += delta.CacheRead
	prev.tokens.CacheWrite += delta.CacheWrite
	prev.fromAPI = true
	t.usage[run] = prev
	t.corrected = true
	return nil
}

// settle marks a run as having usage-endpoint tokens without changing the
// counts already cached. The marker is a correction line with no usage, so a
// later read does not ask again and a shrink warning is not repeated.
func (t *transcriptFile) settle(agent, run string, at time.Time) error {
	if t.usage[run].fromAPI {
		return nil
	}
	l := line{
		RunUsage: run,
		FromAPI:  true,
		Params: params{
			SessionID: agent,
			Update:    update{Type: "turn_completed"},
		},
	}
	if !at.IsZero() {
		l.TimestampUS = at.UnixMicro()
	}
	if err := t.appendLines([]line{l}); err != nil {
		return err
	}
	prev := t.usage[run]
	prev.fromAPI = true
	t.usage[run] = prev
	t.corrected = true
	return nil
}

func (t *transcriptFile) appendLines(lines []line) error {
	var body []byte
	for _, l := range lines {
		data, err := json.Marshal(l)
		if err != nil {
			return errors.New("grokcloud: encode transcript")
		}
		body = append(append(body, data...), '\n')
	}
	t.body = append(t.body, body...)
	t.lines += len(lines)
	t.dirty = true
	return nil
}

// needsUsage reports whether a finished run still lacks usage-endpoint
// tokens and is young enough to ask again.
func (t *transcriptFile) needsUsage(now time.Time, fallback time.Time) bool {
	for id := range t.runs {
		u := t.usage[id]
		if u.fromAPI {
			continue
		}
		ended := u.ended
		if ended.IsZero() {
			ended = fallback
		}
		if ended.IsZero() || now.Sub(ended) <= usageRetryFor {
			return true
		}
	}
	return false
}

func tokenTotal(t session.GrokTokens) int64 {
	b := t.Breakdown()
	return b.Total()
}

// correctionTokens is what to append so a parser summing events reaches want
// without raising the sum above the usage endpoint's total. Grok input
// includes cache tokens, so a per-field difference can add cache on top of
// an input count that already included it. When the cached total is already
// at least the recorded total, nothing is appended.
func correctionTokens(have, want session.GrokTokens) (session.GrokTokens, bool) {
	warn := have != want && tokenTotal(have) >= tokenTotal(want)
	if tokenTotal(have) >= tokenTotal(want) {
		return session.GrokTokens{}, warn
	}
	if tokensZero(have) {
		return want, false
	}
	hb, wb := have.Breakdown(), want.Breakdown()
	missing := tokenTotal(want) - tokenTotal(have)
	delta := session.GrokTokens{
		Output:     max(wb.Output-hb.Output, 0),
		CacheRead:  max(wb.CacheRead-hb.CacheRead, 0),
		CacheWrite: max(wb.CacheWrite-hb.CacheWrite, 0),
	}
	delta.Input = max(wb.Input-hb.Input, 0) + delta.CacheRead + delta.CacheWrite
	if tokenTotal(delta) > missing {
		// The splits disagree. Add only the missing total, as input, so the
		// uploaded sum cannot pass the recorded total.
		return session.GrokTokens{Input: missing}, true
	}
	if tokenTotal(delta) < missing {
		delta.Input += missing - tokenTotal(delta)
	}
	return delta, have.CacheRead != want.CacheRead || have.CacheWrite != want.CacheWrite || hb.Input != wb.Input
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
