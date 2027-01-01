package tui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/testenv/grokstore"
)

const (
	grokLocalID    = "0f8fad5b-d9cb-469f-a165-70867728950e"
	grokLogOnlyID  = "1f8fad5b-d9cb-469f-a165-70867728950e"
	grokStoreID    = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
	grokSubagentID = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	grokCloudID    = "bc-00000000-0000-4000-8000-000000000001"
)

func TestFetchGrokUsageAggregatesLocalAndCloudTokens(t *testing.T) {
	home := t.TempDir()
	cloud := t.TempDir()
	stubGrokUsageDirs(t, home, cloud)
	writeGrokLocalUsageFixture(t, home)
	writeGrokCloudUsageFixture(t, cloud)

	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	// Local usage.json: 2 turns * (10100 input including 4800 cache + 181 output) = 20562
	// 1.x log fallback: 1000+20 = 1020
	// 2.x usage.json: 3000+40 = 3040
	// Cloud original 100+10 plus correction 50+5 = 165; summing both lines is required.
	// Subagent 1000+20 is left out because the parent already includes it.
	const wantLifetime = 20562 + 1020 + 3040 + 165
	if snapshot.Summary.Sessions != 4 || snapshot.Summary.LifetimeTokens != wantLifetime {
		t.Fatalf("summary = %#v, want 4 sessions and %d tokens", snapshot.Summary, wantLifetime)
	}
	if snapshot.Summary.CacheRead != 4800+4800+600+800+40+20 {
		t.Fatalf("cache read = %d", snapshot.Summary.CacheRead)
	}
	byID := map[string]grokHistoricalSession{}
	for _, session := range snapshot.History {
		byID[session.ID] = session
	}
	if _, ok := byID[grokSubagentID]; ok {
		t.Fatal("subagent session was counted")
	}
	if got := byID[grokLocalID]; got.LifetimeTokens != 20562 || got.Model != "mock-2" || got.Turns != 2 {
		t.Fatalf("local usage.json session = %#v", got)
	}
	if got := byID[grokLogOnlyID]; got.LifetimeTokens != 1020 || got.Turns != 1 {
		t.Fatalf("1.x turn_completed fallback = %#v", got)
	}
	if got := byID[grokStoreID]; got.LifetimeTokens != 3040 {
		t.Fatalf("2.x usage.json session = %#v", got)
	}
	cloudSession := byID[grokCloudID]
	if !cloudSession.Cloud || cloudSession.LifetimeTokens != 165 || cloudSession.Title != "Fix the thing" || cloudSession.Turns != 1 {
		t.Fatalf("cloud session = %#v", cloudSession)
	}
	if cloudSession.LifetimeTokens == 55 || cloudSession.LifetimeTokens == 110+165 {
		t.Fatalf("cloud tokens %d look like a last-line or double count", cloudSession.LifetimeTokens)
	}
	models := map[string]int64{}
	for _, model := range snapshot.Models {
		models[model.Model] = model.Tokens
	}
	if models["mock-1"] != 10281+1020 || models["mock-2"] != 10281 || models["grok-5"] != 3040 || models[grokUnknownModel] != 165 {
		t.Fatalf("models = %#v", snapshot.Models)
	}
}

func TestFetchGrokUsagePrefersUsageJSONOverLog(t *testing.T) {
	home := t.TempDir()
	stubGrokUsageDirs(t, home, "")
	dir := writeGrokNativeSession(t, home, grokLocalID, "usage.json wins", false)
	writeFile(t, filepath.Join(dir, "usage.json"), grokUsageJSON(grokLocalID, "2026-12-29T22:58:18Z", "mock-1", 50, 5, 10, 0))
	writeFile(t, filepath.Join(dir, "updates.jsonl"), grokTurnCompletedLine(grokLocalID, "mock-1", 9999, 9, 0, 0, 1798585098133))

	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Summary.LifetimeTokens != 55 {
		t.Fatalf("lifetime = %d, want usage.json total 55 rather than the log or the sum of both", snapshot.Summary.LifetimeTokens)
	}
}

