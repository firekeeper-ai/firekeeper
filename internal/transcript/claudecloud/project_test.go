package claudecloud

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

const (
	chatID   = "session_chat"
	threadID = "session_thread"
)

func toolCall(uuid, callID, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "assistant", "uuid": uuid, "created_at": "2026-12-01T10:00:00Z",
		"message": map[string]any{"id": "msg_" + uuid, "role": "assistant", "model": "claude-sonnet-5-5",
			"usage":   map[string]any{"input_tokens": 7, "output_tokens": 3},
			"content": []map[string]any{{"type": "tool_use", "id": callID, "name": name, "input": input}}}}
}

func toolResult(uuid, callID, text string) map[string]any {
	return map[string]any{"type": "user", "uuid": uuid, "created_at": "2026-12-01T10:00:01Z",
		"message": map[string]any{"role": "user", "content": []map[string]any{
			{"type": "tool_result", "tool_use_id": callID, "content": []map[string]any{{"type": "text", "text": text}}}}}}
}

func wake(uuid string, messages ...map[string]any) map[string]any {
	return map[string]any{"type": "user", "uuid": uuid, "created_at": "2026-12-01T09:59:00Z",
		"message":       map[string]any{"role": "user", "content": "<wake><message>markup</message></wake>"},
		"wake_envelope": map[string]any{"messages": messages}}
}

// projectCloud serves one project: a chat that started one thread, neither
// of them in the session list.
func projectCloud(t *testing.T) (*fakeCloud, *Client) {
	t.Helper()
	f, c := newFakeCloud(t)
	chat, thread := cloudSession(chatID, "2026-12-01T11:00:00Z"), cloudSession(threadID, "2026-12-01T12:00:00Z")
	thread["parent_session_id"] = "cse_chat"
	f.unlisted = map[string]map[string]any{chatID: chat, threadID: thread}
	f.events[chatID] = []map[string]any{
		wake("c1", map[string]any{"from": "human", "trigger": true, "body": "please fix it"}),
		toolCall("c2", "t1", toolStartThread, map[string]any{"title": "Fix"}),
		toolResult("c3", "t1", `{"created":true,"session_id":"cse_thread"}`),
		// The same shape from another tool must not be followed.
		toolCall("c4", "t2", "Bash", map[string]any{"command": "cat x"}),
		toolResult("c5", "t2", `{"session_id":"cse_stranger"}`),
	}
	f.events[threadID] = []map[string]any{
		wake("t1", map[string]any{"from": "human", "trigger": false, "body": "older"}, map[string]any{"from": "human", "trigger": true, "body": "please fix it"}),
		{"type": "user", "uuid": "t2", "created_at": "2026-12-01T10:00:00Z", "isSynthetic": true,
			"message": map[string]any{"role": "user", "content": "<system-note>state</system-note>"}},
		wake("t3", map[string]any{"from": "system", "trigger": true, "body": "check in"}),
		toolCall("t4", "p1", toolPostMessage, map[string]any{"text": "Fixed.", "update_type": "result"}),
		toolResult("t5", "p1", `{"message_id":"m"}`),
	}
	return f, c
}

