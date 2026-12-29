package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/testenv/grokstore"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

const thirdUUID = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"

var grokStart = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func setGrokNow(t *testing.T, now time.Time) {
	t.Helper()
	previous := grokNow
	grokNow = func() time.Time { return now }
	t.Cleanup(func() { grokNow = previous })
}

// grokFixture writes a 1.x session updated a minute after it was created.
func grokFixture(t *testing.T, home, id, cwd string, created time.Time, extra string) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", "dir", id)
	fixtureFile(t, filepath.Join(dir, "summary.json"), fmt.Sprintf(
		`{"info":{"id":%q,"cwd":%q},"generated_title":"Title %s","created_at":%q,"updated_at":%q,"current_model_id":"grok-config","head_branch":"main"%s}`,
		id, cwd, id[:4], created.Format(time.RFC3339Nano), created.Add(time.Minute).Format(time.RFC3339Nano), extra))
	fixtureFile(t, filepath.Join(dir, "updates.jsonl"), "{}\n")
	fixtureFile(t, filepath.Join(dir, "usage.json"),
		`{"turns":[{"endedAt":"2026-12-01T10:00:30Z","primaryModelId":"grok-4.5","modelUsage":{"grok-4.5":{"inputTokens":100,"outputTokens":7,"cachedReadTokens":60,"cacheCreationTokens":10}}}]}`)
	return dir
}

func grokLinker(home, cwd string, pids ...int) *discoverer {
	return &discoverer{ctx: context.Background(), opts: Options{Home: home, GrokHome: home, Run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if name != "lsof" {
			return nil, errors.New("unexpected command")
		}
		var out strings.Builder
		for _, pid := range pids {
			fmt.Fprintf(&out, "p%d\nn%s\n", pid, cwd)
		}
		return []byte(out.String()), nil
	}}}
}

func grokGroup(pid int, elapsed, line string) ProcessGroup {
	root := ProcessInfo{PID: pid, Elapsed: elapsed, Invocation: parseInvocation(strings.Fields(line))}
	role, _ := grokSignature.classify(root.Invocation)
	id, _ := grokAdapter{}.SessionID(root.Invocation)
	return ProcessGroup{Provider: event.ProviderGrok, Role: role, Root: root, Processes: []ProcessInfo{root}, explicitID: id}
}

