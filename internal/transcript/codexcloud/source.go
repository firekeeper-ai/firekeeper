package codexcloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/codex"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/pkg/contract"
)

// Source reads the cache Sync writes, for provider codex. It is not
// registered: only a cloud backfill and the daemon's cloud pass use it, in
// place of the local Codex source.
type Source struct {
	// Dir is the cache directory Sync wrote.
	Dir string
}

var _ cloudsync.Source = (*Source)(nil)

// Locate returns the cached transcript for meta, if there is one.
func (s *Source) Locate(meta session.Meta) ([]string, error) {
	if meta.Provider != "" && meta.Provider != transcript.ProviderCodex || !session.ValidUUID(meta.ID) {
		return nil, nil
	}
	path := transcriptPath(s.Dir, meta.ID)
	if _, err := os.Stat(path); err != nil {
		return nil, nil
	}
	return []string{path}, nil
}

// Read parses a cached transcript with the Codex parser, which takes the
// session id from the first record.
func (s *Source) Read(path string, fromOffset int64) ([]transcript.Event, int64, error) {
	return (&codex.Source{}).Read(path, fromOffset)
}

// Enumerate lists the cached threads, newest update first. Threads with no
// items are left out.
func (s *Source) Enumerate(ctx context.Context, opts reader.EnumerateOptions) ([]session.Meta, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*.json"))
	if err != nil {
		return nil, errors.New("codexcloud: search cache")
	}
	var metas []session.Meta
	bad := 0
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t, ok := readCached(s.Dir, strings.TrimSuffix(filepath.Base(path), ".json"))
		if !ok {
			bad++
			continue
		}
		if t.Events == 0 || !opts.ModifiedAfter.IsZero() && !t.UpdatedAt.After(opts.ModifiedAfter) {
			continue
		}
		meta := metaFor(s.Dir, t)
		if opts.Skip != nil && opts.Skip(meta) {
			continue
		}
		metas = append(metas, meta)
	}
	reader.SortNewestFirst(metas, nil)
	if bad > 0 {
		return metas, &session.Warning{Message: "codexcloud: skipped unreadable cache entries"}
	}
	return metas, nil
}

// cloudRoot is the directory shown for a thread that reports none. Neither it
// nor a reported one is a path on this machine.
const cloudRoot = "/codex-cloud"

func metaFor(dir string, t Thread) session.Meta {
	cwd := t.CWD
	if cwd == "" {
		cwd = cloudRoot
	}
	meta := session.Meta{
		ID:          t.ID,
		Provider:    transcript.ProviderCodex,
		Origin:      string(contract.OriginCloud),
		State:       session.SessionStateEnded,
		CWD:         cwd,
		Project:     filepath.Base(filepath.Clean(cwd)),
		Model:       t.Model,
		Title:       t.Title,
		Branch:      t.Branch,
		GitBranch:   t.Branch,
		RolloutPath: transcriptPath(dir, t.ID),
		UpdatedAt:   t.UpdatedAt,
		ParentID:    t.ParentID,
	}
	if !t.CreatedAt.IsZero() {
		meta.StartedAt = &t.CreatedAt
	}
	meta.LastActivityAt = &t.UpdatedAt
	return meta
}
