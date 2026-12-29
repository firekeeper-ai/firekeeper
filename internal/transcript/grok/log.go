package grok

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/fsutil"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// readLog parses the complete lines of a 1.x log from fromOffset onward. A
// line without a newline is still being written and is left for the next
// read. Tool results don't name their tool and replies don't name their
// model, so a read starting mid-file parses the earlier lines for them.
func readLog(path string, fromOffset int64) ([]transcript.Event, int64, error) {
	file, err := fsutil.Open(path)
	if err != nil {
		return nil, fromOffset, fmt.Errorf("grok: open transcript: %w", cause(err))
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fromOffset, fmt.Errorf("grok: stat transcript: %w", cause(err))
	}
	if fromOffset > info.Size() {
		return nil, fromOffset, fmt.Errorf("grok: offset %d is past end of transcript (%d bytes); file was truncated or rewritten", fromOffset, info.Size())
	}
	p := parser{sessionID: session.GrokSessionID(path), tools: map[string]string{}}
	lines := bufio.NewReaderSize(file, 256<<10)
	var offset int64
	for offset < fromOffset {
		line, err := lines.ReadBytes('\n')
		offset += int64(len(line))
		if err != nil || offset > fromOffset {
			return nil, fromOffset, fmt.Errorf("grok: offset %d is not at a line boundary", fromOffset)
		}
		p.parse(bytes.TrimRight(line, "\r\n"))
	}
	var events []transcript.Event
	for {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return events, offset, nil
		}
		if err != nil {
			return events, offset, fmt.Errorf("grok: read transcript: %w", cause(err))
		}
		offset += int64(len(line))
		events = append(events, p.parse(bytes.TrimRight(line, "\r\n")))
	}
}

func pendingLines(ctx context.Context, path string, from int64) (count, size int64, err error) {
	file, err := fsutil.Open(path)
	if err != nil {
		return 0, 0, fmt.Errorf("grok: open transcript: %w", cause(err))
	}
	defer file.Close()
	if _, err := file.Seek(from, io.SeekStart); err != nil {
		return 0, 0, fmt.Errorf("grok: read transcript: %w", cause(err))
	}
	buf := make([]byte, 256<<10)
	for {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		n, err := file.Read(buf)
		size += int64(n)
		count += int64(bytes.Count(buf[:n], []byte("\n")))
		if errors.Is(err, io.EOF) {
			return count, size, nil
		}
		if err != nil {
			return 0, 0, fmt.Errorf("grok: read transcript: %w", cause(err))
		}
	}
}

// record is one log line, a notification of the Agent Client Protocol. Only
// the fields the parser reads are decoded; Raw keeps the rest.
type record struct {
	Timestamp   int64 `json:"timestamp"`
	TimestampUS int64 `json:"timestamp_us"`
	Params      struct {
		SessionID string `json:"sessionId"`
		Update    update `json:"update"`
		Meta      struct {
			AgentTimestampMS int64 `json:"agentTimestampMs"`
		} `json:"_meta"`
	} `json:"params"`
}

type update struct {
	Type       string          `json:"sessionUpdate"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`
	Usage      *struct {
		session.GrokTokens
		Models map[string]session.GrokTokens `json:"modelUsage"`
	} `json:"usage"`
	Meta struct {
		ModelID   string          `json:"modelId"`
		Synthetic json.RawMessage `json:"syntheticPrompt"`
		Hidden    bool            `json:"hideFromScrollback"`
		Tool      struct {
			Name string `json:"name"`
		} `json:"x.ai/tool"`
	} `json:"_meta"`
}

// time is when the agent made the update. A fork copies its parent's lines
// with a new timestamp and keeps that one.
func (r record) time() *time.Time {
	const maxMillis = 253402300799999 // the end of year 9999
	switch {
	case r.Params.Meta.AgentTimestampMS > 0 && r.Params.Meta.AgentTimestampMS <= maxMillis:
		return optionalTime(time.UnixMilli(r.Params.Meta.AgentTimestampMS).UTC())
	case r.TimestampUS > 0 && r.TimestampUS/1000 <= maxMillis:
		return optionalTime(time.UnixMicro(r.TimestampUS).UTC())
	case r.Timestamp > 0 && r.Timestamp <= maxMillis/1000:
		return optionalTime(time.Unix(r.Timestamp, 0).UTC())
	}
	return nil
}

