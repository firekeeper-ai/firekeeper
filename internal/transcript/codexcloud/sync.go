package codexcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// cacheSchema is the layout version of cached metadata.
const cacheSchema = 1

// SyncOptions configures one Sync.
type SyncOptions struct {
	// Dir is the cache directory, owned by Firekeeper.
	Dir string
	// After skips threads last updated at or before it. Zero keeps all.
	After time.Time
	// Progress receives one line per thread fetched. Nil discards them.
	Progress io.Writer
	// MaxFetch, when positive, caps how many threads are downloaded.
	MaxFetch int
}

// Sync caches every cloud thread newer than opts.After, archived ones
// included, as JSONL files in opts.Dir: <id>.jsonl holds rollout-shaped lines,
// <id>.json the metadata. A thread is downloaded again when its update time
// moves, or when it was still running last time.
//
// Transcripts are only ever appended to, so offsets a reporter saved stay
// valid. Items of a running turn can still change; they are left for a later
// Sync until they are complete.
//
// An error that says the login or the service is unusable (AccountWide) ends
// the Sync. One that concerns a single thread is recorded in Failed.
func Sync(ctx context.Context, c *Client, opts SyncOptions) (cloudsync.Result, error) {
	var res cloudsync.Result
	if opts.Dir == "" {
		return res, errors.New("codexcloud: no cache directory")
	}
	if err := cloudsync.MakeCacheDir(opts.Dir); err != nil {
		return res, fmt.Errorf("codexcloud: %w", err)
	}
	threads, err := c.Threads(ctx, opts.After, false)
	if err != nil {
		return res, err
	}
	archived, err := c.Threads(ctx, opts.After, true)
	if err != nil {
		return res, err
	}
	threads = append(threads, archived...)
	sort.SliceStable(threads, func(i, j int) bool { return threads[i].UpdatedAt.After(threads[j].UpdatedAt) })
	res.Listed = len(threads)
	seen := map[string]bool{}
	for i, t := range threads {
		if seen[t.ID] {
			continue // archived between the two lists
		}
		seen[t.ID] = true
		if cached, ok := readCached(opts.Dir, t.ID); ok && cached.UpdatedAt.Equal(t.UpdatedAt) && !cached.Active {
			res.Current++
			continue
		}
		if opts.MaxFetch > 0 && res.Fetched+len(res.Failed) >= opts.MaxFetch {
			res.Remaining++
			continue
		}
		err := syncThread(ctx, c, opts.Dir, &t)
		switch {
		case err == nil:
			res.Fetched++
			if opts.Progress != nil {
				fmt.Fprintf(opts.Progress, "fetched cloud thread %s (%d events)\n", t.ID, t.Events)
			}
		case ctx.Err() != nil:
			return res, ctx.Err()
		case AccountWide(err):
			res.Remaining += len(threads) - i
			return res, err
		default:
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", t.ID, err))
		}
	}
	return res, nil
}

// syncThread downloads t and appends what its cached transcript lacks.
func syncThread(ctx context.Context, c *Client, dir string, t *Thread) error {
	items, err := c.Items(ctx, t.ID)
	if err != nil {
		return err
	}
	body, state, err := readTranscript(dir, t.ID)
	if err != nil {
		return err
	}
	add := func(l line) error {
		data, err := json.Marshal(l)
		if err != nil {
			return errors.New("codexcloud: encode transcript")
		}
		body = append(append(body, data...), '\n')
		state.lines++
		return nil
	}
	if state.lines == 0 {
		// The parser takes the session id from this record.
		meta := line{Type: "session_meta", Payload: map[string]any{"id": t.ID, "cwd": t.CWD}}
		if !t.CreatedAt.IsZero() {
			meta.Timestamp = t.CreatedAt.Format(time.RFC3339)
		}
		if err := add(meta); err != nil {
			return err
		}
	}
	for _, it := range items {
		// An item that started after the thread was listed belongs to a turn
		// the list did not know about yet.
		if it.running() && (t.Active || it.started.After(t.UpdatedAt.Add(time.Second))) {
			break
		}
		if state.items[it.key] {
			continue
		}
		state.items[it.key] = true
		if t.Model != "" && t.Model != state.model {
			state.model = t.Model
			if err := add(line{Type: "turn_context", Payload: map[string]any{"model": t.Model}}); err != nil {
				return err
			}
		}
		for _, l := range it.lines() {
			if err := add(l); err != nil {
				return err
			}
		}
	}
	t.Schema = cacheSchema
	if t.Events = state.lines; len(state.items) == 0 {
		t.Events = 0 // nothing but the header
	}
	if err := cloudsync.WriteAtomic(transcriptPath(dir, t.ID), body, t.UpdatedAt); err != nil {
		return err
	}
	meta, err := json.Marshal(t)
	if err != nil {
		return errors.New("codexcloud: encode cache metadata")
	}
	return cloudsync.WriteAtomic(metaPath(dir, t.ID), meta, t.UpdatedAt)
}

// transcriptState is what a cached transcript already holds.
type transcriptState struct {
	lines int
	model string
	items map[string]bool
}

func readTranscript(dir, id string) ([]byte, transcriptState, error) {
	state := transcriptState{items: map[string]bool{}}
	body, err := os.ReadFile(transcriptPath(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, state, nil
	}
	if err != nil {
		return nil, state, errors.New("codexcloud: read cached transcript")
	}
	for raw := range bytes.Lines(body) {
		var l struct {
			Type    string `json:"type"`
			Item    string `json:"cloud_item"`
			Payload struct {
				Model string `json:"model"`
			} `json:"payload"`
		}
		if json.Unmarshal(raw, &l) != nil {
			return nil, state, errors.New("codexcloud: cached transcript is damaged")
		}
		state.lines++
		if l.Item != "" {
			state.items[l.Item] = true
		}
		if l.Type == "turn_context" {
			state.model = l.Payload.Model
		}
	}
	return body, state, nil
}

func transcriptPath(dir, id string) string { return filepath.Join(dir, id+".jsonl") }
func metaPath(dir, id string) string       { return filepath.Join(dir, id+".json") }

func readCached(dir, id string) (Thread, bool) {
	data, err := os.ReadFile(metaPath(dir, id))
	if err != nil {
		return Thread{}, false
	}
	var t Thread
	if json.Unmarshal(data, &t) != nil || t.ID != id || t.Schema != cacheSchema {
		return Thread{}, false
	}
	if _, err := os.Stat(transcriptPath(dir, id)); err != nil {
		return Thread{}, false
	}
	return t, true
}