func TestFetchGrokUsageSkipsMalformedAndLookalikeCloudFiles(t *testing.T) {
	home := t.TempDir()
	cloud := t.TempDir()
	stubGrokUsageDirs(t, home, cloud)
	writeFile(t, filepath.Join(cloud, "not-json.json"), "{")
	writeFile(t, filepath.Join(cloud, grokCloudID+".json"), `{"schema":1,"id":"other","events":1}`)
	writeFile(t, filepath.Join(cloud, grokCloudID+".jsonl"), grokTurnCompletedLine(grokCloudID, "", 10, 1, 0, 0, 0))
	writeFile(t, filepath.Join(cloud, "notes.txt"), "nope")

	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.hasData() {
		t.Fatalf("malformed cache produced data: %#v", snapshot)
	}
}

func TestFetchGrokUsageEmptyHomesHaveNoData(t *testing.T) {
	stubGrokUsageDirs(t, t.TempDir(), t.TempDir())
	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.hasData() {
		t.Fatalf("empty homes = %#v", snapshot)
	}
}

func TestGrokUsageViewShowsLocalHistoryAndQuotaLimitation(t *testing.T) {
	m := NewModel()
	m.width = 110
	m.usageProvider = grokProvider
	today := time.Now().Format("2006-01-02")
	m.grokUsage = grokUsageSnapshot{
		Summary: grokUsageSummary{Sessions: 2, Turns: 4, LifetimeTokens: 1200, InputTokens: 900, CacheRead: 200, OutputTokens: 100},
		Daily:   []grokDailyUsage{{StartDate: today, Tokens: 1200}},
		DailyByModel: []grokDailyModelUsage{
			{StartDate: today, Model: "grok-4.7", Tokens: 1200},
		},
		Models: []grokUsageModel{{Model: "grok-4.7", Tokens: 1200}},
		History: []grokHistoricalSession{
			{ID: grokLocalID, Title: "Tidy the README", WorkDir: "/work/demo", Model: "grok-4.7", LifetimeTokens: 1200, UpdatedAt: time.Now()},
		},
	}
	rawView := m.viewUsagePage(24)
	view := ansi.Strip(rawView)
	for _, expected := range []string{"╭─Lifetime", "Turns", "1.2K", "Quota: grok.com/dashboard/usage", "╭─Tokens by day", "Today", "GROK 4.7"} {
		if !strings.Contains(view, expected) {
			t.Fatalf("Grok usage view missing %q:\n%s", expected, view)
		}
	}
}

func TestGrokUsageEnterOpensSelectedSessionChat(t *testing.T) {
	m := NewModel()
	m.activeTab = usageTab
	m.usageProvider = grokProvider
	m.width, m.height = 120, 40
	m.grokUsage.History = []grokHistoricalSession{{ID: grokLocalID, Title: "history", RolloutPath: "/tmp/updates.jsonl"}}
	m.grokUsage.Summary.Sessions = 1
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(model)
	if cmd == nil || !m.chat.open || m.chat.meta.ID != grokLocalID || m.chat.meta.Provider != "grok" || m.chat.meta.RolloutPath != "/tmp/updates.jsonl" {
		t.Fatalf("chat = %+v", m.chat)
	}
}