// parser carries the state later lines depend on.
type parser struct {
	sessionID string
	seq       int64
	model     string
	tools     map[string]string // tool name by call id
}

// parse builds the event for one line and advances seq.
func (p *parser) parse(line []byte) transcript.Event {
	event := transcript.Event{SessionID: p.sessionID, Provider: transcript.ProviderGrok, Seq: p.seq, Role: transcript.RoleMeta}
	p.seq++
	if !json.Valid(line) {
		// Keep unreadable lines, quoted so Raw stays valid JSON.
		event.Raw, _ = json.Marshal(string(line))
		return event
	}
	event.Raw = json.RawMessage(bytes.Clone(line))
	var rec record
	if json.Unmarshal(line, &rec) != nil {
		return event
	}
	if event.SessionID == "" {
		event.SessionID = rec.Params.SessionID
	}
	event.TS = rec.time()
	u := rec.Params.Update
	switch u.Type {
	case "user_message_chunk":
		if u.Meta.ModelID != "" {
			p.model = u.Meta.ModelID
		}
		event.Text = contentText(u.Content)
		switch {
		case event.Text == "": // an image; its prompt is a chunk of its own
		case u.Meta.Hidden || hasValue(u.Meta.Synthetic) && string(u.Meta.Synthetic) != "false":
			event.Role = transcript.RoleSystem
		default:
			event.Role = transcript.RoleUser
		}
	case "agent_message_chunk":
		if event.Text = contentText(u.Content); event.Text != "" {
			event.Role = transcript.RoleAssistant
			event.Model = optional(p.model)
		}
	case "agent_thought_chunk":
		// Thinking is not a reply, so it stays meta, like Claude's.
		event.Text = contentText(u.Content)
		event.Model = optional(p.model)
	case "tool_call":
		name := session.FirstNonEmpty(u.Meta.Tool.Name, u.Title)
		if u.ToolCallID != "" {
			p.tools[u.ToolCallID] = name
		}
		event.Role = transcript.RoleToolCall
		event.ToolName = optional(name)
		event.Model = optional(p.model)
		event.Text = valueText(u.RawInput)
	case "tool_call_update":
		if u.Status != "completed" && u.Status != "failed" {
			break // progress, which the result repeats
		}
		event.Role = transcript.RoleToolResult
		event.ToolName = optional(session.FirstNonEmpty(p.tools[u.ToolCallID], u.Meta.Tool.Name))
		event.Text = truncate(session.FirstNonEmpty(contentText(u.Content), valueText(u.RawOutput)))
	case "turn_completed":
		p.usage(&event, u)
	}
	return event
}

// usage reads the tokens of the prompt that just ended, subagents included.
// With several models the counts belong to no single one, so no model is
// named.
func (p *parser) usage(event *transcript.Event, u update) {
	if u.Usage == nil {
		return
	}
	event.Tokens = tokens(u.Usage.GrokTokens)
	switch len(u.Usage.Models) {
	case 0:
		event.Model = optional(p.model)
	case 1:
		for model := range u.Usage.Models {
			event.Model = optional(model)
		}
	}
}

// contentText reads the text of one content block or a list of tool outputs.
// An edit's output is a diff, which Raw keeps; the text names its file.
func contentText(raw json.RawMessage) string {
	type block struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Path    string `json:"path"`
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if !hasValue(raw) {
		return ""
	}
	var blocks []block
	if raw[0] == '[' {
		_ = json.Unmarshal(raw, &blocks) // an unknown shape has no text
	} else {
		var one block
		_ = json.Unmarshal(raw, &one)
		blocks = []block{one}
	}
	var texts []string
	for _, b := range blocks {
		text := session.FirstNonEmpty(b.Text, b.Content.Text)
		if b.Type == "diff" && b.Path != "" {
			text = "Edited " + b.Path
		}
		texts = append(texts, text)
	}
	return strings.TrimRight(joinText(texts...), "\n")
}
