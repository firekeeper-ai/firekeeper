// Package daemon runs the reporter's upload pass on a fixed interval until
// it is told to stop.
//
// Each cycle runs reporter.RunOnce and then sends a heartbeat, so the
// dashboard sees the machine online even when there is nothing new. With
// Reporter.ScanEnded set, each pass also reads the transcripts that
// changed since the previous pass, so sessions that start and end between
// passes are not missed. The scan window is held in memory: the first pass
// looks back Reporter.ScanLookback, and each later pass starts twice the
// interval before the previous complete pass began. A
// failed cycle backs off exponentially. Only one daemon runs per home
// directory, enforced by a lock on ~/.firekeeper/daemon.lock, and it logs
// to ~/.firekeeper/daemon.log. Logs carry counts and sanitized errors,
// never transcript text.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/otelrecv"
	"github.com/firekeeper-ai/firekeeper/internal/providerdir"
	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/claudecloud"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/codexcloud"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/grokcloud"
)

const (
	// DefaultInterval is the time between passes when Config.Interval is
	// zero.
	DefaultInterval = 15 * time.Second
	// MinInterval is the shortest interval Run accepts.
	MinInterval = 5 * time.Second

	minBackoff = 2 * time.Second
	maxBackoff = 5 * time.Minute

	logMaxBytes = 10 << 20
	logBackups  = 3
)

// ErrLocked means another daemon holds the lock for the same home.
var ErrLocked = errors.New("another firekeeper daemon is already running")

// ErrNoProviders means the reporter config would upload nothing.
var ErrNoProviders = errors.New("no provider enabled; the daemon uploads nothing without one")

