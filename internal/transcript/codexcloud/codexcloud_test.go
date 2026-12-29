package codexcloud

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/firekeeper-ai/firekeeper/internal/providerdir"
	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/testenv/fakeapi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

const (
	testToken   = "test-token-not-a-real-secret"
	testAccount = "test-account"
	threadA     = "019b7d6d-65cc-75b5-bf5b-74f249456a23"
	threadB     = "019b7d6d-65cc-75b5-bf5b-74f249456a24"
	testMachine = "11111111-2222-3333-4444-555555555555"
)

var base = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func msg(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
func str(n protowire.Number, s string) []byte { return appendString(nil, n, s) }
func sub(n protowire.Number, parts ...[]byte) []byte {
	return appendString(nil, n, string(msg(parts...)))
}
func num(n protowire.Number, v int64) []byte { return appendUint(nil, n, uint64(v)) }

func thread(id string, updated time.Time, active bool) []byte {
	status := protowire.Number(2)
	if active {
		status = 4
	}
	return msg(num(5, base.Unix()), str(6, "/workspace/demo"), num(9, 0), str(14, id), str(15, "gpt-test"),
		str(17, "Fix the thing"), str(18, "codex_cloud"), sub(29, sub(status)), num(32, updated.Unix()))
}

// entry is one history item: kind and body as the service nests them, next
// to the two extra fields it also sends.
func entry(minute int, done bool, kind protowire.Number, body ...[]byte) []byte {
	at := base.Add(time.Duration(minute) * time.Minute)
	out := msg(str(1, "turn-1"), sub(2, sub(kind, body...), num(20, 1), num(21, 1)), num(3, at.UnixMilli()))
	if done {
		out = append(out, num(4, at.Add(time.Second).UnixMilli())...)
	}
	return out
}

func prompt(id, text string) []byte {
	return entry(0, true, kindUserMessage, sub(2, sub(1, sub(1, str(1, text)))), str(3, id))
}
func reply(id, text string) []byte {
	return entry(5, true, kindAgentMessage, str(2, id), str(6, text))
}
func command(id, cmd, output string, status int64) []byte {
	return entry(1, status != statusInProgress, kindCommand, str(1, output), str(2, cmd), str(7, id), num(12, status))
}

func jsonValue(t *testing.T, v any) string {
	t.Helper()
	pv, err := structpb.NewValue(v)
	if err != nil {
		t.Fatal(err)
	}
	b, err := proto.Marshal(pv)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeCodex serves the thread service over HTTP/2 from memory.
type fakeCodex struct {
	t        *testing.T
	threads  [][]byte
	archived [][]byte
	items    map[string][][]byte
	// failItems and failAll answer with a gRPC or HTTP status.
	failItems map[string]int
	failHTTP  int
	calls     map[string]int
	// originators is the filter of the last list call.
	originators []string
}

func newFakeCodex(t *testing.T) (*fakeCodex, *Client) {
	t.Helper()
	f := &fakeCodex{t: t, items: map[string][][]byte{}, failItems: map[string]int{}, calls: map[string]int{}}
	srv := httptest.NewUnstartedServer(f)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c := NewClient(Credentials{token: testToken, account: testAccount})
	c.BaseURL, c.HTTP = srv.URL, srv.Client()
	return f, c
}

func (f *fakeCodex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 2 || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+testToken ||
		r.Header.Get("ChatGPT-Account-ID") != testAccount || r.Header.Get("Content-Type") != "application/grpc" || r.Header.Get("TE") != "trailers" {
		f.t.Errorf("unexpected request: %s %s", r.Proto, r.URL.Path)
	}
	if f.failHTTP != 0 {
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(f.failHTTP)
		_, _ = w.Write([]byte("internal secret detail"))
		return
	}
	body, _ := io.ReadAll(r.Body)
	if len(body) < 5 || int(binary.BigEndian.Uint32(body[1:5])) != len(body)-5 {
		f.t.Error("bad request frame")
		return
	}
	req, err := decode(body[5:])
	if err != nil {
		f.t.Error(err)
	}
	method := strings.TrimPrefix(r.URL.Path, servicePath)
	f.calls[method]++
	var rows [][]byte
	cursor := ""
	switch method {
	case "ListThreads":
		rows, cursor = f.threads, req.text(1)
		f.originators = nil
		if filter, ok, _ := req.message(6); ok {
			for _, v := range filter[1] {
				f.originators = append(f.originators, string(v.bytes))
			}
		}
		if archived, _ := req.uint(5); archived == 1 {
			rows = f.archived
		}
	case "ListItems":
		id := req.text(1)
		rows, cursor = f.items[id], req.text(3)
		if code := f.failItems[id]; code != 0 {
			w.Header().Set("Grpc-Status", strconv.Itoa(code))
			w.Header().Set("Grpc-Message", "internal secret detail")
			w.WriteHeader(http.StatusOK)
			return
		}
	default:
		f.t.Errorf("called %s, which is not a known read", method)
	}
	// Two rows a page, less than asked for, as the service does.
	start, _ := strconv.Atoi(cursor)
	end := min(start+2, len(rows))
	var list []byte
	for _, row := range rows[start:end] {
		list = append(list, sub(1, row)...)
	}
	reply := sub(1, list)
	if end < len(rows) {
		reply = append(reply, str(2, strconv.Itoa(end))...)
	}
	w.Header().Set("Trailer", "Grpc-Status")
	w.Header().Set("Content-Type", "application/grpc")
	_, _ = w.Write(append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(reply))), reply...))
	w.Header().Set("Grpc-Status", "0")
}

