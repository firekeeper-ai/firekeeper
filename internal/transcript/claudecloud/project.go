package claudecloud

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// Claude projects run a coordinator session (the project chat) and one cloud
// session per thread. The session list leaves all of them out, so they are
// found by id: one the user names, then the threads its transcript started.
// See "Claude projects" in NOTES.md.
const (
	// toolStartThread is the coordinator's call that creates a thread. Its
	// result names the thread's session.
	toolStartThread = "mcp__hearthbot__start_thread"
	// toolPostMessage is how a project session speaks to the user. Plain
	// assistant text in these sessions is never shown to them.
	toolPostMessage = "mcp__hearthbot__post_message"

	sessionPrefix = "session_"
	// altPrefix is the prefix some replies use for the same session id.
	altPrefix = "cse_"
)

// ErrInvalidSessionID means a value is not a cloud session id.
var ErrInvalidSessionID = errors.New("not a Claude cloud session id (session_...)")

// ParseSessionID checks a cloud session id and returns its session_ form.
// The API names one session both session_X and cse_X.
func ParseSessionID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if rest, ok := strings.CutPrefix(id, altPrefix); ok {
		id = sessionPrefix + rest
	}
	if !strings.HasPrefix(id, sessionPrefix) || id == sessionPrefix || !safeID(id) {
		return "", ErrInvalidSessionID
	}
	return id, nil
}

// cachedUnlisted returns the ids of cached sessions the list leaves out, in
// name order, so a rerun refreshes them without being told their ids again.
func cachedUnlisted(dir string) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, sessionPrefix+"*.json"))
	if err != nil {
		return nil, errors.New("claudecloud: search cache")
	}
	var ids []string
	for _, path := range paths {
		id := strings.TrimSuffix(filepath.Base(path), ".json")
		if info, ok := readCached(dir, id); ok && info.Unlisted {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// startedThreads returns the sessions a cached transcript started as project
// threads, in order. Only the result of the start call itself counts, so an
// id quoted elsewhere in the conversation is never followed.
func startedThreads(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("claudecloud: read cached transcript")
	}
	defer file.Close()
	calls := map[string]bool{}
	var ids []string
	r := bufio.NewReader(file)
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"tool_`)) {
			for _, b := range contentBlocks(line) {
				switch {
				case b.Type == "tool_use" && b.Name == toolStartThread:
					calls[b.ID] = true
				case b.Type == "tool_result" && calls[b.ToolUseID]:
					if id, ok := threadSession(b.Content); ok && !slices.Contains(ids, id) {
						ids = append(ids, id)
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return ids, nil
		}
		if err != nil {
			return nil, errors.New("claudecloud: read cached transcript")
		}
	}
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

func contentBlocks(line []byte) []contentBlock {
	var rec struct {
		Message struct {
			Content []contentBlock `json:"content"`
		} `json:"message"`
	}
	// String content does not decode into blocks; it holds no tool calls.
	if json.Unmarshal(line, &rec) != nil {
		return nil
	}
	return rec.Message.Content
}

// threadSession reads the session id from a start call's result, which is
// JSON in a string or in text blocks.
func threadSession(content json.RawMessage) (string, bool) {
	var texts []string
	var text string
	var parts []contentBlock
	if json.Unmarshal(content, &text) == nil {
		texts = append(texts, text)
	} else if json.Unmarshal(content, &parts) == nil {
		for _, p := range parts {
			texts = append(texts, p.Text)
		}
	}
	for _, t := range texts {
		var result struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal([]byte(t), &result) != nil {
			continue
		}
		if id, err := ParseSessionID(result.SessionID); err == nil {
			return id, true
		}
	}
	return "", false
}

// readable rewrites the role and text of project events to what the person
// saw. Raw, tokens, and seq stay as parsed. An event of any other shape is
// left alone, so ordinary cloud sessions read as before.
func readable(events []transcript.Event) {
	for i := range events {
		switch events[i].Role {
		case transcript.RoleUser:
			readableUser(&events[i])
		case transcript.RoleToolCall:
			readablePost(&events[i])
		}
	}
}

// readableUser replaces a wake envelope's markup with the messages the person
// typed. A wake with none, and other text the harness wrote, is context and
// not a prompt.
func readableUser(event *transcript.Event) {
	var rec struct {
		Synthetic bool `json:"isSynthetic"`
		Wake      *struct {
			Messages []struct {
				Body    string `json:"body"`
				From    string `json:"from"`
				Trigger bool   `json:"trigger"`
			} `json:"messages"`
		} `json:"wake_envelope"`
	}
	if json.Unmarshal(event.Raw, &rec) != nil {
		return
	}
	if rec.Wake == nil {
		if rec.Synthetic {
			event.Role = transcript.RoleSystem
		}
		return
	}
	var bodies []string
	for _, m := range rec.Wake.Messages {
		if m.From == "human" && m.Trigger && m.Body != "" {
			bodies = append(bodies, m.Body)
		}
	}
	if len(bodies) == 0 {
		event.Role = transcript.RoleSystem
		return
	}
	event.Text = strings.Join(bodies, "\n\n")
}

// readablePost shows a posted message as the assistant's reply.
func readablePost(event *transcript.Event) {
	if event.ToolName == nil || *event.ToolName != toolPostMessage {
		return
	}
	var post *contentBlock
	for _, b := range contentBlocks(event.Raw) {
		if b.Type != "tool_use" {
			continue
		}
		if post != nil {
			return // several calls in one event: keep them all visible
		}
		post = &b
	}
	if post == nil {
		return
	}
	var input struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(post.Input, &input) != nil || input.Text == "" {
		return
	}
	event.Role = transcript.RoleAssistant
	event.Text = input.Text
	event.ToolName = nil
}
