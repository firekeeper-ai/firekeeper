package grok

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/testenv/grokstore"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/transcripttest"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

const (
	fixtureHome = "testdata/home"
	fixtureID   = "0f8fad5b-d9cb-469f-a165-70867728950e"
	subagentID  = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	storeID     = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
)

var fixtureLog = filepath.Join(fixtureHome, "sessions", "%2Fwork%2Fdemo", fixtureID, "updates.jsonl")

// Messages of a synthetic 2.x session.
const (
	msgSystem  = `{"role":"system","content":"You are a coding agent."}`
	msgContext = `{"role":"user","content":[{"type":"text","text":"<user_info>linux</user_info>"}]}`
	msgPrompt1 = `{"role":"user","content":[{"type":"text","text":"<timestamp>now</timestamp>\n<user_query>\nfix the readme\n</user_query>"},{"type":"text","text":"<open_files>a.go</open_files>"}],"providerOptions":{"cursor":{"requestId":"r1"}}}`
	msgThink   = `{"role":"assistant","content":[{"type":"reasoning","text":"hmm"}],"providerOptions":{"cursor":{"modelName":"grok-5"}}}`
	msgCall    = `{"role":"assistant","content":[{"type":"text","text":"Editing."},{"type":"tool-call","toolCallId":"c1","toolName":"StrReplace","args":{"path":"README.md"}},{"type":"tool-call","toolCallId":"c2","toolName":"Shell","args":{"command":"ls"}}],"providerOptions":{"cursor":{"modelName":"grok-5"}}}`
	msgResult  = `{"role":"tool","content":[{"type":"tool-result","toolCallId":"c1","toolName":"StrReplace","result":"ok"},{"type":"tool-result","toolCallId":"c2","result":{"stdout":"a.go"}}]}`
	msgReply   = `{"role":"assistant","content":[{"type":"text","text":"Done."}],"providerOptions":{"cursor":{"modelName":"grok-5"}}}`
	msgSummary = `{"role":"user","content":[{"type":"text","text":"[Previous conversation summary]: fixed it"}]}`
	msgPrompt2 = `{"role":"user","content":[{"type":"text","text":"<user_query>again</user_query>"}],"providerOptions":{"cursor":{"requestId":"r2"}}}`
	msgReply2  = `{"role":"assistant","content":"Sure.","providerOptions":{"cursor":{"modelName":"grok-5"}}}`
)

const t0 = int64(1798000000000)

func usageTurn(endedMS int64, models string) string {
	return fmt.Sprintf(`{"endedAt":%q,"modelUsage":{%s}}`, time.UnixMilli(endedMS).UTC().Format(time.RFC3339Nano), models)
}

const grokUsage = `"grok-5":{"inputTokens":100,"outputTokens":10,"cachedReadTokens":60,"cacheCreationTokens":5}`

func usageFile(turns ...string) string { return `{"turns":[` + strings.Join(turns, ",") + `]}` }

var (
	turn1 = grokstore.Turn{RequestID: "r1", Started: t0, Steps: []grokstore.Step{
		{Text: "Editing.", Started: t0 + 1000}, {Call: "c1", Started: t0 + 2000, Done: t0 + 3000},
		{Call: "c2", Started: t0 + 2500, Done: t0 + 4000}, {Text: "Done.", Started: t0 + 5000},
	}}
	turn2 = grokstore.Turn{RequestID: "r2", Started: t0 + 10000, Steps: []grokstore.Step{{Text: "Sure.", Started: t0 + 11000}}}

	// The session after its first prompt, and after a compaction and a
	// second prompt.
	storeBefore = grokstore.Session{
		Meta:     `{"createdAtMs":1798000000000,"updatedAtMs":1798000006000,"title":"Fix it","workspacePaths":["/work/demo"]}`,
		Usage:    usageFile(usageTurn(t0+6000, grokUsage+`,"idle":{}`)),
		Messages: []string{msgSystem, msgContext, msgPrompt1, msgThink, msgCall, msgResult, msgReply},
		Turns:    []grokstore.Turn{turn1},
	}
	storeAfter = grokstore.Session{
		Meta:     storeBefore.Meta,
		Usage:    usageFile(usageTurn(t0+6000, grokUsage+`,"idle":{}`), usageTurn(t0+12000, grokUsage+`,"grok-5-mini":{"inputTokens":7}`)),
		Messages: []string{msgSummary, msgPrompt1, msgPrompt2, msgReply2},
		Turns:    []grokstore.Turn{turn1, turn2},
		Archives: []grokstore.Archive{{Messages: storeBefore.Messages, Summary: msgSummary}},
	}
)

