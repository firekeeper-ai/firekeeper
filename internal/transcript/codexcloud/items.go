package codexcloud

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// Item kinds, by the field that holds them.
const (
	kindUserMessage  = 1
	kindAgentMessage = 3
	kindReasoning    = 6
	kindCommand      = 7
	kindFileChange   = 8
	kindMCP          = 9
	// lastKind is the highest known kind; higher fields describe the item.
	lastKind = 19
)

const statusInProgress = 1

// item is one entry of a thread's history.
type item struct {
	// key identifies the item within its thread across downloads.
	key                string
	kind               protowire.Number
	body               message
	raw                []byte
	started, completed time.Time
}

func itemFrom(entry message) (item, error) {
	value, ok, err := entry.message(2)
	if err != nil || !ok {
		return item{}, errShape
	}
	var it item
	for kind := protowire.Number(1); kind <= lastKind; kind++ {
		if vs := value[kind]; len(vs) > 0 {
			it.kind, it.raw = kind, vs[len(vs)-1].bytes
			break
		}
	}
	it.started, it.completed = millis(entry, 3), millis(entry, 4)
	idField := map[protowire.Number]protowire.Number{
		kindUserMessage: 3, kindAgentMessage: 2, kindReasoning: 2, kindCommand: 7, kindFileChange: 2, kindMCP: 5,
	}[it.kind]
	if idField != 0 {
		if it.body, err = decode(it.raw); err != nil {
			return item{}, errShape
		}
		it.key = it.body.text(idField)
	}
	if it.key == "" {
		// Kinds that are not mapped still get a stable identity.
		it.key = fmt.Sprintf("%s/%d/%d", entry.text(1), it.kind, it.started.UnixMilli())
	}
	return it, nil
}

func millis(m message, n protowire.Number) time.Time {
	ms, ok := m.uint(n)
	if !ok || ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(ms)).UTC()
}

// running reports whether the item can still change while its thread is
// active: it has not completed, or its command, patch or tool call has not.
func (it item) running() bool {
	status, _ := it.body.uint(map[protowire.Number]protowire.Number{
		kindCommand: 12, kindFileChange: 3, kindMCP: 12}[it.kind])
	return it.completed.IsZero() || status == statusInProgress
}

// line is one cached line in the shape of a Codex rollout record.
type line struct {
	Timestamp string `json:"timestamp,omitempty"`
	Type      string `json:"type"`
	// Item is the item's key, so a later download can tell what is cached.
	Item    string         `json:"cloud_item,omitempty"`
	Payload map[string]any `json:"payload"`
}

// lines returns the rollout records for an item: one for a message, a call
// and its output for a tool.
func (it item) lines() []line {
	at := it.started
	if at.IsZero() {
		at = it.completed
	}
	record := func(at time.Time, payload map[string]any) line {
		l := line{Type: "response_item", Item: it.key, Payload: payload}
		if !at.IsZero() {
			l.Timestamp = at.Format("2006-01-02T15:04:05.000Z07:00")
		}
		return l
	}
	done := it.completed
	if done.IsZero() {
		done = at
	}
	call := func(name, input, output string) []line {
		return []line{
			record(at, map[string]any{"type": "custom_tool_call", "call_id": it.key, "name": name, "input": input}),
			record(done, map[string]any{"type": "custom_tool_call_output", "call_id": it.key, "output": output}),
		}
	}
	switch it.kind {
	case kindUserMessage:
		return []line{record(at, messagePayload("user", "input_text", userText(it.body)))}
	case kindAgentMessage:
		return []line{record(done, messagePayload("assistant", "output_text", it.body.text(6)))}
	case kindReasoning:
		var summary []map[string]any
		if list, ok, err := it.body.message(3); err == nil && ok {
			for _, v := range list[1] {
				summary = append(summary, map[string]any{"type": "summary_text", "text": string(v.bytes)})
			}
		}
		return []line{record(done, map[string]any{"type": "reasoning", "summary": summary})}
	case kindCommand:
		return call("shell", it.body.text(2), it.body.text(1))
	case kindFileChange:
		return call("apply_patch", patchText(it.body), statusText(it.body, 3))
	case kindMCP:
		return call(strings.Trim(it.body.text(11)+"."+it.body.text(13), "."), jsonField(it.body, 2), mcpOutput(it.body))
	}
	// Anything else is kept as a marker without content, which the parser
	// reads as metadata.
	l := record(done, map[string]any{"type": fmt.Sprintf("cloud_item_kind_%d", it.kind)})
	l.Type = "cloud_item"
	return []line{l}
}

