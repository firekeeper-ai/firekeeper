package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/fsutil"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

// GrokSource is the Source value for Grok Build sessions.
const GrokSource = "Grok Build"

const (
	// grokEventsTailBytes bounds how much of events.jsonl state comes from.
	grokEventsTailBytes = int64(1 << 20)
	// grokJSONMaxBytes bounds the small JSON files read whole.
	grokJSONMaxBytes = 16 << 20

	grokUpdatesFile = "updates.jsonl"
	grokStoreFile   = "session.sqlite"
	grokUsageFile   = "usage.json"
)

// grokNow is the clock linking compares process start times with. Tests
// replace it.
var grokNow = time.Now

// isOtherAgentProgram reports a program called agent that isn't Grok Build's
// copy of itself. The name is too common to accept outside Grok's folders.
func isOtherAgentProgram(inv invocation) bool {
	name := inv.programName()
	if name != "agent" && name != "agent.exe" {
		return false
	}
	path := strings.ToLower(slashPath(inv.Program))
	return !strings.Contains(path, "/.grok/") && !strings.Contains(path, "/grok/")
}

// grokSessionIDFromArgs reads the id given to --resume or --session-id. A
// title, a bare --resume and a fork, which gets an id of its own, name none.
func grokSessionIDFromArgs(args []string) (string, bool) {
	if hasFlag(args, grokSignature.flags, "--fork-session") {
		return "", false
	}
	id, ok := flagValue(args, "-r", "--resume", "-s", "--session-id")
	if !ok || !ValidUUID(id) {
		return "", false
	}
	return strings.ToLower(id), true
}

// GrokSession is one session folder's metadata. No message text is read.
type GrokSession struct {
	ID  string
	Dir string
	// Unified marks the layout of Grok Build 2.x, which shares its session
	// store with the former Cursor agents.
	Unified    bool
	CWD        string
	Title      string
	Model      string
	Branch     string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	Subagent   bool
	ForkedFrom string
}

// TranscriptPath is the file the session's messages are in.
func (s GrokSession) TranscriptPath() string {
	if s.Unified {
		return filepath.Join(s.Dir, grokStoreFile)
	}
	return filepath.Join(s.Dir, grokUpdatesFile)
}

func (d *discoverer) grokHome() (string, error) {
	if d.opts.GrokHome != "" {
		return d.opts.GrokHome, nil
	}
	return d.dirs().Dir(event.ProviderGrok)
}

// GrokHome returns Grok Build's data folder, honoring GROK_HOME (default
// ~/.grok).
func GrokHome() (string, error) { return standalone().grokHome() }

// GrokSessionID returns the session a transcript path belongs to, or "" when
// the path isn't a Grok Build transcript.
func GrokSessionID(path string) string {
	dir := filepath.Dir(path)
	id := filepath.Base(dir)
	if !ValidUUID(id) {
		return ""
	}
	switch filepath.Base(path) {
	case grokUpdatesFile:
		return strings.ToLower(id)
	case grokStoreFile:
		if filepath.Base(filepath.Dir(dir)) == "sessions" && filepath.Base(filepath.Dir(filepath.Dir(dir))) == "agent-host" {
			return strings.ToLower(id)
		}
	}
	return ""
}

func grokUnifiedDir(home string) string { return filepath.Join(home, "agent-host", "sessions") }

// GrokSessions lists every session under home changed after since (all of
// them when since is zero), newest first. A session that Grok Build 2.x took
// over from an older release is in both layouts under one id; the 2.x copy
// is the one that continues, so only it is listed.
func GrokSessions(home string, since time.Time) []GrokSession {
	byID := map[string]GrokSession{}
	add := func(pattern string) {
		// The pattern is constant below home, so Glob can't fail on it.
		paths, _ := filepath.Glob(pattern)
		for _, path := range paths {
			if info, err := os.Stat(path); err != nil || !since.IsZero() && info.ModTime().Before(since) {
				continue
			}
			s, err := ReadGrokSession(filepath.Dir(path))
			if err != nil {
				continue
			}
			if previous, ok := byID[s.ID]; ok && (previous.Unified && !s.Unified || previous.Unified == s.Unified && !s.UpdatedAt.After(previous.UpdatedAt)) {
				continue
			}
			byID[s.ID] = s
		}
	}
	add(filepath.Join(globLiteral(grokUnifiedDir(home)), "*", "meta.json"))
	add(filepath.Join(globLiteral(filepath.Join(home, "sessions")), "*", "*", "summary.json"))
	sessions := make([]GrokSession, 0, len(byID))
	for _, s := range byID {
		sessions = append(sessions, s)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].UpdatedAt.Equal(sessions[j].UpdatedAt) {
			return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
		}
		return sessions[i].ID < sessions[j].ID
	})
	return sessions
}

