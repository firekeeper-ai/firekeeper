package grokcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/testenv/fakeapi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

const (
	testKey     = "test-key-not-a-real-secret"
	agentA      = "bc-00000000-0000-4000-8000-000000000001"
	agentB      = "bc-00000000-0000-4000-8000-000000000002"
	testMachine = "11111111-2222-3333-4444-555555555555"
)

var base = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// fakeRun is one run of the fake API. A zero stream answers 410.
type fakeRun struct {
	id, status, result, stream string
	at                         time.Time
}

type fakeAgent struct {
	id      string
	updated time.Time
	runs    []fakeRun // oldest first
	usage   string    // the runs array
}

type fakeGrok struct {
	t      *testing.T
	mu     sync.Mutex
	agents []*fakeAgent
	calls  []string
	// fail answers a path with a status.
	fail map[string]int
	// usageBody, when set, is written as the usage reply.
	usageBody string
}

func newFake(t *testing.T, agents ...*fakeAgent) (*fakeGrok, *Client) {
	f := &fakeGrok{t: t, agents: agents, fail: map[string]int{}}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	c, err := NewClient(testKey)
	if err != nil {
		t.Fatal(err)
	}
	c.BaseURL = server.URL
	return f, c
}

func stamp(at time.Time) string { return at.Format(time.RFC3339Nano) }

func (r fakeRun) json(agent string, full bool) string {
	result := ""
	if full && r.result != "" {
		result = fmt.Sprintf(`,"result":%q`, r.result)
	}
	return fmt.Sprintf(`{"id":%q,"agentId":%q,"status":%q,"createdAt":%q,"updatedAt":%q,"git":{"branches":[{"repoUrl":"https://github.com/acme/demo","branch":"cursor/fix"}]}%s}`,
		r.id, agent, r.status, stamp(r.at), stamp(r.at.Add(10*time.Minute)), result)
}

func (f *fakeGrok) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testKey {
		f.t.Errorf("unexpected %s with authorization %q", r.Method, r.Header.Get("Authorization"))
	}
	f.mu.Lock()
	f.calls = append(f.calls, r.URL.Path)
	status := f.fail[r.URL.Path]
	usageBody := f.usageBody
	f.mu.Unlock()
	if status != 0 {
		w.Header().Set("Retry-After", "1800")
		http.Error(w, "echoes "+testKey, status)
		return
	}
	if r.URL.Path == "/v1/agents" {
		// One agent a page.
		n := 0
		_, _ = fmt.Sscan(r.URL.Query().Get("cursor"), &n)
		if n >= len(f.agents) {
			fmt.Fprint(w, `{"items":[]}`)
			return
		}
		next := ""
		if n+1 < len(f.agents) {
			next = fmt.Sprintf(`,"nextCursor":"%d"`, n+1)
		}
		fmt.Fprintf(w, `{"items":[%s]%s}`, f.agents[n].json(""), next)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/agents/"), "/")
	for _, a := range f.agents {
		if a.id != parts[0] {
			continue
		}
		switch {
		case len(parts) == 1:
			fmt.Fprint(w, a.json(`,"repos":[{"url":"https://github.com/acme/demo.git","startingRef":"main"}]`))
		case parts[1] == "usage":
			if usageBody != "" {
				fmt.Fprint(w, usageBody)
				return
			}
			fmt.Fprintf(w, `{"totalUsage":{},"runs":[%s]}`, a.usage)
		case len(parts) == 2:
			var items []string
			for i := len(a.runs) - 1; i >= 0; i-- {
				items = append(items, a.runs[i].json(a.id, false))
			}
			fmt.Fprintf(w, `{"items":[%s]}`, strings.Join(items, ","))
		default:
			for _, run := range a.runs {
				switch {
				case run.id != parts[2]:
				case len(parts) == 3:
					fmt.Fprint(w, run.json(a.id, true))
				case run.stream == "":
					w.WriteHeader(http.StatusGone)
				default:
					fmt.Fprint(w, run.stream)
				}
			}
		}
		return
	}
	http.NotFound(w, r)
}

func (a *fakeAgent) json(extra string) string {
	return fmt.Sprintf(`{"id":%q,"name":"Fix the thing","status":"IDLE","env":{"type":"cloud"},"url":"https://cursor.com/agents/%s","createdAt":%q,"updatedAt":%q%s}`,
		a.id, a.id, stamp(base), stamp(a.updated), extra)
}

func (f *fakeGrok) streams() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/stream") {
			n++
		}
	}
	return n
}

func (f *fakeGrok) usageCalls() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/usage") {
			n++
		}
	}
	return n
}

func tokenSum(events []transcript.Event) transcript.Tokens {
	var total transcript.Tokens
	for _, e := range events {
		total.Input += e.Tokens.Input
		total.Output += e.Tokens.Output
		total.Cache += e.Tokens.Cache
		total.CacheRead += e.Tokens.CacheRead
		total.CacheWrite += e.Tokens.CacheWrite
	}
	return total
}

func syncAt(t *testing.T, c *Client, dir string, now time.Time) cloudsync.Result {
	t.Helper()
	return mustSync(t, c, SyncOptions{Dir: dir, Now: now})
}

func sse(second int, name, data string) string {
	return fmt.Sprintf("id: %d-0\nevent: %s\ndata: %s\n\n", base.Add(time.Duration(second)*time.Second).UnixMilli(), name, data)
}

