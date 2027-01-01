package tui

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/firekeeper-ai/firekeeper/internal/fsutil"
	"github.com/firekeeper-ai/firekeeper/internal/parallel"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// grokUsageHistoryLimit bounds the session browser, like the other providers.
const grokUsageHistoryLimit = 500

// grokUnknownModel is the daily-chart bucket for tokens that name no model,
// such as Grok Build cloud agents.
const grokUnknownModel = "unknown"

// grokUsageHome and grokCloudUsageDir are variables so tests never read the
// developer's Grok Build data or cloud cache.
var (
	grokUsageHome     = session.GrokHome
	grokCloudUsageDir = defaultGrokCloudUsageDir
)

type grokUsageSummary struct {
	Sessions       int64
	Turns          int64
	InputTokens    int64
	CacheRead      int64
	CacheCreation  int64
	OutputTokens   int64
	LifetimeTokens int64
}

type grokDailyUsage struct {
	StartDate string
	Tokens    int64
}

type grokDailyModelUsage struct {
	StartDate string
	Model     string
	Tokens    int64
}

type grokUsageModel struct {
	Model  string
	Tokens int64
}

type grokHistoricalSession struct {
	ID             string
	Title          string
	WorkDir        string
	GitBranch      string
	Model          string
	UpdatedAt      time.Time
	InputTokens    int64
	CacheRead      int64
	CacheCreation  int64
	OutputTokens   int64
	LifetimeTokens int64
	Turns          int64
	Cloud          bool
	RolloutPath    string
}

type grokUsageSnapshot struct {
	Summary      grokUsageSummary
	Daily        []grokDailyUsage
	DailyByModel []grokDailyModelUsage
	Models       []grokUsageModel
	History      []grokHistoricalSession
}

type grokUsageResultMsg struct {
	snapshot  grokUsageSnapshot
	refreshed time.Time
	err       error
}

// grokTurnCounts is one prompt's tokens after Grok Build's overlapping
// counters have been split: input no longer includes cache.
type grokTurnCounts struct {
	At     time.Time
	Model  string
	Models map[string]session.TokenBreakdown
	Total  session.TokenBreakdown
	// Correction is a later cloud_run_usage line: it adds tokens, not a turn.
	Correction bool
}

func refreshGrokUsage() tea.Cmd {
	return func() tea.Msg {
		snapshot, err := fetchGrokUsage()
		return grokUsageResultMsg{snapshot: snapshot, refreshed: time.Now(), err: err}
	}
}

func defaultGrokCloudUsageDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".firekeeper", "cloud", "grok")
}

// fetchGrokUsage sums tokens from local Grok Build sessions and from the
// cloud-agent cache. Local sessions prefer usage.json (1.x and 2.x) and fall
// back to 1.x turn_completed lines when that file has no counts. Cloud
// transcripts are append-only: a late usage correction is a second
// turn_completed line with only the missing tokens, so summing every usage
// line yields the recorded total without counting a run twice.
func fetchGrokUsage() (grokUsageSnapshot, error) {
	acc := newGrokUsageAcc()
	if home, err := grokUsageHome(); err != nil {
		return grokUsageSnapshot{}, err
	} else if home != "" {
		if err := acc.addLocal(home); err != nil {
			return grokUsageSnapshot{}, err
		}
	}
	if dir := grokCloudUsageDir(); dir != "" {
		if err := acc.addCloud(dir); err != nil {
			return grokUsageSnapshot{}, err
		}
	}
	return acc.snapshot(), nil
}

type grokUsageAcc struct {
	summary grokUsageSummary
	models  map[string]int64
	daily   map[string]int64
	byModel map[string]map[string]int64
	history []grokHistoricalSession
}

func newGrokUsageAcc() *grokUsageAcc {
	return &grokUsageAcc{
		models:  map[string]int64{},
		daily:   map[string]int64{},
		byModel: map[string]map[string]int64{},
	}
}

