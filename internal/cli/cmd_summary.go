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
	"unicode/utf8"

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
	StartedAt      *time.Time          `json:"started_at"`
	LastActivityAt *time.Time          `json:"last_activity_at"`
	Prompts        int                 `json:"prompts"`
	Turns          *int                `json:"turns"`
	ToolCalls      int                 `json:"tool_calls"`
	AgentSeconds   *float64            `json:"agent_seconds"`
	Tokens         turns.Tokens        `json:"tokens"`
	// Models splits the counts by model, in order of first use.
	Models []modelSummary `json:"models"`

	activity turns.Activity
}

// modelSummary is one model's share of a session. Prompts have no model.
type modelSummary struct {
	// Model is empty for usage logged without one, such as the run total
	// Copilot CLI writes for several models.
	Model        string       `json:"model"`
	Turns        *int         `json:"turns"`
	ToolCalls    int          `json:"tool_calls"`
	AgentSeconds *float64     `json:"agent_seconds"`
	Tokens       turns.Tokens `json:"tokens"`

	turns     int
	agentTime time.Duration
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
		Title:     cmp.Or(meta.Title, meta.Name),
		StartedAt: meta.StartedAt, LastActivityAt: meta.LastActivityAt,
	}
	if out.Project == "" {
		out.Project = reader.ProjectName(meta.CWD)
	}
	out.Models = out.observe(events, meta.Model)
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

// observe counts events into s and returns each model's share, so the shares
// add up to the totals. A record without a model, such as a tool result,
// belongs to the model that last replied or called a tool, but tokens are
// never guessed. fallback names the model when no event does.
func (s *sessionSummary) observe(events []transcript.Event, fallback string) []modelSummary {
	models := []modelSummary{}
	share := func(name string) *modelSummary {
		for i := range models {
			if models[i].Model == name {
				return &models[i]
			}
		}
		models = append(models, modelSummary{Model: name})
		return &models[len(models)-1]
	}
	current, named := "", false
	for _, e := range events {
		model := ""
		if e.Model != nil {
			model = *e.Model
		}
		named = named || model != ""
		// Subagent records are meta and do not change the main model.
		if model != "" && (e.Role == transcript.RoleAssistant || e.Role == transcript.RoleToolCall) {
			current = model
		}

		turnsBefore, _ := s.activity.Turns()
		callsBefore := s.activity.ToolCalls
		timeBefore, _ := s.activity.AgentTime()
		s.activity.Observe(e)
		turnsNow, _ := s.activity.Turns()
		timeNow, _ := s.activity.AgentTime()
		if n, calls, d := turnsNow-turnsBefore, s.activity.ToolCalls-callsBefore, timeNow-timeBefore; n > 0 || calls > 0 || d > 0 {
			m := share(cmp.Or(model, current))
			m.turns += n
			m.ToolCalls += calls
			m.agentTime += d
		}

		used := turns.Tokens{
			Input: max(e.Tokens.Input, 0), Output: max(e.Tokens.Output, 0),
			CacheRead: max(e.Tokens.CacheRead, 0), CacheWrite: max(e.Tokens.CacheWrite, 0),
		}
		if used != (turns.Tokens{}) {
			addTokens(&s.Tokens, used)
			addTokens(&share(model).Tokens, used)
		}
	}
	_, turnsKnown := s.activity.Turns()
	_, timed := s.activity.AgentTime()
	for i := range models {
		m := &models[i]
		if !named {
			m.Model = fallback
		}
		if turnsKnown {
			m.Turns = &m.turns
		}
		if timed {
			secs := m.agentTime.Seconds()
			m.AgentSeconds = &secs
		}
	}
	return models
}

func addTokens(sum *turns.Tokens, t turns.Tokens) {
	sum.Input += t.Input
	sum.Output += t.Output
	sum.CacheRead += t.CacheRead
	sum.CacheWrite += t.CacheWrite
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
	var names []string
	for _, m := range s.Models {
		if m.Model != "" {
			names = append(names, m.Model)
		}
	}
	modelLabel := "Model"
	if len(names) > 1 {
		modelLabel = "Models"
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, row := range [][2]string{
		{"Session", s.SessionID},
		{"Title", s.Title},
		{"Provider", session.ToolName(s.Provider)},
		{modelLabel, strings.Join(names, ", ")},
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
	if err := tw.Flush(); err != nil || len(names) < 2 {
		return err
	}
	return s.printModels(w)
}

// printModels prints a row per model, with the numbers right-aligned.
func (s sessionSummary) printModels(w io.Writer) error {
	rows := [][]string{{"By model", "Turns", "Tool calls", "Agent time", "In", "Out", "Cache read", "Cache write"}}
	for _, m := range s.Models {
		turnsText, timeText := "—", "—"
		if m.Turns != nil {
			turnsText = strconv.Itoa(*m.Turns)
		}
		if m.AgentSeconds != nil {
			timeText = turns.DurationText(m.agentTime)
		}
		row := []string{cmp.Or(printable(m.Model), "(not recorded)"), turnsText, strconv.Itoa(m.ToolCalls), timeText}
		for _, n := range []int64{m.Tokens.Input, m.Tokens.Output, m.Tokens.CacheRead, m.Tokens.CacheWrite} {
			row = append(row, strconv.FormatInt(n, 10))
		}
		rows = append(rows, row)
	}
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], utf8.RuneCountInString(cell))
		}
	}
	var out strings.Builder
	for _, row := range rows {
		fmt.Fprintf(&out, "\n%-*s", widths[0], row[0])
		for i, cell := range row[1:] {
			fmt.Fprintf(&out, "  %*s", widths[i+1], cell)
		}
	}
	_, err := fmt.Fprintf(w, "%s\n", out.String())
	return err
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
