package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/claudecloud"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

type countingPoller struct{ polls int }

func (p *countingPoller) Poll(context.Context) cloudsync.PollResult {
	p.polls++
	return cloudsync.PollResult{Ran: true}
}

func runCycles(t *testing.T, cfg Config, cycles int) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	cfg.Dir = dir
	cfg.Clock = &fakeClock{limit: cycles, cancel: cancel}
	cfg.Rand = func() float64 { return 0 }
	cfg.RunOnce = func(context.Context, reporter.Config) (reporter.Summary, error) { return reporter.Summary{}, nil }
	cfg.Heartbeat = func(context.Context, reporter.Config, reporter.Summary) error { return nil }
	if err := Run(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "daemon.log"))
	return string(log)
}

func TestClaudeCloudIsOffByDefault(t *testing.T) {
	poller := &countingPoller{}
	cfg := Config{Reporter: uploading()}
	cfg.ClaudeCloud.Poller = poller // not Enabled: must never be used
	log := runCycles(t, cfg, 3)
	if poller.polls != 0 || strings.Contains(log, "claude cloud") {
		t.Fatalf("polls = %d, log = %q", poller.polls, log)
	}
}

func TestClaudeCloudPollsEachCycleWhenEnabled(t *testing.T) {
	poller := &countingPoller{}
	cfg := Config{Reporter: uploading(), ClaudeCloud: CloudConfig{Enabled: true, Poller: poller}}
	runCycles(t, cfg, 3)
	if poller.polls != 3 {
		t.Fatalf("polls = %d, want one due-check per cycle", poller.polls)
	}
}

func TestClaudeCloudNeedsClaudeInProviders(t *testing.T) {
	cfg := Config{Reporter: uploading(), ClaudeCloud: CloudConfig{Enabled: true}}
	cfg.Reporter.Home = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	cfg.Dir = dir
	cfg.Clock = &fakeClock{limit: 2, cancel: cancel}
	cfg.RunOnce = func(context.Context, reporter.Config) (reporter.Summary, error) { return reporter.Summary{}, nil }
	cfg.Heartbeat = func(context.Context, reporter.Config, reporter.Summary) error { return nil }
	if err := Run(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "daemon.log"))
	if !strings.Contains(string(log), "claude cloud sync is off") {
		t.Fatalf("log = %q", log)
	}
	status, ok := cloudsync.ReadStatus(filepath.Join(dir, claudecloud.StatusFile))
	if !ok || !strings.Contains(status.Warning, "not in providers") {
		t.Fatalf("status = %+v", status)
	}
}

func TestClaudeCloudRealPollerDoesNothingWithoutLogin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("the real poller would read the macOS keychain")
	}
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "no-claude"))
	cfg := Config{Reporter: reporter.Config{Server: "http://127.0.0.1:1", Home: home,
		Providers: []transcript.Provider{transcript.ProviderClaude}},
		ClaudeCloud: CloudConfig{Enabled: true, Interval: 10 * time.Minute}}
	log := runCycles(t, cfg, 2)
	if !strings.Contains(log, "claude cloud sync: on, every 10m0s") || !strings.Contains(log, "no Claude Code login found") {
		t.Fatalf("log = %q", log)
	}
	if strings.Count(log, "claude cloud sync failed") != 1 {
		t.Fatalf("the failure must be tried once per interval, not every cycle: %q", log)
	}
}

func TestClaudeCloudIntervalMinimum(t *testing.T) {
	err := Run(context.Background(), Config{Reporter: uploading(), Dir: t.TempDir(),
		ClaudeCloud: CloudConfig{Enabled: true, Interval: time.Minute}})
	if err == nil || !strings.Contains(err.Error(), "claude_cloud.interval") {
		t.Fatalf("err = %v", err)
	}
}

func TestCloudSyncsRunSideBySide(t *testing.T) {
	claude, codex := &countingPoller{}, &countingPoller{}
	runCycles(t, Config{Reporter: uploading(), ClaudeCloud: CloudConfig{Enabled: true, Poller: claude}, CodexCloud: CloudConfig{Enabled: true, Poller: codex}}, 2)
	if claude.polls != 2 || codex.polls != 2 {
		t.Fatalf("polls = %d, %d", claude.polls, codex.polls)
	}
	err := Run(context.Background(), Config{Reporter: uploading(), Dir: t.TempDir(), CodexCloud: CloudConfig{Enabled: true, Interval: time.Minute}})
	if err == nil || !strings.Contains(err.Error(), "codex_cloud.interval") {
		t.Fatalf("err = %v", err)
	}
}

func TestCodexCloudRealPollerDoesNothingWithoutLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, "no-codex"))
	log := runCycles(t, Config{Reporter: reporter.Config{Server: "http://127.0.0.1:1", Home: home,
		Providers: []transcript.Provider{transcript.ProviderCodex}}, CodexCloud: CloudConfig{Enabled: true}}, 2)
	if !strings.Contains(log, "codex cloud sync: on, every 15m0s") || strings.Count(log, "no Codex login file found") != 1 {
		t.Fatalf("log = %q", log)
	}
}

func TestGrokCloudRealPollerNeedsAKey(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Reporter: reporter.Config{Server: "http://127.0.0.1:1", Home: t.TempDir(),
		Providers: []transcript.Provider{transcript.ProviderGrok}}, Dir: dir, GrokCloud: CloudConfig{Enabled: true}}
	if log := runCycles(t, cfg, 2); strings.Count(log, "grok cloud sync is off: grokcloud: no API key") != 1 {
		t.Fatalf("log = %q", log)
	}
}
