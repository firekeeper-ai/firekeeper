package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

// Claude Code writes each subagent's transcript to its own file,
// <session>/subagents/agent-<agent id>.jsonl, or one level deeper under
// workflows/<run id>/. Its records carry the parent's sessionId, and events
// are keyed by session and line, so each file is a session of its own here,
// with the id <parent session id>.agent-<agent id>.

const subagentMark = ".agent-"

var (
	agentIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	// plainAgentID is the id of an agent that started with an empty context.
	plainAgentID = regexp.MustCompile(`^a?[0-9a-f]{7,40}$`)
)

// subagentPath splits a subagent transcript's path into its session's folder
// (the session's transcript without .jsonl) and the agent's id.
func subagentPath(path string) (sessionDir, agentID string, ok bool) {
	name, isJSONL := strings.CutSuffix(filepath.Base(path), ".jsonl")
	agentID, isAgent := strings.CutPrefix(name, "agent-")
	if !isJSONL || !isAgent || !agentIDPattern.MatchString(agentID) {
		return "", "", false
	}
	dir := filepath.Dir(path)
	if filepath.Base(filepath.Dir(dir)) == "workflows" {
		dir = filepath.Dir(filepath.Dir(dir))
	}
	if filepath.Base(dir) != "subagents" {
		return "", "", false
	}
	sessionDir = filepath.Dir(dir)
	return sessionDir, agentID, session.ValidUUID(filepath.Base(sessionDir))
}

// validSessionID reports whether id names a session or a subagent of one.
func validSessionID(id string) bool {
	parent, agent, isAgent := strings.Cut(id, subagentMark)
	return session.ValidUUID(parent) && (!isAgent || agentIDPattern.MatchString(agent))
}

// transcriptGlobs matches every transcript below the config directory.
func transcriptGlobs(configDir string) []string {
	project := filepath.Join(configDir, "projects", "*")
	return append([]string{filepath.Join(project, "*.jsonl")}, subagentGlobs(filepath.Join(project, "*"))...)
}

func subagentGlobs(sessionDir string) []string {
	dir := filepath.Join(sessionDir, "subagents")
	return []string{filepath.Join(dir, "agent-*.jsonl"), filepath.Join(dir, "workflows", "*", "agent-*.jsonl")}
}

// SubagentTranscripts lists the transcripts of the subagents that the session
// with the given transcript started. It does not read them.
func SubagentTranscripts(transcript string) []string {
	dir, isJSONL := strings.CutSuffix(transcript, ".jsonl")
	if !isJSONL {
		return nil
	}
	var paths []string
	for _, pattern := range subagentGlobs(dir) {
		matches, _ := filepath.Glob(pattern) // a bad pattern means none
		for _, path := range matches {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

// agentMeta is the file Claude Code writes beside a subagent's transcript.
// Every field is optional, and so is the file.
type agentMeta struct {
	Type          string `json:"agentType"`
	Description   string `json:"description"`
	ParentAgentID string `json:"parentAgentId"`
}

func readAgentMeta(path string) agentMeta {
	var meta agentMeta
	f, err := os.Open(strings.TrimSuffix(path, ".jsonl") + ".meta.json")
	if err != nil {
		return meta
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, reader.HeadBytes))
	if err != nil || json.Unmarshal(data, &meta) != nil {
		return agentMeta{}
	}
	return meta
}

// parentAgentPath returns the transcript of the subagent that started the one
// at path, or "" when the main session did or the file is gone.
func (m agentMeta) parentAgentPath(path string) string {
	if !agentIDPattern.MatchString(m.ParentAgentID) {
		return ""
	}
	sessionDir, agentID, ok := subagentPath(path)
	if !ok || m.ParentAgentID == agentID {
		return ""
	}
	name := "agent-" + m.ParentAgentID + ".jsonl"
	for _, dir := range []string{filepath.Dir(path), filepath.Join(sessionDir, "subagents")} {
		parent := filepath.Join(dir, name)
		if info, err := os.Stat(parent); err == nil && info.Mode().IsRegular() {
			return parent
		}
	}
	return ""
}

// describeSubagent fills in what the transcript at path does not say itself.
func describeSubagent(meta *session.Meta, path string) {
	sessionDir, _, ok := subagentPath(path)
	if !ok {
		return
	}
	info := readAgentMeta(path)
	meta.Subagent = true
	meta.ParentID = filepath.Base(sessionDir)
	if parent := info.parentAgentPath(path); parent != "" {
		meta.ParentID = sessionIDFromPath(parent)
	}
	meta.AgentRole = cleanMeta(info.Type)
	meta.Title = cleanMeta(info.Description)
}

// copiedMessages returns the ids of the API messages in the transcripts a
// subagent was started from, when it may have started with a copy of their
// context. Their usage is already counted there. Other subagents start empty,
// so nothing is read for them.
func copiedMessages(path string) map[string]bool {
	sessionDir, agentID, ok := subagentPath(path)
	if !ok {
		return nil
	}
	info := readAgentMeta(path)
	if info.Type != "fork" && plainAgentID.MatchString(agentID) {
		return nil
	}
	ids := map[string]bool{}
	addMessageIDs(ids, sessionDir+".jsonl")
	if parent := info.parentAgentPath(path); parent != "" {
		addMessageIDs(ids, parent)
	}
	return ids
}

// addMessageIDs adds the message ids of the transcript at path, as far as it
// can be read.
func addMessageIDs(ids map[string]bool, path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	lines := bufio.NewReaderSize(f, 256<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			return
		}
		if !bytes.Contains(line, []byte(`"assistant"`)) {
			continue
		}
		var rec struct {
			Type    string `json:"type"`
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Type == "assistant" && rec.Message.ID != "" {
			ids[rec.Message.ID] = true
		}
	}
}
