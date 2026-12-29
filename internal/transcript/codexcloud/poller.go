package codexcloud

import (
	"context"
	"path/filepath"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// StatusFile is the status file name inside ~/.firekeeper.
const StatusFile = "codex-cloud-status.json"

// CacheDir is where cloud threads are cached, given ~/.firekeeper:
// Firekeeper's own directory, never the Codex one.
func CacheDir(firekeeperDir string) string {
	return filepath.Join(firekeeperDir, "cloud", "codex")
}

// PollerConfig configures the daemon's poller.
type PollerConfig struct {
	// Reporter is the daemon's reporter config.
	Reporter reporter.Config
	// Interval is the time between successful passes; zero means
	// cloudsync.DefaultPollInterval. Lookback opens the first window.
	Interval, Lookback time.Duration
	// Dir is ~/.firekeeper, which holds the cache and the status file.
	Dir string
	// Logf receives log lines.
	Logf func(format string, args ...any)

	// Credentials loads the login for one pass.
	Credentials func() (Credentials, error)
	// NewClient and Now replace NewClient and time.Now in tests.
	NewClient func(Credentials) *Client
	Now       func() time.Time
}

// NewPoller returns the daemon's poller for Codex cloud threads.
func NewPoller(cfg PollerConfig) (*cloudsync.Poller, error) {
	if cfg.NewClient == nil {
		cfg.NewClient = NewClient
	}
	dir := CacheDir(cfg.Dir)
	return cloudsync.NewPoller(cloudsync.Config{
		Name:     "codex cloud",
		Provider: transcript.ProviderCodex,
		Source:   &Source{Dir: dir},
		Sync: func(ctx context.Context, req cloudsync.Request) (cloudsync.Result, error) {
			creds, err := cfg.Credentials()
			if err != nil {
				return cloudsync.Result{}, err
			}
			return Sync(ctx, cfg.NewClient(creds), SyncOptions{Dir: dir, After: req.After, MaxFetch: req.MaxFetch})
		},
		RetryAfter: RetryAfter,
		Reporter:   cfg.Reporter,
		Interval:   cfg.Interval,
		Lookback:   cfg.Lookback,
		StatusPath: filepath.Join(cfg.Dir, StatusFile),
		Logf:       cfg.Logf,
		Now:        cfg.Now,
	})
}
