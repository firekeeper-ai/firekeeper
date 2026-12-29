package claudecloud

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// PollerConfig configures a Poller.
type PollerConfig struct {
	// Reporter is the daemon's reporter config. The poller copies it for
	// its own passes, limited to provider claude and the cloud cache.
	Reporter reporter.Config
	// Interval is the time between successful passes. Zero means
	// DefaultPollInterval; less than MinPollInterval is an error.
	Interval time.Duration
	// Lookback opens the window on the first pass: sessions last updated
	// before it are left to `backfill --claude-cloud`. Zero means
	// reporter.DefaultScanLookback.
	Lookback time.Duration
	// Dir is the cache directory. Empty means ~/.firekeeper/cloud/claude.
	Dir string
	// StatusPath receives the outcome of each pass for the dashboard.
	// Empty means ~/.firekeeper/claude-cloud-status.json.
	StatusPath string
	// MaxFetch caps downloads per pass. Zero means DefaultMaxFetch.
	MaxFetch int
	// Logf receives log lines. Nil discards them.
	Logf func(format string, args ...any)

	// Credentials, BaseURL, HTTP, RunOnce, and Now replace the real
	// implementations in tests. Nil or empty means LoadCredentials on the
	// home directory, DefaultBaseURL, a client that never follows
	// redirects, reporter.RunOnce, and time.Now.
	Credentials func(context.Context) (Credentials, error)
	BaseURL     string
	HTTP        *http.Client
	RunOnce     func(context.Context, reporter.Config) (reporter.Summary, error)
	Now         func() time.Time
}

// StatusFile is the default status file name inside ~/.firekeeper.
const StatusFile = "claude-cloud-status.json"

// NewPoller returns the daemon's poller for Claude cloud sessions, whose
// first pass is due at once.
func NewPoller(cfg PollerConfig) (*cloudsync.Poller, error) {
	if cfg.Dir == "" || cfg.StatusPath == "" || cfg.Credentials == nil {
		home := cfg.Reporter.Home
		if home == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				return nil, errors.New("find home directory")
			}
			home = h
		}
		if cfg.Dir == "" {
			cfg.Dir = filepath.Join(home, ".firekeeper", "cloud", "claude")
		}
		if cfg.StatusPath == "" {
			cfg.StatusPath = filepath.Join(home, ".firekeeper", StatusFile)
		}
		if cfg.Credentials == nil {
			cfg.Credentials = func(ctx context.Context) (Credentials, error) { return LoadCredentials(ctx, home) }
		}
	}
	// checks spreads the requests for project sessions over passes.
	var checks projectChecks
	return cloudsync.NewPoller(cloudsync.Config{
		Name:     "claude cloud",
		Provider: transcript.ProviderClaude,
		Source:   &Source{Dir: cfg.Dir},
		Sync: func(ctx context.Context, req cloudsync.Request) (SyncResult, error) {
			creds, err := cfg.Credentials(ctx)
			if err != nil {
				return SyncResult{}, err
			}
			client := NewClient(creds)
			client.BaseURL, client.HTTP = cfg.BaseURL, cfg.HTTP
			checks.now = req.Now
			return Sync(ctx, client, SyncOptions{Dir: cfg.Dir, After: req.After, MaxFetch: req.MaxFetch, Projects: true, checks: &checks})
		},
		RetryAfter: RetryAfter,
		Reporter:   cfg.Reporter,
		Interval:   cfg.Interval,
		Lookback:   cfg.Lookback,
		StatusPath: cfg.StatusPath,
		MaxFetch:   cfg.MaxFetch,
		Logf:       cfg.Logf,
		RunOnce:    cfg.RunOnce,
		Now:        cfg.Now,
	})
}
