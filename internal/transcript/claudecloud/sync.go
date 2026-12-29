package claudecloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// cacheSchema is the layout version of cached metadata. Raising it makes the
// next Sync download every session again. 1 added Repo.
const cacheSchema = 1

// SyncOptions configures one Sync.
type SyncOptions struct {
	// Dir is the cache directory, owned by Firekeeper.
	Dir string
	// After skips sessions last updated at or before it. Zero keeps all.
	After time.Time
	// Progress receives one line per session fetched. Nil discards them.
	Progress io.Writer
	// MaxFetch, when positive, caps how many sessions have their events
	// downloaded in one Sync. The rest are counted in Remaining and left
	// for a later Sync, so one daemon pass stays short and polite.
	MaxFetch int
	// Projects also syncs Claude project sessions, which the list leaves
	// out: SessionIDs, those cached by an earlier Sync, and every thread
	// their transcripts started. Each costs one extra request.
	Projects bool
	// SessionIDs are sessions to look up by id. Used only with Projects.
	SessionIDs []string
}

// SyncResult counts what one Sync did. It holds no transcript data.
type SyncResult struct {
	// Listed is the number of sessions the API reported.
	Listed int
	// Projects is the number of project sessions found by id. They count in
	// the fields below like listed ones.
	Projects int
	// Fetched sessions had their events downloaded; Current were already
	// cached at the same update time; Skipped fell before After.
	Fetched, Current, Skipped int
	// Remaining counts sessions that needed a download but were left for a
	// later Sync by MaxFetch.
	Remaining int
	// Failed holds one message per session that could not be cached. The
	// rest of the pass still ran.
	Failed []string
}

// Sync caches every cloud session newer than opts.After as JSONL files in
// opts.Dir: <id>.jsonl holds the user and assistant events, <id>.json the
// metadata. A session is downloaded again only when the API reports a newer
// update time, and its file is rewritten with the same leading lines, so
// offsets a reporter saved stay valid and a rerun uploads only what is new.
//
// Download errors are split in two. One that says the login or the API is
// unusable right now (AccountWide: 401, 403, 408, 429, 5xx, or no reply)
// ends the Sync with that error, so the daemon backs off rather than asking
// for the next session. One that concerns only this session (404 because it
// was deleted, a malformed page, too many pages, a cache write failure) is
// recorded in Failed and the Sync goes on; that session is asked for again
// on the next pass, one request per pass, and still counts toward MaxFetch.
func Sync(ctx context.Context, c *Client, opts SyncOptions) (SyncResult, error) {
	var res SyncResult
	if opts.Dir == "" {
		return res, errors.New("claudecloud: no cache directory")
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return res, errors.New("claudecloud: create cache directory")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(opts.Dir, 0o700); err != nil {
			return res, errors.New("claudecloud: protect cache directory")
		}
	}
	sessions, err := c.Sessions(ctx)
	if err != nil {
		return res, err
	}
	res.Listed = len(sessions)
	for _, info := range sessions {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if err := syncSession(ctx, c, opts, info, &res); err != nil {
			if AccountWide(err) {
				// The login or the API is the problem, not this session:
				// every further request would fail the same way. Stop here
				// so the caller backs off. Sessions cached so far stay.
				res.Remaining += remainingAfter(sessions, info.ID)
			}
			return res, err
		}
	}
	if !opts.Projects {
		return res, nil
	}
	return res, syncProjects(ctx, c, opts, sessions, &res)
}

// syncSession brings one session's cache entry up to date and counts the
// outcome in res. It returns an error only when the Sync must stop.
func syncSession(ctx context.Context, c *Client, opts SyncOptions, info SessionInfo, res *SyncResult) error {
	if !opts.After.IsZero() && !info.UpdatedAt.After(opts.After) {
		res.Skipped++
		return nil
	}
	if cached, ok := readCached(opts.Dir, info.ID); ok && cached.UpdatedAt.Equal(info.UpdatedAt) {
		res.Current++
		return nil
	}
	if opts.MaxFetch > 0 && res.Fetched+len(res.Failed) >= opts.MaxFetch {
		res.Remaining++
		return nil
	}
	events, err := c.Events(ctx, info.ID)
	if err != nil {
		return sessionFailed(ctx, info.ID, err, res)
	}
	lines := transcriptLines(events)
	info.Events = len(lines)
	info.Schema = cacheSchema
	if err := writeCached(opts.Dir, info, lines); err != nil {
		return sessionFailed(ctx, info.ID, err, res)
	}
	res.Fetched++
	if opts.Progress != nil {
		fmt.Fprintf(opts.Progress, "fetched cloud session %s (%d events)\n", info.ID, info.Events)
	}
	return nil
}

