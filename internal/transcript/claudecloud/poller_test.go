package claudecloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/testenv/fakeapi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// pollHarness wires a Poller to the fake cloud API, the fake dashboard, the
// real reporter, and a hand-moved clock. Nothing reaches the network.
type pollHarness struct {
	t     *testing.T
	cloud *fakeCloud
	api   *fakeapi.Server
	home  string
	now   time.Time
	logs  []string
	creds func(context.Context) (Credentials, error)
	p     *cloudsync.Poller
}

func newPollHarness(t *testing.T, mutate func(*PollerConfig)) *pollHarness {
	t.Helper()
	f, c := newFakeCloud(t)
	h := &pollHarness{t: t, cloud: f, api: fakeapi.New(), home: t.TempDir(),
		now: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)}
	h.creds = func(context.Context) (Credentials, error) {
		return Credentials{token: testToken, OrgUUID: testOrg}, nil
	}
	if err := os.MkdirAll(filepath.Join(h.home, ".firekeeper"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.home, ".firekeeper", "machine-id"), []byte(testMachine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dashboard := httptest.NewServer(h.api.Handler())
	t.Cleanup(dashboard.Close)
	cfg := PollerConfig{
		Reporter: reporter.Config{
			Server:    dashboard.URL,
			Providers: []transcript.Provider{transcript.ProviderCodex, transcript.ProviderClaude},
			Home:      h.home,
			// The daemon's own discovery must not leak into cloud passes.
			Discover: func(context.Context, session.Options) ([]session.Meta, error) {
				t.Fatal("the cloud pass ran local discovery")
				return nil, nil
			},
		},
		BaseURL:     c.BaseURL,
		Credentials: func(ctx context.Context) (Credentials, error) { return h.creds(ctx) },
		Now:         func() time.Time { return h.now },
		Logf:        func(format string, args ...any) { h.logs = append(h.logs, fmt.Sprintf(format, args...)) },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	p, err := NewPoller(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.p = p
	return h
}

func (h *pollHarness) statusPath() string {
	return filepath.Join(h.home, ".firekeeper", StatusFile)
}

func (h *pollHarness) status() cloudsync.Status {
	h.t.Helper()
	s, ok := cloudsync.ReadStatus(h.statusPath())
	if !ok {
		h.t.Fatal("no status file")
	}
	return s
}

func TestPollerCloudDoesNotResolveLocalCWD(t *testing.T) {
	cwd := cloudLocalRepo(t, true)
	h := newPollHarness(t, func(cfg *PollerConfig) {
		cfg.Reporter.Exclude = []string{cwd}
	})
	item := cloudSession(sid, "2026-10-01T11:00:00Z")
	item["session_context"].(map[string]any)["cwd"] = cwd
	item["external_metadata"] = map[string]any{}
	item["session_context"].(map[string]any)["outcomes"] = []map[string]any{}
	h.cloud.sessions = []map[string]any{item}
	h.cloud.events[sid] = conversation(sid)
	result := h.p.Poll(context.Background())
	if result.Err != nil || result.Events != 5 {
		t.Fatalf("poll = %+v", result)
	}
	stored, ok := h.api.Session(testMachine, sid)
	if !ok || stored.CWD != cwd || stored.Project != "nested" || stored.Branch != "" || stored.Commit != "" || stored.FilesSource == "git" {
		t.Fatalf("stored cloud session has local metadata: %+v", stored)
	}
}

func TestPollerImportsIncrementallyWithoutDuplicates(t *testing.T) {
	h := newPollHarness(t, nil)
	h.cloud.sessions = []map[string]any{cloudSession(sid, "2026-10-01T11:00:00Z")}
	h.cloud.events[sid] = conversation(sid)

	first := h.p.Poll(context.Background())
	if !first.Ran || first.Err != nil || first.Events != 5 || first.Sync.Fetched != 1 {
		t.Fatalf("first pass = %+v", first)
	}
	if got := h.api.Events(testMachine, sid); len(got) != 5 {
		t.Fatalf("server holds %d events, want 5", len(got))
	}
	if stored, ok := h.api.Session(testMachine, sid); !ok || stored.Origin != "cloud" || stored.CWD != "/claude-cloud/octo/demo" {
		t.Fatalf("stored = %+v", stored)
	}
	if !first.Next.Equal(h.now.Add(cloudsync.DefaultPollInterval)) {
		t.Fatalf("next = %v, want one interval later", first.Next)
	}

	// Not due yet: nothing is asked of the API.
	h.now = h.now.Add(time.Minute)
	listCalls := h.cloud.sessionCalls
	if again := h.p.Poll(context.Background()); again.Ran || h.cloud.sessionCalls != listCalls {
		t.Fatalf("a pass ran before it was due: %+v", again)
	}

	// Due, but nothing changed: the list is read, no events are downloaded
	// and nothing is uploaded.
	h.now = h.now.Add(cloudsync.DefaultPollInterval)
	second := h.p.Poll(context.Background())
	if !second.Ran || second.Err != nil || second.Events != 0 || second.Sync.Current != 1 || h.cloud.eventCalls[sid] != 4 {
		t.Fatalf("second pass = %+v, event calls %d", second, h.cloud.eventCalls[sid])
	}

	// The session continues in the cloud; only the new event uploads.
	h.cloud.sessions = []map[string]any{cloudSession(sid, "2026-10-01T12:30:00Z")}
	h.cloud.events[sid] = append(h.cloud.events[sid], map[string]any{"type": "assistant", "uuid": "e8", "session_id": sid,
		"created_at": "2026-10-01T12:20:00.000000Z", "timestamp": "2026-10-01T12:20:00.500Z",
		"message": map[string]any{"id": "m4", "role": "assistant", "model": "claude-sonnet-5-5", "content": []map[string]any{{"type": "text", "text": "more"}}}})
	h.now = h.now.Add(cloudsync.DefaultPollInterval)
	third := h.p.Poll(context.Background())
	if third.Err != nil || third.Events != 1 {
		t.Fatalf("third pass = %+v, want one new event", third)
	}
	if got := h.api.Events(testMachine, sid); len(got) != 6 {
		t.Fatalf("server holds %d events, want 6", len(got))
	}
	if s := h.status(); s.Warning != "" || !s.LastSuccess.Equal(h.now) {
		t.Fatalf("status = %+v", s)
	}
	if h.cloud.badAuth != 0 {
		t.Fatal("a request lacked the credentials")
	}
}

func TestPollerSkipsSessionsBeforeLookback(t *testing.T) {
	h := newPollHarness(t, nil)
	h.cloud.sessions = []map[string]any{cloudSession(sid, "2026-09-01T11:00:00Z")}
	h.cloud.events[sid] = conversation(sid)
	res := h.p.Poll(context.Background())
	if res.Err != nil || res.Sync.Skipped != 1 || res.Events != 0 || h.cloud.eventCalls[sid] != 0 {
		t.Fatalf("pass = %+v; sessions older than the lookback are left to backfill", res)
	}
}

func TestPollerBacksOffAndWarns(t *testing.T) {
	h := newPollHarness(t, nil)
	h.creds = func(context.Context) (Credentials, error) { return Credentials{}, ErrTokenExpired }

	want := []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour}
	for i, wait := range want {
		res := h.p.Poll(context.Background())
		if !res.Ran || !errors.Is(res.Err, ErrTokenExpired) {
			t.Fatalf("pass %d = %+v", i, res)
		}
		if got := res.Next.Sub(h.now); got != wait {
			t.Fatalf("pass %d waits %s, want %s", i, got, wait)
		}
		if s := h.status(); !strings.Contains(s.Warning, "run `claude` once") {
			t.Fatalf("status warning = %q", s.Warning)
		}
		// Polling again before the backoff ends does nothing.
		if again := h.p.Poll(context.Background()); again.Ran {
			t.Fatal("a pass ran during backoff")
		}
		h.now = res.Next
	}
	if h.cloud.sessionCalls != 0 {
		t.Fatal("the API was called without credentials")
	}
	full := 0
	for _, line := range h.logs {
		if strings.Contains(line, "run `claude` once") {
			full++
		}
	}
	if full != 1 {
		t.Fatalf("the same warning was logged in full %d times, want once: %q", full, h.logs)
	}

	// The user ran claude; the next pass recovers and clears the warning.
	h.creds = func(context.Context) (Credentials, error) {
		return Credentials{token: testToken, OrgUUID: testOrg}, nil
	}
	res := h.p.Poll(context.Background())
	if res.Err != nil || res.Next.Sub(h.now) != cloudsync.DefaultPollInterval {
		t.Fatalf("recovery = %+v", res)
	}
	if s := h.status(); s.Warning != "" || s.LastSuccess.IsZero() {
		t.Fatalf("status after recovery = %+v", s)
	}
	if !strings.Contains(strings.Join(h.logs, "\n"), "recovered after 7 failed passes") {
		t.Fatalf("logs = %q", h.logs)
	}
}

func TestPollerReportsKeychainTimeout(t *testing.T) {
	h := newPollHarness(t, nil)
	h.creds = func(ctx context.Context) (Credentials, error) {
		return loadCredentialsWithTimeout(ctx, h.home, CredentialOptions{
			GOOS:   "darwin",
			Getenv: func(string) string { return "" },
			Keychain: func(ctx context.Context) ([]byte, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}, 30*time.Millisecond)
	}
	res := h.p.Poll(context.Background())
	if !errors.Is(res.Err, ErrKeychainTimeout) || res.Next.Sub(h.now) != cloudsync.DefaultPollInterval {
		t.Fatalf("pass = %+v", res)
	}
	if s := h.status(); s.Warning != ErrKeychainTimeout.Error() {
		t.Fatalf("warning = %q", s.Warning)
	}
	if h.cloud.sessionCalls != 0 {
		t.Fatal("cloud API was called after the keychain timed out")
	}
}

func TestPollerBacksOffOnPaginationCycle(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"data":[],"has_more":true,"last_id":"same"}`))
	}))
	defer srv.Close()
	h := newPollHarness(t, func(c *PollerConfig) { c.BaseURL = srv.URL })
	res := h.p.Poll(context.Background())
	if res.Err == nil || !strings.Contains(res.Err.Error(), "repeated pagination cursor") ||
		res.Next.Sub(h.now) != cloudsync.DefaultPollInterval || calls != 2 {
		t.Fatalf("pass = %+v, requests = %d", res, calls)
	}
	if s := h.status(); !strings.Contains(s.Warning, "repeated pagination cursor") {
		t.Fatalf("warning = %q", s.Warning)
	}
}

func TestPollerSurfacesAPIRefusalAndShapeChange(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"401":          {http.StatusUnauthorized, `{"error":"secret detail"}`, "sign in again"},
		"403":          {http.StatusForbidden, `{}`, "sign in again"},
		"shape change": {http.StatusOK, `{"data": "not a list"}`, "may have changed"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			h := newPollHarness(t, func(c *PollerConfig) { c.BaseURL = srv.URL })
			res := h.p.Poll(context.Background())
			warning := h.status().Warning
			if res.Err == nil || !strings.Contains(warning, tc.want) {
				t.Fatalf("pass = %+v, warning %q", res, warning)
			}
			if strings.Contains(warning, "secret detail") || strings.Contains(warning, testToken) {
				t.Fatalf("warning leaks the response or token: %q", warning)
			}
			if res.Next.Sub(h.now) != cloudsync.DefaultPollInterval {
				t.Fatalf("first failure waits %s", res.Next.Sub(h.now))
			}
		})
	}
}

func TestPollerLeavesWorkForASoonerPass(t *testing.T) {
	h := newPollHarness(t, func(c *PollerConfig) { c.MaxFetch = 1 })
	other := "session_01TESTBBBBBBBBBBBBBBBBBB"
	h.cloud.sessions = []map[string]any{cloudSession(sid, "2026-10-01T11:00:00Z"), cloudSession(other, "2026-10-01T11:30:00Z")}
	h.cloud.events[sid], h.cloud.events[other] = conversation(sid), conversation(other)
	res := h.p.Poll(context.Background())
	if res.Err != nil || res.Sync.Fetched != 1 || res.Sync.Remaining != 1 || res.Next.Sub(h.now) != cloudsync.MoreWorkDelay {
		t.Fatalf("pass = %+v", res)
	}
	h.now = res.Next
	res = h.p.Poll(context.Background())
	if res.Err != nil || res.Sync.Fetched != 1 || res.Sync.Remaining != 0 || res.Next.Sub(h.now) != cloudsync.DefaultPollInterval {
		t.Fatalf("second pass = %+v", res)
	}
	if len(h.api.Events(testMachine, sid)) != 5 || len(h.api.Events(testMachine, other)) != 5 {
		t.Fatal("both sessions should be uploaded")
	}
}

// manySessions gives the fake cloud n changed sessions, more than one pass
// may download.
func manySessions(f *fakeCloud, n int) []string {
	ids := make([]string, n)
	for i := range n {
		id := fmt.Sprintf("session_01MANY%020d", i)
		ids[i] = id
		f.sessions = append(f.sessions, cloudSession(id, fmt.Sprintf("2026-10-01T11:%02d:00Z", i)))
		f.events[id] = conversation(id)
	}
	return ids
}

// A rate limit or refused login on /events must back off the whole pass:
// one request per pass, the interval doubling, never cloudsync.MoreWorkDelay, however
// much work is pending (review of #45).
func TestPollerBacksOffOnAccountWideEventErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status     int
		retryAfter string
		waits      []time.Duration
		warn       string
	}{
		"429":             {http.StatusTooManyRequests, "", []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}, "HTTP 429"},
		"429 retry-after": {http.StatusTooManyRequests, "7200", []time.Duration{2 * time.Hour, 2 * time.Hour, 2 * time.Hour, 2 * time.Hour}, "HTTP 429"},
		"401":             {http.StatusUnauthorized, "", []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}, "sign in again"},
		"503":             {http.StatusServiceUnavailable, "", []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}, "HTTP 503"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newPollHarness(t, nil)
			for _, id := range manySessions(h.cloud, 30) {
				h.cloud.failEvents[id] = tc.status
			}
			h.cloud.retryAfter = tc.retryAfter
			h.cloud.pageSize = 1000 // one list request per pass, like the real API
			for i, wait := range tc.waits {
				res := h.p.Poll(context.Background())
				if !res.Ran || res.Err == nil || !strings.Contains(h.status().Warning, tc.warn) {
					t.Fatalf("pass %d = %+v, warning %q", i, res, h.status().Warning)
				}
				if got := res.Next.Sub(h.now); got != wait {
					t.Fatalf("pass %d waits %s, want %s (cloudsync.MoreWorkDelay must not apply)", i, got, wait)
				}
				if calls := h.cloud.totalEventCalls(); calls != i+1 {
					t.Fatalf("after pass %d: %d events requests, want %d (one per pass)", i, calls, i+1)
				}
				// Nothing runs before the wait is over, even a minute later.
				h.now = h.now.Add(cloudsync.MoreWorkDelay)
				if again := h.p.Poll(context.Background()); again.Ran {
					t.Fatal("a pass ran during backoff")
				}
				h.now = res.Next
			}
			if h.cloud.sessionCalls != len(tc.waits) {
				t.Fatalf("list requests = %d", h.cloud.sessionCalls)
			}

			// The API recovers: the cap applies, and leftover work comes back
			// after cloudsync.MoreWorkDelay.
			h.cloud.failEvents = map[string]int{}
			res := h.p.Poll(context.Background())
			if res.Err != nil || res.Sync.Fetched != cloudsync.DefaultMaxFetch || res.Sync.Remaining != 5 || res.Next.Sub(h.now) != cloudsync.MoreWorkDelay {
				t.Fatalf("recovery = %+v next %s", res, res.Next.Sub(h.now))
			}
		})
	}
}

// Sessions cached before a pass stopped are still uploaded by that pass.
func TestPollerUploadsWhatItGotBeforeARateLimit(t *testing.T) {
	h := newPollHarness(t, nil)
	ids := manySessions(h.cloud, 3) // newest is ids[2]
	h.cloud.failEvents[ids[1]] = http.StatusTooManyRequests
	res := h.p.Poll(context.Background())
	if res.Err == nil || res.Sync.Fetched != 1 || res.Next.Sub(h.now) != cloudsync.DefaultPollInterval {
		t.Fatalf("pass = %+v", res)
	}
	if len(h.api.Events(testMachine, ids[2])) != 5 || h.cloud.eventCalls[ids[0]] != 0 {
		t.Fatalf("uploaded %d events for the fetched session; calls %v", len(h.api.Events(testMachine, ids[2])), h.cloud.eventCalls)
	}
}

// A session-level failure (404: deleted) is a warning, not a backoff, but it
// never earns the sooner cloudsync.MoreWorkDelay retry.
func TestPollerSessionFailureWaitsTheInterval(t *testing.T) {
	h := newPollHarness(t, func(c *PollerConfig) { c.MaxFetch = 1 })
	ids := manySessions(h.cloud, 2)
	h.cloud.failEvents[ids[1]] = http.StatusNotFound
	res := h.p.Poll(context.Background())
	if res.Err != nil || len(res.Sync.Failed) != 1 || res.Sync.Remaining != 1 || res.Next.Sub(h.now) != cloudsync.DefaultPollInterval {
		t.Fatalf("pass = %+v next %s", res, res.Next.Sub(h.now))
	}
	if !strings.Contains(h.status().Warning, "will be retried") {
		t.Fatalf("warning = %q", h.status().Warning)
	}
}

func TestNewPollerChecks(t *testing.T) {
	base := reporter.Config{Home: t.TempDir(), Providers: []transcript.Provider{transcript.ProviderClaude}}
	if _, err := NewPoller(PollerConfig{Reporter: base, Interval: 5 * time.Minute}); err == nil {
		t.Fatal("an interval under the minimum was accepted")
	}
	codexOnly := base
	codexOnly.Providers = []transcript.Provider{transcript.ProviderCodex}
	if _, err := NewPoller(PollerConfig{Reporter: codexOnly}); err == nil || !strings.Contains(err.Error(), "claude is not in providers") {
		t.Fatalf("err = %v; the provider allowlist must include claude", err)
	}
	p, err := NewPoller(PollerConfig{Reporter: base})
	if err != nil || p.Interval() != cloudsync.DefaultPollInterval {
		t.Fatalf("p = %v, err = %v", p, err)
	}
}

// addProject gives the harness one project with a chat and n threads, all
// last updated at updated, and returns the thread ids.
func (h *pollHarness) addProject(n int, updated string) []string {
	h.cloud.unlisted = map[string]map[string]any{chatID: cloudSession(chatID, updated)}
	h.cloud.events[chatID] = conversation(chatID)
	ids := make([]string, n)
	rows := make([]map[string]any, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("session_thread%03d", i)
		rows[i] = threadRow(ids[i])
		h.cloud.unlisted[ids[i]] = cloudSession(ids[i], updated)
		h.cloud.events[ids[i]] = conversation(ids[i])
	}
	h.cloud.replies = map[string]any{
		projectsPath: list(map[string]any{"id": "chan_a", "channel_session_id": "cse_chat"}),
		timelinePath: list(rows...),
	}
	return ids
}

func TestPollerSyncsProjects(t *testing.T) {
	h := newPollHarness(t, nil)
	thread := h.addProject(1, "2026-10-01T11:00:00Z")[0]
	res := h.p.Poll(context.Background())
	if res.Err != nil || res.Warning != "" || res.Sync.Projects != 2 || res.Sync.Fetched != 2 {
		t.Fatalf("first pass = %+v", res)
	}
	if len(h.api.Events(testMachine, chatID)) != 5 || len(h.api.Events(testMachine, thread)) != 5 {
		t.Fatal("the project chat and its thread should be uploaded")
	}

	h.cloud.unlisted[thread] = cloudSession(thread, "2026-10-01T12:10:00Z")
	h.cloud.events[thread] = append(h.cloud.events[thread], toolCall("e8", "p1", toolPostMessage, map[string]any{"text": "more"}))
	h.now = res.Next
	if res = h.p.Poll(context.Background()); res.Err != nil || res.Sync.Fetched != 1 || res.Events != 1 {
		t.Fatalf("second pass = %+v, want one new event", res)
	}
}

func TestPollerSpreadsProjectChecks(t *testing.T) {
	h := newPollHarness(t, nil)
	// All too old to download, so only the checks themselves count.
	ids := h.addProject(119, "2026-09-01T11:00:00Z")
	var checked int
	for i, want := range []int{50, 50, 20} { // 119 threads and the chat
		res := h.p.Poll(context.Background())
		wait := cloudsync.MoreWorkDelay
		if i == 2 {
			wait = cloudsync.DefaultPollInterval
		}
		if checked = res.Sync.Projects; res.Err != nil || checked != want || res.Next.Sub(h.now) != wait {
			t.Fatalf("pass %d checked %d, next in %s: %+v", i, checked, res.Next.Sub(h.now), res)
		}
		h.now = res.Next
	}

	// From now on the quiet ones take turns, and a thread that wakes up is
	// found within one round of 120 sessions.
	woken := ids[118]
	h.cloud.unlisted[woken] = cloudSession(woken, h.now.Format(time.RFC3339))
	fetched := 0
	for range 5 {
		res := h.p.Poll(context.Background())
		if res.Err != nil || res.Sync.Projects > maxQuietChecks+1 {
			t.Fatalf("quiet pass = %+v", res)
		}
		fetched += res.Sync.Fetched
		h.now = res.Next
	}
	if fetched != 1 || len(h.api.Events(testMachine, woken)) != 5 {
		t.Fatalf("the woken thread was downloaded %d times", fetched)
	}
	// It is busy now, so its next change is seen on the next pass.
	h.cloud.unlisted[woken] = cloudSession(woken, h.now.Format(time.RFC3339))
	if res := h.p.Poll(context.Background()); res.Sync.Fetched != 1 {
		t.Fatalf("busy pass = %+v", res)
	}
}

func TestPollerProjectDownloadsShareTheCap(t *testing.T) {
	h := newPollHarness(t, nil)
	ids := h.addProject(30, "2026-10-01T11:00:00Z")
	res := h.p.Poll(context.Background())
	if res.Err != nil || res.Sync.Fetched != cloudsync.DefaultMaxFetch || res.Sync.Projects != cloudsync.DefaultMaxFetch || res.Sync.Remaining != 6 || res.Next.Sub(h.now) != cloudsync.MoreWorkDelay {
		t.Fatalf("first pass = %+v", res)
	}
	h.now = res.Next
	if res = h.p.Poll(context.Background()); res.Err != nil || res.Sync.Fetched != 6 || res.Sync.Projects != 6 || res.Sync.Remaining != 0 {
		t.Fatalf("catch-up = %+v", res)
	}
	for _, id := range ids {
		if len(h.api.Events(testMachine, id)) != 5 {
			t.Fatalf("%s was not uploaded", id)
		}
	}
}

func TestPollerProjectWarnings(t *testing.T) {
	for name, tc := range map[string]struct {
		path   string
		status int
		shown  bool
	}{
		"no access to projects": {projectsPath, http.StatusForbidden, false},
		"no projects endpoint":  {projectsPath, http.StatusNotFound, false},
		"one project gone":      {timelinePath, http.StatusNotFound, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newPollHarness(t, nil)
			h.addProject(1, "2026-10-01T11:00:00Z")
			h.cloud.sessions = []map[string]any{cloudSession(sid, "2026-10-01T11:00:00Z")}
			h.cloud.events[sid] = conversation(sid)
			h.cloud.failPaths = map[string]int{tc.path: tc.status}
			for range 2 {
				res := h.p.Poll(context.Background())
				if res.Err != nil || res.Next.Sub(h.now) != cloudsync.DefaultPollInterval || (h.status().Warning != "") != tc.shown {
					t.Fatalf("pass = %+v, status %+v", res, h.status())
				}
				h.now = res.Next
			}
			if len(h.api.Events(testMachine, sid)) != 5 {
				t.Fatal("ordinary sessions must still sync")
			}
			if n := strings.Count(strings.Join(h.logs, "\n"), "Claude project"); n != 1 {
				t.Fatalf("warned %d times: %q", n, h.logs)
			}
		})
	}
}