// FindGrokSession returns the session with id under home, the 2.x copy when
// it is in both layouts.
func FindGrokSession(home, id string) (GrokSession, bool) {
	if !ValidUUID(id) {
		return GrokSession{}, false
	}
	id = strings.ToLower(id)
	if s, err := ReadGrokSession(filepath.Join(grokUnifiedDir(home), id)); err == nil {
		return s, true
	}
	dir := findGrokNativeDir(home, id)
	if dir == "" {
		return GrokSession{}, false
	}
	s, err := ReadGrokSession(dir)
	return s, err == nil
}

// findGrokNativeDir returns the 1.x folder of session id, the most recently
// changed when several working directories have one, or "".
func findGrokNativeDir(home, id string) string {
	paths, _ := filepath.Glob(filepath.Join(globLiteral(filepath.Join(home, "sessions")), "*", id, "summary.json"))
	var best string
	var newest time.Time
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && (best == "" || info.ModTime().After(newest)) {
			best, newest = filepath.Dir(path), info.ModTime()
		}
	}
	return best
}

// globLiteral escapes the pattern characters in a real path. Windows has no
// escape character, and its paths rarely hold any.
func globLiteral(path string) string {
	if filepath.Separator == '\\' {
		return path
	}
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// ReadGrokSession reads the metadata of the session in dir, from meta.json
// (2.x) or summary.json (1.x).
func ReadGrokSession(dir string) (GrokSession, error) {
	id := filepath.Base(dir)
	if !ValidUUID(id) {
		return GrokSession{}, errors.New("grok: not a session folder")
	}
	s := GrokSession{ID: strings.ToLower(id), Dir: dir}
	var meta struct {
		CreatedAt  int64    `json:"createdAtMs"`
		UpdatedAt  int64    `json:"updatedAtMs"`
		Title      string   `json:"title"`
		Workspaces []string `json:"workspacePaths"`
	}
	if readGrokJSON(filepath.Join(dir, "meta.json"), &meta) == nil {
		s.Unified = true
		s.Title = strings.TrimSpace(meta.Title)
		s.CreatedAt, s.UpdatedAt = grokMillis(meta.CreatedAt), grokMillis(meta.UpdatedAt)
		for _, path := range meta.Workspaces {
			if path = strings.TrimSpace(path); path != "" {
				s.CWD = path
				break
			}
		}
		s.Model = lastGrokModel(ReadGrokUsage(dir))
		return s, nil
	}
	var summary struct {
		Info struct {
			ID  string `json:"id"`
			CWD string `json:"cwd"`
		} `json:"info"`
		Summary   string    `json:"session_summary"`
		Title     string    `json:"generated_title"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
		ActiveAt  time.Time `json:"last_active_at"`
		Model     string    `json:"current_model_id"`
		Kind      string    `json:"session_kind"`
		Branch    string    `json:"head_branch"`
		Parent    string    `json:"parent_session_id"`
		ForkedAt  string    `json:"forked_at"`
	}
	if err := readGrokJSON(filepath.Join(dir, "summary.json"), &summary); err != nil {
		return GrokSession{}, err
	}
	if !strings.EqualFold(summary.Info.ID, id) {
		return GrokSession{}, errors.New("grok: session metadata names another session")
	}
	s.CWD, s.Branch = summary.Info.CWD, summary.Branch
	s.Title = strings.TrimSpace(FirstNonEmpty(summary.Title, summary.Summary))
	s.CreatedAt, s.UpdatedAt = summary.CreatedAt, summary.UpdatedAt
	if summary.ActiveAt.After(s.UpdatedAt) {
		s.UpdatedAt = summary.ActiveAt
	}
	// current_model_id is the name in the user's config, which for a custom
	// model differs from the one usage and messages record.
	s.Model = FirstNonEmpty(lastGrokModel(ReadGrokUsage(dir)), summary.Model)
	s.Subagent = summary.Kind == "subagent"
	if summary.ForkedAt != "" && ValidUUID(summary.Parent) {
		s.ForkedFrom = strings.ToLower(summary.Parent)
	}
	return s, nil
}

// GrokUsage is a session's usage.json: one entry for each prompt, written
// when its work ends.
type GrokUsage struct {
	Turns []GrokTurnUsage
}

// GrokTurnUsage is one prompt's usage, including its subagents'.
type GrokTurnUsage struct {
	EndedAt time.Time
	Primary string
	Models  map[string]GrokTokens
	// Raw is the entry as Grok Build wrote it.
	Raw json.RawMessage
}

// GrokTokens is how Grok Build counts tokens: input includes cached and
// cache creation tokens, and output includes reasoning.
type GrokTokens struct {
	Input      int64 `json:"inputTokens"`
	Output     int64 `json:"outputTokens"`
	CacheRead  int64 `json:"cachedReadTokens"`
	CacheWrite int64 `json:"cacheCreationTokens"`
}

// Breakdown splits the counts so that no token is in two of them.
func (t GrokTokens) Breakdown() TokenBreakdown {
	read, write := max(t.CacheRead, 0), max(t.CacheWrite, 0)
	return TokenBreakdown{Input: max(t.Input-read-write, 0), Output: max(t.Output, 0), CacheRead: read, CacheWrite: write}
}

// ReadGrokUsage reads the usage of the session in dir. It is empty before the
// first prompt's work ends and when the file can't be read.
func ReadGrokUsage(dir string) GrokUsage {
	var file struct {
		Turns []json.RawMessage `json:"turns"`
	}
	if readGrokJSON(filepath.Join(dir, grokUsageFile), &file) != nil {
		return GrokUsage{}
	}
	var usage GrokUsage
	for _, raw := range file.Turns {
		var turn struct {
			EndedAt string                `json:"endedAt"`
			Primary string                `json:"primaryModelId"`
			Models  map[string]GrokTokens `json:"modelUsage"`
		}
		if json.Unmarshal(raw, &turn) != nil {
			continue
		}
		ended, _ := time.Parse(time.RFC3339Nano, turn.EndedAt)
		usage.Turns = append(usage.Turns, GrokTurnUsage{EndedAt: ended, Primary: turn.Primary, Models: turn.Models, Raw: raw})
	}
	return usage
}

// Tokens is the session's total.
func (u GrokUsage) Tokens() TokenBreakdown {
	var total TokenBreakdown
	for _, turn := range u.Turns {
		for _, tokens := range turn.Models {
			total = total.add(tokens.Breakdown())
		}
	}
	return total
}

// GrokStoreUsage is the usage of the 2.x session in dir. A session begun in
// 1.x starts a new usage file when 2.x takes it over, so the old one's
// prompts come first.
func GrokStoreUsage(dir string) GrokUsage {
	usage := ReadGrokUsage(dir)
	if old := grokMigratedDir(dir); old != "" {
		usage.Turns = append(ReadGrokUsage(old).Turns, usage.Turns...)
	}
	return usage
}

// GrokStoreModTime is when the 2.x session in dir last changed: its database,
// the write-ahead log that new messages go to first, or its usage.
func GrokStoreModTime(dir string) time.Time {
	return newestModTime(dir, grokStoreFile, grokStoreFile+"-wal", grokUsageFile)
}

// newestModTime is when any of dir's files last changed, zero when none exist.
func newestModTime(dir string, names ...string) time.Time {
	var newest time.Time
	for _, name := range names {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

// GrokMigratedDir is the 1.x folder of the 2.x session in dir, or "".
func GrokMigratedDir(dir string) string {
	return grokMigratedDir(dir)
}

// grokMigratedDir is the 1.x folder of the 2.x session in dir, or "".
func grokMigratedDir(dir string) string {
	return findGrokNativeDir(filepath.Dir(filepath.Dir(filepath.Dir(dir))), filepath.Base(dir))
}

// lastGrokModel is the main model of the latest prompt.
func lastGrokModel(u GrokUsage) string {
	for i := len(u.Turns) - 1; i >= 0; i-- {
		if model := u.Turns[i].MainModel(); model != "" {
			return model
		}
	}
	return ""
}

// MainModel is the prompt's primary model, or the one with the most tokens
// when none is named.
func (t GrokTurnUsage) MainModel() string {
	if t.Primary != "" {
		return t.Primary
	}
	var best string
	var most int64 = -1
	for model, tokens := range t.Models {
		if total := tokens.Breakdown().Total(); total > most || total == most && model < best {
			best, most = model, total
		}
	}
	return best
}

func readGrokJSON(path string, out any) error {
	file, err := fsutil.Open(path)
	if err != nil {
		return errors.New("grok: open session file")
	}
	defer file.Close()
	if json.NewDecoder(io.LimitReader(file, grokJSONMaxBytes)).Decode(out) != nil {
		return errors.New("grok: decode session file")
	}
	return nil
}

// grokMillis reads Unix milliseconds. Values outside years 1970 to 9999 are
// left zero.
func grokMillis(ms int64) time.Time {
	if ms <= 0 || ms > maxUnixMillis {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// grokActive is one entry of active_sessions.json, the sessions open in a
// Grok Build window and the process of that window.
type grokActive struct {
	SessionID string    `json:"session_id"`
	PID       int       `json:"pid"`
	OpenedAt  time.Time `json:"opened_at"`
}

// enrichGrokSessions links Grok Build processes to their sessions. The list
// Grok Build keeps of its open sessions names the process, so it comes first,
// then an id on the command line. A run missing from both, such as grok -p,
// is guessed by working directory; see claimSessions.
func (d *discoverer) enrichGrokSessions(groups []ProcessGroup) error {
	home, err := d.grokHome()
	if err != nil {
		return err
	}
	now := grokNow()
	var active []grokActive
	_ = readGrokJSON(filepath.Join(home, "active_sessions.json"), &active) // absent until a window opens
	claimed := map[string]bool{}
	link := func(index int, s GrokSession) {
		if claimed[s.ID] {
			return
		}
		claimed[s.ID] = true
		groups[index].Sessions = append(groups[index].Sessions, d.grokInfo(s))
	}
	var guess []int
	for index := range groups {
		group := groups[index]
		for _, entry := range active {
			if !group.runsGrok(entry, now) {
				continue
			}
			if s, ok := FindGrokSession(home, entry.SessionID); ok {
				link(index, s)
			}
		}
		if len(groups[index].Sessions) > 0 {
			sessions := groups[index].Sessions
			sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt) })
			continue
		}
		if group.Role != RoleSession {
			continue // a server is linked from evidence only (invariant 8)
		}
		if id, ok := group.explicitSessionID(); ok {
			if s, found := FindGrokSession(home, id); found {
				link(index, s)
			}
			continue
		}
		guess = append(guess, index)
	}
	if len(guess) > 0 {
		d.guessGrokSessions(home, groups, guess, now, claimed, link)
	}
	return nil
}

// runsGrok reports whether entry was written by one of the group's
// processes, and not by an earlier process that had the same PID.
func (g ProcessGroup) runsGrok(entry grokActive, now time.Time) bool {
	for _, p := range g.Processes {
		if p.PID != entry.PID {
			continue
		}
		elapsed, known := parseElapsed(p.Elapsed)
		return !known || !entry.OpenedAt.Before(now.Add(-elapsed-claimTolerance))
	}
	return false
}

func (d *discoverer) guessGrokSessions(home string, groups []ProcessGroup, indexes []int, now time.Time, claimed map[string]bool, link func(int, GrokSession)) {
	workDirs := d.claudeWorkDirs(groups, indexes)
	perDir := map[string][]claimant{}
	oldest := now
	for _, index := range indexes {
		root := groups[index].Root
		dir := workDirs[root.PID]
		if value, ok := flagValue(root.Invocation.Rest, "--cwd"); ok && filepath.IsAbs(value) {
			dir = value
		}
		if dir == "" {
			continue
		}
		elapsed, known := parseElapsed(root.Elapsed)
		c := claimant{index: index, started: now.Add(-elapsed), known: known,
			resumes: hasFlag(root.Invocation.Rest, grokSignature.flags, "-c", "--continue", "-r", "--resume")}
		perDir[grokDirKey(dir)] = append(perDir[grokDirKey(dir)], c)
		if c.resumes {
			oldest = time.Time{}
		} else if !oldest.IsZero() && c.started.Before(oldest) {
			oldest = c.started
		}
	}
	if len(perDir) == 0 {
		return
	}
	if !oldest.IsZero() {
		oldest = oldest.Add(-claimTolerance)
	}
	byDir := map[string][]GrokSession{}
	for _, s := range GrokSessions(home, oldest) {
		if !s.Subagent && !claimed[s.ID] && s.CWD != "" {
			key := grokDirKey(s.CWD)
			byDir[key] = append(byDir[key], s)
		}
	}
	for dir, processes := range perDir {
		sessions := make([]claimable, len(byDir[dir]))
		for i, s := range byDir[dir] {
			sessions[i] = claimable{created: s.CreatedAt, updated: s.UpdatedAt}
		}
		for index, i := range claimSessions(processes, sessions) {
			link(index, byDir[dir][i])
		}
	}
}

// grokDirKey makes two spellings of a folder equal. Windows ignores case.
func grokDirKey(path string) string {
	path = filepath.Clean(path)
	if filepath.Separator == '\\' {
		return strings.ToLower(path)
	}
	return path
}

func (d *discoverer) grokInfo(s GrokSession) Info {
	clean := d.sanitizeProcessCommand
	info := Info{
		ID: s.ID, Name: d.emptyFallback(clean(s.Title), GrokSource), CWD: clean(s.CWD), Model: clean(s.Model),
		Source: GrokSource, GitBranch: clean(s.Branch), StartedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		ForkedFrom: s.ForkedFrom,
	}
	if path := s.TranscriptPath(); fsutil.FileExists(path) {
		info.RolloutPath = path
	}
	if s.Unified {
		usage := GrokStoreUsage(s.Dir)
		info.Tokens = usage.Tokens()
		info.State = d.grokStoreState(s.Dir, usage)
		if changed := GrokStoreModTime(s.Dir); changed.After(info.UpdatedAt) {
			info.UpdatedAt = changed
		}
	} else {
		info.Tokens = ReadGrokUsage(s.Dir).Tokens()
		status := readGrokEvents(filepath.Join(s.Dir, "events.jsonl"))
		info.State = status.state
		if status.model != "" {
			info.Model = clean(status.model)
		}
		if status.at.After(info.UpdatedAt) {
			info.UpdatedAt = status.at
		}
	}
	info.TokensUsed = info.Tokens.Total()
	return info
}

// grokStatus is what a session's events.jsonl says it is doing.
type grokStatus struct {
	state State
	model string
	at    time.Time
}

// grokEvent holds the events.jsonl fields discovery reads.
type grokEvent struct {
	Time  time.Time `json:"ts"`
	Type  string    `json:"type"`
	Model string    `json:"model_id"`
	Tool  string    `json:"tool_name"`
}

// grokAsks are the tools that wait for the user's answer.
var grokAsks = map[string]bool{"ask_user_question": true, "exit_plan_mode": true}

// readGrokEvents reads the state from the tail of an events.jsonl. A session
// with no events has had no prompt yet, so it is waiting for one.
func readGrokEvents(path string) grokStatus {
	file, err := fsutil.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return grokStatus{state: SessionStateWaiting}
	}
	if err != nil {
		return grokStatus{}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return grokStatus{}
	}
	reader := bufio.NewReader(file)
	if start := info.Size() - grokEventsTailBytes; start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return grokStatus{}
		}
		_, _ = reader.ReadBytes('\n') // the rest of a cut line
	}
	return scanGrokEvents(reader)
}

// scanGrokEvents follows the events of a session. An unanswered permission
// request or question needs input; a prompt being worked on is active.
func scanGrokEvents(reader *bufio.Reader) grokStatus {
	status := grokStatus{state: SessionStateWaiting}
	permissions, questions := 0, 0
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return status // a line without a newline is still being written
		}
		var e grokEvent
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if e.Time.After(status.at) {
			status.at = e.Time
		}
		switch e.Type {
		case "turn_started":
			permissions, questions = 0, 0
			status.model = FirstNonEmpty(e.Model, status.model)
		case "turn_ended":
			permissions, questions = 0, 0
			status.state = SessionStateWaiting
			continue
		case "permission_requested":
			permissions++
		case "permission_resolved":
			permissions = max(permissions-1, 0)
		case "tool_started":
			if grokAsks[e.Tool] {
				questions++
			}
		case "tool_completed":
			if grokAsks[e.Tool] {
				questions = max(questions-1, 0)
			}
		}
		status.state = SessionStateActive
		if permissions+questions > 0 {
			status.state = SessionStateNeedsInput
		}
	}
}

// grokStoreState reads the state of a 2.x session. Its store has no event
// log, so this goes by the last message: a reply without a tool call ends the
// work, and so does usage recorded after the last write, which covers work
// the user stopped. Approval prompts aren't recorded, so NEEDS INPUT is never
// reported.
func (d *discoverer) grokStoreState(dir string, usage GrokUsage) State {
	last, ok, err := d.lastGrokStoreMessage(filepath.Join(dir, grokStoreFile))
	switch {
	case err != nil:
		return SessionStateUnknown
	case !ok || last.Role == "assistant" && !last.HasToolCall():
		return SessionStateWaiting
	}
	if n := len(usage.Turns); n > 0 {
		written := newestModTime(dir, grokStoreFile, grokStoreFile+"-wal")
		if !usage.Turns[n-1].EndedAt.Before(written.Add(-claimTolerance)) {
			return SessionStateWaiting
		}
	}
	return SessionStateActive
}
