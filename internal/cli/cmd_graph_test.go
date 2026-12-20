package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/firekeeper-ai/firekeeper/internal/session"
)

func TestGraphLocalHistory(t *testing.T) {
	const (
		root       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		child      = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		sibling    = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		grandchild = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
		ignored    = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
		fork       = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	)
	home, project, private := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("CODEX_THREAD_ID", strings.ToUpper(grandchild))
	if err := os.WriteFile(filepath.Join(private, ".firekeeper-ignore"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "archived_sessions")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct{ id, parent, cwd string }{
		{root, "", project}, {child, root, project}, {sibling, root, project},
		{grandchild, child, project}, {ignored, root, private}, {fork, "", project},
	} {
		payload := map[string]any{"id": m.id, "cwd": m.cwd, "timestamp": "2026-01-02T15:00:00Z"}
		if m.parent != "" {
			payload["source"] = map[string]any{"subagent": map[string]any{"thread_spawn": map[string]any{
				"parent_thread_id": m.parent, "agent_nickname": "Reviewer", "agent_role": "explorer",
			}}}
		}
		if m.id == fork {
			payload["forked_from_id"] = root
		}
		if m.id == grandchild {
			payload["base_instructions"] = strings.Repeat("x", 70000)
		}
		head, err := json.Marshal(map[string]any{"type": "session_meta", "payload": payload})
		if err != nil {
			t.Fatal(err)
		}
		records := string(head) + "\n" + `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"text":"unprinted prompt"}]}}` + "\n"
		if m.id == child {
			records += `{"timestamp":"2026-01-02T15:12:00Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":"Reviewed parser tests."}}` + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "rollout-"+m.id+".jsonl"), []byte(records), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"graph"}, {"graph", root}, {"graph", child, "--no-text"}} {
		var out, diag bytes.Buffer
		code, handled := RunSubcommand(args, &out, &diag)
		if !handled || code != 0 || diag.Len() != 0 {
			t.Fatalf("dispatch = %v, %d, %s", handled, code, &diag)
		}
		s := out.String()
		for _, want := range []string{"flowchart TD\n", "Root agent", "Reviewer (explorer)", root, child, grandchild, sibling, "a0 --> a1", "a0 --> a2", "a1 --> a3"} {
			if !strings.Contains(s, want) {
				t.Errorf("missing %s", want)
			}
		}
		if strings.Count(s, " --> ") != 3 || strings.Contains(s, ignored) || strings.Contains(s, fork) || strings.Contains(s, "unprinted prompt") {
			t.Fatal("unexpected edge, session or prompt")
		}
		if strings.Contains(s, "Reviewed parser tests.") != (args[len(args)-1] != "--no-text") {
			t.Fatal("unexpected reply visibility")
		}
	}
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"graph", "bad-id"}, 2}, {[]string{"graph", child, root}, 2}, {[]string{"graph", ignored}, 1},
	} {
		var out, diag bytes.Buffer
		code, _ := RunSubcommand(tc.args, &out, &diag)
		if code != tc.code || out.Len() != 0 || diag.Len() == 0 {
			t.Errorf("bad arguments or unavailable session returned %d", code)
		}
	}
}

func TestAgentTreePartialHistory(t *testing.T) {
	orphan := session.Meta{ID: "a", ParentID: "missing"}
	tree, err := agentTree([]session.Meta{orphan}, "a")
	if err != nil || len(tree) != 1 || tree[0].meta.ParentID == "" {
		t.Fatal("missing parent should leave a visible subtree")
	}
	_, err = agentTree([]session.Meta{{ID: "a", ParentID: "b"}, {ID: "b", ParentID: "a"}}, "a")
	if err == nil {
		t.Fatal("accepted a cycle")
	}
}

func TestGraphLabelWork(t *testing.T) {
	node := graphNode{
		meta:  session.Meta{ID: "a", Title: "Review the parser"},
		reply: "Handled quoted input",
	}
	withText, withoutText := node.label(false), node.label(true)
	for _, text := range []string{node.meta.Title, node.reply} {
		if !strings.Contains(withText, text) || strings.Contains(withoutText, text) {
			t.Fatal("title or reply visibility did not respect --no-text")
		}
	}
}

func FuzzGraphText(f *testing.F) {
	f.Add("Review\x1b[31m\n\"] --> x\n%%{init}%% <tag> #quot; &quot;")
	f.Fuzz(func(t *testing.T, s string) {
		got := graphText(s, 40)
		if strings.ContainsAny(got, "\x1b\r\n\"<>&#%`\\") || !utf8.ValidString(got) || utf8.RuneCountInString(got) > 40 {
			t.Fatal("unsafe or oversized graph label")
		}
	})
}
