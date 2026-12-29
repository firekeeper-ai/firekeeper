package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/firekeeper-ai/firekeeper/internal/config"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/internal/turns"
)

// sessionSummary is one session's totals. The count fields have the names and
// meaning of the dashboard server's GET /v1/sessions/{uid}/activity.
type sessionSummary struct {
	SessionID      string              `json:"session_id"`
	Provider       transcript.Provider `json:"provider"`
	Project        string              `json:"project"`
	Title          string              `json:"title"`
	Model          string              `json:"model"`
	StartedAt      *time.Time          `json:"started_at"`
	LastActivityAt *time.Time          `json:"last_activity_at"`
	Prompts        int                 `json:"prompts"`
	Turns          *int                `json:"turns"`
	ToolCalls      int                 `json:"tool_calls"`
	AgentSeconds   *float64            `json:"agent_seconds"`
	Tokens         turns.Tokens        `json:"tokens"`

	activity turns.Activity
}

func runSummary(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("firekeeper summary", flag.ContinueOnError)
	fs.SetOutput(stderr)
	providerName := fs.String("provider", "", "provider to search (codex, claude, copilot, kimi, opencode, gemini, cursor)")
	asJSON := fs.Bool("json", false, "print the totals as JSON")
	if err := fs.Parse(flagsBeforePositionals(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	id := strings.TrimSpace(fs.Arg(0))
	if fs.NArg() != 1 || id == "" {
		fmt.Fprintln(stderr, "firekeeper summary: one session id is required (firekeeper recent lists them)")
		return 2
	}
	providers := reader.Registered()
	if strings.TrimSpace(*providerName) != "" {
		provider, err := config.ParseProvider(*providerName)
		if err != nil {
			fmt.Fprintf(stderr, "firekeeper summary: %v\n", err)
			return 2
		}
		providers = []transcript.Provider{provider}
	}
	c, err := loadConfig(configFlags{})
	if err != nil {
		fmt.Fprintf(stderr, "firekeeper summary: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	meta, provider, err := findTranscriptSession(ctx, id, providers, time.Time{}, c.Exclude)
	if err != nil {
		if ctx.Err() != nil {
			fmt.Fprintln(stderr, "firekeeper summary: interrupted")
		} else {
			fmt.Fprintf(stderr, "firekeeper summary: %v\n", err)
		}
		return 1
	}
	events, err := readTranscriptEvents(provider, meta)
	if err != nil {
		fmt.Fprintf(stderr, "firekeeper summary: %v\n", err)
		return 1
	}
	summary := summarize(provider, meta, events)
	if *asJSON {
		err = json.NewEncoder(stdout).Encode(summary)
	} else {
		err = summary.print(stdout)
	}
	if err != nil {
		fmt.Fprintf(stderr, "firekeeper summary: write output: %v\n", err)
		return 1
	}
	return 0
}

func summarize(provider transcript.Provider, meta session.Meta, events []transcript.Event) sessionSummary {
	out := sessionSummary{
		SessionID: meta.ID, Provider: provider, Project: meta.Project,
		Title: cmp.Or(meta.Title, meta.Name), Model: meta.Model,
		StartedAt: meta.StartedAt, LastActivityAt: meta.LastActivityAt,
	}
	if out.Project == "" {
		out.Project = reader.ProjectName(meta.CWD)
	}
	lastModel := ""
	for _, e := range events {
		out.activity.Observe(e)
		out.Tokens.Input += max(e.Tokens.Input, 0)
		out.Tokens.Output += max(e.Tokens.Output, 0)
		out.Tokens.CacheRead += max(e.Tokens.CacheRead, 0)
		out.Tokens.CacheWrite += max(e.Tokens.CacheWrite, 0)
		if e.Model != nil && *e.Model != "" {
			lastModel = *e.Model
		}
	}
	out.Model = cmp.Or(out.Model, lastModel)
	out.Prompts, out.ToolCalls = out.activity.Prompts, out.activity.ToolCalls
	if n, ok := out.activity.Turns(); ok {
		out.Turns = &n
	}
	if d, ok := out.activity.AgentTime(); ok {
		secs := d.Seconds()
		out.AgentSeconds = &secs
	}
	return out
}

func (s sessionSummary) print(w io.Writer) error {
	tokens := "—"
	if t := s.Tokens; t != (turns.Tokens{}) {
		tokens = fmt.Sprintf("%d in, %d out, %d cache read, %d cache write", t.Input, t.Output, t.CacheRead, t.CacheWrite)
	}
	local := func(ts *time.Time) string {
		if ts == nil {
			return ""
		}
		return ts.Local().Format("2006-01-02 15:04:05")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, row := range [][2]string{
		{"Session", s.SessionID},
		{"Title", s.Title},
		{"Provider", session.ToolName(s.Provider)},
		{"Model", s.Model},
		{"Project", s.Project},
		{"Started", local(s.StartedAt)},
		{"Updated", local(s.LastActivityAt)},
		{"Prompts", strconv.Itoa(s.Prompts)},
		{"Turns", s.activity.TurnsText()},
		{"Tool calls", strconv.Itoa(s.ToolCalls)},
		{"Agent time", s.activity.AgentTimeText()},
		{"Tokens", tokens},
	} {
		if row[1] != "" {
			fmt.Fprintf(tw, "%s\t%s\n", row[0], printable(row[1]))
		}
	}
	return tw.Flush()
}

// printable drops control characters, so a session's title cannot move the
// cursor or recolor the terminal.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, text)
}