// describe gives each event as "seq role tool model text".
func describe(events []transcript.Event) []string {
	var out []string
	for _, e := range events {
		tool, model := "-", "-"
		if e.ToolName != nil {
			tool = *e.ToolName
		}
		if e.Model != nil {
			model = *e.Model
		}
		out = append(out, fmt.Sprintf("%d %s %s %s %s", e.Seq, e.Role, tool, model, strings.ReplaceAll(e.Text, "\n", "|")))
	}
	return out
}

func TestReadLog(t *testing.T) {
	events, _, err := (&Source{}).Read(fixtureLog, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"0 user - - do the work",
		"1 meta - mock-1 thinking about it",
		"2 assistant - mock-1 Step 0.",
		`3 tool_call run_terminal_command mock-1 {"command":"echo hi && ls","description":"list"}`,
		"4 meta - - ",
		"5 tool_result run_terminal_command - hi|README.md",
	}
	got := describe(events)
	if len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("events:\n%s", strings.Join(got, "\n"))
	}
	var total transcript.Tokens
	var files []string
	for _, e := range events {
		if e.SessionID != fixtureID || e.TS == nil {
			t.Errorf("seq %d: session %q, time %v", e.Seq, e.SessionID, e.TS)
		}
		total.Input += e.Tokens.Input
		total.Output += e.Tokens.Output
		total.Cache += e.Tokens.Cache
		files = append(files, event.TouchedFiles(e)...)
	}
	// The same totals usage.json has.
	dir := session.ReadGrokUsage(filepath.Dir(fixtureLog)).Tokens()
	if total.Input != dir.Input || total.Output != dir.Output || total.Cache != dir.Cache() || total.Input == 0 {
		t.Errorf("tokens = %+v, usage.json has %+v", total, dir)
	}
	if len(files) != 2 {
		t.Errorf("touched files = %q", files)
	}
}

func TestLogSumsAppendedUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "updates.jsonl")
	body := "{\"params\":{\"sessionId\":\"s\",\"update\":{\"sessionUpdate\":\"turn_completed\"}}}\n" +
		"{\"params\":{\"sessionId\":\"s\",\"update\":{\"sessionUpdate\":\"turn_completed\",\"usage\":{\"inputTokens\":100,\"outputTokens\":7,\"cachedReadTokens\":60,\"cacheCreationTokens\":10}}}}\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	events, _, err := (&Source{}).Read(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	var total transcript.Tokens
	for _, e := range events {
		total.Input += e.Tokens.Input
		total.Output += e.Tokens.Output
		total.Cache += e.Tokens.Cache
	}
	if total != (transcript.Tokens{Input: 30, Output: 7, Cache: 70}) {
		t.Fatalf("tokens = %+v, want the later correction added once", total)
	}
	later, _, err := (&Source{}).Read(path, int64(strings.Index(body, "\n")+1))
	if err != nil {
		t.Fatal(err)
	}
	if len(later) != 1 || later[0].Tokens != (transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}) {
		t.Fatalf("incremental read = %+v", later)
	}
}

