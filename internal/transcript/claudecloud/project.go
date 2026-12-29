package claudecloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// Claude projects run a coordinator session (the project chat) and one session
// per thread. The session list leaves all of them out, so they are found
// through the projects themselves. See "Claude projects" in NOTES.md.
const (
	// toolPostMessage is how a project session speaks to the user. Plain
	// assistant text in these sessions is never shown to them.
	toolPostMessage = "mcp__hearthbot__post_message"

	sessionPrefix = "session_"
	// altPrefix is the prefix some replies use for the same session id.
	altPrefix     = "cse_"
	channelPrefix = "chan_"

	// projectPageSize is the most projects, or threads of one project, a
	// request returns. How the API continues past it is not known, so a full
	// page is reported as possibly incomplete.
	projectPageSize = 200
)

// project is one Claude project: its id and the session of its chat.
type project struct {
	id, chat string
}

// projectSession is a session found through a project. parent is the project
// chat's session for a thread, and empty for the chat itself.
type projectSession struct {
	id, parent string
}

// sessionID returns id in its session_ form. The API names one session both
// session_X and cse_X.
func sessionID(raw string) (string, bool) {
	id := raw
	if rest, ok := strings.CutPrefix(id, altPrefix); ok {
		id = sessionPrefix + rest
	}
	return id, len(id) > len(sessionPrefix) && strings.HasPrefix(id, sessionPrefix) && safeID(id)
}

// projects lists the user's Claude projects, archived ones included, and
// whether there may be more than one request returns.
func (c *Client) projects(ctx context.Context) ([]project, bool, error) {
	items, err := getList[struct {
		ID   string `json:"id"`
		Chat string `json:"channel_session_id"`
	}](ctx, c, "/code/channels", url.Values{
		"scope": {"joined"}, "include_archived": {"true"}, "limit": {fmt.Sprint(projectPageSize)}})
	if err != nil {
		return nil, false, err
	}
	var out []project
	for _, item := range items {
		if !strings.HasPrefix(item.ID, channelPrefix) || !safeID(item.ID) {
			return nil, false, errProjectShape
		}
		chat, _ := sessionID(item.Chat)
		out = append(out, project{id: item.ID, chat: chat})
	}
	return out, len(items) >= projectPageSize, nil
}