// sessionFailed records a failure that concerns only this session, and
// returns one that must stop the Sync.
func sessionFailed(ctx context.Context, id string, err error, res *SyncResult) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if AccountWide(err) {
		return err
	}
	res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", id, err))
	return nil
}

// syncProjects looks up project sessions by id and follows the threads they
// started. listed sessions are already done.
func syncProjects(ctx context.Context, c *Client, opts SyncOptions, listed []SessionInfo, res *SyncResult) error {
	seen := make(map[string]bool, len(listed))
	for _, info := range listed {
		seen[info.ID] = true
	}
	cached, err := cachedUnlisted(opts.Dir)
	if err != nil {
		return err
	}
	queue := append(append([]string{}, opts.SessionIDs...), cached...)
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		info, err := c.Session(ctx, id)
		if err != nil {
			if err := sessionFailed(ctx, id, err, res); err != nil {
				return err
			}
			continue
		}
		res.Projects++
		info.Unlisted = true
		if err := syncSession(ctx, c, opts, info, res); err != nil {
			return err
		}
		if _, ok := readCached(opts.Dir, id); !ok {
			continue // skipped or failed: no transcript to follow
		}
		threads, err := startedThreads(transcriptPath(opts.Dir, id))
		if err != nil {
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		queue = append(queue, threads...)
	}
	return nil
}

// remainingAfter counts the sessions listed after id, which a stopped Sync
// did not look at. It is an upper bound on the work left.
func remainingAfter(sessions []SessionInfo, id string) int {
	for i, info := range sessions {
		if info.ID == id {
			return len(sessions) - i
		}
	}
	return 0
}

// transcriptLines converts API events into Claude Code transcript lines.
// Only user and assistant events are conversation; the rest is session
// plumbing (control messages, rate limits, environment logs) and is dropped.
// Each line is the event as received, with `timestamp` filled from
// `created_at` when absent (prompts arrive without one) and sub-agent
// messages marked `isSidechain`. Key order is the encoder's, so the same
// event always produces the same bytes.
func transcriptLines(events []Event) [][]byte {
	var lines [][]byte
	for _, e := range events {
		if e.Type != "user" && e.Type != "assistant" {
			continue
		}
		var rec map[string]json.RawMessage
		if json.Unmarshal(e.Raw, &rec) != nil {
			continue
		}
		if !hasString(rec["timestamp"]) && e.CreatedAt != "" {
			ts, _ := json.Marshal(e.CreatedAt)
			rec["timestamp"] = ts
		}
		if raw, ok := rec["parent_tool_use_id"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && len(raw) > 0 {
			rec["isSidechain"] = json.RawMessage("true")
		}
		line, err := json.Marshal(rec)
		if err != nil {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

func hasString(raw json.RawMessage) bool {
	var s string
	return json.Unmarshal(raw, &s) == nil && s != ""
}

func transcriptPath(dir, id string) string { return filepath.Join(dir, id+".jsonl") }
func metaPath(dir, id string) string       { return filepath.Join(dir, id+".json") }

func readCached(dir, id string) (SessionInfo, bool) {
	if !safeID(id) {
		return SessionInfo{}, false
	}
	data, err := os.ReadFile(metaPath(dir, id))
	if err != nil {
		return SessionInfo{}, false
	}
	var info SessionInfo
	if json.Unmarshal(data, &info) != nil || info.ID != id || info.Schema != cacheSchema {
		return SessionInfo{}, false
	}
	if _, err := os.Stat(transcriptPath(dir, id)); err != nil {
		return SessionInfo{}, false
	}
	return info, true
}

// writeCached writes the transcript, then the metadata that marks it
// complete, each through a rename so a crash never leaves a torn file.
func writeCached(dir string, info SessionInfo, lines [][]byte) error {
	var body bytes.Buffer
	for _, line := range lines {
		body.Write(line)
		body.WriteByte('\n')
	}
	if err := writeAtomic(transcriptPath(dir, info.ID), body.Bytes(), info.UpdatedAt); err != nil {
		return err
	}
	meta, err := json.Marshal(info)
	if err != nil {
		return errors.New("encode cache metadata")
	}
	return writeAtomic(metaPath(dir, info.ID), meta, info.UpdatedAt)
}

func writeAtomic(path string, data []byte, mtime time.Time) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return errors.New("write cache file")
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := os.Chmod(name, 0o600); err != nil {
		tmp.Close()
		return errors.New("write cache file")
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return errors.New("write cache file")
	}
	if err := tmp.Close(); err != nil {
		return errors.New("write cache file")
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(name, mtime, mtime)
	}
	if err := os.Rename(name, path); err != nil {
		return errors.New("write cache file")
	}
	return nil
}