func (a *grokUsageAcc) addLocal(home string) error {
	found := session.GrokSessions(home, time.Time{})
	type item struct {
		session grokHistoricalSession
		turns   []grokTurnCounts
	}
	items := make([]item, len(found))
	errs := make([]error, len(found))
	parallel.Bounded(len(found), func(i int) {
		s := found[i]
		if s.Subagent {
			return
		}
		turns, err := localGrokTurns(s)
		if err != nil {
			errs[i] = err
			return
		}
		row := grokHistoricalSession{
			ID: s.ID, Title: s.Title, WorkDir: s.CWD, GitBranch: s.Branch,
			Model: s.Model, UpdatedAt: s.UpdatedAt, RolloutPath: s.TranscriptPath(),
		}
		for _, turn := range turns {
			applyGrokTurn(&row, turn)
		}
		items[i] = item{session: row, turns: turns}
	})
	for i, item := range items {
		if errs[i] != nil {
			return errs[i]
		}
		if item.session.ID == "" {
			continue
		}
		a.addSession(item.session, item.turns)
	}
	return nil
}

func (a *grokUsageAcc) addCloud(dir string) error {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return fmt.Errorf("list Grok Build cloud cache: %w", err)
	}
	type item struct {
		session grokHistoricalSession
		turns   []grokTurnCounts
	}
	items := make([]item, len(paths))
	errs := make([]error, len(paths))
	parallel.Bounded(len(paths), func(i int) {
		id := strings.TrimSuffix(filepath.Base(paths[i]), ".json")
		if !cloudsync.SafeID(id) {
			return
		}
		meta, ok := readGrokCloudMeta(paths[i], id)
		if !ok || meta.Events == 0 {
			return
		}
		path := filepath.Join(dir, id+".jsonl")
		turns, err := grokLogTurns(path, "")
		if err != nil {
			errs[i] = err
			return
		}
		row := grokHistoricalSession{
			ID: id, Title: meta.Name, WorkDir: grokCloudWorkDir(meta.Repo),
			GitBranch: meta.Branch, UpdatedAt: meta.UpdatedAt, Cloud: true, RolloutPath: path,
		}
		if row.UpdatedAt.IsZero() {
			if info, err := os.Stat(path); err == nil {
				row.UpdatedAt = info.ModTime()
			}
		}
		for _, turn := range turns {
			applyGrokTurn(&row, turn)
		}
		items[i] = item{session: row, turns: turns}
	})
	for i, item := range items {
		if errs[i] != nil {
			return errs[i]
		}
		if item.session.ID == "" {
			continue
		}
		a.addSession(item.session, item.turns)
	}
	return nil
}

func (a *grokUsageAcc) addSession(row grokHistoricalSession, turns []grokTurnCounts) {
	row.Title = emptyFallback(sanitizeProcessCommand(row.Title), grokUsageTitle(row))
	row.WorkDir = sanitizeProcessCommand(row.WorkDir)
	row.GitBranch = sanitizeProcessCommand(row.GitBranch)
	row.Model = sanitizeProcessCommand(row.Model)
	a.summary.Sessions++
	a.summary.Turns += row.Turns
	a.summary.InputTokens += row.InputTokens
	a.summary.CacheRead += row.CacheRead
	a.summary.CacheCreation += row.CacheCreation
	a.summary.OutputTokens += row.OutputTokens
	a.summary.LifetimeTokens += row.LifetimeTokens
	a.history = append(a.history, row)
	for _, turn := range turns {
		a.addTurn(turn)
	}
}

func (a *grokUsageAcc) addTurn(turn grokTurnCounts) {
	day := ""
	if !turn.At.IsZero() {
		day = turn.At.Local().Format("2006-01-02")
		a.daily[day] += turn.Total.Total()
	}
	if len(turn.Models) == 0 {
		a.addModelTokens(day, turn.Model, turn.Total.Total())
		return
	}
	for model, tokens := range turn.Models {
		a.addModelTokens(day, model, tokens.Total())
	}
}

func (a *grokUsageAcc) addModelTokens(day, model string, tokens int64) {
	if tokens == 0 {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = grokUnknownModel
	}
	a.models[model] += tokens
	if day == "" {
		return
	}
	if a.byModel[day] == nil {
		a.byModel[day] = map[string]int64{}
	}
	a.byModel[day][model] += tokens
}

