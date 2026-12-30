package session

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// Grok Build 2.x keeps a session as content-addressed blobs in a SQLite
// key-value table. A manifest names the current root, a protobuf record that
// lists the messages, which are JSON without times, and the turns, whose
// protobuf steps hold the times. The field numbers are in the transcript
// package's NOTES.md.
const (
	grokBlobPrefix = "agentKv:blob:"
	// grokBlobBatch bounds the keys of one query, which is passed on
	// sqlite3's command line.
	grokBlobBatch = 200

	grokRootMessages = 1
	grokRootTurns    = 8
	grokRootArchives = 13

	grokArchiveMessages = 1
	grokArchiveSummary  = 4

	grokTurnAgent     = 1 // wraps the three below
	grokTurnPrompt    = 1
	grokTurnSteps     = 2
	grokTurnRequestID = 3

	grokPromptStarted   = 25
	grokPromptCompleted = 26

	grokStepReply    = 1
	grokStepTool     = 2
	grokReplyText    = 1
	grokReplyStarted = 2
	grokToolCallID   = 57
	grokToolStarted  = 59
	grokToolDone     = 60
)

// grokSummaryPrefix starts the message that replaces a compacted history.
const grokSummaryPrefix = "[Previous conversation summary]:"

var errGrokStore = errors.New("grok: session store is not readable")

// GrokStoreMessage is one message of a 2.x session.
type GrokStoreMessage struct {
	Role  string
	Parts []GrokStorePart
	// Prompt is what the user typed, "" for any other message.
	Prompt string
	// Summary marks a compaction's replacement for the messages before it.
	Summary bool
	Model   string
	// At is when the message was written, zero when the store doesn't say.
	At time.Time
	// Raw is the message as Grok Build wrote it.
	Raw json.RawMessage

	requestID string
}