// Clock schedules the wait between passes. Tests replace it so backoff can
// be checked without sleeping.
type Clock interface {
	After(time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Config configures Run.
type Config struct {
	// Reporter configures each pass. Its Providers allowlist is the
	// daemon's; Run refuses to start without one. Out and Stop are set by
	// Run.
	Reporter reporter.Config
	// Interval is the time between successful passes. Zero means
	// DefaultInterval.
	Interval time.Duration
	// Dir holds daemon.lock and daemon.log. Empty means
	// ~/.firekeeper, using Reporter.Home when set.
	Dir string
	// Out, when set, also receives every log line.
	Out io.Writer

	// Telemetry, when enabled, also serves the loopback OTLP listener.
	// It is independent of uploading: with no providers the daemon only
	// listens, and it still uploads nothing.
	Telemetry TelemetryConfig

	// ClaudeCloud, when enabled, also imports Claude Code on the web
	// sessions on its own, slower schedule. Off unless the config file
	// turns it on.
	ClaudeCloud CloudConfig

	// CodexCloud does the same for Codex cloud threads.
	CodexCloud CloudConfig

	// GrokCloud does the same for Grok Build cloud agents, with the API key
	// GrokCloudKey.
	GrokCloud    CloudConfig
	GrokCloudKey string

	// UsageLimits, when set, reads each uploaded provider's usage limits
	// every usageLimitsInterval, and the next heartbeat carries them.
	UsageLimits UsageLimitSource

	// RunOnce, Heartbeat, Clock, Rand, and Listen replace the real
	// implementations in tests. Nil means reporter.RunOnce,
	// reporter.Heartbeat, the system clock, math/rand/v2.Float64, and
	// otelrecv.Listen.
	RunOnce   func(context.Context, reporter.Config) (reporter.Summary, error)
	Heartbeat func(context.Context, reporter.Config, reporter.Summary) error
	Clock     Clock
	Rand      func() float64
	Listen    func(context.Context, otelrecv.Options) error
}

// TelemetryConfig is the opt-in loopback receiver. Enabled is false unless
// the config file sets it.
type TelemetryConfig struct {
	Enabled bool
	Port    int
	Path    string
}

// CloudConfig is one opt-in cloud poller.
type CloudConfig struct {
	Enabled bool
	// Interval is the time between cloud passes. Zero means
	// cloudsync.DefaultPollInterval.
	Interval time.Duration
	// Poller replaces the real poller in tests.
	Poller CloudPoller
}

// CloudPoller runs a cloud pass when one is due.
type CloudPoller interface {
	Poll(context.Context) cloudsync.PollResult
}

// Run reports every Interval until ctx is cancelled. Cancelling ctx is a
// graceful stop: the batch in flight finishes and its offset is saved, no
// new batch starts, and Run returns nil. Run returns an error only when it
// cannot start.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Interval == 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Interval < MinInterval {
		return fmt.Errorf("interval must be at least %s", MinInterval)
	}
	for _, cloud := range []struct {
		table string
		CloudConfig
	}{{"claude_cloud", cfg.ClaudeCloud}, {"codex_cloud", cfg.CodexCloud}, {"grok_cloud", cfg.GrokCloud}} {
		if cloud.Enabled && cloud.Interval != 0 && cloud.Interval < cloudsync.MinPollInterval {
			return fmt.Errorf("%s.interval must be at least %s", cloud.table, cloudsync.MinPollInterval)
		}
	}
	if !cfg.Reporter.Uploading() && !cfg.Telemetry.Enabled {
		return ErrNoProviders
	}
	if cfg.RunOnce == nil {
		cfg.RunOnce = reporter.RunOnce
	}
	if cfg.Heartbeat == nil {
		cfg.Heartbeat = reporter.Heartbeat
	}
	if cfg.Clock == nil {
		cfg.Clock = realClock{}
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Float64
	}
	if cfg.Dir == "" {
		home := cfg.Reporter.Home
		if home == "" {
			var err error
			if home, err = os.UserHomeDir(); err != nil {
				return errors.New("find home directory")
			}
		}
		cfg.Dir = filepath.Join(home, ".firekeeper")
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return fmt.Errorf("create daemon directory: %w", cause(err))
	}

	lock, err := acquireLock(filepath.Join(cfg.Dir, "daemon.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()

	logFile, err := openLog(filepath.Join(cfg.Dir, "daemon.log"), logMaxBytes, logBackups)
	if err != nil {
		return err
	}
	defer logFile.Close()
	var w io.Writer = logFile
	if cfg.Out != nil {
		w = io.MultiWriter(logFile, cfg.Out)
	}

	d := &daemon{cfg: cfg, log: log.New(w, "", log.LstdFlags)}
	d.cfg.Reporter.Providers = d.usableProviders(cfg.Reporter.Providers)
	d.cloud = d.newCloudPollers()
	if cfg.UsageLimits != nil {
		d.limits = newLimitsPoller(cfg.UsageLimits, d.cfg.Reporter.Providers, d.log.Printf, d.now)
	}
	listenDone := d.startTelemetry(ctx, w)
	switch {
	case d.cfg.Reporter.Uploading():
		d.loop(ctx)
	case cfg.Reporter.Uploading():
		d.log.Printf("started: no usable upload provider; fix the variables named above and restart")
		<-ctx.Done()
		d.log.Printf("stopped")
	default:
		d.log.Printf("started: telemetry listener only, no upload providers")
		<-ctx.Done()
		d.log.Printf("stopped")
	}
	if listenDone != nil {
		<-listenDone
	}
	return nil
}

// usableProviders is providers without those whose data folder override is
// not an absolute path. Each one dropped is logged once, here; the others,
// and the daemon, keep running.
func (d *daemon) usableProviders(providers []transcript.Provider) []transcript.Provider {
	dirs := providerdir.Lookup{Home: d.home}
	var usable []transcript.Provider
	for _, p := range providers {
		if err := dirs.Check(p); err != nil {
			d.log.Printf("skipping provider %s: %v", p, err)
			continue
		}
		usable = append(usable, p)
	}
	return usable
}

// home is the reporter's home folder, or the user's.
func (d *daemon) home() (string, error) {
	if d.cfg.Reporter.Home != "" {
		return d.cfg.Reporter.Home, nil
	}
	return os.UserHomeDir()
}

func (d *daemon) startTelemetry(ctx context.Context, logOut io.Writer) <-chan struct{} {
	if !d.cfg.Telemetry.Enabled {
		return nil
	}
	listen := d.cfg.Listen
	if listen == nil {
		listen = otelrecv.Listen
	}
	port := d.cfg.Telemetry.Port
	if port == 0 {
		port = 4318
	}
	path := d.cfg.Telemetry.Path
	if path == "" {
		var err error
		path, err = otelrecv.DefaultPath()
		if err != nil {
			d.log.Printf("telemetry listener: %v", err)
			return nil
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := listen(ctx, otelrecv.Options{
			Port: port, Path: path, Stdout: io.Discard, Stderr: logOut, Quiet: true,
		})
		if err != nil && ctx.Err() == nil {
			d.log.Printf("telemetry listener: %v", err)
		}
	}()
	return done
}

type daemon struct {
	cfg         Config
	log         *log.Logger
	lastWarning string
	// scanAfter opens the next pass's scan window. Zero until the first
	// pass sets it from Reporter.ScanLookback.
	scanAfter time.Time
	// cloud holds a poller for each cloud sync that is on.
	cloud []CloudPoller
	// limits reads usage limits; nil when that is off.
	limits *limitsPoller
}

// newCloudPollers returns a poller for each cloud sync that is on and can run.
// They share nothing but the schedule's code: one with an expired login backs
// off alone.
func (d *daemon) newCloudPollers() []CloudPoller {
	var pollers []CloudPoller
	add := func(cc CloudConfig, name, login, statusFile string, build func() (*cloudsync.Poller, error)) {
		if !cc.Enabled {
			return
		}
		if cc.Poller != nil {
			pollers = append(pollers, cc.Poller)
			return
		}
		p, err := build()
		if err != nil {
			// The rest of the daemon runs as usual; the dashboard shows why
			// this sync does not.
			d.log.Printf("%s sync is off: %v", name, err)
			_ = cloudsync.WriteStatus(filepath.Join(d.cfg.Dir, statusFile), cloudsync.Status{LastAttempt: d.now(), Warning: err.Error()})
			return
		}
		d.log.Printf("%s sync: on, every %s, with %s (read-only)", name, p.Interval(), login)
		pollers = append(pollers, p)
	}
	add(d.cfg.ClaudeCloud, "claude cloud", "your Claude Code login", claudecloud.StatusFile, func() (*cloudsync.Poller, error) {
		return claudecloud.NewPoller(claudecloud.PollerConfig{
			Reporter:   d.cfg.Reporter,
			Interval:   d.cfg.ClaudeCloud.Interval,
			Lookback:   d.cfg.Reporter.ScanLookback,
			Dir:        filepath.Join(d.cfg.Dir, "cloud", "claude"),
			StatusPath: filepath.Join(d.cfg.Dir, claudecloud.StatusFile),
			Logf:       d.log.Printf,
			Now:        d.now,
		})
	})
	add(d.cfg.CodexCloud, "codex cloud", "your Codex login", codexcloud.StatusFile, func() (*cloudsync.Poller, error) {
		home := d.cfg.Reporter.Home
		if home == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				return nil, errors.New("find home directory")
			}
			home = h
		}
		return codexcloud.NewPoller(codexcloud.PollerConfig{
			Reporter:    d.cfg.Reporter,
			Interval:    d.cfg.CodexCloud.Interval,
			Lookback:    d.cfg.Reporter.ScanLookback,
			Dir:         d.cfg.Dir,
			Logf:        d.log.Printf,
			Now:         d.now,
			Credentials: func() (codexcloud.Credentials, error) { return codexcloud.LoadCredentials(home) },
		})
	})
	add(d.cfg.GrokCloud, "grok cloud", "your Grok API key", grokcloud.StatusFile, func() (*cloudsync.Poller, error) {
		client, err := grokcloud.NewClient(d.cfg.GrokCloudKey)
		if err != nil {
			return nil, err
		}
		return grokcloud.NewPoller(grokcloud.PollerConfig{
			Reporter: d.cfg.Reporter,
			Interval: d.cfg.GrokCloud.Interval,
			Lookback: d.cfg.Reporter.ScanLookback,
			Dir:      d.cfg.Dir,
			Logf:     d.log.Printf,
			Client:   client,
			Now:      d.now,
		})
	})
	return pollers
}

func (d *daemon) now() time.Time {
	if d.cfg.Reporter.Now != nil {
		return d.cfg.Reporter.Now()
	}
	return time.Now()
}

func (d *daemon) loop(ctx context.Context) {
	providers := make([]string, len(d.cfg.Reporter.Providers))
	for i, p := range d.cfg.Reporter.Providers {
		providers[i] = string(p)
	}
	scan := "off (live sessions only)"
	if d.cfg.Reporter.ScanEnded {
		lookback := d.cfg.Reporter.ScanLookback
		if lookback <= 0 {
			lookback = reporter.DefaultScanLookback
		}
		scan = "lookback " + lookback.String()
	}
	d.log.Printf("started: providers %s, interval %s, transcript scan %s", strings.Join(providers, ","), d.cfg.Interval, scan)
	failures := 0
	for {
		err := d.cycle(ctx)
		for _, cloud := range d.cloud {
			if ctx.Err() == nil {
				cloud.Poll(ctx)
			}
		}
		if ctx.Err() != nil {
			d.log.Printf("stopped")
			return
		}
		wait := d.cfg.Interval
		if err != nil {
			failures++
			wait = backoff(failures, d.cfg.Rand)
			d.log.Printf("pass failed (%d in a row), retrying in %s: %v", failures, wait.Round(time.Millisecond), err)
		} else {
			if failures > 0 {
				d.log.Printf("recovered after %d failed %s", failures, plural(failures, "pass", "passes"))
			}
			failures = 0
		}
		select {
		case <-ctx.Done():
			d.log.Printf("stopped")
			return
		case <-d.cfg.Clock.After(wait):
		}
	}
}

// cycle runs one pass and one heartbeat. The pass runs on a context that
// ctx does not cancel, with ctx.Done as its Stop channel, so a stop request
// lets the batch in flight finish and saves its offset.
//
// The scan window moves forward only after a pass whose scan was complete
// and in which no session failed, so sessions left over by the scan's
// limit or budget, or that failed to upload, are found again next pass.
// The margin of twice the interval covers a transcript written while the
// previous pass was enumerating.
func (d *daemon) cycle(ctx context.Context) error {
	cfg := d.cfg.Reporter
	cfg.Out = nil
	cfg.Stop = ctx.Done()
	start := d.now()
	if cfg.ScanEnded {
		if d.scanAfter.IsZero() {
			lookback := cfg.ScanLookback
			if lookback <= 0 {
				lookback = reporter.DefaultScanLookback
			}
			d.scanAfter = start.Add(-lookback)
		}
		cfg.ScanAfter = d.scanAfter
	}
	summary, err := d.cfg.RunOnce(context.WithoutCancel(ctx), cfg)
	if err != nil {
		return fmt.Errorf("report pass: %w", err)
	}
	if cfg.ScanEnded && summary.Scan.Complete && !summary.Failed() {
		if next := start.Add(-2 * d.cfg.Interval); next.After(d.scanAfter) {
			d.scanAfter = next
		}
	}
	if s := summary.Scan; s.Found > 0 || s.Excluded > 0 {
		d.log.Printf("transcript scan: %d changed %s not running, %d read, %d left for the next pass, %d excluded",
			s.Found, plural(s.Found, "session", "sessions"), s.Read, s.Deferred, s.Excluded)
	}
	warning := ""
	if summary.Warning != nil {
		warning = summary.Warning.Error()
	}
	if warning != d.lastWarning {
		if warning != "" {
			d.log.Printf("discovery warning: %s", warning)
		}
		d.lastWarning = warning
	}

	failed, events, batches, dups := 0, 0, 0, 0
	for _, s := range summary.Sessions {
		if s.Err != nil {
			failed++
			d.log.Printf("%s %s: %v", s.Provider, s.SessionID, s.Err)
		}
		events += s.Events
		batches += s.Batches
		dups += s.Duplicates
	}
	if events > 0 {
		d.log.Printf("uploaded %d events in %d %s (%d duplicates)", events, batches, plural(batches, "batch", "batches"), dups)
	}
	if summary.Stopped || ctx.Err() != nil {
		return nil
	}
	if d.limits != nil {
		summary.UsageLimits = d.limits.poll(ctx)
	}
	if err := d.cfg.Heartbeat(ctx, cfg, summary); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if d.limits != nil {
		d.limits.sent()
	}
	if failed > 0 {
		return fmt.Errorf("%d %s failed", failed, plural(failed, "session", "sessions"))
	}
	return nil
}

// backoff is the wait after the nth consecutive failure: 2s doubling to
// 5m, shortened by up to a quarter at random so restarted daemons spread
// out, and never under 2s.
func backoff(n int, random func() float64) time.Duration {
	d := maxBackoff
	if n < 20 {
		d = min(minBackoff<<(n-1), maxBackoff)
	}
	d -= time.Duration(random() * float64(d) / 4)
	return max(d, minBackoff)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// cause drops the path from filesystem errors so messages stay free of
// machine-specific locations.
func cause(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Err
	}
	return err
}
