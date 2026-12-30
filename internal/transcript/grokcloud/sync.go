package grokcloud

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// cacheSchema is the layout version of cached metadata.
const cacheSchema = 1

// usageRetryFor is how long after a run ends Firekeeper keeps asking the
// usage endpoint. The API records tokens after a run finishes, and a later
// pass appends them; after this age a missing count is left as it is.
const usageRetryFor = 7 * 24 * time.Hour

// SyncOptions configures one Sync.
type SyncOptions struct {
	// Dir is the cache directory, owned by Firekeeper.
	Dir string
	// After skips agents last updated at or before it. Zero keeps all.
	After time.Time
	// Progress receives one line per agent fetched. Nil discards them.
	Progress io.Writer
	// MaxFetch, when positive, caps how many agents, and how many runs in
	// all, are downloaded. Usage retries have the same cap, counted apart.
	MaxFetch int
	// Now is the clock used to stop asking for late usage. Zero means
	// time.Now.
	Now time.Time
}

// agentInfo is the cached metadata of one agent.
type agentInfo struct {
	Schema    int       `json:"schema"`
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	Repo      string    `json:"repo,omitempty"` // owner/name
	Branch    string    `json:"branch,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Pending is true when some run was not over, or not downloaded yet.
	Pending bool `json:"pending,omitempty"`
	// UsageSettled is true when every finished run has usage-endpoint
	// tokens, or is older than usageRetryFor. Old caches leave it false so
	// a later pass can still fill in missing counts.
	UsageSettled bool `json:"usage_settled,omitempty"`
	// UsageCheckedAt is when this agent last had a usage retry, so a later
	// pass can start with the agents checked longest ago.
	UsageCheckedAt time.Time `json:"usage_checked_at,omitzero"`
	// Corrected is true when a usage correction has been appended. Upload
	// eligibility uses unsent bytes, not this flag.
	Corrected bool `json:"corrected,omitempty"`
	// Events is the number of transcript lines.
	Events int `json:"events"`
}

// Sync caches every cloud agent newer than opts.After, archived ones included,
// in opts.Dir: <id>.jsonl holds the transcript, <id>.json the metadata. An
// agent is read again when its update time moves, when it had a run in
// progress last time, or when a finished run is still waiting for tokens.
//
// Transcripts are only ever appended to, so offsets a reporter saved stay
// valid. A run is added once it is over. Tokens the usage endpoint records
// later are appended as a correction, never written over the original line.
//
// An error that says the key or the API is unusable (AccountWide) ends the
// Sync. One that concerns a single agent is recorded in Failed.
func Sync(ctx context.Context, c *Client, opts SyncOptions) (cloudsync.Result, error) {
	var res cloudsync.Result
	if opts.Dir == "" {
		return res, errors.New("grokcloud: no cache directory")
	}
	if err := cloudsync.MakeCacheDir(opts.Dir); err != nil {
		return res, fmt.Errorf("grokcloud: %w", err)
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	agents, err := c.agents(ctx)
	if err != nil {
		return res, err
	}
	res.Listed = len(agents)
	slices.SortStableFunc(agents, func(a, b apiAgent) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	seen := map[string]bool{}
	runsLeft := opts.MaxFetch // of no meaning when MaxFetch is zero
	var retries []usageRetry
	for i, a := range agents {
		if seen[a.ID] {
			continue // the list moved while it was read
		}
		seen[a.ID] = true
		if !cloudsync.SafeID(a.ID) {
			res.Failed = append(res.Failed, "an agent has an id that is not safe to use as a file name")
			continue
		}
		cached, haveCache := readCached(opts.Dir, a.ID)
		awaiting, awaitErr := agentAwaitsUsage(opts.Dir, cached, haveCache, now)
		if awaitErr != nil {
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", a.ID, awaitErr))
			continue
		}
		if !opts.After.IsZero() && !a.UpdatedAt.After(opts.After) && !awaiting {
			if haveCache && !cached.UsageSettled {
				if err := persistUsageSettled(ctx, opts.Dir, cached, now); err != nil {
					res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", a.ID, err))
					continue
				}
			}
			res.Skipped++
			continue
		}
		usageOnly := haveCache && cached.UpdatedAt.Equal(a.UpdatedAt) && !cached.Pending && awaiting
		if usageOnly {
			retries = append(retries, usageRetry{agent: a, checked: cached.UsageCheckedAt})
			continue
		}
		if haveCache && cached.UpdatedAt.Equal(a.UpdatedAt) && !cached.Pending && !awaiting {
			if !cached.UsageSettled {
				if err := persistUsageSettled(ctx, opts.Dir, cached, now); err != nil {
					res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", a.ID, err))
					continue
				}
			}
			res.Current++
			continue
		}
		if opts.MaxFetch > 0 && (res.Fetched+len(res.Failed) >= opts.MaxFetch || runsLeft <= 0) {
			res.Remaining++
			continue
		}
		limit := -1
		if opts.MaxFetch > 0 {
			limit = runsLeft
		}
		got, err := syncAgent(ctx, c, opts.Dir, a, limit, now)
		runsLeft -= got.runs
		if stop, done := finishSyncAgent(ctx, &res, agents, i, a, got, err, opts.Progress); stop {
			return res, done
		}
	}
	if err := retryUsage(ctx, c, opts, now, retries, &res); err != nil {
		return res, err
	}
	return res, nil
}

type usageRetry struct {
	agent   apiAgent
	checked time.Time
}

// retryUsage asks the usage endpoint for agents that are otherwise unchanged.
// It has its own cap, starts with the agents checked longest ago, and does
// not set Remaining: leftover retries wait for the normal poll interval.
func retryUsage(ctx context.Context, c *Client, opts SyncOptions, now time.Time, retries []usageRetry, res *cloudsync.Result) error {
	slices.SortStableFunc(retries, func(a, b usageRetry) int {
		if n := a.checked.Compare(b.checked); n != 0 {
			return n
		}
		return a.agent.UpdatedAt.Compare(b.agent.UpdatedAt)
	})
	budget := opts.MaxFetch
	for i, item := range retries {
		if budget > 0 && i >= budget {
			break
		}
		got, err := syncAgent(ctx, c, opts.Dir, item.agent, -1, now)
		if stop, done := finishSyncAgent(ctx, res, nil, 0, item.agent, got, err, opts.Progress); stop {
			return done
		}
	}
	return nil
}

func finishSyncAgent(ctx context.Context, res *cloudsync.Result, agents []apiAgent, i int, a apiAgent, got synced, err error, progress io.Writer) (bool, error) {
	if got.warning != "" {
		res.Warnings = append(res.Warnings, got.warning)
	}
	switch {
	case ctx.Err() != nil:
		return true, ctx.Err()
	case err != nil && AccountWide(err):
		if got.runs > 0 || got.changed {
			res.Fetched++
		}
		if agents != nil {
			res.Remaining += len(agents) - i
		}
		return true, err
	case err != nil:
		if got.runs > 0 || got.changed {
			res.Fetched++
		}
		res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", a.ID, err))
		return false, nil
	case got.runs == 0 && !got.changed:
		res.Current++
	default:
		res.Fetched++
		if progress != nil {
			fmt.Fprintf(progress, "fetched cloud agent %s (%d events)\n", a.ID, got.events)
		}
	}
	if got.more {
		res.Remaining++
	}
	return false, nil
}

// synced is what syncAgent did.
type synced struct {
	runs, events int
	// changed is true when the metadata moved, more when limit left runs out.
	changed, more bool
	warning       string
}

// agentAwaitsUsage reports whether a cached agent still needs the usage
// endpoint. Metadata written by this version records the answer; an older
// cache is scanned. An unfinished later run does not hide finished runs
// that are still waiting for tokens. A transcript that cannot be read is
// not treated as settled.
func agentAwaitsUsage(dir string, cached agentInfo, haveCache bool, now time.Time) (bool, error) {
	if !haveCache || cached.UsageSettled {
		return false, nil
	}
	t, err := readTranscript(dir, cached.ID)
	if err != nil {
		return true, err
	}
	return t.needsUsage(now, cached.UpdatedAt), nil
}

// syncAgent appends the runs of a that its cached transcript lacks, at most
// limit of them unless it is negative. Runs downloaded before an error are
// kept. Late usage is appended as a correction.
func syncAgent(ctx context.Context, c *Client, dir string, a apiAgent, limit int, now time.Time) (synced, error) {
	var res synced
	unlock, err := cloudsync.LockCache(ctx, dir, a.ID)
	if err != nil {
		return res, err
	}
	defer unlock()

	full, err := c.agent(ctx, a.ID)
	if err != nil {
		return res, err
	}
	t, err := readTranscript(dir, a.ID)
	if err != nil {
		return res, err
	}
	runs, err := c.runs(ctx, a.ID, t.runs)
	if err != nil {
		return res, err
	}
	needUsage := len(runs) > 0 || t.needsUsage(now, a.UpdatedAt)
	var usage map[string]runUsage
	if needUsage {
		if usage, err = c.usage(ctx, a.ID); err != nil {
			if AccountWide(err) {
				return res, err
			}
			res.warning = fmt.Sprintf("%s: usage: %v", a.ID, err)
			usage = nil
		}
	}
	cached, _ := readCached(dir, a.ID)
	info := agentInfo{
		Schema: cacheSchema, ID: a.ID, Name: full.Name, Branch: cached.Branch,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, UsageCheckedAt: cached.UsageCheckedAt,
	}
	if needUsage && len(runs) == 0 {
		info.UsageCheckedAt = now
	}
	if len(full.Repos) > 0 {
		info.Repo = repoName(full.Repos[0].URL)
	}
	var failure error
	for _, r := range runs {
		for _, b := range r.Git.Branches {
			info.Branch = cmp.Or(b.Branch, info.Branch)
			info.Repo = cmp.Or(info.Repo, repoName(b.RepoURL))
		}
		if !r.ended() {
			info.Pending = true
			break
		}
		if res.runs == limit {
			info.Pending, res.more = true, true
			break
		}
		if failure = t.add(ctx, c, a.ID, r, usage); failure != nil {
			info.Pending = true
			break
		}
		res.runs++
	}
	if usage != nil {
		if warn := t.applyUsage(a.ID, usage, now); warn != "" && res.warning == "" {
			res.warning = warn
		}
	}
	info.UsageSettled = !info.Pending && !t.needsUsage(now, a.UpdatedAt)
	info.Corrected = cached.Corrected || t.corrected
	info.Events, res.events = t.lines, t.lines
	res.changed = info != cached || t.dirty
	if ctx.Err() != nil || !res.changed && res.runs == 0 {
		return res, failure
	}
	if t.dirty || t.lines == 0 {
		if err := cloudsync.WriteAtomic(transcriptPath(dir, a.ID), t.body, a.UpdatedAt); err != nil {
			return synced{}, err
		}
	}
	meta, err := json.Marshal(info)
	if err != nil {
		return synced{}, errors.New("grokcloud: encode cache metadata")
	}
	if err := cloudsync.WriteAtomic(metaPath(dir, a.ID), meta, a.UpdatedAt); err != nil {
		return synced{}, err
	}
	return res, failure
}

// applyUsage appends a correction for each finished run whose usage-endpoint
// tokens are now recorded and higher than what the transcript already has.
func (t *transcriptFile) applyUsage(agent string, usage map[string]runUsage, now time.Time) string {
	var warn string
	for id := range t.runs {
		u, ok := usage[id]
		if !ok || !u.recorded {
			continue
		}
		have := t.usage[id]
		if have.fromAPI {
			continue
		}
		want := grokTokens(u.tokens)
		delta, mismatch := correctionTokens(have.tokens, want)
		if mismatch && warn == "" {
			warn = fmt.Sprintf("%s: usage: cached tokens do not match the recorded count for a run", agent)
		}
		at := have.ended
		if at.IsZero() {
			at = now
		}
		if err := t.correct(agent, id, at, delta); err != nil && warn == "" {
			warn = fmt.Sprintf("%s: usage: %v", agent, err)
			continue
		}
		if tokensZero(delta) {
			if err := t.settle(agent, id, at); err != nil && warn == "" {
				warn = fmt.Sprintf("%s: usage: %v", agent, err)
			}
		}
	}
	return warn
}

// persistUsageSettled records that an agent no longer needs usage retries,
// so later polls do not reread its transcript. It rechecks under the lock
// so a concurrent import cannot be marked settled by mistake.
func persistUsageSettled(ctx context.Context, dir string, cached agentInfo, now time.Time) error {
	unlock, err := cloudsync.LockCache(ctx, dir, cached.ID)
	if err != nil {
		return err
	}
	defer unlock()
	info, ok := readCached(dir, cached.ID)
	if !ok || info.UsageSettled {
		return nil
	}
	t, err := readTranscript(dir, info.ID)
	if err != nil {
		return err
	}
	if info.Pending || t.needsUsage(now, info.UpdatedAt) {
		return nil
	}
	info.UsageSettled = true
	meta, err := json.Marshal(info)
	if err != nil {
		return errors.New("grokcloud: encode cache metadata")
	}
	return cloudsync.WriteAtomic(metaPath(dir, info.ID), meta, info.UpdatedAt)
}

func transcriptPath(dir, id string) string { return filepath.Join(dir, id+".jsonl") }
func metaPath(dir, id string) string       { return filepath.Join(dir, id+".json") }

func readCached(dir, id string) (agentInfo, bool) {
	data, err := os.ReadFile(metaPath(dir, id))
	if err != nil {
		return agentInfo{}, false
	}
	var info agentInfo
	if json.Unmarshal(data, &info) != nil || info.ID != id || info.Schema != cacheSchema {
		return agentInfo{}, false
	}
	if _, err := os.Stat(transcriptPath(dir, id)); err != nil {
		return agentInfo{}, false
	}
	return info, true
}

// readTranscript reads a cached transcript, or an empty one.
func readTranscript(dir, id string) (*transcriptFile, error) {
	t := &transcriptFile{runs: map[string]bool{}, usage: map[string]cachedRun{}}
	body, err := os.ReadFile(transcriptPath(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, errors.New("grokcloud: read cached transcript")
	}
	for raw := range bytes.Lines(body) {
		var l struct {
			TimestampUS int64  `json:"timestamp_us"`
			Run         string `json:"cloud_run_done"`
			Correction  string `json:"cloud_run_usage"`
			FromAPI     bool   `json:"cloud_usage"`
			Params      struct {
				Update struct {
					Usage *session.GrokTokens `json:"usage"`
				} `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal(raw, &l) != nil {
			return nil, errors.New("grokcloud: cached transcript is damaged")
		}
		t.lines++
		ended := time.Time{}
		if l.TimestampUS > 0 {
			ended = time.UnixMicro(l.TimestampUS).UTC()
		}
		var tokens session.GrokTokens
		if l.Params.Update.Usage != nil {
			tokens = *l.Params.Update.Usage
		}
		switch {
		case l.Run != "":
			t.runs[l.Run] = true
			t.usage[l.Run] = cachedRun{tokens: tokens, fromAPI: l.FromAPI, ended: ended}
		case l.Correction != "":
			t.corrected = true
			prev := t.usage[l.Correction]
			prev.tokens.Input += tokens.Input
			prev.tokens.Output += tokens.Output
			prev.tokens.CacheRead += tokens.CacheRead
			prev.tokens.CacheWrite += tokens.CacheWrite
			prev.fromAPI = prev.fromAPI || l.FromAPI
			if prev.ended.IsZero() {
				prev.ended = ended
			}
			t.usage[l.Correction] = prev
		}
	}
	t.body = body
	return t, nil
}