func TestEnrichGrokSessions(t *testing.T) {
	now := grokStart.Add(time.Minute)
	setGrokNow(t, now)
	setup := func(t *testing.T) (home, cwd string) {
		home = t.TempDir()
		cwd = filepath.Join(home, "project")
		grokFixture(t, home, sessionUUID, cwd, grokStart, "")
		grokFixture(t, home, otherUUID, cwd, grokStart.Add(-time.Hour), "")
		grokFixture(t, home, thirdUUID, cwd, grokStart, `,"session_kind":"subagent"`)
		return home, cwd
	}
	active := func(id string, pid int, opened time.Time) string {
		return fmt.Sprintf(`[{"session_id":%q,"pid":%d,"opened_at":%q}]`, id, pid, opened.Format(time.RFC3339Nano))
	}
	for name, tc := range map[string]struct {
		active, line, elapsed string
		want                  string
	}{
		"open sessions list":        {active(otherUUID, 30, now.Add(-30*time.Second)), "grok", "00:40", otherUUID},
		"list from an earlier pid":  {active(otherUUID, 30, now.Add(-time.Hour)), "grok", "00:40", sessionUUID},
		"list of another process":   {active(otherUUID, 31, now), "grok", "00:40", sessionUUID},
		"listed session is gone":    {active("11111111-1111-4111-8111-111111111111", 30, now), "grok", "00:40", sessionUUID},
		"list is damaged":           {`[{`, "grok", "00:40", sessionUUID},
		"id on the command line":    {"", "grok --resume " + otherUUID, "00:40", otherUUID},
		"unknown id is not guessed": {"", "grok --resume 11111111-1111-4111-8111-111111111111", "00:40", ""},
		"headless run":              {"", "grok -p hello", "00:40", sessionUUID},
		"another directory":         {"", "grok -p hello --cwd " + filepath.Join(os.TempDir(), "elsewhere"), "00:40", ""},
		"nothing written since":     {"", "grok", "00:01", sessionUUID},
		"continue":                  {"", "grok -c", "30:00", otherUUID},
		"server is not guessed":     {"", "grok agent leader", "00:40", ""},
		"unreadable start time":     {"", "grok", "?", ""},
	} {
		t.Run(name, func(t *testing.T) {
			home, cwd := setup(t)
			if tc.active != "" {
				fixtureFile(t, filepath.Join(home, "active_sessions.json"), tc.active)
			}
			groups := []ProcessGroup{grokGroup(30, tc.elapsed, tc.line)}
			if err := grokLinker(home, cwd, 30).enrichGrokSessions(groups); err != nil {
				t.Fatal(err)
			}
			got := ""
			if len(groups[0].Sessions) > 0 {
				got = groups[0].Sessions[0].ID
			}
			if got != tc.want || len(groups[0].Sessions) > 1 {
				t.Fatalf("linked %d sessions, first %q; want %q", len(groups[0].Sessions), got, tc.want)
			}
		})
	}

	home, cwd := setup(t)
	groups := []ProcessGroup{grokGroup(30, "00:40", "grok"), grokGroup(31, "00:40", "grok")}
	if err := grokLinker(home, cwd, 30, 31).enrichGrokSessions(groups); err != nil {
		t.Fatal(err)
	}
	if len(groups[0].Sessions)+len(groups[1].Sessions) != 1 {
		t.Fatal("two processes share one session")
	}
	got := append(groups[0].Sessions, groups[1].Sessions...)[0]
	want := TokenBreakdown{Input: 30, Output: 7, CacheRead: 60, CacheWrite: 10}
	if got.Name != "Title 0f8f" || got.CWD != cwd || got.Model != "grok-4.5" || got.GitBranch != "main" || got.Tokens != want ||
		got.State != SessionStateWaiting || GrokSessionID(got.RolloutPath) != sessionUUID || !got.StartedAt.Equal(grokStart) {
		t.Fatalf("session = %+v", got)
	}
}

func TestScanGrokEvents(t *testing.T) {
	const started = `{"type":"turn_started","model_id":"m"}` + "\n"
	const asked = `{"type":"permission_requested"}` + "\n"
	const question = `{"type":"tool_started","tool_name":"ask_user_question"}` + "\n"
	for name, tc := range map[string]struct {
		log  string
		want State
	}{
		"empty":               {"", SessionStateWaiting},
		"working":             {started + `{"type":"tool_started","tool_name":"grep"}` + "\n", SessionStateActive},
		"finished":            {started + `{"type":"turn_ended"}` + "\n", SessionStateWaiting},
		"approval":            {started + asked, SessionStateNeedsInput},
		"approved":            {started + asked + `{"type":"permission_resolved"}` + "\n", SessionStateActive},
		"question":            {started + question, SessionStateNeedsInput},
		"answered":            {started + question + `{"type":"tool_completed","tool_name":"ask_user_question"}` + "\n", SessionStateActive},
		"stopped at approval": {started + asked + `{"type":"turn_ended"}` + "\n" + started, SessionStateActive},
		"unfinished line":     {started + `{"type":"turn_ended"}`, SessionStateActive},
		"damaged line":        {started + "{\n", SessionStateActive},
	} {
		if got := scanGrokEvents(bufio.NewReader(strings.NewReader(tc.log))); got.state != tc.want {
			t.Errorf("%s: %s, want %s", name, got.state, tc.want)
		}
	}
	// Only the end of a long log is read.
	path := filepath.Join(t.TempDir(), "events.jsonl")
	fixtureFile(t, path, strings.Repeat(started, int(grokEventsTailBytes)/len(started)+2)+asked)
	if got := readGrokEvents(path); got.state != SessionStateNeedsInput || got.model != "m" {
		t.Errorf("long log: %+v", got)
	}
}

