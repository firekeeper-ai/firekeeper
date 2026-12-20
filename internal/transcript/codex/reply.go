package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/fsutil"
	"github.com/firekeeper-ai/firekeeper/internal/session"
)

// LatestFinalReply returns the newest complete final answer recorded near the
// end of an enumerated rollout. An active turn may have no final answer yet.
func LatestFinalReply(meta session.Meta) (string, error) {
	f, err := fsutil.Open(meta.RolloutPath)
	if err != nil {
		return "", cause(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", cause(err)
	}
	const tailBytes = 256 << 10
	start := max(0, info.Size()-tailBytes)
	data := make([]byte, info.Size()-start)
	n, err := f.ReadAt(data, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", cause(err)
	}
	data = data[:n]
	if start > 0 {
		// The first line may start outside the window.
		_, data, _ = bytes.Cut(data, []byte{'\n'})
	}
	// Forked context can contain final answers copied from another thread.
	var after *time.Time
	if meta.ForkedFromID != "" || meta.ParentID != "" {
		if meta.StartedAt == nil {
			return "", nil
		}
		after = meta.StartedAt
	}
	return finalReplyFromTail(data, after), nil
}

func finalReplyFromTail(data []byte, after *time.Time) string {
	// Ignore a trailing record until the writer completes the line.
	end := bytes.LastIndexByte(data, '\n')
	for end > 0 {
		start := bytes.LastIndexByte(data[:end], '\n') + 1
		line := data[start:end]
		end = start - 1
		if !bytes.Contains(line, []byte(`"task_complete"`)) && !bytes.Contains(line, []byte(`"final_answer"`)) {
			continue
		}
		var rec struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type             string          `json:"type"`
				Role             string          `json:"role"`
				Phase            string          `json:"phase"`
				Content          json.RawMessage `json:"content"`
				LastAgentMessage string          `json:"last_agent_message"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &rec) != nil || after != nil && !parseTime(rec.Timestamp).After(*after) {
			continue
		}
		p := rec.Payload
		switch {
		case rec.Type == "event_msg" && p.Type == "task_complete" && p.LastAgentMessage != "":
			return p.LastAgentMessage
		case rec.Type == "response_item" && p.Type == "message" && p.Role == "assistant" && p.Phase == "final_answer":
			if text := joinText(p.Content); text != "" {
				return text
			}
		}
	}
	return ""
}
