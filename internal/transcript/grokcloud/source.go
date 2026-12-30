package grokcloud

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/grok"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/pkg/contract"
)

// Source reads the cache Sync writes, for provider grok. It is not registered:
// only a cloud backfill and the daemon's cloud pass use it, in place of the
// local Grok source.
type Source struct {
	// Dir is the cache directory Sync wrote.
	Dir string
	// StatePath is the reporter's state.json. Empty uses the file beside
	// the Firekeeper directory that holds Dir.
	StatePath string
}

var _ cloudsync.Source = (*Source)(nil)

// Locate returns the cached transcript for meta, if there is one.
func (s *Source) Locate(meta session.Meta) ([]string, error) {
	if meta.Provider != "" && meta.Provider != transcript.ProviderGrok || !cloudsync.SafeID(meta.ID) {
		return nil, nil
	}
	path := transcriptPath(s.Dir, meta.ID)
	if _, err := os.Stat(path); err != nil {
		return nil, nil
	}
	return []string{path}, nil
}

// Read parses a cached transcript with the Grok parser, which takes the
// session id from the records.
func (s *Source) Read(path string, fromOffset int64) ([]transcript.Event, int64, error) {
	return (&grok.Source{}).Read(path, fromOffset)
}

// Enumerate lists the cached agents, newest update first. Agents with no
// finished run are left out.
func (s *Source) Enumerate(ctx context.Context, opts reader.EnumerateOptions) ([]session.Meta, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*.json"))
	if err != nil {
		return nil, errors.New("grokcloud: search cache")
	}
	var metas []session.Meta
	bad := 0
	offsets := s.uploadOffsets()
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, ok := readCached(s.Dir, strings.TrimSuffix(filepath.Base(path), ".json"))
		if !ok {
			bad++
			continue
		}
		if info.Events == 0 || !opts.ModifiedAfter.IsZero() && !info.UpdatedAt.After(opts.ModifiedAfter) && !s.unsent(info.ID, offsets) {
			continue
		}
		meta := metaFor(s.Dir, info)
		if opts.Skip != nil && opts.Skip(meta) {
			continue
		}
		metas = append(metas, meta)
	}
	reader.SortNewestFirst(metas, nil)
	if bad > 0 {
		return metas, &session.Warning{Message: "grokcloud: skipped unreadable cache entries"}
	}
	return metas, nil
}

func (s *Source) stateFile() string {
	if s.StatePath != "" {
		return s.StatePath
	}
	return filepath.Join(filepath.Dir(filepath.Dir(s.Dir)), "state.json")
}

func (s *Source) uploadOffsets() map[string]int64 {
	state, err := reporter.LoadState(s.stateFile())
	if err != nil || state == nil {
		return nil
	}
	out := make(map[string]int64, len(state.Files))
	for path, pos := range state.Files {
		out[path] = pos.Offset
		if abs, err := filepath.Abs(path); err == nil {
			out[abs] = pos.Offset
		}
	}
	return out
}

// unsent reports whether a cached transcript has grown past the reporter's
// saved offset. A session that was never uploaded is left to the lookback
// and to backfill. A #201 cache with a correction line and no flag is
// eligible the same way, because the file is larger than the offset.
func (s *Source) unsent(id string, offsets map[string]int64) bool {
	path := transcriptPath(s.Dir, id)
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	offset, ok := offsets[abs]
	if !ok {
		offset, ok = offsets[path]
	}
	return ok && info.Size() > offset
}

// cloudRoot is the directory shown for a cloud agent, followed by its
// repository. The API reports no directory, and this is not one on this
// machine.
const cloudRoot = "/grok-cloud"

func metaFor(dir string, info agentInfo) session.Meta {
	cwd := path.Join(cloudRoot, info.Repo)
	meta := session.Meta{
		ID:             info.ID,
		Provider:       transcript.ProviderGrok,
		Origin:         string(contract.OriginCloud),
		State:          session.SessionStateEnded,
		CWD:            cwd,
		Project:        path.Base(cwd),
		Title:          info.Name,
		Branch:         info.Branch,
		GitBranch:      info.Branch,
		RolloutPath:    transcriptPath(dir, info.ID),
		UpdatedAt:      info.UpdatedAt,
		LastActivityAt: &info.UpdatedAt,
	}
	if !info.CreatedAt.IsZero() {
		meta.StartedAt = &info.CreatedAt
	}
	return meta
}