func (a *grokUsageAcc) snapshot() grokUsageSnapshot {
	snapshot := grokUsageSnapshot{Summary: a.summary, History: a.history}
	sort.Slice(snapshot.History, func(i, j int) bool {
		if !snapshot.History[i].UpdatedAt.Equal(snapshot.History[j].UpdatedAt) {
			return snapshot.History[i].UpdatedAt.After(snapshot.History[j].UpdatedAt)
		}
		return snapshot.History[i].ID < snapshot.History[j].ID
	})
	if len(snapshot.History) > grokUsageHistoryLimit {
		snapshot.History = snapshot.History[:grokUsageHistoryLimit]
	}
	for day, tokens := range a.daily {
		snapshot.Daily = append(snapshot.Daily, grokDailyUsage{StartDate: day, Tokens: tokens})
	}
	sort.Slice(snapshot.Daily, func(i, j int) bool { return snapshot.Daily[i].StartDate < snapshot.Daily[j].StartDate })
	for day, models := range a.byModel {
		for model, tokens := range models {
			snapshot.DailyByModel = append(snapshot.DailyByModel, grokDailyModelUsage{StartDate: day, Model: model, Tokens: tokens})
		}
	}
	sort.Slice(snapshot.DailyByModel, func(i, j int) bool {
		if snapshot.DailyByModel[i].StartDate != snapshot.DailyByModel[j].StartDate {
			return snapshot.DailyByModel[i].StartDate < snapshot.DailyByModel[j].StartDate
		}
		return snapshot.DailyByModel[i].Model < snapshot.DailyByModel[j].Model
	})
	for model, tokens := range a.models {
		snapshot.Models = append(snapshot.Models, grokUsageModel{Model: model, Tokens: tokens})
	}
	sort.Slice(snapshot.Models, func(i, j int) bool {
		if snapshot.Models[i].Tokens == snapshot.Models[j].Tokens {
			return snapshot.Models[i].Model < snapshot.Models[j].Model
		}
		return snapshot.Models[i].Tokens > snapshot.Models[j].Tokens
	})
	return snapshot
}

func (s grokUsageSnapshot) hasData() bool {
	return s.Summary.Turns > 0 || s.Summary.Sessions > 0 || s.Summary.LifetimeTokens > 0
}

func grokUsageTitle(row grokHistoricalSession) string {
	if row.Cloud {
		return "Grok Build cloud agent"
	}
	return "Grok Build session"
}

func grokCloudWorkDir(repo string) string {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return "/grok-cloud"
	}
	return "/grok-cloud/" + repo
}

func localGrokTurns(s session.GrokSession) ([]grokTurnCounts, error) {
	if !s.Unified {
		return grokNativeTurns(s.Dir, s.Model)
	}
	// Prefer usage.json over the log separately for the 1.x folder and the
	// 2.x folder. A migrated session can have 1.x tokens only in
	// turn_completed lines and 2.x tokens in a new usage.json.
	var turns []grokTurnCounts
	if old := session.GrokMigratedDir(s.Dir); old != "" {
		native, err := grokNativeTurns(old, s.Model)
		if err != nil {
			return nil, err
		}
		turns = append(turns, native...)
	}
	store := grokUsageTurns(session.ReadGrokUsage(s.Dir))
	return append(turns, store...), nil
}

func grokNativeTurns(dir, model string) ([]grokTurnCounts, error) {
	if turns := grokUsageTurns(session.ReadGrokUsage(dir)); grokTurnsHaveTokens(turns) {
		return turns, nil
	}
	return grokLogTurns(filepath.Join(dir, "updates.jsonl"), model)
}

func grokUsageTurns(usage session.GrokUsage) []grokTurnCounts {
	turns := make([]grokTurnCounts, 0, len(usage.Turns))
	for _, turn := range usage.Turns {
		counts := grokTurnCounts{At: turn.EndedAt, Model: turn.MainModel(), Models: map[string]session.TokenBreakdown{}}
		for model, tokens := range turn.Models {
			part := tokens.Breakdown()
			if part.Total() == 0 {
				continue
			}
			counts.Models[model] = part
			counts.Total = addTokenBreakdown(counts.Total, part)
		}
		if counts.Total.Total() == 0 {
			continue
		}
		turns = append(turns, counts)
	}
	return turns
}

