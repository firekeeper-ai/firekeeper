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

	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// cacheSchema is the layout version of cached metadata.
const cacheSchema = 1

// SyncOptions configures one Sync.
type SyncOptions struct {
	// Dir is the cache directory, owned by Firekeeper.
	Dir string
	// After skips agents last updated at or before it. Zero keeps all.
	After time.Time
	// Progress receives one line per agent fetched. Nil discards them.
	Progress io.Writer
	// MaxFetch, when positive, caps how many agents, and how many runs in
	// all, are downloaded.
	MaxFetch int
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
	// Events is the number of transcript lines.
	Events int `json:"events"`
}

// Sync caches every cloud agent newer than opts.After, archived ones included,
// in opts.Dir: <id>.jsonl holds the transcript, <id>.json the metadata. An
// agent is read again when its update time moves, or when it had a run in
// progress last time.
//
// Transcripts are only ever appended to, so offsets a reporter saved stay
// valid. A run is added once it is over.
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
	agents, err := c.agents(ctx)
	if err != nil {
		return res, err
	}
	res.Listed = len(agents)
	slices.SortStableFunc(agents, func(a, b apiAgent) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	seen := map[string]bool{}
	runsLeft := opts.MaxFetch // of no meaning when MaxFetch is zero
	for i, a := range agents {
		if seen[a.ID] {
			continue // the list moved while it was read
		}
		seen[a.ID] = true
		if !opts.After.IsZero() && !a.UpdatedAt.After(opts.After) {
			res.Skipped++
			continue
		}
		if !cloudsync.SafeID(a.ID) {
			res.Failed = append(res.Failed, "an agent has an id that is not safe to use as a file name")
			continue
		}
		if cached, ok := readCached(opts.Dir, a.ID); ok && cached.UpdatedAt.Equal(a.UpdatedAt) && !cached.Pending {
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
		got, err := syncAgent(ctx, c, opts.Dir, a, limit)
		runsLeft -= got.runs
		switch {
		case ctx.Err() != nil:
			return res, ctx.Err()
		case err != nil && AccountWide(err):
			if got.runs > 0 {
				res.Fetched++
			}
			res.Remaining += len(agents) - i
			return res, err
		case err != nil:
			if got.runs > 0 {
				res.Fetched++
			}
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", a.ID, err))
			continue
		case got.runs == 0 && !got.changed:
			res.Current++
		default:
			res.Fetched++
			if opts.Progress != nil {
				fmt.Fprintf(opts.Progress, "fetched cloud agent %s (%d events)\n", a.ID, got.events)
			}
		}
		if got.more {
			res.Remaining++
		}
	}
	return res, nil
}

// synced is what syncAgent did.
type synced struct {
	runs, events int
	// changed is true when the metadata moved, more when limit left runs out.
	changed, more bool
}

// syncAgent appends the runs of a that its cached transcript lacks, at most
// limit of them unless it is negative. Runs downloaded before an error are
// kept.
func syncAgent(ctx context.Context, c *Client, dir string, a apiAgent, limit int) (synced, error) {
	var res synced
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
	var usage map[string]apiTokens
	if len(runs) > 0 {
		if usage, err = c.usage(ctx, a.ID); err != nil && AccountWide(err) {
			return res, err
		}
	}
	cached, _ := readCached(dir, a.ID)
	info := agentInfo{
		Schema: cacheSchema, ID: a.ID, Name: full.Name, Branch: cached.Branch,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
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
	info.Events, res.events = t.lines, t.lines
	res.changed = info != cached
	if ctx.Err() != nil || !res.changed && res.runs == 0 {
		return res, failure
	}
	if res.runs > 0 || t.lines == 0 {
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
	t := &transcriptFile{runs: map[string]bool{}}
	body, err := os.ReadFile(transcriptPath(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, errors.New("grokcloud: read cached transcript")
	}
	for raw := range bytes.Lines(body) {
		var l struct {
			Run string `json:"cloud_run_done"`
		}
		if json.Unmarshal(raw, &l) != nil {
			return nil, errors.New("grokcloud: cached transcript is damaged")
		}
		t.lines++
		if l.Run != "" {
			t.runs[l.Run] = true
		}
	}
	t.body = body
	return t, nil
}