func TestLogRecords(t *testing.T) {
	line := func(update string) string { return `{"params":{"update":` + update + `}}` }
	for name, tt := range map[string]struct{ line, want string }{
		"unreadable":       {`{"params":`, "0 meta - - "},
		"another shape":    {`{"params":[]}`, "0 meta - - "},
		"hidden prompt":    {line(`{"sessionUpdate":"user_message_chunk","content":{"text":"x"},"_meta":{"hideFromScrollback":true}}`), "0 system - - x"},
		"synthetic prompt": {line(`{"sessionUpdate":"user_message_chunk","content":{"text":"x"},"_meta":{"syntheticPrompt":{"kind":"k"}}}`), "0 system - - x"},
		"not synthetic":    {line(`{"sessionUpdate":"user_message_chunk","content":{"text":"x"},"_meta":{"syntheticPrompt":false}}`), "0 user - - x"},
		"image":            {line(`{"sessionUpdate":"user_message_chunk","content":{"type":"image","data":"AA"}}`), "0 meta - - "},
		"empty reply":      {line(`{"sessionUpdate":"agent_message_chunk","content":{"text":""}}`), "0 meta - - "},
		"untitled call":    {line(`{"sessionUpdate":"tool_call","title":"grep"}`), "0 tool_call grep - "},
		"diff":             {line(`{"sessionUpdate":"tool_call_update","status":"completed","content":[{"type":"diff","path":"a.go"}]}`), "0 tool_result - - Edited a.go"},
		"output only":      {line(`{"sessionUpdate":"tool_call_update","status":"failed","rawOutput":{"error":"no"}}`), `0 tool_result - - {"error":"no"}`},
		"no usage":         {line(`{"sessionUpdate":"turn_completed"}`), "0 meta - - "},
		"two models":       {line(`{"sessionUpdate":"turn_completed","usage":{"inputTokens":3,"modelUsage":{"a":{},"b":{}}}}`), "0 meta - - "},
		"usage correction": {line(`{"sessionUpdate":"turn_completed","usage":{"inputTokens":30,"outputTokens":7,"cachedReadTokens":60,"cacheCreationTokens":10}}`), "0 meta - - "},
	} {
		p := parser{tools: map[string]string{}}
		if got := describe([]transcript.Event{p.parse([]byte(tt.line))})[0]; got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestReadStore(t *testing.T) {
	path := grokstore.Write(t, t.TempDir(), storeID, storeAfter)
	events, end, err := (&Source{}).Read(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	const p1, sum, p2, use = 1 << sectionBits, 2 << sectionBits, 3 << sectionBits, usageSlot
	want := []string{
		"0 system - - You are a coding agent.",
		"1 system - - <user_info>linux</user_info>",
		fmt.Sprintf("%d user - - fix the readme", p1),
		fmt.Sprintf("%d meta - grok-5 hmm", p1+1),
		fmt.Sprintf(`%d tool_call StrReplace grok-5 Editing.|{"path":"README.md"}|{"command":"ls"}`, p1+2),
		fmt.Sprintf(`%d tool_result StrReplace - ok|{"stdout":"a.go"}`, p1+3),
		fmt.Sprintf("%d assistant - grok-5 Done.", p1+4),
		fmt.Sprintf("%d meta - grok-5 ", p1+use),
		fmt.Sprintf("%d system - - [Previous conversation summary]: fixed it", sum),
		fmt.Sprintf("%d user - - again", p2),
		fmt.Sprintf("%d assistant - grok-5 Sure.", p2+1),
		fmt.Sprintf("%d meta - grok-5 ", p2+use),
		fmt.Sprintf("%d meta - grok-5-mini ", p2+use+1),
	}
	if got := describe(events); !reflect.DeepEqual(got, want) {
		t.Fatalf("events:\n%s", strings.Join(got, "\n"))
	}
	if end != p2+use+2 {
		t.Errorf("end = %d", end)
	}
	var times []int64
	for _, e := range events[2:7] {
		times = append(times, e.TS.UnixMilli()-t0)
	}
	if !reflect.DeepEqual(times, []int64{0, 0, 1000, 4000, 5000}) {
		t.Errorf("times = %v", times)
	}
	if want := (transcript.Tokens{Input: 35, Output: 10, Cache: 65, CacheRead: 60, CacheWrite: 5}); events[7].Tokens != want {
		t.Errorf("tokens = %+v", events[7].Tokens)
	}
	if files := event.TouchedFiles(events[4]); !reflect.DeepEqual(files, []string{"README.md"}) {
		t.Errorf("touched files = %q", files)
	}
}

// Usage of the 1.x release a session began in comes before its own.
func TestReadStoreMigrated(t *testing.T) {
	home := t.TempDir()
	path := grokstore.Write(t, home, storeID, grokstore.Session{
		Meta: storeAfter.Meta, Usage: usageFile(usageTurn(t0+12000, grokUsage)),
		Messages: []string{msgPrompt1, msgReply, msgPrompt2, msgReply2}, Turns: []grokstore.Turn{turn1, turn2},
	})
	old := filepath.Join(home, "sessions", "%2Fwork", storeID)
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"summary.json": `{"info":{"id":"` + storeID + `","cwd":"/work"}}`,
		"usage.json":   usageFile(usageTurn(t0+6000, `"grok-4":{"inputTokens":9}`)),
	} {
		if err := os.WriteFile(filepath.Join(old, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	events, _, err := (&Source{}).Read(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range events {
		if e.Role == transcript.RoleMeta {
			got = append(got, fmt.Sprintf("%d %s", e.Seq>>sectionBits, *e.Model))
		}
	}
	if !reflect.DeepEqual(got, []string{"1 grok-4", "2 grok-5"}) {
		t.Fatalf("usage = %q", got)
	}
}

func TestSeqStability(t *testing.T) {
	before := grokstore.Write(t, t.TempDir(), storeID, storeBefore)
	unfinished := storeBefore
	unfinished.Usage, unfinished.Messages = "", storeBefore.Messages[:4]
	partial := grokstore.Write(t, t.TempDir(), storeID, unfinished)
	after := grokstore.Write(t, t.TempDir(), storeID, storeAfter)
	// Compacted while working on the first prompt, before its usage.
	midway := unfinished
	midway.Messages = []string{msgSummary, msgPrompt1, msgCall}
	midway.Archives = []grokstore.Archive{{Messages: unfinished.Messages, Summary: msgSummary}}
	working := grokstore.Write(t, t.TempDir(), storeID, midway)
	midway.Messages, midway.Usage = append(midway.Messages, msgResult, msgReply), storeBefore.Usage
	finished := grokstore.Write(t, t.TempDir(), storeID, midway)
	transcripttest.RunSeqStability(t, &Source{}, []transcripttest.SeqCase{
		{Name: "log", Path: fixtureLog},
		{Name: "store", Path: after, Partial: before},
		{Name: "store, before the prompt's usage", Path: before, Partial: partial},
		{Name: "store, compacted while working", Path: finished, Partial: working},
	})
}

func TestReadErrors(t *testing.T) {
	s := &Source{}
	store := grokstore.Write(t, t.TempDir(), storeID, storeBefore)
	for name, tt := range map[string]struct {
		path string
		from int64
	}{
		"negative offset": {fixtureLog, -1}, "past end": {fixtureLog, 1 << 40}, "mid-line": {fixtureLog, 5},
		"store past end": {store, 1 << 40},
	} {
		if _, _, err := s.Read(tt.path, tt.from); err == nil || strings.Contains(err.Error(), tt.path) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dir := t.TempDir()
	for _, name := range []string{"updates.jsonl", "session.sqlite"} {
		path := filepath.Join(dir, name)
		if _, _, err := s.Read(path, 0); !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), dir) {
			t.Errorf("missing %s: Read %v", name, err)
		}
		if _, err := s.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("missing %s: Stat %v", name, err)
		}
		if _, _, err := s.Pending(context.Background(), path, 0); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("missing %s: Pending %v", name, err)
		}
	}
	corrupt := filepath.Join(dir, "session.sqlite")
	if err := os.WriteFile(corrupt, []byte("not a database, but long enough to look at"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Read(corrupt, 0); err == nil || strings.Contains(err.Error(), dir) {
		t.Errorf("corrupt store: %v", err)
	}
}

func TestStatAndPending(t *testing.T) {
	for _, path := range []string{fixtureLog, grokstore.Write(t, t.TempDir(), storeID, storeAfter)} {
		s := &Source{}
		events, end, err := s.Read(path, 0)
		if err != nil {
			t.Fatal(err)
		}
		info, err := s.Stat(path)
		if err != nil || info.Size != end || info.ModTime.IsZero() {
			t.Errorf("Stat = %+v, %v; want size %d", info, err, end)
		}
		if n, size, err := s.Pending(context.Background(), path, 0); err != nil || n != int64(len(events)) || size == 0 {
			t.Errorf("Pending = %d, %d, %v; want %d events", n, size, err, len(events))
		}
		if n, size, err := s.Pending(context.Background(), path, end); err != nil || n != 0 || size != 0 {
			t.Errorf("Pending at the end = %d, %d, %v", n, size, err)
		}
	}
}

func TestLocate(t *testing.T) {
	s := &Source{Dir: fixtureHome}
	home := t.TempDir()
	store := grokstore.Write(t, home, storeID, storeBefore)
	for name, tt := range map[string]struct {
		source *Source
		meta   session.Meta
		want   []string
	}{
		"by id":            {s, session.Meta{ID: fixtureID}, []string{fixtureLog}},
		"store by id":      {&Source{Dir: home}, session.Meta{ID: storeID, Provider: transcript.ProviderGrok}, []string{store}},
		"path given":       {&Source{Dir: home}, session.Meta{ID: fixtureID, RolloutPath: fixtureLog}, []string{fixtureLog}},
		"another's path":   {s, session.Meta{ID: fixtureID, RolloutPath: store}, []string{fixtureLog}},
		"unknown session":  {s, session.Meta{ID: storeID}, nil},
		"not an id":        {s, session.Meta{ID: "../../x"}, nil},
		"another provider": {s, session.Meta{ID: fixtureID, Provider: transcript.ProviderCursor}, nil},
	} {
		if got, err := tt.source.Locate(tt.meta); err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestEnumerate(t *testing.T) {
	metas, err := (&Source{Dir: fixtureHome}).Enumerate(context.Background(), reader.EnumerateOptions{})
	if err != nil || len(metas) != 1 {
		t.Fatalf("%d sessions, %v; want the main one without its subagent", len(metas), err)
	}
	m := metas[0]
	if m.ID != fixtureID || m.Provider != transcript.ProviderGrok || m.Source != session.GrokSource || m.State != session.SessionStateEnded ||
		m.RolloutPath != fixtureLog || m.Title != "Tidy the README" || m.Name != m.Title || m.CWD != "/work/demo" || m.Project != "demo" ||
		m.GitBranch != "main" || m.Model != "mock-2" || m.StartedAt == nil || m.LastActivityAt == nil {
		t.Errorf("meta = %+v", m)
	}

	home := t.TempDir()
	store := grokstore.Write(t, home, storeID, storeBefore)
	source := &Source{Dir: home}
	metas, err = source.Enumerate(context.Background(), reader.EnumerateOptions{})
	if err != nil || len(metas) != 1 || metas[0].RolloutPath != store || metas[0].Title != "Fix it" || metas[0].Model != "grok-5" {
		t.Fatalf("2.x: %+v, %v", metas, err)
	}
	for name, opts := range map[string]reader.EnumerateOptions{
		"skip":           {Skip: func(m session.Meta) bool { return m.CWD == "/work/demo" }},
		"modified after": {ModifiedAfter: time.Now().Add(time.Hour)},
	} {
		if metas, err := source.Enumerate(context.Background(), opts); err != nil || len(metas) != 0 {
			t.Errorf("%s: %d sessions, %v", name, len(metas), err)
		}
	}
	if metas, err := (&Source{Dir: filepath.Join(home, "missing")}).Enumerate(context.Background(), reader.EnumerateOptions{}); err != nil || len(metas) != 0 {
		t.Errorf("missing directory: %d sessions, %v", len(metas), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := source.Enumerate(ctx, reader.EnumerateOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

func FuzzParseLog(f *testing.F) {
	data, err := os.ReadFile(fixtureLog)
	if err != nil {
		f.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		f.Add([]byte(line))
	}
	f.Add([]byte(`{"params":{"update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":-1,"cachedReadTokens":-9223372036854775808}}}}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		p := parser{tools: map[string]string{}}
		check(t, p.parse(line))
	})
}

func FuzzStoreEvents(f *testing.F) {
	f.Add(msgCall, "r1", int64(5), int64(-3))
	f.Add(msgPrompt1, "r2", int64(0), int64(1)<<62)
	f.Fuzz(func(t *testing.T, raw, model string, ended, count int64) {
		var part session.GrokStorePart
		_ = json.Unmarshal([]byte(raw), &part)
		if !json.Valid([]byte(raw)) {
			raw = "{}"
		}
		messages := []session.GrokStoreMessage{
			{Role: "user", Prompt: "p", Raw: json.RawMessage(raw)},
			{Role: "assistant", Model: model, Parts: []session.GrokStorePart{part}, Raw: json.RawMessage(raw)},
			{Role: raw, Raw: json.RawMessage(raw)},
		}
		usage := session.GrokUsage{Turns: []session.GrokTurnUsage{{EndedAt: time.Unix(ended%1e9, 0), Raw: json.RawMessage("{}"),
			Models: map[string]session.GrokTokens{model: {Input: count, Output: ended, CacheRead: count}}}}}
		events, err := storeEvents(storeID, messages, usage)
		if err != nil {
			t.Fatal(err)
		}
		for i, e := range events {
			check(t, e)
			if i > 0 && e.Seq <= events[i-1].Seq {
				t.Fatal("seqs do not increase")
			}
		}
	})
}

func check(t *testing.T, e transcript.Event) {
	t.Helper()
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := transcripttest.CheckTokens([]transcript.Event{e}); err != nil {
		t.Fatal(err)
	}
}