func messagePayload(role, part, text string) map[string]any {
	return map[string]any{"type": "message", "role": role, "content": []map[string]any{{"type": part, "text": text}}}
}

// userText joins the text parts of a prompt. Images, files and mentions have
// no text and are left out.
func userText(body message) string {
	content, ok, err := body.message(2)
	if err != nil || !ok {
		return ""
	}
	parts, err := content.messages(1)
	if err != nil {
		return ""
	}
	var texts []string
	for _, part := range parts {
		if text, ok, err := part.message(1); err == nil && ok && text.text(1) != "" {
			texts = append(texts, text.text(1))
		}
	}
	return strings.Join(texts, "\n")
}

// patchText writes file changes as the apply_patch input Codex rollouts hold,
// which is also what lists a session's changed files.
func patchText(body message) string {
	list, ok, err := body.message(1)
	if err != nil || !ok {
		return ""
	}
	changes, err := list.messages(1)
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("*** Begin Patch\n")
	for _, change := range changes {
		verb, moved := "Update", ""
		if kind, ok, err := change.message(2); err == nil && ok {
			if _, add := kind[1]; add {
				verb = "Add"
			} else if _, del := kind[2]; del {
				verb = "Delete"
			} else if update, ok, err := kind.message(3); err == nil && ok {
				moved = update.text(1)
			}
		}
		fmt.Fprintf(&b, "*** %s File: %s\n", verb, change.text(3))
		if moved != "" {
			fmt.Fprintf(&b, "*** Move to: %s\n", moved)
		}
		if diff := strings.TrimRight(change.text(1), "\n"); diff != "" && verb != "Delete" {
			if verb == "Add" && !strings.HasPrefix(diff, "+") && !strings.HasPrefix(diff, "@@") {
				diff = "+" + strings.ReplaceAll(diff, "\n", "\n+")
			}
			b.WriteString(diff + "\n")
		}
	}
	b.WriteString("*** End Patch")
	return b.String()
}

func statusText(body message, n protowire.Number) string {
	status, _ := body.uint(n)
	switch status {
	case statusInProgress:
		return "in progress"
	case 2:
		return "completed"
	case 3:
		return "failed"
	case 4:
		return "declined"
	}
	return ""
}

// jsonField returns a google.protobuf.Value field as JSON, or "".
func jsonField(m message, n protowire.Number) string {
	if len(m[n]) == 0 {
		return ""
	}
	return valueJSON(m[n][len(m[n])-1].bytes)
}

func valueJSON(b []byte) string {
	var v structpb.Value
	if proto.Unmarshal(b, &v) != nil || v.Kind == nil {
		return ""
	}
	out, err := json.Marshal(v.AsInterface())
	if err != nil {
		return ""
	}
	return string(out)
}

// mcpOutput returns the text of an MCP result: the text of its content parts,
// or a part's JSON when it has none.
func mcpOutput(body message) string {
	result, ok, err := body.message(10)
	if err != nil || !ok {
		return statusText(body, 12)
	}
	list, ok, err := result.message(2)
	if err != nil || !ok {
		return statusText(body, 12)
	}
	var texts []string
	for _, v := range list[1] {
		raw := valueJSON(v.bytes)
		var part struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(raw), &part) == nil && part.Text != "" {
			raw = part.Text
		} else if part.Type == "image" || part.Type == "audio" {
			continue // base64 data
		}
		if raw != "" {
			texts = append(texts, raw)
		}
	}
	if len(texts) == 0 {
		return statusText(body, 12)
	}
	return strings.Join(texts, "\n")
}