// fullStream has the simplified events and the detailed ones that repeat them.
func fullStream() string {
	return "event: status\ndata: {\"status\":\"RUNNING\"}\n\n" +
		sse(1, "interaction_update", `{"type":"user-message-appended","userMessage":{"type":"user_message","text":"please fix it"}}`) +
		sse(2, "thinking", `{"text":"hm"}`) +
		sse(3, "assistant", `{"text":"I will "}`) +
		sse(3, "interaction_update", `{"type":"text-delta","text":"I will "}`) +
		sse(4, "assistant", `{"text":"look."}`) +
		sse(5, "tool_call", `{"callId":"c1","name":"edit","status":"running","args":{"path":"/workspace/a.go"}}`) +
		sse(5, "interaction_update", `{"type":"tool-call-started","callId":"c1"}`) +
		"event: heartbeat\ndata: {}\n\n" +
		sse(6, "tool_call", `{"callId":"c1","name":"edit","status":"completed","args":{"path":"/workspace/a.go"},"truncated":{"result":true}}`) +
		sse(6, "interaction_update", `{"type":"step-completed","stepId":1}`) +
		sse(7, "assistant", `{"text":"Done."}`) +
		sse(8, "interaction_update", `{"type":"step-completed","stepId":2}`) +
		sse(8, "interaction_update", `{"type":"turn-ended","usage":{"inputTokens":100,"outputTokens":7,"cacheReadTokens":60,"cacheWriteTokens":10}}`) +
		"event: result\ndata: {\"status\":\"FINISHED\",\"text\":\"Done.\"}\n\nevent: done\ndata: {}\n\n"
}

func agent(id string, runs ...fakeRun) *fakeAgent {
	return &fakeAgent{id: id, updated: base.Add(time.Hour), runs: runs}
}

func finished(id string, minute int, stream string) fakeRun {
	return fakeRun{id: id, status: "FINISHED", at: base.Add(time.Duration(minute) * time.Minute), stream: stream, result: "Final reply."}
}

func mustSync(t *testing.T, c *Client, opts SyncOptions) cloudsync.Result {
	t.Helper()
	res, err := Sync(context.Background(), c, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func read(t *testing.T, dir, id string) []transcript.Event {
	t.Helper()
	events, _, err := (&Source{Dir: dir}).Read(transcriptPath(dir, id), 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func outline(events []transcript.Event) string {
	var out []string
	for _, e := range events {
		out = append(out, string(e.Role)+":"+e.Text)
	}
	return strings.Join(out, "|")
}

func TestSyncConvertsARun(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, fullStream()))
	a.usage = `{"id":"run-1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60,"totalTokens":107}}`
	for name, usage := range map[string]string{"usage endpoint": a.usage, "stream only": ""} {
		t.Run(name, func(t *testing.T) {
			a.usage = usage
			_, c := newFake(t, a)
			dir := t.TempDir()
			if res := mustSync(t, c, SyncOptions{Dir: dir}); res.Fetched != 1 || res.Listed != 1 || len(res.Failed) != 0 {
				t.Fatalf("result = %+v", res)
			}
			events := read(t, dir, agentA)
			want := `user:please fix it|meta:hm|assistant:I will look.|tool_call:{"path":"/workspace/a.go"}|tool_result:[too large; left out by the API]|assistant:Done.|meta:`
			if got := outline(events); got != want {
				t.Fatalf("got  %s\nwant %s", got, want)
			}
			last := events[len(events)-1]
			if last.Tokens != (transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}) {
				t.Fatalf("tokens = %+v", last.Tokens)
			}
			for i, e := range events {
				if e.SessionID != agentA || e.Provider != event.ProviderGrok || e.Seq != int64(i) || e.TS == nil {
					t.Fatalf("event %d = %+v", i, e)
				}
			}
			if at := *events[2].TS; !at.Equal(base.Add(3 * time.Second)) {
				t.Fatalf("a reply's time is %s, want when it began", at)
			}
			if files := event.TouchedFiles(events[3]); len(files) != 1 || files[0] != "/workspace/a.go" {
				t.Fatalf("changed files = %v", files)
			}
		})
	}
}

func TestSyncFallsBackToTheFinalReply(t *testing.T) {
	old, older := finished("run-2", 30, ""), finished("run-1", 0, "")
	a := agent(agentA, older, old)
	_, c := newFake(t, a)
	dir := t.TempDir()
	mustSync(t, c, SyncOptions{Dir: dir})
	if got := outline(read(t, dir, agentA)); got != "assistant:Final reply.|meta:|assistant:Final reply.|meta:" {
		t.Fatalf("got %s", got)
	}
	// Runs older than one whose stream is gone are not asked for.
	b := agent(agentB, finished("run-3", 5, ""))
	f, c := newFake(t, a, b)
	b.updated = base.Add(30 * time.Minute)
	mustSync(t, c, SyncOptions{Dir: t.TempDir()})
	if f.streams() != 2 {
		t.Fatalf("%d streams were opened, want run-1 and run-2 only", f.streams())
	}
	// An error event says the same thing as a 410.
	a.runs = []fakeRun{finished("run-1", 0, sse(1, "assistant", `{"text":"half"}`)+"event: error\ndata: {\"code\":\"stream_expired\"}\n\n")}
	_, c = newFake(t, a)
	dir = t.TempDir()
	mustSync(t, c, SyncOptions{Dir: dir})
	if got := outline(read(t, dir, agentA)); got != "assistant:Final reply.|meta:" {
		t.Fatalf("got %s", got)
	}
}

func TestSyncAppendsAndWaitsForRunsInProgress(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, fullStream()), fakeRun{id: "run-2", status: "WAITING_FOR_BACKGROUND_WORK", at: base.Add(20 * time.Minute)})
	f, c := newFake(t, a)
	dir := t.TempDir()
	mustSync(t, c, SyncOptions{Dir: dir})
	first, err := os.ReadFile(transcriptPath(dir, agentA))
	if err != nil {
		t.Fatal(err)
	}
	if res := mustSync(t, c, SyncOptions{Dir: dir}); res.Current != 1 || res.Fetched != 0 || f.streams() != 1 {
		t.Fatalf("still running: %+v, %d streams", res, f.streams())
	}
	// The run ends without the agent's update time moving.
	a.runs[1] = finished("run-2", 20, sse(1300, "assistant", `{"text":"more"}`)+"event: done\ndata: {}\n\n")
	if res := mustSync(t, c, SyncOptions{Dir: dir}); res.Fetched != 1 {
		t.Fatalf("ended: %+v", res)
	}
	second, _ := os.ReadFile(transcriptPath(dir, agentA))
	if !strings.HasPrefix(string(second), string(first)) || len(second) == len(first) {
		t.Fatal("the transcript was not appended to")
	}
	calls := len(f.calls)
	if res := mustSync(t, c, SyncOptions{Dir: dir}); res.Current != 1 || len(f.calls) != calls+1 {
		t.Fatalf("unchanged: %+v, calls %v", res, f.calls[calls:])
	}
}

