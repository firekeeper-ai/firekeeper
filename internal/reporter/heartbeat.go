package reporter

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/pkg/contract"
)

type heartbeatSession struct {
	SessionID      string     `json:"session_id"`
	State          string     `json:"state"`
	LastActivityAt *time.Time `json:"last_activity_at"`
}

type heartbeatRequest struct {
	Machine  machine            `json:"machine"`
	Sessions []heartbeatSession `json:"sessions"`
	// UsageLimits is left out when there is nothing new, and a server that
	// does not know it ignores it.
	UsageLimits []UsageLimit `json:"usage_limits,omitempty"`
}

// UsageLimit is what one provider says about the user's plan: how much of
// each quota window is used and when it resets. It never holds a credential.
type UsageLimit struct {
	Provider transcript.Provider `json:"provider"`
	Plan     string              `json:"plan,omitempty"`
	Windows  []UsageWindow       `json:"windows"`
}

// UsageWindow is one quota window. WindowMinutes is 0 when the provider does
// not say how long it is, and ResetsAt nil when it does not say when it ends.
type UsageWindow struct {
	Label         string     `json:"label"`
	UsedPercent   float64    `json:"used_percent"`
	WindowMinutes int64      `json:"window_minutes,omitempty"`
	Detail        string     `json:"detail,omitempty"`
	ResetsAt      *time.Time `json:"resets_at"`
}

// bounded cuts l to what docs/api.md lets a heartbeat carry, so that odd
// provider data can never make a server refuse the heartbeat. It reports
// false when nothing is left to send.
func (l UsageLimit) bounded() (UsageLimit, bool) {
	l.Plan = clip(l.Plan)
	windows := make([]UsageWindow, 0, len(l.Windows))
	for _, w := range l.Windows {
		w.Label, w.Detail = clip(w.Label), clip(w.Detail)
		if w.Label == "" || !(w.UsedPercent >= 0) || math.IsInf(w.UsedPercent, 0) || w.WindowMinutes < 0 {
			continue
		}
		if len(windows) == contract.MaxUsageWindows {
			break
		}
		windows = append(windows, w)
	}
	l.Windows = windows
	return l, l.Provider.Valid() && len(windows) > 0
}

// clip shortens s to contract.MaxUsageTextLen bytes without splitting a rune.
func clip(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	for len(s) > contract.MaxUsageTextLen {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// Heartbeat sends POST /v1/heartbeat for the sessions a pass read, marking
// the machine online even when there were no new events. It sends nothing
// when cfg cannot upload. Sessions the pass skipped (a provider not
// allowlisted, an ignored directory) are left out, so a heartbeat reveals
// no more than an upload would. summary.UsageLimits goes along, for
// allowlisted providers only.
func Heartbeat(ctx context.Context, cfg Config, summary Summary) error {
	if !cfg.Uploading() {
		return nil
	}
	r, err := newRun(ctx, cfg)
	if err != nil {
		return err
	}
	id := summary.MachineID
	if id == "" {
		if id, err = session.MachineID(r.home); err != nil {
			return err
		}
	}
	m := r.machine
	m.ID = id
	req := heartbeatRequest{Machine: m, Sessions: []heartbeatSession{}}
	for _, s := range summary.Sessions {
		if s.Skipped != "" || s.SessionID == "" || s.State == "" {
			continue
		}
		req.Sessions = append(req.Sessions, heartbeatSession{SessionID: s.SessionID, State: s.State, LastActivityAt: s.LastActivityAt})
	}
	for _, l := range summary.UsageLimits {
		if l, ok := l.bounded(); ok && slices.Contains(cfg.Providers, l.Provider) {
			req.UsageLimits = append(req.UsageLimits, l)
		}
	}
	_, err = r.postJSON(ctx, "/v1/heartbeat", "heartbeat", req)
	return err
}