func TestReadGrokSession(t *testing.T) {
	home := t.TempDir()
	forked, err := ReadGrokSession(grokFixture(t, home, sessionUUID, "/w", grokStart, fmt.Sprintf(`,"parent_session_id":%q,"forked_at":"2026-12-01T10:00:00Z"`, otherUUID)))
	if err != nil || forked.ForkedFrom != otherUUID || forked.Subagent {
		t.Fatalf("fork = %+v, %v", forked, err)
	}
	dir := filepath.Join(home, "sessions", "dir")
	fixtureFile(t, filepath.Join(dir, thirdUUID, "summary.json"), `{"info":{"id":"`+otherUUID+`"}}`)
	fixtureFile(t, filepath.Join(dir, otherUUID, "summary.json"), `{`)
	fixtureFile(t, filepath.Join(dir, "notes", "summary.json"), `{}`)
	for _, name := range []string{thirdUUID, otherUUID, "notes", "missing"} {
		if _, err := ReadGrokSession(filepath.Join(dir, name)); err == nil || strings.Contains(err.Error(), home) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if sessions := GrokSessions(home, time.Time{}); len(sessions) != 1 {
		t.Errorf("%d sessions, want only the readable one", len(sessions))
	}
	if sessions := GrokSessions(home, time.Now().Add(time.Hour)); len(sessions) != 0 {
		t.Errorf("%d sessions changed in the future", len(sessions))
	}
	// The 2.x copy of a session is the one that continues.
	path := grokstore.Write(t, home, sessionUUID, grokstore.Session{Meta: `{"title":"New"}`})
	for _, s := range append(GrokSessions(home, time.Time{}), func() GrokSession { s, _ := FindGrokSession(home, sessionUUID); return s }()) {
		if !s.Unified || s.Title != "New" || s.TranscriptPath() != path {
			t.Errorf("session in both layouts = %+v", s)
		}
	}
	if _, ok := FindGrokSession(home, "../"+sessionUUID); ok {
		t.Error("found a session by a path")
	}
}

func TestGrokSessionID(t *testing.T) {
	for path, want := range map[string]string{
		"/h/sessions/d/" + sessionUUID + "/updates.jsonl":           sessionUUID,
		"/h/agent-host/sessions/" + sessionUUID + "/session.sqlite": sessionUUID,
		"/h/other/sessions/" + sessionUUID + "/session.sqlite":      "",
		"/h/sessions/d/" + sessionUUID + "/chat_history.jsonl":      "",
		"/h/sessions/d/notes/updates.jsonl":                         "",
		"":                                                          "",
	} {
		if got := GrokSessionID(filepath.FromSlash(path)); got != want {
			t.Errorf("GrokSessionID(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestGrokStoreState(t *testing.T) {
	const prompt = `{"role":"user","content":[{"type":"text","text":"<user_query>x</user_query>"}]}`
	const call = `{"role":"assistant","content":[{"type":"tool-call","toolCallId":"c","toolName":"Shell"}]}`
	const reply = `{"role":"assistant","content":"done"}`
	later := `{"turns":[{"endedAt":"` + time.Now().Add(time.Minute).UTC().Format(time.RFC3339) + `"}]}`
	for name, tc := range map[string]struct {
		messages []string
		usage    string
		want     State
	}{
		"new":            {nil, "", SessionStateWaiting},
		"prompted":       {[]string{prompt}, "", SessionStateActive},
		"running a tool": {[]string{prompt, call}, `{"turns":[{"endedAt":"2026-01-01T00:00:00Z"}]}`, SessionStateActive},
		"stopped":        {[]string{prompt, call}, later, SessionStateWaiting},
		"answered":       {[]string{prompt, reply}, "", SessionStateWaiting},
	} {
		home := t.TempDir()
		grokstore.Write(t, home, sessionUUID, grokstore.Session{Meta: "{}", Usage: tc.usage, Messages: tc.messages})
		s, _ := FindGrokSession(home, sessionUUID)
		if got := standalone().grokInfo(s); got.State != tc.want {
			t.Errorf("%s: %s, want %s", name, got.State, tc.want)
		}
	}
	home := t.TempDir()
	path := grokstore.Write(t, home, sessionUUID, grokstore.Session{Meta: "{}"})
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := FindGrokSession(home, sessionUUID)
	if got := standalone().grokInfo(s); got.State != SessionStateUnknown {
		t.Errorf("damaged store: %s", got.State)
	}
}

func TestReadGrokStoreDamaged(t *testing.T) {
	const id = "00000000000000000000000000000000000000000000000000000000000000aa"
	raw, _ := hex.DecodeString(id)
	list := func(field byte) []byte { return append([]byte{field<<3 | 2, 32}, raw...) }
	manifest := `{"latestRootBlobIdHex":"` + id + `"}`
	for name, tc := range map[string]struct {
		manifest string
		blob     []byte
		wantErr  bool
	}{
		"no root yet":          {`{}`, nil, false},
		"root missing":         {manifest, nil, false},
		"manifest not JSON":    {`{`, nil, true},
		"root id not hex":      {`{"latestRootBlobIdHex":"' OR 1=1 --"}`, nil, true},
		"root not protobuf":    {manifest, []byte{0xff}, true},
		"message not JSON":     {manifest, list(1), true},
		"archive not readable": {manifest, list(13), false},
	} {
		path := filepath.Join(t.TempDir(), "session.sqlite")
		blobs := map[string][]byte{}
		if tc.blob != nil {
			blobs[id] = tc.blob
		}
		grokstore.WriteDatabase(t, path, []byte(tc.manifest), blobs)
		if messages, err := ReadGrokStore(context.Background(), path); (err != nil) != tc.wantErr || len(messages) != 0 {
			t.Errorf("%s: %d messages, %v", name, len(messages), err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	path := grokstore.Write(t, t.TempDir(), sessionUUID, grokstore.Session{})
	if _, err := ReadGrokStore(ctx, path); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

func FuzzParseProto(f *testing.F) {
	f.Add([]byte{0x0a, 1, 'x', 0x10, 5})
	f.Add([]byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0x0f})
	f.Fuzz(func(t *testing.T, data []byte) {
		fields, ok := parseProto(data)
		if !ok && fields != nil {
			t.Fatal("fields from a malformed record")
		}
		size := 0
		for _, field := range fields {
			size += len(field.bytes)
			_ = protoTime(fields, field.number)
		}
		if size > len(data) {
			t.Fatal("fields hold more than the record")
		}
	})
}

func FuzzGrokStoreMessage(f *testing.F) {
	f.Add([]byte(`{"role":"user","content":[{"type":"text","text":"<user_query>x</user_query>"}]}`))
	f.Add([]byte(`{"role":"tool","content":[{"type":"tool-result","result":{}}]}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		m, ok := parseGrokStoreMessage(raw)
		if ok && (m.Role == "" || !bytes.Equal(m.Raw, raw) || m.Prompt != "" && (m.Role != "user" || m.Summary)) {
			t.Fatalf("message = %+v", m)
		}
	})
}

func FuzzGrokEvents(f *testing.F) {
	f.Add([]byte(`{"type":"turn_started"}` + "\n" + `{"type":"permission_requested"}` + "\n"))
	f.Fuzz(func(t *testing.T, log []byte) {
		switch scanGrokEvents(bufio.NewReader(bytes.NewReader(log))).state {
		case SessionStateActive, SessionStateWaiting, SessionStateNeedsInput:
		default:
			t.Fatal("unexpected state")
		}
	})
}
