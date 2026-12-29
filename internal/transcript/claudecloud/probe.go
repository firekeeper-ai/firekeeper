package claudecloud

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// Temporary: used only by cmd/claude-projects-probe, removed with it.

var (
	probeKey    = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]{0,40}$`)
	probeID     = regexp.MustCompile(`^(chan|cmsg|session|cse|user|env)_[A-Za-z0-9]+$`)
	probeChanID = regexp.MustCompile(`^chan_[A-Za-z0-9]+$`)
	// probeOpaque values hold tool data or conversation, whose own field
	// names could say something private.
	probeOpaque = []string{"input", "tool_use_result", "wire_tool_inputs", "modelUsage", "current_branches", "metadata"}
)

// Probe prints the shape of each reply that could list or hold project
// sessions. session is optional; without it one is taken from a project.
func Probe(ctx context.Context, c *Client, session string, out io.Writer) {
	betas := []string{betaHeader, betaHeader + ",oauth-2025-04-20", "oauth-2025-04-20"}
	ask := func(label, path string) any {
		for _, beta := range betas {
			status, body, err := c.probeGet(ctx, path, beta)
			if err != nil {
				fmt.Fprintf(out, "\n## %s\nno reply: %v\n", label, err)
				return nil
			}
			fmt.Fprintf(out, "\n## %s [%s]\nHTTP %d\n", label, beta, status)
			var v any
			if json.Unmarshal(body, &v) != nil {
				fmt.Fprintln(out, "not JSON")
				continue
			}
			if status == http.StatusOK {
				probeShape(out, "$", []any{v})
				return v
			}
			if m, ok := v.(map[string]any); ok {
				if e, ok := m["error"].(map[string]any); ok {
					fmt.Fprintf(out, "error: %.40v: %.200v\n", e["type"], e["message"])
				}
			}
		}
		return nil
	}

	channels := ask("projects", "/code/channels?scope=joined&include_archived=true&limit=200")
	if channel := probeFind(channels, probeChanID.MatchString); channel != "" {
		base := "/code/channels/" + channel
		ask("project", base)
		rows := ask("timeline, bound", base+"/timeline?limit=200&bound_only=true&include_bound_session_rows=true")
		ask("timeline, thread roots", base+"/timeline?limit=200&thread_roots_only=true")
		if session == "" {
			session = probeFind(rows, func(s string) bool { _, err := ParseSessionID(s); return err == nil })
		}
	}
	ask("agent owned sessions", "/code/sessions/agent_owned?limit=50")
	if session == "" {
		fmt.Fprintln(out, "\nno project session found; pass one as an argument")
		return
	}
	ask("session", "/sessions/"+session)
	ask("session events", "/sessions/"+session+"/events?limit=50")
	ask("code session", "/code/sessions/"+session)
	ask("code session events", "/code/sessions/"+session+"/events?limit=50&sort_order=asc")
}

func (c *Client) probeGet(ctx context.Context, path, beta string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+path, nil)
	if err != nil {
		return 0, nil, err
	}
	token, organization := c.auth()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-version", anthropicVersion)
	req.Header.Set("anthropic-beta", beta)
	req.Header.Set("x-organization-uuid", organization)
	resp, err := c.http().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	return resp.StatusCode, body, err
}

// probeFind returns the first string value in v that ok accepts, in key order.
func probeFind(v any, ok func(string) bool) string {
	switch v := v.(type) {
	case string:
		if ok(v) {
			return v
		}
	case []any:
		for _, item := range v {
			if s := probeFind(item, ok); s != "" {
				return s
			}
		}
	case map[string]any:
		for _, key := range probeKeys([]any{v}) {
			if s := probeFind(v[key], ok); s != "" {
				return s
			}
		}
	}
	return ""
}

func probeKeys(values []any) []string {
	var keys []string
	for _, v := range values {
		if m, ok := v.(map[string]any); ok {
			for key := range m {
				if !slices.Contains(keys, key) {
					keys = append(keys, key)
				}
			}
		}
	}
	slices.Sort(keys)
	return keys
}

// probeShape prints one line per path for all values seen there together.
func probeShape(out io.Writer, path string, values []any) {
	var kinds []string
	var items []any
	for _, v := range values {
		kind := "null"
		switch v := v.(type) {
		case string:
			kind = "string"
			if id := probeID.FindStringSubmatch(v); id != nil {
				kind = id[1] + "_ id"
			}
		case bool:
			kind = fmt.Sprint(v)
		case float64:
			kind = "number"
		case []any:
			kind = "array"
			items = append(items, v...)
		case map[string]any:
			kind = "object"
		}
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	slices.Sort(kinds)
	fmt.Fprintf(out, "%s: %s (%d)\n", path, strings.Join(kinds, "|"), len(values))
	if len(items) > 0 {
		probeShape(out, path+"[]", items)
	}
	hidden := 0
	for _, key := range probeKeys(values) {
		if !probeKey.MatchString(key) {
			hidden++
			continue
		}
		var children []any
		for _, v := range values {
			if m, ok := v.(map[string]any); ok {
				if child, ok := m[key]; ok {
					children = append(children, child)
				}
			}
		}
		if slices.Contains(probeOpaque, key) {
			fmt.Fprintf(out, "%s.%s: (not shown) (%d)\n", path, key, len(children))
			continue
		}
		probeShape(out, path+"."+key, children)
	}
	if hidden > 0 {
		fmt.Fprintf(out, "%s: %d other keys not shown\n", path, hidden)
	}
}