func TestSyncKeepsWhatItHasWhenAStreamIsCut(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, fullStream()), finished("run-2", 20, sse(1, "assistant", `{"text":"half"}`)))
	_, c := newFake(t, a)
	dir := t.TempDir()
	res := mustSync(t, c, SyncOptions{Dir: dir})
	if len(res.Failed) != 1 || !strings.Contains(res.Failed[0], "cut off") || res.Fetched != 1 {
		t.Fatalf("result = %+v", res)
	}
	if got := outline(read(t, dir, agentA)); strings.Contains(got, "half") || !strings.Contains(got, "Done.") {
		t.Fatalf("got %s", got)
	}
	a.runs[1].stream += "event: done\ndata: {}\n\n"
	if res := mustSync(t, c, SyncOptions{Dir: dir}); res.Fetched != 1 || !strings.Contains(outline(read(t, dir, agentA)), "half") {
		t.Fatalf("retry = %+v", res)
	}
}

func TestSyncLimitsAndCutoff(t *testing.T) {
	done := "event: done\ndata: {}\n\n"
	a := agent(agentA, finished("run-1", 0, done), finished("run-2", 15, done), finished("run-3", 30, done))
	b := agent(agentB, finished("run-4", 0, done))
	b.updated = base.Add(30 * time.Minute)
	f, c := newFake(t, b, a)
	dir := t.TempDir()
	if res := mustSync(t, c, SyncOptions{Dir: dir, MaxFetch: 2}); f.streams() != 2 || res.Remaining != 2 {
		t.Fatalf("first pass: %+v, %d streams", res, f.streams())
	}
	if res := mustSync(t, c, SyncOptions{Dir: dir, MaxFetch: 2}); f.streams() != 4 || res.Remaining != 0 {
		t.Fatalf("second pass: %+v, %d streams", res, f.streams())
	}
	if res := mustSync(t, c, SyncOptions{Dir: t.TempDir(), After: base.Add(45 * time.Minute)}); res.Fetched != 1 || res.Skipped != 1 {
		t.Fatalf("cutoff: %+v", res)
	}
}

func TestSyncErrors(t *testing.T) {
	path := "/v1/agents/" + agentA
	for name, tc := range map[string]struct {
		path        string
		status      int
		accountWide bool
	}{
		"bad key":        {"/v1/agents", 401, true},
		"no permission":  {"/v1/agents", 403, true},
		"rate limited":   {path + "/runs/run-1/stream", 429, true},
		"server error":   {path, 503, true},
		"agent deleted":  {path, 404, false},
		"unknown stream": {path + "/runs/run-1/stream", 404, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, c := newFake(t, agent(agentA, finished("run-1", 0, fullStream())))
			f.fail[tc.path] = tc.status
			res, err := Sync(context.Background(), c, SyncOptions{Dir: t.TempDir()})
			if tc.accountWide != (err != nil) || tc.accountWide != (len(res.Failed) == 0) || AccountWide(err) != tc.accountWide {
				t.Fatalf("result %+v, err %v", res, err)
			}
			if tc.accountWide && RetryAfter(err) != 30*time.Minute || RateLimited(err) != (tc.status == 429) {
				t.Fatalf("hints of %v", err)
			}
			if text := fmt.Sprint(err, res.Failed); strings.Contains(text, testKey) || strings.Contains(text, "echoes") {
				t.Fatalf("the error leaks the reply: %s", text)
			}
		})
	}
}

