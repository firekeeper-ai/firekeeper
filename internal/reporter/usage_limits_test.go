package reporter

import (
	"context"
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/testenv/fakeapi"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/pkg/contract"
)

func TestHeartbeatSendsBoundedLimitsOfAllowedProviders(t *testing.T) {
	api := fakeapi.New()
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	reset := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	many := make([]UsageWindow, contract.MaxUsageWindows+4)
	for i := range many {
		many[i] = UsageWindow{Label: strings.Repeat("é", 200), UsedPercent: 1}
	}
	cfg := Config{Server: srv.URL, Home: t.TempDir(), Providers: []transcript.Provider{transcript.ProviderClaude, transcript.ProviderCodex, transcript.ProviderCopilot}}
	err := Heartbeat(context.Background(), cfg, Summary{MachineID: "m1", UsageLimits: []UsageLimit{
		{Provider: transcript.ProviderClaude, Plan: "max", Windows: []UsageWindow{
			{Label: " ", UsedPercent: 1}, {Label: "Bad", UsedPercent: -1}, {Label: "Bad", UsedPercent: math.NaN()}, {Label: "Bad", UsedPercent: math.Inf(1)},
			{Label: "Weekly", UsedPercent: 41, WindowMinutes: 10080, ResetsAt: &reset},
		}},
		{Provider: transcript.ProviderCodex, Windows: many},
		{Provider: transcript.ProviderCopilot},
		{Provider: transcript.ProviderKimi, Windows: []UsageWindow{{Label: "Weekly"}}}, // not allowlisted
	}})
	if err != nil {
		t.Fatal(err)
	}
	claude, _ := api.UsageLimit("m1", transcript.ProviderClaude)
	if claude.Plan != "max" || len(claude.Windows) != 1 || *claude.Windows[0].UsedPercent != 41 || !claude.Windows[0].ResetsAt.Equal(reset) {
		t.Errorf("claude = %+v", claude)
	}
	if codex, _ := api.UsageLimit("m1", transcript.ProviderCodex); len(codex.Windows) != contract.MaxUsageWindows {
		t.Errorf("codex has %d windows", len(codex.Windows))
	}
	for _, p := range []transcript.Provider{transcript.ProviderCopilot, transcript.ProviderKimi} {
		if l, ok := api.UsageLimit("m1", p); ok {
			t.Errorf("%s was sent: %+v", p, l)
		}
	}
}
