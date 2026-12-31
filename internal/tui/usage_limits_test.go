package tui

import (
	"context"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/claudelimits"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

func TestReadUsageLimit(t *testing.T) {
	original := claudeLimitsSource
	t.Cleanup(func() { claudeLimitsSource = original })
	reset := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name     string
		limits   claudelimits.Limits
		on       bool
		err      error
		ok, fail bool
	}{
		{name: "limits", on: true, ok: true, limits: claudelimits.Limits{SevenDay: &claudelimits.Window{UsedPercent: 41, ResetsAt: reset}, SubscriptionTag: "max"}},
		{name: "turned off"},
		{name: "not signed in", on: true, err: claudelimits.ErrNoToken},
		{name: "rate limited", on: true, err: claudelimits.ErrRateLimited, fail: true},
		{name: "expired", on: true, err: claudelimits.ErrTokenExpired, fail: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claudeLimitsSource = func() (claudelimits.Limits, bool, error) { return tt.limits, tt.on, tt.err }
			got, ok, err := ReadUsageLimit(context.Background(), transcript.ProviderClaude)
			if ok != tt.ok || (err != nil) != tt.fail {
				t.Fatalf("ok = %v, err = %v", ok, err)
			}
			if ok && (got.Plan != "max" || len(got.Windows) != 1 || got.Windows[0].Label != "Weekly" ||
				got.Windows[0].WindowMinutes != 10080 || !got.Windows[0].ResetsAt.Equal(reset)) {
				t.Fatalf("limit = %+v", got)
			}
		})
	}
	if _, ok, err := ReadUsageLimit(context.Background(), transcript.ProviderKimi); ok || err != nil {
		t.Fatalf("kimi: ok = %v, err = %v", ok, err)
	}
}