func TestClientKeepsTheKey(t *testing.T) {
	if _, err := NewClient(" "); !errors.Is(err, ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
	if _, err := NewClient("xai-synthetic"); !errors.Is(err, ErrModelKey) {
		t.Fatalf("err = %v", err)
	}
	if _, err := NewClient("a\r\nb"); err == nil || strings.Contains(err.Error(), "a\r") {
		t.Fatalf("err = %v", err)
	}
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	redirect := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer redirect.Close()
	c, err := NewClient(testKey)
	if err != nil {
		t.Fatal(err)
	}
	c.BaseURL = redirect.URL
	if _, err := c.agents(context.Background()); err == nil || reached {
		t.Fatalf("err = %v, redirect followed = %t", err, reached)
	}
	redirect.Close()
	if _, err := c.agents(context.Background()); !AccountWide(err) || strings.Contains(err.Error(), "http://") {
		t.Fatalf("err = %v", err)
	}
	if s := fmt.Sprintf("%v %+v %#v", c, c, c); strings.Contains(s, testKey) {
		t.Fatalf("printing leaks the key: %s", s)
	}
}

func TestEnumerate(t *testing.T) {
	waiting := agent(agentB, fakeRun{id: "run-9", status: "RUNNING", at: base})
	_, c := newFake(t, agent(agentA, finished("run-1", 0, fullStream())), waiting)
	dir := t.TempDir()
	mustSync(t, c, SyncOptions{Dir: dir})
	s := &Source{Dir: dir}
	metas, err := s.Enumerate(context.Background(), reader.EnumerateOptions{})
	if err != nil || len(metas) != 1 {
		t.Fatalf("metas = %+v, err %v; an agent without a finished run has nothing to upload", metas, err)
	}
	m := metas[0]
	if m.ID != agentA || m.Origin != "cloud" || m.CWD != "/grok-cloud/acme/demo" || m.Project != "demo" || m.Title != "Fix the thing" || m.Branch != "cursor/fix" {
		t.Fatalf("meta = %+v", m)
	}
	if paths, err := s.Locate(m); err != nil || len(paths) != 1 {
		t.Fatalf("paths = %v, err %v", paths, err)
	}
	m.ID = "../x"
	if paths, _ := s.Locate(m); paths != nil {
		t.Fatalf("an unsafe id was located: %v", paths)
	}
	if metas, _ := s.Enumerate(context.Background(), reader.EnumerateOptions{ModifiedAfter: base.Add(time.Hour)}); len(metas) != 0 {
		t.Fatalf("cutoff ignored: %+v", metas)
	}
}

func TestRepoName(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/acme/demo.git":     "acme/demo",
		"https://user:pw@github.com/acme/demo": "acme/demo",
		"https://gitlab.com/a/b/c":             "a/b/c",
		"https://github.com/acme/..":           "",
		"https://github.com/acme":              "",
		"://":                                  "",
		"":                                     "",
	} {
		if got := repoName(raw); got != want {
			t.Errorf("repoName(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestPollerUploadsIncrementally(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, fullStream()))
	f, c := newFake(t, a)
	api := fakeapi.New()
	dashboard := httptest.NewServer(api.Handler())
	defer dashboard.Close()
	home, now := t.TempDir(), base.Add(2*time.Hour)
	dir := filepath.Join(home, ".firekeeper")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine-id"), []byte(testMachine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPoller(PollerConfig{
		Reporter: reporter.Config{Server: dashboard.URL, Home: home, Providers: []transcript.Provider{transcript.ProviderGrok}},
		Dir:      dir, Now: func() time.Time { return now }, Client: c,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.fail["/v1/agents"] = http.StatusUnauthorized
	res := p.Poll(context.Background())
	status, _ := cloudsync.ReadStatus(filepath.Join(dir, StatusFile))
	if res.Err == nil || !strings.Contains(status.Warning, "must be of type Grok Build") {
		t.Fatalf("bad key: %+v, status %+v", res, status)
	}
	delete(f.fail, "/v1/agents")
	now = res.Next
	if res = p.Poll(context.Background()); res.Err != nil || res.Events != 7 {
		t.Fatalf("first pass = %+v", res)
	}
	if s, ok := api.Session(testMachine, agentA); !ok || s.Provider != "grok" || s.Origin != "cloud" || s.CWD != "/grok-cloud/acme/demo" {
		t.Fatalf("stored = %+v", s)
	}
	now = res.Next
	a.updated = now
	a.runs = append(a.runs, finished("run-2", 90, sse(5401, "assistant", `{"text":"more"}`)+"event: done\ndata: {}\n\n"))
	if res = p.Poll(context.Background()); res.Err != nil || res.Events != 2 || len(api.Events(testMachine, agentA)) != 9 {
		t.Fatalf("second pass = %+v, want two new events", res)
	}
}

func TestSyncLateUsageIsAppendedOnce(t *testing.T) {
	now := base.Add(2 * time.Hour)
	a := agent(agentA, finished("run-1", 0, ""))
	f, c := newFake(t, a)
	dir := t.TempDir()
	if res := syncAt(t, c, dir, now); res.Fetched != 1 || len(res.Failed) != 0 {
		t.Fatalf("first import: %+v", res)
	}
	if got := tokenSum(read(t, dir, agentA)); got != (transcript.Tokens{}) {
		t.Fatalf("first import tokens = %+v, want none yet", got)
	}
	first, err := os.ReadFile(transcriptPath(dir, agentA))
	if err != nil {
		t.Fatal(err)
	}

	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60,"totalTokens":107}}`
	if res := syncAt(t, c, dir, now); res.Fetched != 1 || len(res.Failed) != 0 {
		t.Fatalf("late usage: %+v", res)
	}
	second, err := os.ReadFile(transcriptPath(dir, agentA))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(second), string(first)) || len(second) == len(first) {
		t.Fatal("late usage rewrote the cache instead of appending")
	}
	want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
	if got := tokenSum(read(t, dir, agentA)); got != want {
		t.Fatalf("late tokens = %+v, want %+v", got, want)
	}
	events := read(t, dir, agentA)
	if events[len(events)-1].Tokens != want {
		t.Fatalf("correction event tokens = %+v", events[len(events)-1].Tokens)
	}

	calls := f.usageCalls()
	if res := syncAt(t, c, dir, now); res.Current != 1 || res.Fetched != 0 {
		t.Fatalf("repeat sync: %+v", res)
	}
	if f.usageCalls() != calls {
		t.Fatal("usage was fetched again after it had been recorded")
	}
	third, _ := os.ReadFile(transcriptPath(dir, agentA))
	if string(third) != string(second) {
		t.Fatal("repeat sync changed the transcript")
	}
	if got := tokenSum(read(t, dir, agentA)); got != want {
		t.Fatalf("repeat tokens = %+v, want %+v", got, want)
	}
}

func TestSyncFirstImportKeepsUsageEndpointTokens(t *testing.T) {
	now := base.Add(2 * time.Hour)
	a := agent(agentA, finished("run-1", 0, fullStream()))
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60,"totalTokens":107}}`
	f, c := newFake(t, a)
	dir := t.TempDir()
	if res := syncAt(t, c, dir, now); res.Fetched != 1 {
		t.Fatalf("first import: %+v", res)
	}
	want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
	if got := tokenSum(read(t, dir, agentA)); got != want {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
	body, _ := os.ReadFile(transcriptPath(dir, agentA))
	if res := syncAt(t, c, dir, now); res.Current != 1 || f.streams() != 1 {
		t.Fatalf("repeat: %+v, streams %d", res, f.streams())
	}
	again, _ := os.ReadFile(transcriptPath(dir, agentA))
	if string(again) != string(body) {
		t.Fatal("repeat sync appended another copy of the tokens")
	}
}

func TestSyncUsageFailuresAreLogged(t *testing.T) {
	now := base.Add(2 * time.Hour)
	path := "/v1/agents/" + agentA + "/usage"
	for name, setup := range map[string]func(*fakeGrok){
		"not found": func(f *fakeGrok) { f.fail[path] = http.StatusNotFound },
		"garbage":   func(f *fakeGrok) { f.usageBody = `{"runs":` },
		"shape":     func(f *fakeGrok) { f.usageBody = `{"totalUsage":{}}` },
	} {
		t.Run(name, func(t *testing.T) {
			a := agent(agentA, finished("run-1", 0, ""))
			f, c := newFake(t, a)
			setup(f)
			dir := t.TempDir()
			res := syncAt(t, c, dir, now)
			if len(res.Failed) != 0 || res.Fetched != 1 {
				t.Fatalf("result = %+v", res)
			}
			if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], agentA) || !strings.Contains(res.Warnings[0], "usage:") {
				t.Fatalf("warnings = %v", res.Warnings)
			}
			if text := strings.Join(res.Warnings, " "); strings.Contains(text, testKey) || strings.Contains(text, "echoes") {
				t.Fatalf("warning leaks the reply: %s", text)
			}
			if got := tokenSum(read(t, dir, agentA)); got != (transcript.Tokens{}) {
				t.Fatalf("fallback tokens = %+v", got)
			}
			delete(f.fail, path)
			f.mu.Lock()
			f.usageBody = ""
			f.mu.Unlock()
			a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60,"totalTokens":107}}`
			if res := syncAt(t, c, dir, now); len(res.Warnings) != 0 {
				t.Fatalf("retry: %+v", res)
			}
			want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
			if got := tokenSum(read(t, dir, agentA)); got != want {
				t.Fatalf("after retry tokens = %+v, want %+v", got, want)
			}
		})
	}
}

func TestSyncRetriesUsagePastTheCutoff(t *testing.T) {
	now := base.Add(2 * time.Hour)
	a := agent(agentA, finished("run-1", 0, ""))
	_, c := newFake(t, a)
	dir := t.TempDir()
	if res := syncAt(t, c, dir, now); res.Fetched != 1 {
		t.Fatalf("first import: %+v", res)
	}
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	res := mustSync(t, c, SyncOptions{Dir: dir, Now: now, After: a.updated.Add(time.Minute)})
	if res.Fetched != 1 || res.Skipped != 0 {
		t.Fatalf("cutoff skipped an agent still waiting for usage: %+v", res)
	}
	want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
	if got := tokenSum(read(t, dir, agentA)); got != want {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

func TestSyncStopsAskingForOldUsage(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, ""))
	f, c := newFake(t, a)
	dir := t.TempDir()
	now := base.Add(8 * 24 * time.Hour)
	if res := syncAt(t, c, dir, now); res.Fetched != 1 {
		t.Fatalf("first import: %+v", res)
	}
	calls := f.usageCalls()
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	if res := syncAt(t, c, dir, now); res.Current != 1 || f.usageCalls() != calls {
		t.Fatalf("aged out: %+v, usage calls %d want %d", res, f.usageCalls(), calls)
	}
	if got := tokenSum(read(t, dir, agentA)); got != (transcript.Tokens{}) {
		t.Fatalf("aged-out tokens = %+v", got)
	}
}

func TestPollerUploadsLateUsageWithoutDoubleCounting(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, ""))
	_, c := newFake(t, a)
	api := fakeapi.New()
	dashboard := httptest.NewServer(api.Handler())
	defer dashboard.Close()
	home, now := t.TempDir(), base.Add(2*time.Hour)
	dir := filepath.Join(home, ".firekeeper")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine-id"), []byte(testMachine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPoller(PollerConfig{
		Reporter: reporter.Config{Server: dashboard.URL, Home: home, Providers: []transcript.Provider{transcript.ProviderGrok}},
		Dir:      dir, Now: func() time.Time { return now }, Client: c,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res := p.Poll(context.Background()); res.Err != nil || res.Events != 2 {
		t.Fatalf("first pass = %+v", res)
	}
	if own, _, _ := api.Tokens(testMachine, agentA); own != 0 {
		t.Fatalf("first upload tokens = %d", own)
	}
	now = base.Add(2*time.Hour + 15*time.Minute)
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60,"totalTokens":107}}`
	if res := p.Poll(context.Background()); res.Err != nil || res.Events != 1 {
		t.Fatalf("late usage pass = %+v", res)
	}
	if own, _, _ := api.Tokens(testMachine, agentA); own != 107 {
		t.Fatalf("late upload tokens = %d, want 107", own)
	}
	now = now.Add(15 * time.Minute)
	if res := p.Poll(context.Background()); res.Err != nil || res.Events != 0 {
		t.Fatalf("repeat pass = %+v", res)
	}
	if own, _, _ := api.Tokens(testMachine, agentA); own != 107 {
		t.Fatalf("repeat upload tokens = %d, want 107", own)
	}
	if n := len(api.Events(testMachine, agentA)); n != 3 {
		t.Fatalf("stored events = %d, want 3", n)
	}
}

func TestPollerUsageRetriesWaitTheNormalInterval(t *testing.T) {
	var agents []*fakeAgent
	for i := 1; i <= 30; i++ {
		id := fmt.Sprintf("bc-00000000-0000-4000-8000-%012d", i)
		agents = append(agents, agent(id, finished("run-1", 0, "")))
	}
	_, c := newFake(t, agents...)
	api := fakeapi.New()
	dashboard := httptest.NewServer(api.Handler())
	defer dashboard.Close()
	home, now := t.TempDir(), base.Add(2*time.Hour)
	dir := filepath.Join(home, ".firekeeper")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine-id"), []byte(testMachine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := mustSync(t, c, SyncOptions{Dir: CacheDir(dir), Now: now}); res.Fetched != 30 {
		t.Fatalf("import: %+v", res)
	}
	p, err := NewPoller(PollerConfig{
		Reporter: reporter.Config{Server: dashboard.URL, Home: home, Providers: []transcript.Provider{transcript.ProviderGrok}},
		Dir:      dir, Now: func() time.Time { return now }, Client: c,
	})
	if err != nil {
		t.Fatal(err)
	}
	res := p.Poll(context.Background())
	if res.Err != nil {
		t.Fatalf("retry pass = %+v", res)
	}
	if wait := res.Next.Sub(now); wait != 15*time.Minute {
		t.Fatalf("next pass in %s, want the normal interval", wait)
	}
}

