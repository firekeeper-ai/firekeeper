// Package cloudsync is the part of cloud session syncing every provider
// shares: when the daemon runs a pass, how it backs off, what it uploads, and
// the status it leaves for the dashboard. A provider package (claudecloud,
// codexcloud) supplies the login, the API calls and a cache of transcripts.
//
// It reaches no network itself and holds no credentials.
package cloudsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

// Poller limits. A pass downloads at most DefaultMaxFetch sessions; when it
// leaves work behind, the next pass comes after MoreWorkDelay instead of the
// full interval. Errors back off from the interval, doubling to MaxBackoff.
const (
	DefaultPollInterval = 15 * time.Minute
	MinPollInterval     = 10 * time.Minute
	MaxBackoff          = 6 * time.Hour
	DefaultMaxFetch     = 25
	MoreWorkDelay       = time.Minute
	pollScanBudget      = 30 * time.Second
)

// Source reads the transcripts a provider's Sync cached.
type Source interface {
	reader.Source
	reader.Enumerator
}

// Request is what one pass asks of a provider's Sync.
type Request struct {
	// Now is the start of the pass.
	Now time.Time
	// After skips sessions last updated at or before it.
	After time.Time
	// MaxFetch caps how many sessions are downloaded.
	MaxFetch int
}

// Result counts what one Sync did. It holds no transcript data.
type Result struct {
	// Listed is the number of sessions the API reported.
	Listed int
	// Projects is the number of sessions found through Claude projects.
	// They count in the fields below like listed ones.
	Projects int
	// Fetched sessions had their events downloaded; Current were already
	// cached at the same update time; Skipped fell before After.
	Fetched, Current, Skipped int
	// Remaining counts sessions left for a later Sync: by MaxFetch, or
	// because a pass had no room to ask about them.
	Remaining int
	// Failed holds one message per session that could not be cached. The
	// rest of the pass still ran.
	Failed []string
	// Warnings holds messages about anything else that was left out.
	Warnings []string
	// LogOnly keeps Warnings off the dashboard, for ones the user cannot
	// act on.
	LogOnly bool
}

// Config configures a Poller.
type Config struct {
	// Name starts every log line, such as "claude cloud".
	Name string
	// Provider is the one provider the poller uploads for. It must be in
	// Reporter.Providers.
	Provider transcript.Provider
	// Sync brings the cache up to date. An error ends the pass and backs
	// off; sessions cached before it are still uploaded.
	Sync func(context.Context, Request) (Result, error)
	// Source reads what Sync cached.
	Source Source
	// RetryAfter returns the server's Retry-After hint carried by a Sync
	// error, or zero. Nil means the API gives none.
	RetryAfter func(error) time.Duration

	// Reporter is the daemon's reporter config. The poller copies it for
	// its own passes, limited to Provider and Source.
	Reporter reporter.Config
	// Interval is the time between successful passes. Zero means
	// DefaultPollInterval; less than MinPollInterval is an error.
	Interval time.Duration
	// Lookback opens the window on the first pass: sessions last updated
	// before it are left to a backfill. Zero means
	// reporter.DefaultScanLookback.
	Lookback time.Duration
	// StatusPath receives the outcome of each pass for the dashboard.
	StatusPath string
	// MaxFetch caps downloads per pass. Zero means DefaultMaxFetch.
	MaxFetch int
	// Logf receives log lines. Nil discards them.
	Logf func(format string, args ...any)

	// RunOnce and Now replace reporter.RunOnce and time.Now in tests.
	RunOnce func(context.Context, reporter.Config) (reporter.Summary, error)
	Now     func() time.Time
}

// Poller imports new and updated cloud sessions on a schedule, through the
// cache, then the normal redact, batch and ingest path. Already-uploaded
// events are skipped by the reporter's saved offsets. It is not safe for
// concurrent use; the daemon calls it from its own loop.
type Poller struct {
	cfg      Config
	after    time.Time
	next     time.Time
	failures int
	lastLog  string
	// lastWarnings keeps a lasting warning from filling the log.
	lastWarnings string
}

// PollResult is what one Poll did. It holds counts and sanitized messages
// only.
type PollResult struct {
	// Ran is false when the pass was not due.
	Ran  bool
	Sync Result
	// Events, Sessions count what was uploaded.
	Events, Sessions int
	// Err is the pass's failure, if any. Warning is a problem that did not
	// fail the pass, such as one session that could not be downloaded.
	Err     error
	Warning string
	// Next is when the next pass is due.
	Next time.Time
}