func addTokenBreakdown(a, b session.TokenBreakdown) session.TokenBreakdown {
	return session.TokenBreakdown{
		Input: a.Input + b.Input, Output: a.Output + b.Output,
		CacheRead: a.CacheRead + b.CacheRead, CacheWrite: a.CacheWrite + b.CacheWrite,
	}
}

func grokTurnsHaveTokens(turns []grokTurnCounts) bool {
	for _, turn := range turns {
		if turn.Total.Total() > 0 {
			return true
		}
	}
	return false
}

func applyGrokTurn(row *grokHistoricalSession, turn grokTurnCounts) {
	if !turn.Correction {
		row.Turns++
	}
	row.InputTokens += turn.Total.Input
	row.CacheRead += turn.Total.CacheRead
	row.CacheCreation += turn.Total.CacheWrite
	row.OutputTokens += turn.Total.Output
	row.LifetimeTokens += turn.Total.Total()
	if turn.Model != "" {
		row.Model = turn.Model
	}
	if turn.At.After(row.UpdatedAt) {
		row.UpdatedAt = turn.At
	}
}

// grokLogTurns reads turn_completed usage from a 1.x log or a cloud cache
// transcript. Malformed lines are skipped. Lines are read with the same
// unbounded reader as the Grok transcript parser, so a long tool result
// cannot hide later usage.
func grokLogTurns(path, fallbackModel string) ([]grokTurnCounts, error) {
	file, err := fsutil.Open(path)
	if err != nil {
		if !fsutil.FileExists(path) {
			return nil, nil
		}
		return nil, fmt.Errorf("read Grok Build usage log: %w", err)
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 256<<10)
	var turns []grokTurnCounts
	model := fallbackModel
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			turn, next, ok := parseGrokUsageLine(bytes.TrimRight(line, "\r\n"), model)
			if next != "" {
				model = next
			}
			if ok {
				turns = append(turns, turn)
			}
		}
		if errors.Is(err, io.EOF) {
			return turns, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read Grok Build usage log: %w", err)
		}
	}
}

type grokUsageLine struct {
	Timestamp   int64  `json:"timestamp"`
	TimestampUS int64  `json:"timestamp_us"`
	RunUsage    string `json:"cloud_run_usage"`
	Params      struct {
		Update struct {
			Type  string `json:"sessionUpdate"`
			Usage *struct {
				session.GrokTokens
				Models map[string]session.GrokTokens `json:"modelUsage"`
			} `json:"usage"`
			Meta struct {
				ModelID string `json:"modelId"`
			} `json:"_meta"`
		} `json:"update"`
		Meta struct {
			AgentTimestampMS int64 `json:"agentTimestampMs"`
		} `json:"_meta"`
	} `json:"params"`
}

// parseGrokUsageLine reads one transcript line. ok is true when the line is a
// turn_completed record with tokens. next is a model named on this line, for
// later turns that omit one.
func parseGrokUsageLine(line []byte, fallbackModel string) (turn grokTurnCounts, next string, ok bool) {
	var rec grokUsageLine
	if json.Unmarshal(line, &rec) != nil {
		return grokTurnCounts{}, "", false
	}
	if rec.Params.Update.Meta.ModelID != "" {
		next = rec.Params.Update.Meta.ModelID
	}
	if rec.Params.Update.Type != "turn_completed" || rec.Params.Update.Usage == nil {
		return grokTurnCounts{}, next, false
	}
	usage := rec.Params.Update.Usage
	turn = grokTurnCounts{At: grokUsageLineTime(rec), Model: fallbackModel, Models: map[string]session.TokenBreakdown{}, Correction: rec.RunUsage != ""}
	if len(usage.Models) == 1 {
		for model := range usage.Models {
			turn.Model = model
		}
	} else if len(usage.Models) > 1 {
		turn.Model = ""
	}
	for model, tokens := range usage.Models {
		part := tokens.Breakdown()
		if part.Total() == 0 {
			continue
		}
		turn.Models[model] = part
		turn.Total = addTokenBreakdown(turn.Total, part)
	}
	if turn.Total.Total() == 0 {
		turn.Total = usage.GrokTokens.Breakdown()
	}
	if turn.Total.Total() == 0 {
		return grokTurnCounts{}, next, false
	}
	if turn.Model != "" {
		next = turn.Model
	}
	return turn, next, true
}