func TestPollerUploadsLateUsageAfterLookbackRestart(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, ""))
	_, c := newFake(t, a)
	api := fakeapi.New()
	dashboard := httptest.NewServer(api.Handler())
	defer dashboard.Close()
	home, now := t.TempDir(), base.Add(2*time.Hour)
	dir := filepath.Join(home, ".firekeeper")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "machine-id"), []byte(testMachine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := func() *cloudsync.Poller {
		t.Helper()
		p, err := NewPoller(PollerConfig{
			Reporter: reporter.Config{Server: dashboard.URL, Home: home, Providers: []transcript.Provider{transcript.ProviderGrok}},
			Dir:      dir, Now: func() time.Time { return now }, Client: c,
		})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := start()
	if res := p.Poll(context.Background()); res.Err != nil || res.Events != 2 {
		t.Fatalf("first pass = %+v", res)
	}
	if own, _, _ := api.Tokens(testMachine, agentA); own != 0 {
		t.Fatalf("first upload tokens = %d", own)
	}
	info, ok := readCached(CacheDir(dir), agentA)
	if !ok {
		t.Fatal("missing cache metadata")
	}
	updated := info.UpdatedAt

	now = now.Add(48 * time.Hour)
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60,"totalTokens":107}}`
	p = start() // restart: lookback is 24h, agent UpdatedAt is older than that
	if res := p.Poll(context.Background()); res.Err != nil || res.Events != 1 {
		t.Fatalf("restart pass = %+v", res)
	}
	if own, _, _ := api.Tokens(testMachine, agentA); own != 107 {
		t.Fatalf("restart upload tokens = %d, want 107", own)
	}
	info, _ = readCached(CacheDir(dir), agentA)
	if !info.UpdatedAt.Equal(updated) {
		t.Fatalf("UpdatedAt moved from %s to %s", updated, info.UpdatedAt)
	}
	if s, ok := api.Session(testMachine, agentA); !ok || s.LastActivityAt == nil || !s.LastActivityAt.Equal(updated) {
		t.Fatalf("server activity = %+v, want %s", s, updated)
	}
	now = now.Add(15 * time.Minute)
	if res := p.Poll(context.Background()); res.Err != nil || res.Events != 0 {
		t.Fatalf("repeat pass = %+v", res)
	}
	if own, _, _ := api.Tokens(testMachine, agentA); own != 107 {
		t.Fatalf("repeat upload tokens = %d, want 107", own)
	}
}

func writeUploadOffset(t *testing.T, statePath, transcript string, offset int64) {
	t.Helper()
	abs, err := filepath.Abs(transcript)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"files": map[string]any{abs: map[string]any{"offset": offset, "size": offset, "last_seq": 0}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEnumerateKeepsCorrectedSessionsPastLookback(t *testing.T) {
	now := base.Add(2 * time.Hour)
	a := agent(agentA, finished("run-1", 0, ""))
	_, c := newFake(t, a)
	dir := t.TempDir()
	syncAt(t, c, dir, now)
	before, err := os.Stat(transcriptPath(dir, agentA))
	if err != nil {
		t.Fatal(err)
	}
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	syncAt(t, c, dir, now)
	statePath := filepath.Join(t.TempDir(), "state.json")
	writeUploadOffset(t, statePath, transcriptPath(dir, agentA), before.Size())
	src := &Source{Dir: dir, StatePath: statePath}
	metas, err := src.Enumerate(context.Background(), reader.EnumerateOptions{ModifiedAfter: a.updated.Add(time.Minute)})
	if err != nil || len(metas) != 1 || metas[0].ID != agentA {
		t.Fatalf("corrected session dropped by lookback: %+v, %v", metas, err)
	}
	if !metas[0].UpdatedAt.Equal(a.updated) {
		t.Fatalf("UpdatedAt = %s, want the agent's time %s", metas[0].UpdatedAt, a.updated)
	}
	after, _ := os.Stat(transcriptPath(dir, agentA))
	writeUploadOffset(t, statePath, transcriptPath(dir, agentA), after.Size())
	if metas, err := src.Enumerate(context.Background(), reader.EnumerateOptions{ModifiedAfter: a.updated.Add(time.Minute)}); err != nil || len(metas) != 0 {
		t.Fatalf("uploaded correction still eligible: %+v, %v", metas, err)
	}
}

func TestEnumerateUploadsLegacyCorrectionPastLookback(t *testing.T) {
	now := base.Add(2 * time.Hour)
	a := agent(agentA, finished("run-1", 0, ""))
	_, c := newFake(t, a)
	dir := t.TempDir()
	syncAt(t, c, dir, now)
	before, _ := os.Stat(transcriptPath(dir, agentA))
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	syncAt(t, c, dir, now)
	info, _ := readCached(dir, agentA)
	info.Corrected = false
	meta, _ := json.Marshal(info)
	if err := os.WriteFile(metaPath(dir, agentA), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), "state.json")
	writeUploadOffset(t, statePath, transcriptPath(dir, agentA), before.Size())
	metas, err := (&Source{Dir: dir, StatePath: statePath}).Enumerate(context.Background(), reader.EnumerateOptions{ModifiedAfter: a.updated.Add(time.Minute)})
	if err != nil || len(metas) != 1 {
		t.Fatalf("legacy correction dropped: %+v, %v", metas, err)
	}
}

func TestSyncCapsUsageRetries(t *testing.T) {
	now := base.Add(2 * time.Hour)
	var agents []*fakeAgent
	for i := 1; i <= 30; i++ {
		id := fmt.Sprintf("bc-00000000-0000-4000-8000-%012d", i)
		a := agent(id, finished("run-1", 0, ""))
		a.updated = base.Add(time.Duration(i) * time.Minute)
		agents = append(agents, a)
	}
	oldest := agents[0]
	f, c := newFake(t, agents...)
	dir := t.TempDir()
	if res := mustSync(t, c, SyncOptions{Dir: dir, Now: now}); res.Fetched != 30 {
		t.Fatalf("import: %+v", res)
	}
	oldest.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	before := f.usageCalls()
	res := mustSync(t, c, SyncOptions{Dir: dir, Now: now, MaxFetch: 25})
	if got := f.usageCalls() - before; got != 25 {
		t.Fatalf("usage calls = %d, want 25", got)
	}
	if res.Remaining != 0 {
		t.Fatalf("usage retries asked for a catch-up pass: %+v", res)
	}
	want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
	if got := tokenSum(read(t, dir, oldest.id)); got != want {
		t.Fatalf("oldest agent tokens = %+v, want %+v", got, want)
	}
	before = f.usageCalls()
	mustSync(t, c, SyncOptions{Dir: dir, Now: now.Add(time.Minute), MaxFetch: 25})
	if got := f.usageCalls() - before; got == 0 {
		t.Fatal("second pass did not rotate to agents left from the first")
	}
	checked := 0
	for _, a := range agents {
		info, ok := readCached(dir, a.id)
		if ok && !info.UsageCheckedAt.IsZero() {
			checked++
		}
	}
	if checked != 30 {
		t.Fatalf("checked %d agents after two passes, want 30", checked)
	}
}

func TestSyncRetriesUsageWhileALaterRunIsOpen(t *testing.T) {
	now := base.Add(2 * time.Hour)
	a := agent(agentA, finished("run-1", 0, ""), fakeRun{id: "run-2", status: "RUNNING", at: base.Add(20 * time.Minute)})
	_, c := newFake(t, a)
	dir := t.TempDir()
	syncAt(t, c, dir, now)
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	res := mustSync(t, c, SyncOptions{Dir: dir, Now: now, After: a.updated.Add(time.Minute)})
	if res.Skipped != 0 {
		t.Fatalf("pending agent skipped: %+v", res)
	}
	want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
	if got := tokenSum(read(t, dir, agentA)); got != want {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

func TestSyncAppliesUsageWhenANewRunFails(t *testing.T) {
	now := base.Add(2 * time.Hour)
	a := agent(agentA, finished("run-1", 0, ""))
	_, c := newFake(t, a)
	dir := t.TempDir()
	syncAt(t, c, dir, now)
	a.updated = now
	a.runs = append(a.runs, finished("run-2", 20, sse(1, "assistant", `{"text":"half"}`)))
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	res := syncAt(t, c, dir, now)
	if len(res.Failed) != 1 {
		t.Fatalf("result = %+v", res)
	}
	want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
	if got := tokenSum(read(t, dir, agentA)); got != want {
		t.Fatalf("tokens = %+v, want run-1 corrected despite run-2 failing", got)
	}
}

func TestSyncDoesNotExceedRecordedUsage(t *testing.T) {
	now := base.Add(2 * time.Hour)
	stream := sse(8, "interaction_update", `{"type":"turn-ended","usage":{"inputTokens":100,"outputTokens":7}}`) +
		"event: done\ndata: {}\n\n"
	a := agent(agentA, finished("run-1", 0, stream))
	_, c := newFake(t, a)
	dir := t.TempDir()
	syncAt(t, c, dir, now)
	if got := tokenSum(read(t, dir, agentA)); got.Input+got.Cache+got.Output != 107 {
		t.Fatalf("stream tokens = %+v", got)
	}
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60,"totalTokens":107}}`
	res := syncAt(t, c, dir, now)
	if len(res.Warnings) != 0 {
		t.Fatalf("matching totals warned: %v", res.Warnings)
	}
	if got := tokenSum(read(t, dir, agentA)); got.Input+got.Cache+got.Output != 107 {
		t.Fatalf("corrected tokens = %+v, want the recorded total 107", got)
	}

	low := agent(agentB, finished("run-2", 0, stream))
	_, c = newFake(t, low)
	dir = t.TempDir()
	syncAt(t, c, dir, now)
	low.usage = `{"id":"run-2","usageUuid":"u2","usage":{"inputTokens":10,"outputTokens":1,"totalTokens":11}}`
	res = syncAt(t, c, dir, now)
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "usage:") {
		t.Fatalf("shortfall warnings = %v", res.Warnings)
	}
	low.updated = now
	low.runs = append(low.runs, finished("run-3", 20, "event: done\ndata: {}\n\n"))
	again := syncAt(t, c, dir, now)
	if len(again.Warnings) != 0 {
		t.Fatalf("warning repeated after a later run: %v", again.Warnings)
	}
}

