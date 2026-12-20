package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
)

func TestFinalReplyFromTail(t *testing.T) {
	after := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	final := `{"timestamp":"2026-01-02T00:00:00Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"text":"final"}]}}`
	completed := `{"timestamp":"2026-01-03T00:00:00Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":"completed"}}`
	for _, tc := range []struct{ input, want string }{
		{final + "\n" + completed + "\n", "completed"},
		{final + "\n" + completed, "final"},
		{strings.Replace(final, "2026-01-02", "2025-12-31", 1) + "\n", ""},
		{strings.Replace(final, "assistant", "user", 1) + "\n", ""},
		{strings.Replace(completed, "event_msg", "response_item", 1) + "\n", ""},
		{"garbled\n" + final + "\n{}\n\n", "final"},
	} {
		if got := finalReplyFromTail([]byte(tc.input), &after); got != tc.want {
			t.Error("unexpected final reply selection")
		}
	}
	meta := session.Meta{RolloutPath: filepath.Join(t.TempDir(), "rollout")}
	if _, err := LatestFinalReply(meta); err == nil || strings.Contains(err.Error(), meta.RolloutPath) {
		t.Fatal("expected sanitized read error")
	}
	writeFile(t, meta.RolloutPath, final+"\n"+strings.Repeat("x", 256<<10)+"\n", after)
	if got, err := LatestFinalReply(meta); err != nil || got != "" {
		t.Fatal("read outside tail")
	}
}

func FuzzFinalReplyFromTail(f *testing.F) {
	f.Add("some text\n")
	f.Fuzz(func(t *testing.T, s string) {
		// Arbitrary transcript text in a user message must never become a reply.
		payload, err := json.Marshal(map[string]string{"type": "message", "role": "user", "phase": "final_answer", "last_agent_message": s})
		if err != nil {
			t.Fatal(err)
		}
		line := append([]byte(`{"type":"response_item","payload":`), payload...)
		if got := finalReplyFromTail(append(line, '}', '\n'), nil); got != "" {
			t.Fatal("accepted text from the wrong role")
		}
		_ = finalReplyFromTail([]byte(s), nil)
	})
}
