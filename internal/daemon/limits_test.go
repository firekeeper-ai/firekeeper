package daemon

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// settle waits for the read in progress to hand over its result.
func settle(t *testing.T, l *limitsPoller) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); len(l.results) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the read did not finish")
		}
	}
}

func TestLimitsPollerReadsOnScheduleAndKeepsUnsent(t *testing.T) {
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	reads := make(chan transcript.Provider, 100)
	var logs []string
	fail := errors.New("Rate limited")
	l := newLimitsPoller(func(_ context.Context, p transcript.Provider) (reporter.UsageLimit, bool, error) {
		reads <- p
		switch p {
		case transcript.ProviderClaude:
			return reporter.UsageLimit{Provider: p}, true, nil
		case transcript.ProviderCodex:
			return reporter.UsageLimit{}, false, fail
		}
		return reporter.UsageLimit{}, false, nil
	}, []transcript.Provider{transcript.ProviderClaude, transcript.ProviderCodex, transcript.ProviderKimi},
		func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }, func() time.Time { return now })

	ctx := context.Background()
	if got := l.poll(ctx); got != nil {
		t.Fatalf("first poll waited for the read: %v", got)
	}
	settle(t, l)
	// Delivered on every heartbeat until one succeeds, then not again.
	for range 2 {
		if got := l.poll(ctx); len(got) != 1 || got[0].Provider != transcript.ProviderClaude {
			t.Fatalf("limits = %+v", got)
		}
	}
	l.sent()
	if got := l.poll(ctx); got != nil {
		t.Fatalf("sent limits came back: %+v", got)
	}
	if len(reads) != 3 {
		t.Fatalf("%d reads before the interval, want one per provider", len(reads))
	}

	now = now.Add(usageLimitsInterval)
	l.poll(ctx)
	settle(t, l)
	if got := l.poll(ctx); len(got) != 1 || len(reads) != 6 {
		t.Fatalf("limits = %+v after %d reads", got, len(reads))
	}
	if len(logs) != 1 || logs[0] != "usage limits: codex: Rate limited" {
		t.Fatalf("logs = %q, want a lasting problem once", logs)
	}
}

func TestDaemonSendsUsageLimitsWithHeartbeat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got []reporter.UsageLimit
	err := Run(ctx, Config{
		Reporter: uploading(), Dir: t.TempDir(), Clock: tickClock{},
		UsageLimits: func(_ context.Context, p transcript.Provider) (reporter.UsageLimit, bool, error) {
			return reporter.UsageLimit{Provider: p, Plan: "pro"}, true, nil
		},
		RunOnce: func(context.Context, reporter.Config) (reporter.Summary, error) { return reporter.Summary{}, nil },
		Heartbeat: func(_ context.Context, _ reporter.Config, s reporter.Summary) error {
			if len(s.UsageLimits) > 0 {
				got = s.UsageLimits
				cancel()
			}
			return nil
		},
	})
	if err != nil || len(got) != 1 || got[0].Provider != transcript.ProviderCodex || got[0].Plan != "pro" {
		t.Fatalf("err = %v, limits = %+v", err, got)
	}
}

// tickClock waits a moment instead of the interval, so the read can finish.
type tickClock struct{}

func (tickClock) After(time.Duration) <-chan time.Time { return time.After(time.Millisecond) }