func syncProject(t *testing.T, c *Client, dir string, ids ...string) SyncResult {
	t.Helper()
	res, err := Sync(context.Background(), c, SyncOptions{Dir: dir, Projects: true, SessionIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestSyncFollowsProjectThreads(t *testing.T) {
	f, c := projectCloud(t)
	dir := t.TempDir()
	res := syncProject(t, c, dir, chatID)
	if res.Listed != 0 || res.Projects != 2 || res.Fetched != 2 || len(res.Failed) != 0 {
		t.Fatalf("first sync = %+v", res)
	}
	metas, err := (&Source{Dir: dir}).Enumerate(context.Background(), reader.EnumerateOptions{})
	if err != nil || len(metas) != 2 {
		t.Fatalf("enumerate = %+v, %v", metas, err)
	}
	byID := map[string]session.Meta{}
	for _, m := range metas {
		byID[m.ID] = m
	}
	if byID[threadID].ParentID != chatID || byID[chatID].ParentID != "" {
		t.Fatalf("parents = %q, %q", byID[threadID].ParentID, byID[chatID].ParentID)
	}

	// Without the id again, a rerun refreshes both and finds a new thread.
	f.unlisted["session_two"] = cloudSession("session_two", "2026-12-02T12:00:00Z")
	f.events["session_two"] = conversation("session_two")
	f.unlisted[chatID]["updated_at"] = "2026-12-02T11:00:00Z"
	f.events[chatID] = append(f.events[chatID], toolCall("c6", "t3", toolStartThread, nil), toolResult("c7", "t3", `{"session_id":"cse_two"}`))
	if res := syncProject(t, c, dir); res.Projects != 3 || res.Fetched != 2 || res.Current != 1 || len(res.Failed) != 0 {
		t.Fatalf("second sync = %+v", res)
	}
}

func TestSyncWithoutProjectsLooksNothingUp(t *testing.T) {
	f, c := projectCloud(t)
	dir := t.TempDir()
	syncProject(t, c, dir, chatID)
	calls := f.totalEventCalls()
	res := syncOnce(t, c, dir, time.Time{})
	if res.Projects != 0 || res.Fetched != 0 || f.totalEventCalls() != calls {
		t.Fatalf("plain sync = %+v", res)
	}
}

func TestSyncProjectLookupFailures(t *testing.T) {
	f, c := projectCloud(t)
	if res := syncProject(t, c, t.TempDir(), "session_gone", chatID); len(res.Failed) != 1 || res.Projects != 2 {
		t.Fatalf("a missing session must not stop the rest: %+v", res)
	}
	f.failSession = map[string]int{chatID: http.StatusTooManyRequests}
	_, err := Sync(context.Background(), c, SyncOptions{Dir: t.TempDir(), Projects: true, SessionIDs: []string{chatID}})
	if !AccountWide(err) {
		t.Fatalf("err = %v, want an account-wide stop", err)
	}
	f.failSession = nil
	f.unlisted[chatID] = map[string]any{"session": map[string]any{"id": chatID}}
	if res := syncProject(t, c, t.TempDir(), chatID); len(res.Failed) != 1 || res.Projects != 0 {
		t.Fatalf("a changed reply shape must fail: %+v", res)
	}
}

func TestProjectTranscriptReadsAsTheConversation(t *testing.T) {
	_, c := projectCloud(t)
	dir := t.TempDir()
	syncProject(t, c, dir, chatID)
	events, _, err := (&Source{Dir: dir}).Read(transcriptPath(dir, threadID), 0)
	if err != nil || len(events) != 5 {
		t.Fatalf("read %d events, %v", len(events), err)
	}
	want := []struct {
		role transcript.Role
		text string
	}{
		{transcript.RoleUser, "please fix it"},
		{transcript.RoleSystem, "<system-note>state</system-note>"},
		{transcript.RoleSystem, "<wake><message>markup</message></wake>"},
		{transcript.RoleAssistant, "Fixed."},
		{transcript.RoleToolResult, `{"message_id":"m"}`},
	}
	for i, w := range want {
		if events[i].Role != w.role || events[i].Text != w.text || events[i].Seq != int64(i) {
			t.Errorf("event %d = %s %q, want %s %q", i, events[i].Role, events[i].Text, w.role, w.text)
		}
	}
	if events[3].ToolName != nil || events[3].Tokens.Input != 7 || events[3].Tokens.Output != 3 {
		t.Errorf("reply = %+v; it must keep its tokens and drop the tool name", events[3])
	}
}

func TestParseSessionID(t *testing.T) {
	for raw, want := range map[string]string{"session_a1": "session_a1", " cse_a1 ": "session_a1"} {
		if got, err := ParseSessionID(raw); err != nil || got != want {
			t.Errorf("ParseSessionID(%q) = %q, %v", raw, got, err)
		}
	}
	bad := []string{"", "session_", "cse_", "a1", "session_../x", "session_a/b", "chan_a1"}
	if i := slices.IndexFunc(bad, func(s string) bool { _, err := ParseSessionID(s); return !errors.Is(err, ErrInvalidSessionID) }); i >= 0 {
		t.Errorf("ParseSessionID(%q) was accepted", bad[i])
	}
}