func grokUsageLineTime(rec grokUsageLine) time.Time {
	switch {
	case rec.Params.Meta.AgentTimestampMS > 0:
		return time.UnixMilli(rec.Params.Meta.AgentTimestampMS)
	case rec.TimestampUS > 0:
		return time.UnixMicro(rec.TimestampUS)
	case rec.Timestamp > 1e12:
		return time.UnixMilli(rec.Timestamp)
	case rec.Timestamp > 0:
		return time.Unix(rec.Timestamp, 0)
	default:
		return time.Time{}
	}
}

type grokCloudMeta struct {
	Schema    int       `json:"schema"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Repo      string    `json:"repo"`
	Branch    string    `json:"branch"`
	UpdatedAt time.Time `json:"updated_at"`
	Events    int       `json:"events"`
}

func readGrokCloudMeta(path, id string) (grokCloudMeta, bool) {
	body, err := fsutil.ReadFile(path)
	if err != nil {
		return grokCloudMeta{}, false
	}
	var meta grokCloudMeta
	if json.Unmarshal(body, &meta) != nil || meta.ID != id || meta.Schema != 1 {
		return grokCloudMeta{}, false
	}
	if _, err := os.Stat(strings.TrimSuffix(path, ".json") + ".jsonl"); err != nil {
		return grokCloudMeta{}, false
	}
	return meta, true
}

// grokUsageChatPaths finds a Grok Build transcript the registered reader
// cannot locate by id: a cloud-agent cache file. Local sessions are UUIDs
// and stay with the Grok reader.
func grokUsageChatPaths(meta session.Meta) []string {
	if meta.Provider != "" && meta.Provider != transcript.ProviderGrok || !cloudsync.SafeID(meta.ID) || session.ValidUUID(meta.ID) {
		return nil
	}
	if meta.RolloutPath != "" && filepath.Base(meta.RolloutPath) == meta.ID+".jsonl" && fsutil.FileExists(meta.RolloutPath) {
		return []string{meta.RolloutPath}
	}
	dir := grokCloudUsageDir()
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, meta.ID+".jsonl")
	if fsutil.FileExists(path) {
		return []string{path}
	}
	return nil
}

func recentGrokDailyUsage(buckets []grokDailyUsage, now time.Time, count int) []grokDailyUsage {
	byDate := make(map[string]int64, len(buckets))
	for _, bucket := range buckets {
		byDate[bucket.StartDate] += bucket.Tokens
	}
	result := make([]grokDailyUsage, 0, count)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for offset := count - 1; offset >= 0; offset-- {
		date := today.AddDate(0, 0, -offset).Format("2006-01-02")
		result = append(result, grokDailyUsage{StartDate: date, Tokens: byDate[date]})
	}
	return result
}

func recentGrokDailyModelUsage(entries []grokDailyModelUsage, now time.Time, count int) []codexDailyModelUsageBucket {
	byDate := make(map[string]map[string]int64)
	for _, entry := range entries {
		if byDate[entry.StartDate] == nil {
			byDate[entry.StartDate] = make(map[string]int64)
		}
		byDate[entry.StartDate][entry.Model] += entry.Tokens
	}
	result := make([]codexDailyModelUsageBucket, 0, count)
	today := startOfDay(now)
	for offset := count - 1; offset >= 0; offset-- {
		date := today.AddDate(0, 0, -offset).Format("2006-01-02")
		models := make([]modelUsage, 0, len(byDate[date]))
		for model, tokens := range byDate[date] {
			models = append(models, modelUsage{Model: model, Tokens: tokens})
		}
		sort.Slice(models, func(i, j int) bool { return models[i].Model < models[j].Model })
		result = append(result, codexDailyModelUsageBucket{StartDate: date, Models: models})
	}
	return result
}