func TestSyncPersistsExpiredUsageSettled(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, ""))
	_, c := newFake(t, a)
	dir := t.TempDir()
	young := base.Add(2 * time.Hour)
	syncAt(t, c, dir, young)
	info, ok := readCached(dir, agentA)
	if !ok || info.UsageSettled {
		t.Fatalf("young cache = %+v", info)
	}
	old := base.Add(8 * 24 * time.Hour)
	if res := syncAt(t, c, dir, old); res.Current != 1 {
		t.Fatalf("expired pass: %+v", res)
	}
	info, ok = readCached(dir, agentA)
	if !ok || !info.UsageSettled {
		t.Fatalf("expired cache = %+v, want usage_settled", info)
	}

	b := agent(agentB, finished("run-2", 0, ""))
	_, c = newFake(t, b)
	dir = t.TempDir()
	syncAt(t, c, dir, young)
	if err := os.WriteFile(transcriptPath(dir, agentB), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := syncAt(t, c, dir, old)
	if len(res.Failed) != 1 {
		t.Fatalf("unreadable transcript: %+v", res)
	}
	info, ok = readCached(dir, agentB)
	if !ok || info.UsageSettled {
		t.Fatalf("unreadable cache marked settled: %+v", info)
	}
}

func TestSyncConcurrentWritersKeepOneCopy(t *testing.T) {
	a := agent(agentA, finished("run-1", 0, fullStream()))
	a.usage = `{"id":"run-1","usageUuid":"u1","usage":{"inputTokens":30,"outputTokens":7,"cacheWriteTokens":10,"cacheReadTokens":60}}`
	f, c1 := newFake(t, a)
	c2, err := NewClient(testKey)
	if err != nil {
		t.Fatal(err)
	}
	c2.BaseURL = c1.BaseURL
	dir := t.TempDir()
	now := base.Add(2 * time.Hour)
	errc := make(chan error, 2)
	for _, c := range []*Client{c1, c2} {
		go func() {
			_, err := Sync(context.Background(), c, SyncOptions{Dir: dir, Now: now})
			errc <- err
		}()
	}
	for range 2 {
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	}
	if f.streams() != 1 {
		t.Fatalf("%d streams opened, want the second writer to see the first write", f.streams())
	}
	body, err := os.ReadFile(transcriptPath(dir, agentA))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), `"cloud_run_done":"run-1"`); n != 1 {
		t.Fatalf("run closing lines = %d, want 1\n%s", n, body)
	}
	want := transcript.Tokens{Input: 30, Output: 7, Cache: 70, CacheRead: 60, CacheWrite: 10}
	if got := tokenSum(read(t, dir, agentA)); got != want {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

func FuzzUsage(f *testing.F) {
	f.Add([]byte(`{"runs":[{"id":"run-1","usageUuid":"u","usage":{"inputTokens":1,"outputTokens":2}}]}`))
	f.Add([]byte(`{"runs":[]}`))
	f.Add([]byte(`{"totalUsage":{}}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		var reply struct {
			Runs *[]struct {
				ID        string    `json:"id"`
				UsageUUID string    `json:"usageUuid"`
				Usage     apiTokens `json:"usage"`
			} `json:"runs"`
		}
		if json.Unmarshal(body, &reply) != nil || reply.Runs == nil {
			return
		}
		for _, r := range *reply.Runs {
			_ = r.UsageUUID != "" || r.Usage != (apiTokens{})
		}
	})
}

func FuzzHandle(f *testing.F) {
	f.Add("tool_call", []byte(`{"callId":"c","name":"edit","status":"completed","args":{}}`))
	f.Add("interaction_update", []byte(`{"type":"user-message-appended","userMessage":{"text":"x"}}`))
	f.Add("assistant", []byte(`{"text":"x"}`))
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		var r recorder
		r.handle(frame{event: name, data: data})
		r.flush()
		for _, l := range r.lines {
			if l.Params.Update.Type == "" {
				t.Fatal("a line has no type")
			}
		}
	})
}