func TestUsageProviderCyclesToGrokAndLoads(t *testing.T) {
	m := NewModel()
	withUsageData(&m)
	m.activeTab = usageTab
	m.usageProvider = claudeProvider
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = updated.(model)
	if m.usageProvider != grokProvider || !m.grokUsageLoading || cmd == nil {
		t.Fatalf("provider = %v loading = %v cmd nil = %v", m.usageProvider, m.grokUsageLoading, cmd == nil)
	}
	updated, _ = m.Update(grokUsageResultMsg{refreshed: time.Now(), snapshot: grokUsageSnapshot{Summary: grokUsageSummary{Sessions: 1}}})
	m = updated.(model)
	if m.grokUsageLoading || m.grokUsage.Summary.Sessions != 1 {
		t.Fatalf("result not applied: %#v", m.grokUsage)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if updated.(model).usageProvider != codexProvider {
		t.Fatal("Right from Grok did not wrap to Codex")
	}
}

func TestGrokUsageChatPathsFindsCloudCache(t *testing.T) {
	cloud := t.TempDir()
	stubGrokUsageDirs(t, t.TempDir(), cloud)
	path := filepath.Join(cloud, grokCloudID+".jsonl")
	writeFile(t, path, "{}\n")
	got := grokUsageChatPaths(sessionMeta(grokCloudID, path))
	if len(got) != 1 || got[0] != path {
		t.Fatalf("paths = %q", got)
	}
	if grokUsageChatPaths(sessionMeta("../../x", "")) != nil {
		t.Fatal("unsafe id located a transcript")
	}
	if grokUsageChatPaths(sessionMeta(grokLocalID, "")) != nil {
		t.Fatal("local UUID should stay with the Grok reader")
	}
}

func sessionMeta(id, path string) session.Meta {
	return session.Meta{ID: id, Provider: "grok", RolloutPath: path}
}

func TestGrokDailyChartKeepsCloudTokensWhenLocalHistoryExists(t *testing.T) {
	home := t.TempDir()
	cloud := t.TempDir()
	stubGrokUsageDirs(t, home, cloud)
	now := time.Now()
	ended := now.UTC().Format(time.RFC3339)
	dir := writeGrokNativeSession(t, home, grokLocalID, "local", false)
	writeFile(t, filepath.Join(dir, "usage.json"), grokUsageJSON(grokLocalID, ended, "mock-1", 90, 10, 0, 0))
	writeFile(t, filepath.Join(cloud, grokCloudID+".json"), `{
 "schema": 1, "id": "`+grokCloudID+`", "name": "cloud", "events": 1,
 "updated_at": "`+ended+`"
}`)
	writeFile(t, filepath.Join(cloud, grokCloudID+".jsonl"),
		`{"timestamp_us":`+strconv.FormatInt(now.UnixMicro(), 10)+`,"params":{"sessionId":"`+grokCloudID+`","update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":2900,"outputTokens":100}}}}`+"\n")

	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Summary.LifetimeTokens != 3100 {
		t.Fatalf("lifetime = %d, want 3100", snapshot.Summary.LifetimeTokens)
	}
	today := now.Format("2006-01-02")
	var daily, byModel int64
	for _, day := range snapshot.Daily {
		if day.StartDate == today {
			daily += day.Tokens
		}
	}
	models := map[string]int64{}
	for _, entry := range snapshot.DailyByModel {
		if entry.StartDate == today {
			byModel += entry.Tokens
			models[entry.Model] += entry.Tokens
		}
	}
	if daily != 3100 || byModel != 3100 || models["mock-1"] != 100 || models[grokUnknownModel] != 3000 {
		t.Fatalf("daily=%d byModel=%d models=%v, want 100 local + 3000 cloud", daily, byModel, models)
	}

	m := NewModel()
	m.grokUsage = snapshot
	m.usageProvider = grokProvider
	_, lines := m.grokPage().Days(7, 80)
	view := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(view, "3.1K") && !strings.Contains(view, "3100") {
		t.Fatalf("daily chart dropped cloud tokens:\n%s", view)
	}
}

func TestGrokCloudCorrectionDoesNotCountAsATurn(t *testing.T) {
	cloud := t.TempDir()
	stubGrokUsageDirs(t, t.TempDir(), cloud)
	writeGrokCloudUsageFixture(t, cloud)
	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Summary.Turns != 1 || snapshot.Summary.LifetimeTokens != 165 {
		t.Fatalf("summary = %#v, want 1 turn and 165 tokens", snapshot.Summary)
	}
	if len(snapshot.History) != 1 || snapshot.History[0].Turns != 1 {
		t.Fatalf("history = %#v", snapshot.History)
	}
}

func TestGrokMigratedSessionKeepsOneXLogFallback(t *testing.T) {
	home := t.TempDir()
	stubGrokUsageDirs(t, home, "")
	dir := writeGrokNativeSession(t, home, grokLocalID, "migrated", false)
	writeFile(t, filepath.Join(dir, "updates.jsonl"), grokTurnCompletedLine(grokLocalID, "mock-1", 900, 100, 0, 0, 1798585098133))
	grokstore.Write(t, home, grokLocalID, grokstore.Session{
		Meta:  `{"createdAtMs":1798585097000,"updatedAtMs":1798585099000,"title":"migrated","workspacePaths":["/work/demo"]}`,
		Usage: grokUsageJSON(grokLocalID, "2026-12-30T10:00:00Z", "grok-5", 180, 20, 0, 0),
	})

	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Summary.Sessions != 1 || snapshot.Summary.LifetimeTokens != 1200 {
		t.Fatalf("summary = %#v, want the 1.x log's 1000 plus the 2.x usage.json's 200", snapshot.Summary)
	}
}

func TestGrokUsageLogReadsPastLongLines(t *testing.T) {
	home := t.TempDir()
	stubGrokUsageDirs(t, home, "")
	dir := writeGrokNativeSession(t, home, grokLogOnlyID, "long line", false)
	long := `{"params":{"sessionId":"` + grokLogOnlyID + `","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + strings.Repeat("x", 5<<20) + `"}}}}`
	writeFile(t, filepath.Join(dir, "updates.jsonl"), long+"\n"+grokTurnCompletedLine(grokLogOnlyID, "mock-1", 40, 2, 0, 0, 1798585098061)+"\n")

	snapshot, err := fetchGrokUsage()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Summary.LifetimeTokens != 42 {
		t.Fatalf("lifetime = %d, want 42 after a line longer than 4 MiB", snapshot.Summary.LifetimeTokens)
	}
}

func TestParseGrokUsageLineRejectsMalformedInput(t *testing.T) {
	if _, _, ok := parseGrokUsageLine([]byte("not json"), ""); ok {
		t.Fatal("malformed line counted")
	}
	if _, _, ok := parseGrokUsageLine([]byte(`{"params":{"update":{"sessionUpdate":"turn_completed"}}}`), ""); ok {
		t.Fatal("turn without usage counted")
	}
	if _, _, ok := parseGrokUsageLine([]byte(`{"params":{"update":{"sessionUpdate":"agent_message_chunk","usage":{"inputTokens":9}}}}`), ""); ok {
		t.Fatal("non-usage update counted")
	}
}

func FuzzParseGrokUsageLine(f *testing.F) {
	f.Add([]byte(`{"params":{"update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":10,"outputTokens":2,"cachedReadTokens":4}}}}`))
	f.Add([]byte("not json"))
	f.Add([]byte(`{"params":{"update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":-1}}}}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		turn, _, ok := parseGrokUsageLine(line, "m")
		if !ok {
			return
		}
		if turn.Total.Total() <= 0 || turn.Total.Input < 0 || turn.Total.Output < 0 || turn.Total.CacheRead < 0 || turn.Total.CacheWrite < 0 {
			t.Fatalf("invalid tokens from %q: %+v", line, turn.Total)
		}
	})
}

func stubGrokUsageDirs(t *testing.T, home, cloud string) {
	t.Helper()
	prevHome, prevCloud := grokUsageHome, grokCloudUsageDir
	grokUsageHome = func() (string, error) { return home, nil }
	grokCloudUsageDir = func() string { return cloud }
	t.Cleanup(func() {
		grokUsageHome, grokCloudUsageDir = prevHome, prevCloud
	})
}

func writeGrokLocalUsageFixture(t *testing.T, home string) {
	t.Helper()
	dir := writeGrokNativeSession(t, home, grokLocalID, "Tidy the README", false)
	writeFile(t, filepath.Join(dir, "usage.json"), `{
 "sessionId": "`+grokLocalID+`",
 "turns": [
  {"endedAt":"2026-12-29T22:58:18Z","primaryModelId":"mock-1","modelUsage":{"mock-1":{"inputTokens":10100,"outputTokens":181,"cachedReadTokens":4800,"cacheCreationTokens":0}}},
  {"endedAt":"2026-12-29T22:58:19Z","primaryModelId":"mock-2","modelUsage":{"mock-2":{"inputTokens":10100,"outputTokens":181,"cachedReadTokens":4800,"cacheCreationTokens":0}}}
 ]
}`)
	writeFile(t, filepath.Join(dir, "updates.jsonl"), grokTurnCompletedLine(grokLocalID, "mock-1", 10100, 181, 4800, 0, 1798585098133)+"\n"+
		grokTurnCompletedLine(grokLocalID, "mock-2", 10100, 181, 4800, 0, 1798585098528))

	logDir := writeGrokNativeSession(t, home, grokLogOnlyID, "Log only", false)
	writeFile(t, filepath.Join(logDir, "updates.jsonl"), grokTurnCompletedLine(grokLogOnlyID, "mock-1", 1000, 20, 600, 0, 1798585098061))

	sub := writeGrokNativeSession(t, home, grokSubagentID, "SUBTASK look around", true)
	writeFile(t, filepath.Join(sub, "updates.jsonl"), grokTurnCompletedLine(grokSubagentID, "mock-1", 1000, 20, 600, 0, 1798585098061))
	writeFile(t, filepath.Join(sub, "usage.json"), grokUsageJSON(grokSubagentID, "2026-12-29T22:58:18Z", "mock-1", 1000, 20, 600, 0))

	grokstore.Write(t, home, grokStoreID, grokstore.Session{
		Meta:  `{"createdAtMs":1798585097000,"updatedAtMs":1798585099000,"title":"Store session","workspacePaths":["/work/store"]}`,
		Usage: grokUsageJSON(grokStoreID, "2026-12-29T23:00:00Z", "grok-5", 3000, 40, 800, 0),
	})
}

func writeGrokCloudUsageFixture(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, grokCloudID+".json"), `{
 "schema": 1,
 "id": "`+grokCloudID+`",
 "name": "Fix the thing",
 "repo": "acme/demo",
 "branch": "cursor/fix",
 "created_at": "2026-12-29T22:00:00Z",
 "updated_at": "2026-12-29T23:00:00Z",
 "events": 3
}`)
	original := grokTurnCompletedLine(grokCloudID, "", 100, 10, 40, 0, 0)
	correction := `{"cloud_run_usage":"run-1","timestamp_us":1798585200000000,"params":{"sessionId":"` + grokCloudID + `","update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":50,"outputTokens":5,"cachedReadTokens":20,"cacheCreationTokens":0}}}}`
	writeFile(t, filepath.Join(dir, grokCloudID+".jsonl"), original+"\n"+correction+"\n")
}

func writeGrokNativeSession(t *testing.T, home, id, title string, subagent bool) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", "%2Fwork%2Fdemo", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	kind := "session"
	if subagent {
		kind = "subagent"
	}
	writeFile(t, filepath.Join(dir, "summary.json"), `{
 "info": {"id": "`+id+`", "cwd": "/work/demo"},
 "generated_title": "`+title+`",
 "created_at": "2026-12-29T22:58:17Z",
 "updated_at": "2026-12-29T22:58:18Z",
 "current_model_id": "mock",
 "session_kind": "`+kind+`",
 "head_branch": "main"
}`)
	return dir
}

func grokUsageJSON(id, ended, model string, input, output, cacheRead, cacheWrite int64) string {
	return `{
 "sessionId": "` + id + `",
 "turns": [{"endedAt":"` + ended + `","primaryModelId":"` + model + `","modelUsage":{"` + model + `":{"inputTokens":` + strconv.FormatInt(input, 10) + `,"outputTokens":` + strconv.FormatInt(output, 10) + `,"cachedReadTokens":` + strconv.FormatInt(cacheRead, 10) + `,"cacheCreationTokens":` + strconv.FormatInt(cacheWrite, 10) + `}}}]
}`
}

func grokTurnCompletedLine(id, model string, input, output, cacheRead, cacheWrite, tsMS int64) string {
	usage := `"usage":{"inputTokens":` + strconv.FormatInt(input, 10) + `,"outputTokens":` + strconv.FormatInt(output, 10) + `,"cachedReadTokens":` + strconv.FormatInt(cacheRead, 10) + `,"cacheCreationTokens":` + strconv.FormatInt(cacheWrite, 10)
	if model != "" {
		usage += `,"modelUsage":{"` + model + `":{"inputTokens":` + strconv.FormatInt(input, 10) + `,"outputTokens":` + strconv.FormatInt(output, 10) + `,"cachedReadTokens":` + strconv.FormatInt(cacheRead, 10) + `,"cacheCreationTokens":` + strconv.FormatInt(cacheWrite, 10) + `}}`
	}
	usage += `}`
	meta := ""
	if tsMS > 0 {
		meta = `,"_meta":{"agentTimestampMs":` + strconv.FormatInt(tsMS, 10) + `}`
	}
	return `{"params":{"sessionId":"` + id + `","update":{"sessionUpdate":"turn_completed",` + usage + `}` + meta + `}}`
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
