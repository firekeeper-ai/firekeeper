package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

// Enumerate lists historical session transcripts, and each subagent's as a
// session linked to the one that started it. Project directory names are lossy
// encodings, so cwd is read from a bounded transcript head, never guessed from
// the directory name.
func (s *Source) Enumerate(ctx context.Context, opts reader.EnumerateOptions) ([]session.Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := s.configDir()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, pattern := range transcriptGlobs(dir) {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil, errors.New("claude: search transcripts failed")
		}
		paths = append(paths, matches...)
	}
	type candidate struct {
		path  string
		mtime time.Time
	}
	byID := map[string]candidate{}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := strings.ToLower(sessionIDFromPath(path))
		if id == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if !opts.ModifiedAfter.IsZero() && !info.ModTime().After(opts.ModifiedAfter) {
			continue
		}
		if previous, exists := byID[id]; exists && !info.ModTime().After(previous.mtime) {
			continue
		}
		byID[id] = candidate{path: path, mtime: info.ModTime()}
	}
	var metas []session.Meta
	bad := 0
	parentCWD := parentCWDs(ctx)
	for _, c := range byID {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		meta, err := readSessionHead(ctx, c.path)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			bad++
			continue
		}
		sessionCWD := parentCWD(c.path)
		meta.CWD = session.FirstNonEmpty(meta.CWD, sessionCWD)
		meta.ID = sessionIDFromPath(c.path)
		meta.Provider = transcript.ProviderClaude
		meta.State = session.SessionStateEnded
		meta.RolloutPath = c.path
		meta.LastActivityAt = &c.mtime
		meta.UpdatedAt = c.mtime
		meta.Project = reader.ProjectName(meta.CWD)
		meta.GitBranch = meta.Branch
		describeSubagent(&meta, c.path)
		if opts.Skip != nil {
			if opts.Skip(meta) {
				continue
			}
			// A subagent may run in a worktree outside the directory that
			// excludes its session. What excludes the session excludes it too.
			if sessionCWD != "" && sessionCWD != meta.CWD {
				parent := meta
				parent.CWD = sessionCWD
				if opts.Skip(parent) {
					continue
				}
			}
		}
		metas = append(metas, meta)
	}
	reader.SortNewestFirst(metas, nil)
	if bad > 0 {
		return metas, &session.Warning{Message: fmt.Sprintf("claude: skipped %d empty, unreadable, or corrupt transcript(s)", bad)}
	}
	return metas, nil
}

// parentCWDs returns a lookup of the working directory of the session that the
// subagent with the given transcript belongs to. It is "" for other
// transcripts, and when the session's transcript is gone. Each session is read
// once.
func parentCWDs(ctx context.Context) func(path string) string {
	known := map[string]string{}
	return func(path string) string {
		dir, _, ok := subagentPath(path)
		if !ok {
			return ""
		}
		cwd, seen := known[dir]
		if !seen {
			if meta, err := readSessionHead(ctx, dir+".jsonl"); err == nil {
				cwd = meta.CWD
			}
			known[dir] = cwd
		}
		return cwd
	}
}

// cleanMeta makes a metadata value safe to show on one line.
func cleanMeta(value string) string {
	return strings.TrimSpace(session.SanitizeProcessCommand(value))
}

// readSessionHead decodes metadata only, retaining no conversation text.
func readSessionHead(ctx context.Context, path string) (session.Meta, error) {
	f, err := os.Open(path)
	if err != nil {
		return session.Meta{}, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, reader.HeadBytes))
	scanner.Buffer(make([]byte, 4096), reader.HeadBytes)
	var meta session.Meta
	decoded := false
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return meta, err
		}
		var r struct {
			CWD       string `json:"cwd"`
			Branch    string `json:"gitBranch"`
			Timestamp string `json:"timestamp"`
			Message   *struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &r) != nil {
			continue
		}
		decoded = true
		meta.CWD = session.FirstNonEmpty(meta.CWD, cleanMeta(r.CWD))
		meta.Branch = session.FirstNonEmpty(meta.Branch, cleanMeta(r.Branch))
		if r.Message != nil && r.Message.Model != syntheticModel {
			meta.Model = session.FirstNonEmpty(meta.Model, cleanMeta(r.Message.Model))
		}
		if meta.StartedAt == nil {
			if ts, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
				meta.StartedAt = &ts
			}
		}
		if meta.CWD != "" && meta.Branch != "" && meta.Model != "" && meta.StartedAt != nil {
			break
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return meta, err
	}
	if !decoded {
		return meta, errors.New("no decodable record")
	}
	if _, _, subagent := subagentPath(path); !subagent {
		meta.Title = cleanMeta(tailTitle(f))
	}
	return meta, nil
}

// tailTitle returns the newest "ai-title" Claude Code recorded, or "". Claude
// Code rewrites that record as the session grows and usually first writes it
// well past the head, so the end of the file is read instead. Only the title
// is kept; the rest of the tail is discarded.
func tailTitle(f *os.File) string {
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := max(info.Size()-reader.HeadBytes, 0)
	buf := make([]byte, info.Size()-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	buf = buf[:n]
	marker := []byte(`"ai-title"`)
	lines := bytes.Split(buf, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], marker) {
			continue
		}
		// The first line of a mid-file tail may be cut; it then fails to decode.
		var r struct {
			Type    string `json:"type"`
			AITitle string `json:"aiTitle"`
		}
		if json.Unmarshal(lines[i], &r) == nil && r.Type == "ai-title" && strings.TrimSpace(r.AITitle) != "" {
			return r.AITitle
		}
	}
	return ""
}
