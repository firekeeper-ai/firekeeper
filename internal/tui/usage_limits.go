package tui

import (
	"context"
	"errors"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// ReadUsageLimit reads one provider's quota windows for the daemon, with the
// same request `firekeeper usage` makes. main installs it. Providers without
// a quota source report nothing.
func ReadUsageLimit(_ context.Context, p transcript.Provider) (reporter.UsageLimit, bool, error) {
	var report ProviderUsageReport
	switch p {
	case transcript.ProviderClaude:
		report = claudeUsageReport(claudeLimitsSource())
	case transcript.ProviderCodex:
		report = codexUsageReport(fetchCodexAccount())
	case transcript.ProviderCopilot:
		report = copilotUsageReport(fetchCopilotPlan())
	default:
		return reporter.UsageLimit{}, false, nil
	}
	return usageLimit(p, report)
}

// usageLimit turns a provider's usage report into what a heartbeat carries.
func usageLimit(p transcript.Provider, report ProviderUsageReport) (reporter.UsageLimit, bool, error) {
	switch report.Status {
	case usageStatusOK:
	case usageStatusUnavailable, usageStatusRateLimited:
		return reporter.UsageLimit{}, false, errors.New(report.Message)
	default: // disabled, not signed in, or no quota: nothing to report
		return reporter.UsageLimit{}, false, nil
	}
	limit := reporter.UsageLimit{Provider: p, Plan: report.Plan}
	for _, w := range report.Windows {
		limit.Windows = append(limit.Windows, reporter.UsageWindow(w))
	}
	return limit, len(limit.Windows) > 0, nil
}
