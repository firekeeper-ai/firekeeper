package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/turns"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

// Keep only a short history, in transcript order. A recorded edit is an
// attempt, not evidence of a successful write or a Git working tree change.
type sessionActivity struct {
	tools []string
	files []string
}

func (a *sessionActivity) observe(e event.Event) {
	if e.ToolName != nil && e.Role != event.RoleToolResult {
		name := sanitizeProcessCommand(*e.ToolName)
		if e.TS != nil {
			name = e.TS.Local().Format("15:04:05") + "  " + name
		}
		a.tools = append(a.tools, name)
		if len(a.tools) > 6 {
			a.tools = a.tools[1:]
		}
	}
	for _, path := range event.TouchedFiles(e) {
		path = sanitizeProcessCommand(path)
		if i := slices.Index(a.files, path); i >= 0 {
			a.files = slices.Delete(a.files, i, i+1)
		}
		a.files = append(a.files, path)
		if len(a.files) > 10 {
			a.files = a.files[1:]
		}
	}
}

// turnsLabel is the session's model responses, or a dash when its provider
// does not record them.
func turnsLabel(a turns.Activity) string {
	n, ok := a.Turns()
	if !ok {
		return "—"
	}
	return strconv.Itoa(n)
}

// agentTimeLabel is the session's agent time, or a dash when its transcript
// has no timestamps to measure it by.
func agentTimeLabel(a turns.Activity) string {
	d, ok := a.AgentTime()
	switch {
	case !ok:
		return "—"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// activitySummary is the one-line form shown on the chat view.
func activitySummary(a turns.Activity) string {
	return fmt.Sprintf("turns %s · tool calls %s · agent time %s", turnsLabel(a), strconv.Itoa(a.ToolCalls), agentTimeLabel(a))
}

func (m model) detailLines(width int) []string {
	c := m.chat
	var lines []string
	heading := func(title string) {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, dashPaint(title, dashBlue, true))
	}
	field := func(label, value string) {
		if value == "" {
			return
		}
		prefix := min(11, width/2)
		for i, part := range chatWrap(sanitizeProcessCommand(value), width-prefix) {
			if i > 0 {
				label = ""
			}
			lines = append(lines, dashPaint(dashCell(label, prefix, false), usageMutedColor, false)+dashPaint(part, usageTextColor, false))
		}
	}
	// The cursor can move to a different runtime after a poll. Never mix its
	// metadata with the transcript we opened.
	group, info, ok := m.selectedSession()
	if !ok || group.root.pid != c.rootPID || group.provider != c.provider || info.id != c.meta.ID {
		heading("Runtime no longer selected or running")
		field("Title", c.meta.Name)
		field("Directory", c.meta.CWD)
	} else {
		heading(toolLabel(c.provider) + "  ·  " + info.state.String())
		field("Title", info.name)
		field("Directory", info.cwd)
		field("Branch", info.gitBranch)
		field("Model", sessionModelLabel(info))
		field("Tokens", formatTokenCount(sessionTokenTotal(info))+"  "+ansi.Strip(dashTokenBreakdownText(info.tokens)))
		field("", info.undercountWarning)
		field("Updated", formatSessionTime(info.updatedAt))
		field("Runtime", fmt.Sprintf("PID %d  ·  %s  ·  up %s", group.root.pid, displayTTY(group.root.tty), emptyFallback(group.root.elapsed, "—")))
	}
	field("Session", c.meta.ID)
	if !c.loadedAt.IsZero() {
		heading("Activity")
		field("Prompts", strconv.Itoa(c.counts.Prompts))
		field("Turns", turnsLabel(c.counts))
		field("Tool calls", strconv.Itoa(c.counts.ToolCalls))
		field("Agent time", agentTimeLabel(c.counts))
	}
	heading("Recent tools")
	switch {
	case c.err != "":
		field("", "Transcript unavailable. Press r to retry.")
	case c.loading && c.loadedAt.IsZero():
		field("", "Reading transcript…")
	case len(c.activity.tools) == 0:
		field("", "No tool calls recorded.")
	}
	recent := func(list []string) {
		for i := len(list) - 1; i >= 0; i-- {
			for _, part := range strings.Split(ansi.Wrap(list[i], max(1, width-2), ""), "\n") {
				lines = append(lines, dashPaint("  "+part, usageTextColor, false))
			}
		}
	}
	recent(c.activity.tools)
	if len(c.activity.files) > 0 {
		heading("Recent edit targets")
		recent(c.activity.files)
	}
	return lines
}
