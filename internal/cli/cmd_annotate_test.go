package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

// annotateEnv is a linked machine whose uploaded session is s1.
func annotateEnv(t *testing.T, metas ...session.Meta) (e *linkEnv, upload func()) {
	t.Helper()
	e = newLinkEnv(t)
	if code, _, stderr := e.login(strptr("alice@example.com"), "laptop"); code != 0 {
		t.Fatalf("login: %d %s", code, stderr)
	}
	stubExport(t, transcript.ProviderCodex, metas[0], nil)
	exportEnumerate = func(p transcript.Provider) (reader.Enumerator, bool) {
		return metaList(metas), p == transcript.ProviderCodex
	}
	home, retry := configHome, annotateRetry
	configHome, annotateRetry = func() (string, error) { return e.home, nil }, 10*time.Millisecond
	t.Cleanup(func() { configHome, annotateRetry = home, retry })
	machineID, err := session.MachineID(e.home)
	if err != nil {
		t.Fatal(err)
	}
	return e, func() {
		if status, body := e.bearer("POST", "/v1/ingest", e.storedConfig().Token, strings.ReplaceAll(e2eIngest, "%s", machineID)); status != http.StatusOK {
			t.Errorf("ingest: %d %s", status, body)
		}
	}
}

type metaList []session.Meta

func (l metaList) Enumerate(_ context.Context, opts reader.EnumerateOptions) ([]session.Meta, error) {
	var out []session.Meta
	for _, m := range l {
		if opts.Skip == nil || !opts.Skip(m) {
			out = append(out, m)
		}
	}
	// Some other transcript is damaged; the rest are still usable.
	return out, &session.Warning{Message: "1 unreadable transcript"}
}

func annotated(t *testing.T, run func([]string, *bytes.Buffer, *bytes.Buffer) int, args ...string) map[string]any {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(append(args, "--json"), &stdout, &stderr); code != 0 {
		t.Fatalf("%v: %d %s", args, code, stderr.String())
	}
	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func tagCmd(args []string, o, e *bytes.Buffer) int   { return runTag(args, o, e) }
func scoreCmd(args []string, o, e *bytes.Buffer) int { return runScore(args, o, e) }

func TestTagAndScore(t *testing.T) {
	e, upload := annotateEnv(t, session.Meta{ID: "s1", Title: "Fix parser"})
	upload()

	got := annotated(t, tagCmd, "s1", "task=parser-fix", "trial=1", "--run-url", "https://wandb.ai/me/p/runs/1", "expr=a=b")
	labels := got["labels"].(map[string]any)
	if got["session_id"] != "s1" || len(labels) != 3 || labels["expr"] != "a=b" || got["run_url"] != "https://wandb.ai/me/p/runs/1" || got["score"] != nil {
		t.Fatalf("tag: %v", got)
	}
	// Flags and labels mix freely; what is not named is kept.
	got = annotated(t, tagCmd, "trial=", "--run-url", "", "s1")
	if labels = got["labels"].(map[string]any); len(labels) != 2 || got["run_url"] != "" {
		t.Fatalf("remove: %v", got)
	}

	got = annotated(t, scoreCmd, "s1", "--fail", "--value", "0", "--note", "log in "+e.home+"/out.txt, key sk-ant-api03-"+strings.Repeat("a1B2", 20))
	score := got["score"].(map[string]any)
	note := score["note"].(string)
	if score["passed"] != false || score["value"] != 0.0 || strings.Contains(note, e.home) || strings.Contains(note, "a1B2") || !strings.Contains(note, "~/out.txt") {
		t.Fatalf("score: %v", score)
	}
	got = annotated(t, scoreCmd, "--pass", "s1")
	if score = got["score"].(map[string]any); score["passed"] != true || score["value"] != 0.0 || score["note"] != note {
		t.Fatalf("second score: %v", score)
	}
	// Reading changes nothing.
	if again := annotated(t, scoreCmd, "s1"); again["score"].(map[string]any)["scored_at"] != score["scored_at"] {
		t.Fatalf("read changed the score: %v", again)
	}

	var stdout, stderr bytes.Buffer
	if code := runTag([]string{"s1"}, &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	for _, want := range []string{"Fix parser", "expr=a=b, task=parser-fix", "passed, 0", "~/out.txt"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout.String())
		}
	}
	if got = annotated(t, scoreCmd, "s1", "--clear"); got["score"] != nil {
		t.Fatalf("clear: %v", got)
	}
}