// projectSessions lists the sessions of one project: its chat, then those
// bound to its threads.
func (c *Client) projectSessions(ctx context.Context, p project) ([]projectSession, bool, error) {
	rows, err := getList[struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"bound_sessions"`
	}](ctx, c, "/code/channels/"+p.id+"/timeline", url.Values{
		"thread_roots_only": {"true"}, "omit_reactions_and_attachments": {"true"}, "limit": {fmt.Sprint(projectPageSize)}})
	if err != nil {
		return nil, false, err
	}
	var out []projectSession
	if _, ok := sessionID(p.chat); ok {
		out = append(out, projectSession{id: p.chat})
	}
	for _, row := range rows {
		for _, s := range row.Sessions {
			id, ok := sessionID(s.ID)
			if !ok {
				return nil, false, errProjectShape
			}
			if id != p.chat {
				out = append(out, projectSession{id: id, parent: p.chat})
			}
		}
	}
	return out, len(rows) >= projectPageSize, nil
}

var errProjectShape = errors.New("claudecloud: unexpected projects reply; the internal API may have changed")

// getList reads a reply whose items are in data. A reply without data is a
// changed shape, not an empty list.
func getList[T any](ctx context.Context, c *Client, path string, q url.Values) ([]T, error) {
	var reply struct {
		Data *[]T `json:"data"`
	}
	if _, err := c.get(ctx, path, q, &reply, maxResponseBytes); err != nil {
		return nil, err
	}
	if reply.Data == nil {
		return nil, errProjectShape
	}
	return *reply.Data, nil
}

// syncProjects caches the sessions of every Claude project. listed sessions
// are already done. Trouble with projects alone becomes a warning, so an
// account without them still imports the rest.
func syncProjects(ctx context.Context, c *Client, opts SyncOptions, listed []SessionInfo, res *SyncResult) error {
	// warn records err, or returns it when the Sync must stop. The session
	// list just worked, so a 403 here means no access to projects, not a
	// refused login.
	warn := func(what string, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var status *StatusError
		if errors.As(err, &status) && status.Status == http.StatusForbidden {
			res.Warnings = append(res.Warnings, what+": access refused (HTTP 403)")
			return nil
		}
		if AccountWide(err) {
			return err
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", what, err))
		return nil
	}
	seen := make(map[string]bool, len(listed))
	for _, info := range listed {
		seen[info.ID] = true
	}
	projects, full, err := c.projects(ctx)
	if err != nil {
		return warn("Claude projects could not be listed", err)
	}
	if full {
		res.Warnings = append(res.Warnings, fmt.Sprintf("only the first %d Claude projects were read", projectPageSize))
	}
	for _, p := range projects {
		sessions, full, err := c.projectSessions(ctx, p)
		if err != nil {
			if err := warn("Claude project "+p.id+" could not be read", err); err != nil {
				return err
			}
			continue
		}
		if full {
			res.Warnings = append(res.Warnings, fmt.Sprintf("only the first %d threads of Claude project %s were read", projectPageSize, p.id))
		}
		for _, s := range sessions {
			if seen[s.id] {
				continue
			}
			seen[s.id] = true
			info, err := c.Session(ctx, s.id)
			if err != nil {
				if err := sessionFailed(ctx, s.id, err, res); err != nil {
					return err
				}
				continue
			}
			res.Projects++
			info.ParentID = s.parent
			if err := syncSession(ctx, c, opts, info, res); err != nil {
				return err
			}
		}
	}
	return nil
}

type contentBlock struct {
	Type  string          `json:"type"`
	Input json.RawMessage `json:"input"`
}

func contentBlocks(line []byte) []contentBlock {
	var rec struct {
		Message struct {
			Content []contentBlock `json:"content"`
		} `json:"message"`
	}
	// String content does not decode into blocks; it holds no tool calls.
	if json.Unmarshal(line, &rec) != nil {
		return nil
	}
	return rec.Message.Content
}

// readable rewrites the role and text of project events to what the person
// saw. Raw, tokens, and seq stay as parsed. An event of any other shape is
// left alone, so ordinary cloud sessions read as before.
func readable(events []transcript.Event) {
	for i := range events {
		switch events[i].Role {
		case transcript.RoleUser:
			readableUser(&events[i])
		case transcript.RoleToolCall:
			readablePost(&events[i])
		}
	}
}

// readableUser replaces a wake envelope's markup with the messages the person
// typed. A wake with none, and other text the harness wrote, is context and
// not a prompt.
func readableUser(event *transcript.Event) {
	var rec struct {
		Synthetic bool `json:"isSynthetic"`
		Wake      *struct {
			Messages []struct {
				Body    string `json:"body"`
				From    string `json:"from"`
				Trigger bool   `json:"trigger"`
			} `json:"messages"`
		} `json:"wake_envelope"`
	}
	if json.Unmarshal(event.Raw, &rec) != nil {
		return
	}
	if rec.Wake == nil {
		if rec.Synthetic {
			event.Role = transcript.RoleSystem
		}
		return
	}
	var bodies []string
	for _, m := range rec.Wake.Messages {
		if m.From == "human" && m.Trigger && m.Body != "" {
			bodies = append(bodies, m.Body)
		}
	}
	if len(bodies) == 0 {
		event.Role = transcript.RoleSystem
		return
	}
	event.Text = strings.Join(bodies, "\n\n")
}

// readablePost shows a posted message as the assistant's reply.
func readablePost(event *transcript.Event) {
	if event.ToolName == nil || *event.ToolName != toolPostMessage {
		return
	}
	var post *contentBlock
	for _, b := range contentBlocks(event.Raw) {
		if b.Type != "tool_use" {
			continue
		}
		if post != nil {
			return // several calls in one event: keep them all visible
		}
		post = &b
	}
	if post == nil {
		return
	}
	var input struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(post.Input, &input) != nil || input.Text == "" {
		return
	}
	event.Role = transcript.RoleAssistant
	event.Text = input.Text
	event.ToolName = nil
}
