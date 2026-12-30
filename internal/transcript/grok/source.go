// Package grok reads Grok Build sessions as normalized transcript events.
//
// Grok Build 1.x keeps a session as a log, $GROK_HOME/sessions/<directory>/
// <id>/updates.jsonl. 2.x, which former Cursor agents share, keeps it in a
// database, $GROK_HOME/agent-host/sessions/<id>/session.sqlite. See NOTES.md
// for the record shapes and known gaps.
package grok

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/firekeeper-ai/firekeeper/internal/fsutil"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

const (
	// maxToolText is the longest tool output kept in Event.Text.
	maxToolText = 64 << 10
	// readTimeout bounds reading one 2.x database.
	readTimeout = 30 * time.Second
)

func init() {
	reader.Register(transcript.ProviderGrok, &Source{})
}

// Source implements reader.Source, reader.Stater and reader.Enumerator for
// Grok Build. The zero value reads $GROK_HOME, falling back to ~/.grok.
type Source struct {
	// Dir overrides Grok Build's data directory when set.
	Dir string
}

func (s *Source) home() (string, error) {
	if s.Dir != "" {
		return s.Dir, nil
	}
	home, err := session.GrokHome()
	if err != nil {
		return "", errors.New("grok: find home directory")
	}
	return home, nil
}

// Locate returns the transcript of meta's session. The path discovery found
// wins when it belongs to the session and exists.
func (s *Source) Locate(meta session.Meta) ([]string, error) {
	if meta.Provider != "" && meta.Provider != transcript.ProviderGrok || !session.ValidUUID(meta.ID) {
		return nil, nil
	}
	if session.GrokSessionID(meta.RolloutPath) == strings.ToLower(meta.ID) && fsutil.FileExists(meta.RolloutPath) {
		return []string{meta.RolloutPath}, nil
	}
	home, err := s.home()
	if err != nil {
		return nil, err
	}
	found, ok := session.FindGrokSession(home, meta.ID)
	if !ok || !fsutil.FileExists(found.TranscriptPath()) {
		return nil, nil
	}
	return []string{found.TranscriptPath()}, nil
}

// Read returns the events from fromOffset onward. A 1.x log's offsets are
// bytes and its seq is the line index. A 2.x database's are described at
// storeEvents.
func (s *Source) Read(path string, fromOffset int64) ([]transcript.Event, int64, error) {
	if fromOffset < 0 {
		return nil, 0, fmt.Errorf("grok: negative offset %d", fromOffset)
	}
	if !session.IsGrokStore(path) {
		return readLog(path, fromOffset)
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	events, _, err := s.store(ctx, path)
	if err != nil {
		return nil, fromOffset, err
	}
	end := storeEnd(events)
	if fromOffset > end {
		return nil, fromOffset, fmt.Errorf("grok: offset %d is past end of transcript (%d); it was rewound or rewritten", fromOffset, end)
	}
	return eventsFrom(events, fromOffset), end, nil
}

// Stat implements reader.Stater. A 1.x log is a plain file. A 2.x session's
// new messages can be in its write-ahead log and usage file only, so its
// modification time is the latest of the three.
func (s *Source) Stat(path string) (reader.Info, error) {
	if !session.IsGrokStore(path) {
		info, err := os.Stat(path)
		if err != nil {
			return reader.Info{}, fmt.Errorf("grok: stat transcript: %w", cause(err))
		}
		return reader.Info{Size: info.Size(), ModTime: info.ModTime()}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	events, changed, err := s.store(ctx, path)
	if err != nil {
		return reader.Info{}, err
	}
	return reader.Info{Size: storeEnd(events), ModTime: changed}, nil
}

// Pending implements reader.Stater.
func (s *Source) Pending(ctx context.Context, path string, from int64) (count, size int64, err error) {
	from = max(from, 0)
	if !session.IsGrokStore(path) {
		return pendingLines(ctx, path, from)
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	events, _, err := s.store(ctx, path)
	if err != nil {
		return 0, 0, err
	}
	for _, e := range eventsFrom(events, from) {
		count++
		size += int64(len(e.Raw))
	}
	return count, size, nil
}

// cause drops the path from filesystem errors so messages stay free of
// machine-specific locations.
func cause(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

func hasValue(raw json.RawMessage) bool {
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

// valueText is a JSON string's text, or any other value as compact JSON.
func valueText(raw json.RawMessage) string {
	if !hasValue(raw) {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var out bytes.Buffer
	if json.Compact(&out, raw) != nil {
		return string(raw)
	}
	return out.String()
}

func truncate(text string) string {
	if len(text) <= maxToolText {
		return text
	}
	cut := maxToolText
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return fmt.Sprintf("%s\n[truncated %d bytes]", text[:cut], len(text)-cut)
}

func joinText(texts ...string) string {
	var kept []string
	for _, text := range texts {
		if text != "" {
			kept = append(kept, text)
		}
	}
	return strings.Join(kept, "\n")
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func optionalTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

func tokens(t session.GrokTokens) transcript.Tokens {
	b := t.Breakdown()
	return transcript.Tokens{
		Input: b.Input, Output: b.Output,
		Cache: b.CacheRead + b.CacheWrite, CacheRead: b.CacheRead, CacheWrite: b.CacheWrite,
	}
}