func syncOnce(t *testing.T, c *Client, dir string) cloudsync.Result {
	t.Helper()
	res, err := Sync(context.Background(), c, SyncOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func readAll(t *testing.T, dir, id string) []transcript.Event {
	t.Helper()
	events, _, err := (&Source{Dir: dir}).Read(transcriptPath(dir, id), 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestTranscriptReadsAsACodexSession(t *testing.T) {
	f, c := newFakeCodex(t)
	f.threads = [][]byte{thread(threadA, base.Add(time.Hour), false)}
	f.items[threadA] = [][]byte{
		prompt("u1", "please <fix> it"),
		entry(1, true, kindReasoning, str(1, ""), str(2, "r1"), str(3, "")),
		command("c1", "go test ./...", "ok", 2),
		entry(2, true, kindFileChange, sub(1,
			sub(1, str(1, "@@ -1 +1 @@\n-a\n+b\n"), sub(2, sub(3)), str(3, "main.go")),
			sub(1, str(1, "new file\n"), sub(2, sub(1)), str(3, "new.go"))), str(2, "f1"), num(3, 2)),
		entry(3, true, kindMCP, str(2, jsonValue(t, map[string]any{"q": "x"})), str(5, "m1"),
			sub(10, sub(2, str(1, jsonValue(t, map[string]any{"type": "text", "text": "found"})))), str(11, "docs"), num(12, 2), str(13, "search")),
		entry(4, true, 13, str(9, "opaque")),
		reply("a1", "Fixed."),
	}
	dir := t.TempDir()
	if res := syncOnce(t, c, dir); res.Listed != 1 || res.Fetched != 1 || len(res.Failed) != 0 {
		t.Fatalf("sync = %+v", res)
	}
	type got struct {
		role       transcript.Role
		tool, text string
	}
	want := []got{
		{transcript.RoleMeta, "", ""}, // session_meta
		{transcript.RoleMeta, "", ""}, // turn_context
		{transcript.RoleUser, "", "please <fix> it"},
		{transcript.RoleMeta, "", ""},
		{transcript.RoleToolCall, "shell", "go test ./..."},
		{transcript.RoleToolResult, "shell", "ok"},
		{transcript.RoleToolCall, "apply_patch", "*** Begin Patch\n*** Update File: main.go\n@@ -1 +1 @@\n-a\n+b\n*** Add File: new.go\n+new file\n*** End Patch"},
		{transcript.RoleToolResult, "apply_patch", "completed"},
		{transcript.RoleToolCall, "docs.search", `{"q":"x"}`},
		{transcript.RoleToolResult, "docs.search", "found"},
		{transcript.RoleMeta, "", ""},
		{transcript.RoleAssistant, "", "Fixed."},
	}
	events := readAll(t, dir, threadA)
	if len(events) != len(want) {
		t.Fatalf("%d events, want %d", len(events), len(want))
	}
	var files []string
	for i, e := range events {
		g := got{role: e.Role, text: e.Text}
		if e.ToolName != nil {
			g.tool = *e.ToolName
		}
		if g != want[i] || e.SessionID != threadA || e.Seq != int64(i) {
			t.Errorf("event %d = %+v (session %s, seq %d), want %+v", i, g, e.SessionID, e.Seq, want[i])
		}
		files = append(files, event.TouchedFiles(e)...)
	}
	if fmt.Sprint(files) != "[main.go new.go]" {
		t.Errorf("changed files = %v", files)
	}
	if last := events[len(events)-1]; last.Model == nil || *last.Model != "gpt-test" || last.TS == nil || !last.TS.Equal(base.Add(5*time.Minute+time.Second)) {
		t.Errorf("reply = %+v", last)
	}

	metas, err := (&Source{Dir: dir}).Enumerate(context.Background(), reader.EnumerateOptions{})
	if err != nil || len(metas) != 1 {
		t.Fatalf("enumerate = %+v, %v", metas, err)
	}
	if m := metas[0]; m.ID != threadA || m.Provider != transcript.ProviderCodex || m.Origin != "cloud" || m.CWD != "/workspace/demo" || m.Project != "demo" || m.Title != "Fix the thing" || m.Model != "gpt-test" {
		t.Fatalf("meta = %+v", m)
	}
}

func TestSyncOnlyAppends(t *testing.T) {
	f, c := newFakeCodex(t)
	dir := t.TempDir()
	f.threads = [][]byte{thread(threadA, base.Add(time.Hour), true)}
	f.items[threadA] = [][]byte{prompt("u1", "go"), command("c1", "ls", "a", 2), command("c2", "sleep 9", "par", statusInProgress), reply("a1", "after")}
	syncOnce(t, c, dir)
	first, _ := os.ReadFile(transcriptPath(dir, threadA))
	if n := len(readAll(t, dir, threadA)); n != 5 {
		t.Fatalf("%d events; the running command and what follows must wait", n)
	}

	// Same update time, but the thread was active, so it is read again.
	f.items[threadA][2] = command("c2", "sleep 9", "partial done", 2)
	f.threads = [][]byte{thread(threadA, base.Add(time.Hour), false)}
	if res := syncOnce(t, c, dir); res.Fetched != 1 {
		t.Fatalf("second sync = %+v", res)
	}
	second, _ := os.ReadFile(transcriptPath(dir, threadA))
	events := readAll(t, dir, threadA)
	if !strings.HasPrefix(string(second), string(first)) || len(events) != 8 || events[6].Text != "partial done" {
		t.Fatalf("%d events; earlier lines must stay as they were", len(events))
	}

	// Idle and unchanged: nothing is asked for.
	calls := f.calls["ListItems"]
	if res := syncOnce(t, c, dir); res.Current != 1 || f.calls["ListItems"] != calls {
		t.Fatalf("third sync = %+v", res)
	}
}

// A command cut off for good must not hold back a finished thread.
func TestSyncKeepsAnInterruptedItem(t *testing.T) {
	f, c := newFakeCodex(t)
	dir := t.TempDir()
	f.threads = [][]byte{thread(threadA, base.Add(time.Hour), false)}
	f.items[threadA] = [][]byte{prompt("u1", "go"), command("c1", "ls", "", statusInProgress), reply("a1", "stopped")}
	syncOnce(t, c, dir)
	if n := len(readAll(t, dir, threadA)); n != 6 {
		t.Fatalf("%d events, want all 6", n)
	}
}

func TestSyncListsArchivedAndStopsAtTheCutoff(t *testing.T) {
	f, c := newFakeCodex(t)
	old := base.Add(-48 * time.Hour)
	for i := range 6 {
		f.threads = append(f.threads, thread(fmt.Sprintf("019b7d6d-65cc-75b5-bf5b-%012d", i), old, false))
	}
	f.threads = append([][]byte{thread(threadA, base, false)}, f.threads...)
	f.archived = [][]byte{thread(threadB, base, false)}
	f.items[threadA], f.items[threadB] = [][]byte{prompt("u1", "a")}, [][]byte{prompt("u2", "b")}
	res, err := Sync(context.Background(), c, SyncOptions{Dir: t.TempDir(), After: base.Add(-time.Hour)})
	if err != nil || res.Listed != 2 || res.Fetched != 2 || f.calls["ListThreads"] != 2 {
		t.Fatalf("sync = %+v, %v after %d list calls", res, err, f.calls["ListThreads"])
	}
}

func TestSyncSkipsOtherClients(t *testing.T) {
	f, c := newFakeCodex(t)
	// The fake ignores the filter, so this also covers the second check.
	f.threads = [][]byte{append(thread(threadA, base, false), str(18, "codex_work_desktop")...), thread(threadB, base, false)}
	f.items[threadB] = [][]byte{prompt("u1", "b")}
	if res := syncOnce(t, c, t.TempDir()); res.Listed != 1 || res.Fetched != 1 || f.calls["ListItems"] != 1 {
		t.Fatalf("sync = %+v, %d item calls", res, f.calls["ListItems"])
	}
	if got := fmt.Sprint(f.originators); got != "[codex_cloud codex_work_cca]" {
		t.Fatalf("asked for originators %s", got)
	}
}

func TestSyncErrors(t *testing.T) {
	f, c := newFakeCodex(t)
	f.threads = [][]byte{thread(threadA, base.Add(time.Hour), false), thread(threadB, base, false)}
	f.items[threadB] = [][]byte{prompt("u1", "b")}
	f.failItems[threadA] = codeNotFound
	res := syncOnce(t, c, t.TempDir())
	if len(res.Failed) != 1 || res.Fetched != 1 || strings.Contains(res.Failed[0], "secret") {
		t.Fatalf("one missing thread must not stop the rest: %+v", res)
	}
	f.failItems[threadA] = codeUnauthenticated
	if res, err := Sync(context.Background(), c, SyncOptions{Dir: t.TempDir()}); !AccountWide(err) || res.Remaining != 2 || !strings.Contains(err.Error(), "codex login") {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	f.failHTTP = http.StatusTooManyRequests
	if _, err := Sync(context.Background(), c, SyncOptions{Dir: t.TempDir()}); !AccountWide(err) || RetryAfter(err) != 2*time.Hour || strings.Contains(err.Error(), "secret") {
		t.Fatalf("err = %v, retry after %s", err, RetryAfter(err))
	}
	f.failHTTP = 0
	f.threads = [][]byte{str(14, "../../escape")}
	if _, err := Sync(context.Background(), c, SyncOptions{Dir: t.TempDir()}); !errors.Is(err, errShape) {
		t.Fatalf("err = %v, want a changed shape", err)
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	c := NewClient(Credentials{token: testToken, account: testAccount})
	c.BaseURL = srv.URL
	if _, err := c.Threads(context.Background(), time.Time{}, false); err == nil || reached {
		t.Fatalf("err = %v, reached the redirect target: %t", err, reached)
	}
}

func TestLoadCredentials(t *testing.T) {
	now := base
	jwt := func(exp time.Time) string {
		return "h." + base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"exp":%d}`, exp.Unix())) + ".s"
	}
	file := func(mode, token, account string) string {
		b, _ := json.Marshal(map[string]any{"auth_mode": mode, "tokens": map[string]any{"access_token": token, "account_id": account, "refresh_token": "never"}})
		return string(b)
	}
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"valid":          {file("chatgpt", jwt(now.Add(time.Hour)), "acc"), nil},
		"opaque token":   {file("chatgpt", "opaque", "acc"), nil},
		"expired":        {file("chatgpt", jwt(now.Add(30*time.Second)), "acc"), ErrTokenExpired},
		"api key":        {`{"auth_mode":"apikey","OPENAI_API_KEY":"x"}`, ErrNotChatGPT},
		"no tokens":      {`{"auth_mode":"chatgpt"}`, ErrNotChatGPT},
		"header break":   {file("chatgpt", "a\r\nb", "acc"), ErrUnreadableLogin},
		"no account":     {file("chatgpt", "opaque", ""), ErrUnreadableLogin},
		"malformed file": {"{", ErrUnreadableLogin},
		"missing file":   {"", ErrNoLogin},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.body != "" {
				if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			lookup := providerdir.Lookup{Getenv: func(k string) string { return map[string]string{"CODEX_HOME": dir}[k] }}
			creds, err := loadCredentials(lookup, now)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == nil && (creds.token == "" || creds.account != "acc") {
				t.Fatal("the login was not read")
			}
		})
	}
	creds := Credentials{token: testToken, account: testAccount}
	if s := fmt.Sprintf("%v %+v %#v %v", creds, creds, creds, NewClient(creds)); strings.Contains(s, testToken) || strings.Contains(s, testAccount) {
		t.Fatalf("printing leaks the login: %s", s)
	}
}

func TestPollerUploadsIncrementally(t *testing.T) {
	f, c := newFakeCodex(t)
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
	login := ErrTokenExpired
	p, err := NewPoller(PollerConfig{
		Reporter: reporter.Config{Server: dashboard.URL, Home: home, Providers: []transcript.Provider{transcript.ProviderCodex}},
		Dir:      dir, Now: func() time.Time { return now },
		Credentials: func() (Credentials, error) { return Credentials{}, login },
		NewClient:   func(Credentials) *Client { return c },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.threads = [][]byte{thread(threadA, base.Add(time.Hour), false)}
	f.items[threadA] = [][]byte{prompt("u1", "go"), reply("a1", "done")}

	res := p.Poll(context.Background())
	status, _ := cloudsync.ReadStatus(filepath.Join(dir, StatusFile))
	if !errors.Is(res.Err, ErrTokenExpired) || !strings.Contains(status.Warning, "run `codex` once") || len(f.calls) != 0 {
		t.Fatalf("expired login: %+v, status %+v", res, status)
	}
	login, now = nil, res.Next
	if res = p.Poll(context.Background()); res.Err != nil || res.Events != 4 {
		t.Fatalf("first pass = %+v", res)
	}
	if s, ok := api.Session(testMachine, threadA); !ok || s.Provider != "codex" || s.Origin != "cloud" || s.CWD != "/workspace/demo" {
		t.Fatalf("stored = %+v", s)
	}
	now = res.Next
	f.threads = [][]byte{thread(threadA, now, false)}
	f.items[threadA] = append(f.items[threadA], prompt("u2", "more"))
	if res = p.Poll(context.Background()); res.Err != nil || res.Events != 1 || len(api.Events(testMachine, threadA)) != 5 {
		t.Fatalf("second pass = %+v, want one new event", res)
	}
}
