package claudecloud

import (
	"context"
	"net/http"
	"testing"
	"time"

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

func list(items ...map[string]any) map[string]any { return map[string]any{"data": items} }

func threadRow(sessions ...string) map[string]any {
	var bound []map[string]any
	for _, id := range sessions {
		bound = append(bound, map[string]any{"id": id})
	}
	return map[string]any{"id": "cmsg_x", "bound_sessions": bound}
}

const (
	projectsPath = "/v1/code/channels"
	timelinePath = "/v1/code/channels/chan_a/timeline"
)

// projectCloud serves one ordinary session and one project: a chat and one
// thread, neither of them in the session list.
func projectCloud(t *testing.T) (*fakeCloud, *Client) {
	t.Helper()
	f, c := newFakeCloud(t)
	f.sessions = []map[string]any{cloudSession(sid, "2026-12-01T10:00:00Z")}
	f.events[sid] = conversation(sid)
	f.unlisted = map[string]map[string]any{
		chatID:   cloudSession(chatID, "2026-12-01T11:00:00Z"),
		threadID: cloudSession(threadID, "2026-12-01T12:00:00Z"),
	}
	f.replies = map[string]any{
		projectsPath: list(map[string]any{"id": "chan_a", "channel_session_id": "cse_chat"}),
		timelinePath: list(threadRow("cse_thread"), threadRow()),
	}
	f.events[chatID] = conversation(chatID)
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

func syncProject(t *testing.T, c *Client, dir string) SyncResult {
	t.Helper()
	res, err := Sync(context.Background(), c, SyncOptions{Dir: dir, Projects: true})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestSyncFindsProjectSessions(t *testing.T) {
	f, c := projectCloud(t)
	dir := t.TempDir()
	res := syncProject(t, c, dir)
	if res.Listed != 1 || res.Projects != 2 || res.Fetched != 3 || len(res.Failed)+len(res.Warnings) != 0 {
		t.Fatalf("first sync = %+v", res)
	}
	metas, err := (&Source{Dir: dir}).Enumerate(context.Background(), reader.EnumerateOptions{})
	if err != nil || len(metas) != 3 {
		t.Fatalf("enumerate = %+v, %v", metas, err)
	}
	parents := map[string]string{}
	for _, m := range metas {
		parents[m.ID] = m.ParentID
	}
	if parents[threadID] != chatID || parents[chatID] != "" || parents[sid] != "" {
		t.Fatalf("parents = %v", parents)
	}

	// A new thread, and a listed session a project also names.
	f.unlisted["session_two"] = cloudSession("session_two", "2026-12-02T12:00:00Z")
	f.events["session_two"] = conversation("session_two")
	f.replies[timelinePath] = list(threadRow("cse_thread", sid), threadRow("cse_two"))
	if res := syncProject(t, c, dir); res.Projects != 3 || res.Fetched != 1 || res.Current != 3 {
		t.Fatalf("second sync = %+v", res)
	}
}

func TestSyncWithoutProjectsAsksForNone(t *testing.T) {
	_, c := projectCloud(t)
	if res := syncOnce(t, c, t.TempDir(), time.Time{}); res.Projects != 0 || res.Fetched != 1 {
		t.Fatalf("plain sync = %+v", res)
	}
}

func TestSyncProjectTroubleKeepsOtherSessions(t *testing.T) {
	for name, breakIt := range map[string]func(*fakeCloud){
		"no access to projects":  func(f *fakeCloud) { f.failPaths = map[string]int{projectsPath: http.StatusForbidden} },
		"no projects endpoint":   func(f *fakeCloud) { f.failPaths = map[string]int{projectsPath: http.StatusNotFound} },
		"changed projects reply": func(f *fakeCloud) { f.replies[projectsPath] = map[string]any{"channels": []any{}} },
		"unsafe project id":      func(f *fakeCloud) { f.replies[projectsPath] = list(map[string]any{"id": "chan_../x"}) },
		"project gone":           func(f *fakeCloud) { f.failPaths = map[string]int{timelinePath: http.StatusNotFound} },
		"unsafe session id":      func(f *fakeCloud) { f.replies[timelinePath] = list(threadRow("../x")) },
	} {
		t.Run(name, func(t *testing.T) {
			f, c := projectCloud(t)
			breakIt(f)
			if res := syncProject(t, c, t.TempDir()); res.Fetched != 1 || len(res.Warnings) != 1 {
				t.Fatalf("sync = %+v, want the listed session and one warning", res)
			}
		})
	}
}

func TestSyncProjectSessionFailures(t *testing.T) {
	f, c := projectCloud(t)
	delete(f.unlisted, chatID)
	if res := syncProject(t, c, t.TempDir()); len(res.Failed) != 1 || res.Projects != 1 || res.Fetched != 2 {
		t.Fatalf("a missing session must not stop the rest: %+v", res)
	}
	f.failPaths = map[string]int{projectsPath: http.StatusTooManyRequests}
	if _, err := Sync(context.Background(), c, SyncOptions{Dir: t.TempDir(), Projects: true}); !AccountWide(err) {
		t.Fatalf("err = %v, want an account-wide stop", err)
	}
}

func TestSyncWarnsAboutAFullPage(t *testing.T) {
	f, c := projectCloud(t)
	rows := make([]map[string]any, projectPageSize)
	for i := range rows {
		rows[i] = threadRow()
	}
	f.replies[timelinePath] = list(rows...)
	if res := syncProject(t, c, t.TempDir()); len(res.Warnings) != 1 {
		t.Fatalf("warnings = %q", res.Warnings)
	}
}

func TestProjectTranscriptReadsAsTheConversation(t *testing.T) {
	_, c := projectCloud(t)
	dir := t.TempDir()
	syncProject(t, c, dir)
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

func TestSessionID(t *testing.T) {
	for raw, want := range map[string]string{"session_a1": "session_a1", "cse_a1": "session_a1"} {
		if got, ok := sessionID(raw); !ok || got != want {
			t.Errorf("sessionID(%q) = %q, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"", "session_", "cse_", "a1", "session_../x", "session_a/b", "chan_a1"} {
		if _, ok := sessionID(raw); ok {
			t.Errorf("sessionID(%q) was accepted", raw)
		}
	}
}
