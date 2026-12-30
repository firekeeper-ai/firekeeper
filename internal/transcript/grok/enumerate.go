package grok

import (
	"context"
	"os"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

// Enumerate lists historical sessions from their metadata files, without
// opening a transcript. Subagent sessions are left out, because the usage of
// the session that started them includes theirs. So are sessions that never
// got a prompt, which have no transcript.
func (s *Source) Enumerate(ctx context.Context, opts reader.EnumerateOptions) ([]session.Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	home, err := s.home()
	if err != nil {
		return nil, err
	}
	clean := session.SanitizeProcessCommand
	var metas []session.Meta
	for _, found := range session.GrokSessions(home, time.Time{}) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if found.Subagent {
			continue
		}
		path := found.TranscriptPath()
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		changed := info.ModTime()
		if found.Unified {
			changed = session.GrokStoreModTime(found.Dir)
		}
		if !opts.ModifiedAfter.IsZero() && !changed.After(opts.ModifiedAfter) {
			continue
		}
		meta := session.Meta{
			ID: found.ID, Provider: transcript.ProviderGrok, State: session.SessionStateEnded,
			RolloutPath: path, Source: session.GrokSource,
			Model: clean(found.Model), Title: clean(found.Title), CWD: clean(found.CWD), GitBranch: clean(found.Branch),
		}
		meta.Name = meta.Title
		if opts.Skip != nil && opts.Skip(meta) {
			continue
		}
		meta.Project = reader.ProjectName(meta.CWD)
		if !found.CreatedAt.IsZero() {
			started := found.CreatedAt
			meta.StartedAt = &started
		}
		if found.UpdatedAt.After(changed) {
			changed = found.UpdatedAt
		}
		meta.LastActivityAt, meta.UpdatedAt = &changed, changed
		metas = append(metas, meta)
	}
	reader.SortNewestFirst(metas, nil)
	return metas, nil
}
