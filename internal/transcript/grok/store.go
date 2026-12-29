package grok

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

const (
	// sectionBits is how many bits of a seq number an event in its section.
	sectionBits = 20
	// usageSlot is the first of those that numbers usage, so usage follows
	// the messages of its section, however many there were when it was read.
	usageSlot = 1 << (sectionBits - 1)
)

// store returns every event of the 2.x session at path and when the session
// last changed.
func (s *Source) store(ctx context.Context, path string) ([]transcript.Event, time.Time, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, time.Time{}, fmt.Errorf("grok: stat transcript: %w", cause(err))
	}
	dir := filepath.Dir(path)
	// The time comes first: a write during the read then shows as a change.
	changed := session.GrokStoreModTime(dir)
	// Usage is written after a prompt's last message, so reading it first
	// can't return usage without the messages it follows.
	usage := session.GrokStoreUsage(dir)
	messages, err := session.ReadGrokStore(ctx, path)
	if err != nil {
		return nil, time.Time{}, err
	}
	events, err := storeEvents(session.GrokSessionID(path), messages, usage)
	return events, changed, err
}

// storeEvents numbers the messages and usage of a 2.x session. The database
// keeps no position that stays the same as it grows, because usage is in a
// file of its own. Seq is therefore a section and the event's place among the
// messages or usage counts of that section, and an offset is one past the
// last seq. Each prompt starts a section. So does a compaction's summary,
// which is written after the usage of the prompt before it.
func storeEvents(sessionID string, messages []session.GrokStoreMessage, usage session.GrokUsage) ([]transcript.Event, error) {
	var events []transcript.Event
	add := func(section, index int, e transcript.Event) {
		e.SessionID, e.Provider = sessionID, transcript.ProviderGrok
		e.Seq = int64(section)<<sectionBits | int64(index)
		events = append(events, e)
	}
	// Prompt 0 stands for what comes before the first one.
	began := []time.Time{{}}
	ends := []int{0} // the last section each prompt's work reached
	section, index := 0, 0
	tools := map[string]string{}
	for _, m := range messages {
		if m.Prompt != "" || m.Summary {
			section++
			index = 0
		}
		if m.Prompt != "" {
			began, ends = append(began, m.At), append(ends, section)
		} else if m.Role == "assistant" || m.Role == "tool" {
			ends[len(ends)-1] = section
		}
		if index >= usageSlot {
			return nil, errors.New("grok: a prompt has too many messages")
		}
		add(section, index, messageEvent(m, tools))
		index++
	}

	slots := map[int]int{}
	for i, turn := range usage.Turns {
		section := ends[usagePrompt(began, turn.EndedAt, i)]
		for _, model := range slices.Sorted(maps.Keys(turn.Models)) {
			counts := tokens(turn.Models[model])
			if transcript.TotalTokens(counts) == 0 {
				continue
			}
			slot := usageSlot + slots[section]
			if slot >= 1<<sectionBits {
				return nil, errors.New("grok: a prompt has too many usage counts")
			}
			slots[section]++
			add(section, slot, transcript.Event{
				Role: transcript.RoleMeta, TS: optionalTime(turn.EndedAt),
				Model: optional(model), Tokens: counts, Raw: turn.Raw,
			})
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Seq < events[j].Seq })
	return events, nil
}

// usagePrompt finds the prompt whose work ended at ended: the last to begin
// by then. When times don't say, it is the one at the usage's own position.
func usagePrompt(began []time.Time, ended time.Time, position int) int {
	best := 0
	for i, at := range began {
		if !at.IsZero() && !at.After(ended) && (best == 0 || at.After(began[best])) {
			best = i
		}
	}
	if best == 0 {
		best = min(position+1, len(began)-1)
	}
	return best
}

func messageEvent(m session.GrokStoreMessage, tools map[string]string) transcript.Event {
	event := transcript.Event{Role: transcript.RoleMeta, TS: optionalTime(m.At), Raw: m.Raw}
	var text, thinking, calls, results []string
	for _, part := range m.Parts {
		switch part.Type {
		case "text":
			text = append(text, part.Text)
		case "reasoning":
			thinking = append(thinking, part.Text)
		case "tool-call":
			tools[part.ToolCallID] = part.ToolName
			if event.ToolName == nil {
				event.ToolName = optional(part.ToolName)
			}
			calls = append(calls, valueText(part.Args))
		case "tool-result":
			if event.ToolName == nil {
				event.ToolName = optional(session.FirstNonEmpty(part.ToolName, tools[part.ToolCallID]))
			}
			results = append(results, valueText(part.Result))
		}
	}
	event.Text = joinText(text...)
	switch m.Role {
	case "user":
		event.Role = transcript.RoleSystem
		if m.Prompt != "" {
			event.Role, event.Text = transcript.RoleUser, m.Prompt
		}
	case "system":
		event.Role = transcript.RoleSystem
	case "tool":
		event.Role = transcript.RoleToolResult
		event.Text = truncate(joinText(append(results, event.Text)...))
	case "assistant":
		event.Model = optional(m.Model)
		switch {
		case len(calls) > 0:
			event.Role = transcript.RoleToolCall
			event.Text = joinText(append([]string{event.Text}, calls...)...)
		case event.Text != "":
			event.Role = transcript.RoleAssistant
		default:
			event.Text = joinText(thinking...) // meta, like Claude's
		}
	}
	return event
}

func storeEnd(events []transcript.Event) int64 {
	if len(events) == 0 {
		return 0
	}
	return events[len(events)-1].Seq + 1
}

func eventsFrom(events []transcript.Event, from int64) []transcript.Event {
	i := sort.Search(len(events), func(i int) bool { return events[i].Seq >= from })
	return events[i:]
}