// GrokStorePart is one part of a message's content.
type GrokStorePart struct {
	Type       string          `json:"type"`
	Text       string          `json:"text"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Args       json.RawMessage `json:"args"`
	Result     json.RawMessage `json:"result"`

	Options grokStoreOptions `json:"providerOptions"`
}

type grokStoreOptions struct {
	Cursor struct {
		RequestID string `json:"requestId"`
		Model     string `json:"modelName"`
	} `json:"cursor"`
}

// HasToolCall reports whether the message calls a tool.
func (m GrokStoreMessage) HasToolCall() bool {
	for _, part := range m.Parts {
		if part.Type == "tool-call" {
			return true
		}
	}
	return false
}

// ReadGrokStore returns every message of the 2.x session database at path,
// in order, including those compaction replaced. A session with no messages
// yet returns none and no error.
func ReadGrokStore(ctx context.Context, path string) ([]GrokStoreMessage, error) {
	return (&discoverer{ctx: ctx}).readGrokStore(path)
}

func (d *discoverer) readGrokStore(path string) ([]GrokStoreMessage, error) {
	root, err := d.grokStoreRoot(path)
	if err != nil || root == nil {
		return nil, err
	}
	archives := protoIDs(root, grokRootArchives)
	blobs, err := d.grokBlobs(path, archives)
	if err != nil {
		return nil, err
	}
	// Each compaction archives the messages it replaced and the summary that
	// stands for them; the live list starts with the latest summary.
	var segments [][]string
	for _, id := range archives {
		archive, ok := parseProto(blobs[id])
		if !ok || len(archive) == 0 {
			return nil, errGrokStore
		}
		segments = append(segments, protoIDs(archive, grokArchiveMessages), protoIDs(archive, grokArchiveSummary))
	}
	segments = append(segments, protoIDs(root, grokRootMessages))

	// A new segment replays messages of earlier ones, under the same ids.
	var ids []string
	segmentOf := map[string]int{}
	for i, segment := range segments {
		for _, id := range segment {
			if before, seen := segmentOf[id]; seen && before < i {
				continue
			}
			segmentOf[id] = i
			ids = append(ids, id)
		}
	}
	if blobs, err = d.grokBlobs(path, ids); err != nil {
		return nil, err
	}
	messages := make([]GrokStoreMessage, 0, len(ids))
	for _, id := range ids {
		message, ok := parseGrokStoreMessage(blobs[id])
		if !ok {
			return nil, errGrokStore
		}
		messages = append(messages, message)
	}
	times, err := d.grokStoreTimes(path, protoIDs(root, grokRootTurns))
	if err != nil {
		return nil, err
	}
	times.apply(messages)
	return messages, nil
}

// lastGrokStoreMessage reads only the newest message, for its state.
func (d *discoverer) lastGrokStoreMessage(path string) (GrokStoreMessage, bool, error) {
	root, err := d.grokStoreRoot(path)
	if err != nil {
		return GrokStoreMessage{}, false, err
	}
	ids := protoIDs(root, grokRootMessages)
	if len(ids) == 0 {
		return GrokStoreMessage{}, false, nil
	}
	last := ids[len(ids)-1]
	blobs, err := d.grokBlobs(path, []string{last})
	if err != nil {
		return GrokStoreMessage{}, false, err
	}
	message, ok := parseGrokStoreMessage(blobs[last])
	if !ok {
		return GrokStoreMessage{}, false, errGrokStore
	}
	return message, true, nil
}

// grokStoreRoot returns the fields of the current root, nil when the session
// has none yet.
func (d *discoverer) grokStoreRoot(path string) ([]protoField, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	// The manifest is stored as a BLOB, which SQLite's JSON functions would
	// read as their own binary format.
	rows, err := d.grokStoreQuery(path, `SELECT key, hex(value) AS value FROM ItemTable WHERE key = 'agentHost:sessionManifest'`)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var manifest struct {
		Root string `json:"latestRootBlobIdHex"`
	}
	if json.Unmarshal(rows[0].value, &manifest) != nil {
		return nil, errGrokStore
	}
	if manifest.Root == "" {
		return nil, nil
	}
	id := strings.ToLower(manifest.Root)
	blobs, err := d.grokBlobs(path, []string{id})
	if err != nil {
		return nil, err
	}
	// An empty session's root is the empty blob, which isn't always stored.
	if len(blobs[id]) == 0 {
		return nil, nil
	}
	root, ok := parseProto(blobs[id])
	if !ok {
		return nil, errGrokStore
	}
	return root, nil
}

type grokStoreRow struct {
	key   string
	value []byte
}

func (d *discoverer) grokStoreQuery(path, query string) ([]grokStoreRow, error) {
	output, err := d.command("sqlite3", "-readonly", "-json", path, query).Output()
	if err != nil {
		if d.ctx.Err() != nil {
			return nil, d.ctx.Err()
		}
		return nil, errGrokStore // sqlite3's message can quote the query
	}
	var rows []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if len(strings.TrimSpace(string(output))) == 0 {
		return nil, nil
	}
	if json.Unmarshal(output, &rows) != nil {
		return nil, errGrokStore
	}
	out := make([]grokStoreRow, len(rows))
	for i, row := range rows {
		value, err := hex.DecodeString(row.Value)
		if err != nil {
			return nil, errGrokStore
		}
		out[i] = grokStoreRow{key: row.Key, value: value}
	}
	return out, nil
}

// grokBlobs reads blobs by id, a hex SHA-256. Missing ones are left out.
func (d *discoverer) grokBlobs(path string, ids []string) (map[string][]byte, error) {
	blobs := make(map[string][]byte, len(ids))
	for start := 0; start < len(ids); start += grokBlobBatch {
		var keys []string
		for _, id := range ids[start:min(start+grokBlobBatch, len(ids))] {
			// Only hex digits may reach the query.
			if raw, err := hex.DecodeString(id); err != nil || len(raw) != 32 {
				return nil, errGrokStore
			}
			keys = append(keys, "'"+grokBlobPrefix+id+"'")
		}
		rows, err := d.grokStoreQuery(path, "SELECT key, hex(value) AS value FROM cursorDiskKV WHERE key IN ("+strings.Join(keys, ",")+")")
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			blobs[strings.TrimPrefix(row.key, grokBlobPrefix)] = row.value
		}
	}
	return blobs, nil
}

func parseGrokStoreMessage(raw []byte) (GrokStoreMessage, bool) {
	var rec struct {
		Role    string           `json:"role"`
		Content json.RawMessage  `json:"content"`
		Options grokStoreOptions `json:"providerOptions"`
	}
	if json.Unmarshal(raw, &rec) != nil || rec.Role == "" {
		return GrokStoreMessage{}, false
	}
	m := GrokStoreMessage{Role: rec.Role, Model: rec.Options.Cursor.Model, Raw: raw, requestID: rec.Options.Cursor.RequestID}
	var text string
	if json.Unmarshal(rec.Content, &text) == nil {
		m.Parts = []GrokStorePart{{Type: "text", Text: text}}
	} else if json.Unmarshal(rec.Content, &m.Parts) != nil {
		m.Parts = nil // a shape this reader doesn't know; Raw keeps it
	}
	for _, part := range m.Parts {
		m.Model = FirstNonEmpty(m.Model, part.Options.Cursor.Model)
	}
	if m.Role != "user" {
		return m, true
	}
	var prompts []string
	for _, part := range m.Parts {
		if strings.HasPrefix(strings.TrimSpace(part.Text), grokSummaryPrefix) {
			m.Summary = true
			return m, true
		}
		if prompt, ok := grokUserQuery(part.Text); ok {
			prompts = append(prompts, prompt)
		}
	}
	m.Prompt = strings.Join(prompts, "\n")
	return m, true
}

// grokUserQuery returns the prompt in a text part. Grok Build wraps it in
// tags, after an optional timestamp, and adds its own context as other parts.
func grokUserQuery(text string) (string, bool) {
	const open, closing = "<user_query>", "</user_query>"
	before, rest, ok := strings.Cut(text, open)
	end := strings.LastIndex(rest, closing)
	if !ok || end < 0 || strings.TrimSpace(rest[end+len(closing):]) != "" {
		return "", false
	}
	before = strings.TrimSpace(before)
	if before != "" && !(strings.HasPrefix(before, "<timestamp>") && strings.HasSuffix(before, "</timestamp>")) {
		return "", false
	}
	prompt := strings.TrimSpace(rest[:end])
	return prompt, prompt != ""
}

// grokReply identifies a reply's step. Two equal replies to one prompt are
// told apart by their order.
type grokReply struct{ requestID, text string }

type grokStoreTimes struct {
	prompts map[string]time.Time
	replies map[grokReply][]time.Time
	started map[string]time.Time
	done    map[string]time.Time
}

func (d *discoverer) grokStoreTimes(path string, turnIDs []string) (grokStoreTimes, error) {
	times := grokStoreTimes{map[string]time.Time{}, map[grokReply][]time.Time{}, map[string]time.Time{}, map[string]time.Time{}}
	blobs, err := d.grokBlobs(path, turnIDs)
	if err != nil {
		return times, err
	}
	var turns [][]protoField
	var ids []string
	for _, id := range turnIDs {
		wrapper, _ := parseProto(blobs[id])
		for _, field := range wrapper {
			if field.number != grokTurnAgent {
				continue
			}
			if turn, ok := parseProto(field.bytes); ok {
				turns = append(turns, turn)
				ids = append(ids, protoIDs(turn, grokTurnPrompt)...)
				ids = append(ids, protoIDs(turn, grokTurnSteps)...)
			}
		}
	}
	if blobs, err = d.grokBlobs(path, ids); err != nil {
		return times, err
	}
	for _, turn := range turns {
		requestID := protoText(turn, grokTurnRequestID)
		for _, id := range protoIDs(turn, grokTurnPrompt) {
			prompt, _ := parseProto(blobs[id])
			at := protoTime(prompt, grokPromptStarted)
			if at.IsZero() {
				at = protoTime(prompt, grokPromptCompleted)
			}
			times.prompts[requestID] = at
		}
		for _, id := range protoIDs(turn, grokTurnSteps) {
			step, _ := parseProto(blobs[id])
			for _, field := range step {
				inner, ok := parseProto(field.bytes)
				if !ok {
					continue
				}
				switch field.number {
				case grokStepReply:
					key := grokReply{requestID, protoText(inner, grokReplyText)}
					times.replies[key] = append(times.replies[key], protoTime(inner, grokReplyStarted))
				case grokStepTool:
					call := protoText(inner, grokToolCallID)
					times.started[call] = protoTime(inner, grokToolStarted)
					times.done[call] = protoTime(inner, grokToolDone)
				}
			}
		}
	}
	return times, nil
}

// apply sets the time of each message the turns name. The rest take the time
// of the message before them, so times never go missing mid-session.
func (t grokStoreTimes) apply(messages []GrokStoreMessage) {
	requestID := ""
	var last time.Time
	for i := range messages {
		m := &messages[i]
		switch m.Role {
		case "user":
			if m.Prompt != "" {
				requestID = m.requestID
				m.At = t.prompts[requestID]
			}
		case "assistant":
			for _, part := range m.Parts {
				at := t.started[part.ToolCallID]
				if part.Type == "text" {
					key := grokReply{requestID, part.Text}
					if queue := t.replies[key]; len(queue) > 0 {
						at, t.replies[key] = queue[0], queue[1:]
					}
				}
				if m.At.IsZero() || !at.IsZero() && at.Before(m.At) {
					m.At = at
				}
			}
		case "tool":
			for _, part := range m.Parts {
				if done := t.done[part.ToolCallID]; done.After(m.At) {
					m.At = done
				}
			}
		}
		if m.At.IsZero() {
			m.At = last
		} else {
			last = m.At
		}
	}
}

// protoField is one field of a protobuf record: a number for a varint, bytes
// for a length-delimited field.
type protoField struct {
	number protowire.Number
	varint uint64
	bytes  []byte
}

// parseProto splits a protobuf record into its fields, leaving out the kinds
// no field read here has. It reports false for a malformed record.
func parseProto(data []byte) ([]protoField, bool) {
	var fields []protoField
	for len(data) > 0 {
		number, kind, n := protowire.ConsumeTag(data)
		if n < 0 {
			return nil, false
		}
		data = data[n:]
		size := protowire.ConsumeFieldValue(number, kind, data)
		if size < 0 {
			return nil, false
		}
		// ConsumeFieldValue checked the value, so neither of these fails.
		switch kind {
		case protowire.VarintType:
			value, _ := protowire.ConsumeVarint(data)
			fields = append(fields, protoField{number: number, varint: value})
		case protowire.BytesType:
			value, _ := protowire.ConsumeBytes(data)
			fields = append(fields, protoField{number: number, bytes: value})
		}
		data = data[size:]
	}
	return fields, true
}

// protoIDs returns the blob ids in the repeated field number.
func protoIDs(fields []protoField, number protowire.Number) []string {
	var ids []string
	for _, field := range fields {
		if field.number == number && len(field.bytes) == 32 {
			ids = append(ids, hex.EncodeToString(field.bytes))
		}
	}
	return ids
}

func protoText(fields []protoField, number protowire.Number) string {
	for _, field := range fields {
		if field.number == number {
			return string(field.bytes)
		}
	}
	return ""
}

func protoTime(fields []protoField, number protowire.Number) time.Time {
	for _, field := range fields {
		if field.number == number && field.varint <= maxUnixMillis {
			return grokMillis(int64(field.varint))
		}
	}
	return time.Time{}
}

// IsGrokStore reports whether path is a 2.x session database.
func IsGrokStore(path string) bool { return filepath.Base(path) == grokStoreFile }
