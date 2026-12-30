package grokcloud

import (
	"context"
	"path/filepath"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// StatusFile is the status file name inside ~/.firekeeper.
const StatusFile = "grok-cloud-status.json"

// CacheDir is where cloud agents are cached, given ~/.firekeeper.
func CacheDir(firekeeperDir string) string {
	return filepath.Join(firekeeperDir, "cloud", "grok")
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
	// Client reads the API.
	Client *Client
	// Now replaces time.Now in tests.
	Now func() time.Time
}

// NewPoller returns the daemon's poller for Grok Build cloud agents.
func NewPoller(cfg PollerConfig) (*cloudsync.Poller, error) {
	dir := CacheDir(cfg.Dir)
	return cloudsync.NewPoller(cloudsync.Config{
		Name:     "grok cloud",
		Provider: transcript.ProviderGrok,
		Source:   &Source{Dir: dir, StatePath: filepath.Join(cfg.Dir, "state.json")},
		Sync: func(ctx context.Context, req cloudsync.Request) (cloudsync.Result, error) {
			return Sync(ctx, cfg.Client, SyncOptions{Dir: dir, After: req.After, MaxFetch: req.MaxFetch, Now: req.Now})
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
