package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/transcripttest"
)

const (
	agentA = "a0123456789abcdef"
	agentB = "abbbbbbbbbbbbbbbb"
)

// reply is one line of an API response with one content block.
func reply(cwd, messageID, block string, output int) string {
	return fmt.Sprintf(`{"type":"assistant","isSidechain":true,"sessionId":%q,"cwd":%q,"gitBranch":"main","timestamp":"2026-01-01T00:00:01Z","message":{"id":%q,"role":"assistant","model":"claude-test","content":[%s],"usage":{"input_tokens":3,"output_tokens":%d,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}}`+"\n",
		fixtureID, cwd, messageID, block, output)
}

func agentBody(cwd string) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":true,"sessionId":%q,"cwd":%q,"gitBranch":"main","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"Find it."}}`+"\n", fixtureID, cwd) +
		reply(cwd, "msg_s1", `{"type":"text","text":"Looking."}`, 2) +
		reply(cwd, "msg_s1", `{"type":"tool_use","id":"t1","name":"Grep","input":{}}`, 2) +
		reply(cwd, "msg_s1", `{"type":"tool_use","id":"t2","name":"Read","input":{}}`, 90) +
		reply(cwd, "msg_s2", `{"type":"text","text":"Found."}`, 7)
}

// writeSubagent writes a subagent's transcript below dir, and its meta file
// unless meta is empty.
func writeSubagent(t *testing.T, dir, agentID, body, meta string, mtime time.Time) string {
	t.Helper()
	path := writeHistorical(t, dir, "agent-"+agentID, body, mtime)
	if meta != "" {
		if err := os.WriteFile(strings.TrimSuffix(path, ".jsonl")+".meta.json", []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestEnumerateSubagents(t *testing.T) {
	config, repo := t.TempDir(), t.TempDir()
	project := filepath.Join(config, "projects", "-encoded")
	subagents := filepath.Join(project, fixtureID, "subagents")
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	writeHistorical(t, project, fixtureID, fmt.Sprintf(`{"cwd":%q}`+"\n", repo), now)
	first := writeSubagent(t, subagents, agentA, agentBody(repo), `{"agentType":"Explore","description":"Find the\nbug","toolUseId":"toolu_1","spawnDepth":1}`, now)
	writeSubagent(t, subagents, agentB, agentBody(repo), `{"agentType":"general-purpose","spawnDepth":2,"parentAgentId":"`+agentA+`"}`, now)
	writeSubagent(t, subagents, "a11111111", agentBody(repo), "", now)
	writeSubagent(t, subagents, "a22222222", agentBody(repo), "not json", now)
	writeSubagent(t, subagents, "a33333333", agentBody(repo), `{"parentAgentId":"../gone"}`, now)
	writeSubagent(t, filepath.Join(subagents, "workflows", "run-1"), "a44444444", agentBody(repo), `{"parentAgentId":"`+agentA+`"}`, now)
	// Neither a workflow's journal nor an odd name is a session.
	writeHistorical(t, filepath.Join(subagents, "workflows", "run-1"), "journal", agentBody(repo), now)
	writeSubagent(t, subagents, "a b", agentBody(repo), "", now)
	writeSubagent(t, filepath.Join(project, "not-a-session", "subagents"), agentA, agentBody(repo), "", now)

	source := &Source{ConfigDir: config}
	metas, err := source.Enumerate(context.Background(), reader.EnumerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	type link struct{ parent, role, title string }
	want := map[string]link{
		fixtureID:                      {},
		fixtureID + ".agent-" + agentA: {fixtureID, "Explore", "Find the bug"},
		fixtureID + ".agent-" + agentB: {fixtureID + ".agent-" + agentA, "general-purpose", ""},
		fixtureID + ".agent-a11111111": {parent: fixtureID},
		fixtureID + ".agent-a22222222": {parent: fixtureID},
		fixtureID + ".agent-a33333333": {parent: fixtureID},
		fixtureID + ".agent-a44444444": {parent: fixtureID + ".agent-" + agentA},
	}
	if len(metas) != len(want) {
		t.Errorf("got %d sessions, want %d", len(metas), len(want))
	}
	for _, m := range metas {
		w, ok := want[m.ID]
		if got := (link{m.ParentID, m.AgentRole, m.Title}); !ok || got != w || m.Subagent != (w.parent != "") || m.CWD != repo {
			t.Errorf("%s: got %+v subagent %v, want %+v", m.ID, got, m.Subagent, w)
		}
		paths, err := source.Locate(session.Meta{ID: strings.ToUpper(m.ID[:36]) + m.ID[36:]})
		if err != nil || len(paths) != 1 || paths[0] != m.RolloutPath {
			t.Errorf("%s: located %d files, error %v", m.ID, len(paths), err)
		}
		if m.RolloutPath == first && (m.Model != "claude-test" || m.Branch != "main" || m.StartedAt == nil) {
			t.Errorf("subagent metadata = %+v", m)
		}
	}
	for _, id := range []string{fixtureID + ".agent-", fixtureID + ".agent-*", fixtureID + ".agent-../x", "x.agent-" + agentA} {
		if paths, err := source.Locate(session.Meta{ID: id}); err != nil || len(paths) != 0 {
			t.Errorf("Locate(%q) = %v, %v", id, paths, err)
		}
	}
}

// What keeps a session from being read keeps its subagents from being read,
// wherever they ran.
func TestExcludedSessionExcludesSubagentWorktree(t *testing.T) {
	config, repo, worktree := t.TempDir(), t.TempDir(), t.TempDir()
	project := filepath.Join(config, "projects", "-encoded")
	now := time.Now()
	writeHistorical(t, project, fixtureID, fmt.Sprintf(`{"cwd":%q}`+"\n", repo), now.Add(-time.Hour))
	writeSubagent(t, filepath.Join(project, fixtureID, "subagents"), agentA, agentBody(worktree), "", now)
	for excluded, want := range map[string]int{repo: 0, worktree: 0, "elsewhere": 1} {
		metas, err := (&Source{ConfigDir: config}).Enumerate(context.Background(), reader.EnumerateOptions{
			ModifiedAfter: now.Add(-time.Minute),
			Skip: func(m session.Meta) bool {
				if m.ID != fixtureID+".agent-"+agentA {
					t.Errorf("asked about %s", m.ID)
				}
				return m.CWD == excluded
			},
		})
		if err != nil || len(metas) != want {
			t.Errorf("got %d sessions, error %v, want %d", len(metas), err, want)
		}
	}
}

func TestReadSubagent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), fixtureID, "subagents")
	path := writeSubagent(t, dir, agentA, agentBody("/work/demo"), "", time.Now())
	events, _, err := (&Source{}).Read(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	const model = "claude-test"
	checkEvents(t, events, []want{
		{role: transcript.RoleUser, text: "Find it."},
		// The output counts up to its final value, and the rest repeats.
		{role: transcript.RoleAssistant, text: "Looking.", model: model, tokens: transcript.Tokens{Input: 3, Output: 2, Cache: 120, CacheRead: 100, CacheWrite: 20}},
		{role: transcript.RoleToolCall, text: "{}", tool: "Grep", model: model},
		{role: transcript.RoleToolCall, text: "{}", tool: "Read", model: model, tokens: transcript.Tokens{Output: 88}},
		{role: transcript.RoleAssistant, text: "Found.", model: model, tokens: transcript.Tokens{Input: 3, Output: 7, Cache: 120, CacheRead: 100, CacheWrite: 20}},
	}, fixtureID+".agent-"+agentA)

	// Every split of a growing response counts the same.
	data, _ := os.ReadFile(path)
	offset := 0
	for split := 1; split < len(events); split++ {
		offset += strings.IndexByte(string(data[offset:]), '\n') + 1
		tail, _, err := (&Source{}).Read(path, int64(offset))
		if err != nil {
			t.Fatal(err)
		}
		for i, e := range tail {
			if e.Tokens != events[split+i].Tokens || e.Role != events[split+i].Role {
				t.Errorf("split %d: seq %d differs", split, e.Seq)
			}
		}
	}
	plain := writeHistorical(t, t.TempDir(), fixtureID, agentBody("/work/demo"), time.Now())
	transcripttest.RunSeqStability(t, &Source{}, []transcripttest.SeqCase{{Name: "growing usage", Path: plain}})
}

// A fork starts with a copy of its parent's conversation, whose usage its
// parent already counts.
func TestReadForkedSubagentCountsOnlyItsOwnUsage(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, fixtureID, "subagents")
	now := time.Now()
	text := `{"type":"text","text":"x"}`
	main, nested, own := reply("/w", "msg_main", text, 50), reply("/w", "msg_nested", text, 60), reply("/w", "msg_own", text, 7)
	writeHistorical(t, project, fixtureID, main, now)
	writeSubagent(t, dir, agentA, nested, "", now)
	paths := []string{
		writeSubagent(t, dir, agentB, main+nested+own, `{"agentType":"fork","parentAgentId":"`+agentA+`"}`, now),
		writeSubagent(t, dir, "acompact-12345678", main+own, "", now),
	}
	for _, path := range paths {
		events, _, err := (&Source{}).Read(path, 0)
		if err != nil {
			t.Fatal(err)
		}
		var output int64
		for _, e := range events {
			output += e.Tokens.Output
		}
		if output != 7 {
			t.Errorf("%s: output = %d, want 7", filepath.Base(path), output)
		}
	}
}