// Without an id the latest top-level session of this directory is used.
func TestScoreLatestSessionHere(t *testing.T) {
	dir := t.TempDir()
	at := func(min int) *time.Time {
		ts := time.Date(2026, 12, 1, 10, min, 0, 0, time.UTC)
		return &ts
	}
	_, upload := annotateEnv(t,
		session.Meta{ID: "old", CWD: dir, LastActivityAt: at(1)},
		session.Meta{ID: "s1", CWD: dir, LastActivityAt: at(2)},
		session.Meta{ID: "child", CWD: dir, LastActivityAt: at(3), ParentID: "s1"},
		session.Meta{ID: "hidden", CWD: dir, LastActivityAt: at(4)},
		session.Meta{ID: "elsewhere", CWD: t.TempDir(), LastActivityAt: at(5)})
	upload()
	exportSkipReason = func(m session.Meta, _ []string) string {
		if m.ID == "hidden" {
			return "excluded"
		}
		return ""
	}
	wd := annotateWorkingDir
	annotateWorkingDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { annotateWorkingDir = wd })

	if got := annotated(t, scoreCmd, "--pass"); got["session_id"] != "s1" {
		t.Fatalf("scored %v, want s1", got["session_id"])
	}
	var stdout, stderr bytes.Buffer
	if code := runScore([]string{"hidden", "--pass"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "not found") {
		t.Fatalf("excluded session: %d %q", code, stderr.String())
	}
	annotateWorkingDir = func() (string, error) { return t.TempDir(), nil }
	stderr.Reset()
	if code := runScore([]string{"--pass"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "no session found in this directory") {
		t.Fatalf("empty directory: %d %q", code, stderr.String())
	}
}

func TestTagWaitsForUpload(t *testing.T) {
	_, upload := annotateEnv(t, session.Meta{ID: "s1"})
	var stdout, stderr bytes.Buffer
	if code := runTag([]string{"s1", "task=a", "--wait", "30ms"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "firekeeper report --provider codex") {
		t.Fatalf("never uploaded: %d %q", code, stderr.String())
	}
	done := make(chan struct{})
	go func() { defer close(done); time.Sleep(50 * time.Millisecond); upload() }()
	got := annotated(t, tagCmd, "s1", "task=a", "--wait", "10s")
	<-done
	if got["labels"].(map[string]any)["task"] != "a" {
		t.Fatalf("after upload: %v", got)
	}
}

func TestAnnotateErrors(t *testing.T) {
	e, upload := annotateEnv(t, session.Meta{ID: "s1"})
	upload()
	check := func(run func([]string, *bytes.Buffer, *bytes.Buffer) int, want int, text string, args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != want || !strings.Contains(stderr.String(), text) || stdout.Len() > 0 {
			t.Errorf("%v: %d %q, want %d %q", args, code, stderr.String(), want, text)
		}
	}
	check(tagCmd, 2, "only one session id", "s1", "s2")
	check(tagCmd, 2, "invalid label key", "s1", "Task=a")
	check(tagCmd, 2, "given twice", "s1", "task=a", "task=b")
	check(tagCmd, 1, "server said 400", "s1", "--run-url", "javascript:alert(1)")
	check(scoreCmd, 2, "either --pass or --fail", "s1", "--pass", "--fail")
	check(scoreCmd, 2, "finite", "s1", "--value", "NaN")
	check(scoreCmd, 2, "--clear", "s1", "--clear", "--pass")
	check(scoreCmd, 2, "unexpected argument", "s1", "s2")
	check(scoreCmd, 1, "not found", "s9", "--pass")

	e.api.RevokeAll()
	check(scoreCmd, 1, "does not accept the stored token", "s1", "--pass")
	var stdout, stderr bytes.Buffer
	if code := runLogout(nil, &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	// Without a token nothing is sent, so this server is never contacted.
	t.Setenv("FIREKEEPER_SERVER", "https://dashboard.example.com")
	check(scoreCmd, 1, "run `firekeeper login`", "s1", "--pass")
}