// Status is the file the poller writes after each pass so the dashboard
// can show a sync problem. It never holds a token or transcript data.
type Status struct {
	LastAttempt time.Time `json:"last_attempt"`
	LastSuccess time.Time `json:"last_success,omitzero"`
	NextAttempt time.Time `json:"next_attempt"`
	// Warning is the last problem, or empty when the last pass was clean.
	Warning string `json:"warning,omitempty"`
}

// NewPoller checks cfg and returns a poller whose first pass is due at once.
func NewPoller(cfg Config) (*Poller, error) {
	if cfg.Interval == 0 {
		cfg.Interval = DefaultPollInterval
	}
	if cfg.Interval < MinPollInterval {
		return nil, fmt.Errorf("%s sync interval must be at least %s", cfg.Name, MinPollInterval)
	}
	if !slices.Contains(cfg.Reporter.Providers, cfg.Provider) {
		return nil, fmt.Errorf("%[1]s sync is enabled but %[2]s is not in providers; add it to providers to upload cloud sessions", cfg.Name, cfg.Provider)
	}
	if cfg.Lookback <= 0 {
		cfg.Lookback = reporter.DefaultScanLookback
	}
	if cfg.MaxFetch <= 0 {
		cfg.MaxFetch = DefaultMaxFetch
	}
	if cfg.RetryAfter == nil {
		cfg.RetryAfter = func(error) time.Duration { return 0 }
	}
	if cfg.RunOnce == nil {
		cfg.RunOnce = reporter.RunOnce
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	return &Poller{cfg: cfg}, nil
}

// logf logs one line under the provider's name.
func (p *Poller) logf(format string, args ...any) {
	p.cfg.Logf(p.cfg.Name+" "+format, args...)
}

// Interval is the configured time between successful passes.
func (p *Poller) Interval() time.Duration { return p.cfg.Interval }

// Poll runs one pass when one is due and returns what it did. It never
// panics on API errors: every failure is logged once per distinct message,
// written to the status file, and pushes the next pass back.
func (p *Poller) Poll(ctx context.Context) PollResult {
	now := p.cfg.Now()
	if now.Before(p.next) {
		return PollResult{Next: p.next}
	}
	if p.after.IsZero() {
		p.after = now.Add(-p.cfg.Lookback)
	}
	res := p.pass(ctx)
	res.Ran = true
	if ctx.Err() != nil {
		return res
	}
	status := Status{LastAttempt: now}
	if prev, ok := ReadStatus(p.cfg.StatusPath); ok {
		status.LastSuccess = prev.LastSuccess
	}
	wait := p.cfg.Interval
	switch {
	case res.Err != nil:
		p.failures++
		wait = pollBackoff(p.failures, p.cfg.Interval)
		// A server's Retry-After can only lengthen the wait, never shorten
		// it below the backoff, and is capped like the backoff.
		if hint := p.cfg.RetryAfter(res.Err); hint > wait {
			wait = min(hint, MaxBackoff)
		}
		status.Warning = res.Err.Error()
		msg := res.Err.Error()
		if msg != p.lastLog {
			p.logf("sync failed, retrying in %s: %s", wait, msg)
			p.lastLog = msg
		} else {
			p.logf("sync failed again (%d in a row), retrying in %s", p.failures, wait)
		}
	default:
		if p.failures > 0 {
			p.logf("sync recovered after %d failed %s", p.failures, plural(p.failures, "pass", "passes"))
		}
		p.failures, p.lastLog = 0, ""
		status.LastSuccess = now
		status.Warning = res.Warning
		// Come back sooner only for work the cap left over, never to retry
		// sessions that failed: those wait for the normal interval.
		if res.Sync.Remaining > 0 && len(res.Sync.Failed) == 0 {
			wait = MoreWorkDelay
		}
	}
	p.next = now.Add(wait)
	res.Next = p.next
	status.NextAttempt = p.next
	if err := WriteStatus(p.cfg.StatusPath, status); err != nil {
		p.logf("sync: %v", err)
	}
	return res
}

func (p *Poller) pass(ctx context.Context) PollResult {
	var res PollResult
	var err error
	res.Sync, err = p.cfg.Sync(ctx, Request{Now: p.cfg.Now(), After: p.after, MaxFetch: p.cfg.MaxFetch})
	if err != nil {
		// Upload what was cached before the stop, then report the stop so
		// the pass backs off. Nothing cached means nothing to upload.
		res.Err = err
		if res.Sync.Fetched == 0 || ctx.Err() != nil {
			return res
		}
	}
	if n := len(res.Sync.Failed); n > 0 {
		res.Warning = fmt.Sprintf("%d cloud %s could not be downloaded and will be retried: %s",
			n, plural(n, "session", "sessions"), res.Sync.Failed[0])
		p.logf("sync: %s", res.Warning)
	}
	if err == nil {
		p.warnings(&res)
	}
	if res.Sync.Fetched > 0 || res.Sync.Remaining > 0 {
		projects := ""
		if res.Sync.Projects > 0 {
			projects = fmt.Sprintf(" and %d checked in projects", res.Sync.Projects)
		}
		p.logf("sync: %d listed%s, %d downloaded, %d unchanged, %d left for the next pass",
			res.Sync.Listed, projects, res.Sync.Fetched, res.Sync.Current, res.Sync.Remaining)
	}

	source := p.cfg.Source
	only := func(provider transcript.Provider) bool { return provider == p.cfg.Provider }
	cfg := p.cfg.Reporter
	cfg.Out = nil
	cfg.Stop = ctx.Done()
	cfg.Since = 0
	cfg.Providers = []transcript.Provider{p.cfg.Provider}
	cfg.Discover = func(context.Context, session.Options) ([]session.Meta, error) { return nil, nil }
	cfg.Sources = func(provider transcript.Provider) (reader.Source, bool) { return source, only(provider) }
	cfg.ScanEnumerators = func(provider transcript.Provider) (reader.Enumerator, bool) { return source, only(provider) }
	cfg.ScanEnded = true
	cfg.ScanAfter = p.after
	cfg.ScanBudget = pollScanBudget
	syncErr := res.Err
	summary, err := p.cfg.RunOnce(context.WithoutCancel(ctx), cfg)
	if err != nil {
		if syncErr == nil {
			res.Err = fmt.Errorf("upload cloud sessions: %w", err)
		}
		return res
	}
	failed := 0
	for _, s := range summary.Sessions {
		if s.Err != nil {
			failed++
			p.logf("%s: %v", s.SessionID, s.Err)
		}
		if s.Events > 0 {
			res.Sessions++
		}
		res.Events += s.Events
	}
	if res.Events > 0 {
		p.logf("sync: uploaded %d events from %d %s", res.Events, res.Sessions, plural(res.Sessions, "session", "sessions"))
	}
	if summary.Scan.Deferred > 0 {
		res.Sync.Remaining += summary.Scan.Deferred
	}
	if failed > 0 && syncErr == nil {
		res.Err = fmt.Errorf("%d cloud %s failed to upload", failed, plural(failed, "session", "sessions"))
	}
	return res
}

// warnings logs Sync's warnings when they change and adds them to the pass's
// warning unless they are for the log only.
func (p *Poller) warnings(res *PollResult) {
	text := strings.Join(res.Sync.Warnings, "; ")
	if text != p.lastWarnings && text != "" {
		p.logf("sync: %s", text)
	}
	p.lastWarnings = text
	if text == "" || res.Sync.LogOnly {
		return
	}
	if res.Warning != "" {
		text = res.Warning + "; " + text
	}
	res.Warning = text
}

// pollBackoff is the wait after the nth consecutive failure: the interval
// doubling up to MaxBackoff.
func pollBackoff(n int, interval time.Duration) time.Duration {
	d := interval
	for i := 1; i < n && d < MaxBackoff; i++ {
		d *= 2
	}
	return min(d, MaxBackoff)
}

// ReadStatus reads a status file the poller wrote.
func ReadStatus(path string) (Status, bool) {
	data, err := ReadCapped(path, 64<<10)
	if err != nil {
		return Status{}, false
	}
	var s Status
	if json.Unmarshal(data, &s) != nil {
		return Status{}, false
	}
	s.Warning = strings.TrimSpace(s.Warning)
	return s, true
}

// WriteStatus replaces the status file at path with s, mode 0600.
func WriteStatus(path string, s Status) error {
	data, err := json.Marshal(s)
	if err != nil {
		return errors.New("encode status")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.New("write status file")
	}
	if err := WriteAtomic(path, data, time.Time{}); err != nil {
		return errors.New("write status file")
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
