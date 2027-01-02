package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/claude"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/codex"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/copilot"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/cursor"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/gemini"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/grok"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/kimi"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/opencode"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/internal/turns"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

// chat.go renders the c view: the user and assistant messages of the selected
// session and the tools it ran (chat_tools.go), read locally through the
// provider's transcript reader. Context the harness injects is left out. While
// open it re-reads new transcript lines on every process poll and follows the
// latest message unless the user has scrolled up.

// The view keeps this many messages, and this many tool calls. They are
// counted apart so a long run of tool calls cannot push the conversation out.
const (
	chatMaxMessages = 1000
	chatMaxTools    = 1000
)

type chatMessage struct {
	role transcript.Role
	text string
	ts   *time.Time
	// tool is set for a tool call or an unpaired tool result, and nil for a
	// message.
	tool *chatTool
}

// chatState is the open chat view. offsets track how far each transcript file
// has been read so polls only parse new lines.
type chatState struct {
	open     bool
	details  bool
	activity sessionActivity
	counts   turns.Activity
	rootPID  int
	provider event.Provider
	meta     session.Meta
	title    string
	messages []chatMessage
	// rendered caches the chat's lines between transcript reads. It is nil
	// until the first read, when nothing is cached.
	rendered *chatRender
	paths    []string
	offsets  map[string]int64
	loading  bool
	loadedAt time.Time
	err      string
	scroll   int
	follow   bool
	// exporting is set while an HTML export of this session runs.
	exporting bool
}

type chatResultMsg struct {
	details   bool
	activity  sessionActivity
	counts    turns.Activity
	rootPID   int
	sessionID string
	paths     []string
	offsets   map[string]int64
	messages  []chatMessage
	reset     bool
	loadedAt  time.Time
	err       error
}

func (m *model) openChat() tea.Cmd    { return m.openProcessSession(false) }
func (m *model) openDetails() tea.Cmd { return m.openProcessSession(true) }

func (m *model) openProcessSession(details bool) tea.Cmd {
	if len(m.processGroups) == 0 || m.processCursor >= len(m.processGroups) {
		return nil
	}
	group := m.processGroups[m.processCursor]
	info, ok := firstSession(group)
	if !ok {
		m.terminalStatus = "no session metadata for this runtime, so no chat history to show"
		return nil
	}
	m.chat = chatState{
		open:     true,
		rootPID:  group.root.pid,
		provider: group.provider,
		meta: session.Meta{
			ID:          info.id,
			Provider:    group.provider,
			Name:        info.name,
			State:       info.state,
			CWD:         info.cwd,
			Model:       info.model,
			Repository:  info.repository,
			GitBranch:   info.gitBranch,
			RolloutPath: info.rolloutPath,
		},
		title:   dashProjectName(info) + "/" + dashShortID(info.id),
		loading: true,
		details: details,
		follow:  !details,
	}
	return m.chat.load(true)
}

// load reads new transcript events or starts over on a reload.
func (c chatState) load(reset bool) tea.Cmd {
	rootPID, meta := c.rootPID, c.meta
	paths, offsets := c.paths, c.offsets
	if reset {
		paths = nil
	}
	return func() tea.Msg {
		result := chatResultMsg{details: c.details, rootPID: rootPID, sessionID: meta.ID, loadedAt: time.Now()}
		source, ok := reader.For(meta.Provider)
		if !ok {
			result.err = fmt.Errorf("no transcript reader for %s sessions", meta.Provider)
			return result
		}
		if c.details && len(paths) > 0 {
			result.activity = sessionActivity{tools: slices.Clone(c.activity.tools), files: slices.Clone(c.activity.files)}
		}
		if len(paths) > 0 {
			result.counts = c.counts.Clone()
		}
		if len(paths) == 0 {
			located, err := source.Locate(meta)
			if err != nil {
				result.err = err
				return result
			}
			if len(located) == 0 {
				located = grokUsageChatPaths(meta)
			}
			if len(located) == 0 {
				result.err = fmt.Errorf("no transcript found for this session")
				return result
			}
			paths, offsets, result.reset = located, map[string]int64{}, true
		}
		result.paths = paths
		result.offsets = make(map[string]int64, len(paths))
		for _, path := range paths {
			events, next, err := source.Read(path, offsets[path])
			if err != nil && offsets[path] > 0 {
				// Truncated or rotated: start over from the beginning.
				return c.load(true)()
			}
			if err != nil {
				result.err = err
				return result
			}
			result.offsets[path] = next
			for _, e := range events {
				result.counts.Observe(e)
				if c.details {
					result.activity.observe(e)
				}
			}
			result.messages = append(result.messages, chatMessages(events)...)
		}
		return result
	}
}

func chatMessages(events []transcript.Event) []chatMessage {
	var messages []chatMessage
	for _, event := range events {
		tools := transcript.Tools(event)
		role, text := event.Role, event.Text
		if tools.Reply != "" {
			role, text = transcript.RoleAssistant, tools.Reply
		}
		text = strings.TrimSpace(text)
		if (role == transcript.RoleUser && !turns.InjectedContext(text) || role == transcript.RoleAssistant) && text != "" {
			messages = append(messages, chatMessage{role: role, text: text, ts: event.TS})
		}
		messages = append(messages, toolMessages(event.TS, tools)...)
	}
	return messages
}

func (m *model) applyChatResult(msg chatResultMsg) {
	if !m.chat.open || msg.rootPID != m.chat.rootPID || msg.sessionID != m.chat.meta.ID {
		return
	}
	// A pending chat-only read can finish after the same session was
	// reopened in details. Its offsets would skip all the earlier activity.
	if m.chat.details && !msg.details {
		return
	}
	m.chat.loading = false
	if msg.err != nil {
		m.chat.err = sanitizeProcessCommand(msg.err.Error())
		return
	}
	m.chat.err = ""
	m.chat.loadedAt = msg.loadedAt
	if msg.reset {
		m.chat.messages = nil
	}
	m.chat.activity = msg.activity
	m.chat.counts = msg.counts
	m.chat.paths = msg.paths
	m.chat.offsets = msg.offsets
	if msg.reset || len(msg.messages) > 0 || m.chat.rendered == nil {
		m.chat.messages = trimChat(addChatMessages(m.chat.messages, msg.messages, m.chat.provider))
		m.chat.rendered = m.chat.rendered.stale()
	}
	m.clampChatScroll()
}

// refreshChat reads lines appended since the last read.
func (m *model) refreshChat() tea.Cmd {
	if !m.chat.open || m.chat.loading {
		return nil
	}
	m.chat.loading = true
	return m.chat.load(false)
}

func (m model) updateChat(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := max(m.chatPageRows()-1, 1)
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "c":
		if m.chat.details {
			m.chat.details = false
			m.chat.follow = true
			m.clampChatScroll()
			return m, nil
		}
		fallthrough
	case "esc", "q", "backspace":
		m.chat = chatState{}
		return m, nil
	case "enter":
		if m.chat.details {
			m.chat = chatState{}
		}
	case "?":
		m.helpOpen = true
	case "up", "k":
		m.scrollChat(-1)
	case "down", "j":
		m.scrollChat(1)
	case "pgup", "b":
		m.scrollChat(-page)
	case "pgdown", " ", "f":
		m.scrollChat(page)
	case "home", "g":
		m.chat.follow = false
		m.chat.scroll = 0
	case "end", "G":
		m.chat.follow = true
		m.clampChatScroll()
	case "t":
		if !m.chat.details {
			m.cycleToolView()
		}
	case "r":
		if !m.chat.loading {
			m.chat.loading = true
			return m, m.chat.load(true)
		}
	case "e":
		if !m.chat.details {
			return m, m.exportChat()
		}
	case "o":
		return m, m.openShownExport()
	}
	return m, nil
}

func (m *model) scrollChat(delta int) {
	m.chat.follow = false
	m.chat.scroll += delta
	m.clampChatScroll()
}

func (m *model) clampChatScroll() {
	maxScroll := max(len(m.chatLines(m.chatInnerWidth()))-m.chatPageRows(), 0)
	if m.chat.follow || (!m.chat.details && m.chat.scroll >= maxScroll) {
		m.chat.scroll = maxScroll
		m.chat.follow = true
		return
	}
	m.chat.scroll = max(0, min(m.chat.scroll, maxScroll))
}

func (m model) chatInnerWidth() int { return max(m.width-4, 1) }

// chatPageRows is the number of message lines visible inside the chat box.
func (m model) chatPageRows() int { return max(m.height-chromeRows-2, 1) }

// chatLines renders every message as a role header followed by its text
// wrapped to width, with a blank line between messages.
func (m model) chatLines(width int) []string {
	if m.chat.details {
		return m.detailLines(width)
	}
	lines, _ := m.renderChat(width)
	return lines
}

// chatRender holds the rendered chat for one width and tool view.
type chatRender struct {
	width  int
	tools  toolView
	lines  []string
	starts []int
	// byTool keeps each call's lines across transcript reads, so new output
	// does not wrap every earlier one again. A chatTool never changes; pairing
	// it with a result makes a new one.
	byTool map[*chatTool][]string
}

// stale is a cache to render again, keeping the lines of unchanged calls.
func (r *chatRender) stale() *chatRender {
	if r == nil {
		return &chatRender{}
	}
	return &chatRender{width: r.width, tools: r.tools, byTool: r.byTool}
}

// renderChat returns the chat's lines and the line each message starts on. A
// hidden tool call starts where the next message does.
func (m model) renderChat(width int) ([]string, []int) {
	cache := m.chat.rendered
	var known map[*chatTool][]string
	if cache != nil && cache.width == width && cache.tools == m.toolView {
		if cache.starts != nil {
			return cache.lines, cache.starts
		}
		known = cache.byTool
	}
	byTool := map[*chatTool][]string{}
	var lines []string
	starts := make([]int, 0, len(m.chat.messages))
	afterTool := false
	for _, message := range m.chat.messages {
		if message.tool != nil && m.toolView == toolsHidden {
			starts = append(starts, len(lines))
			continue
		}
		// Calls in a row read as one list while each is a line or two.
		together := afterTool && message.tool != nil && m.toolView == toolsBrief
		if len(lines) > 0 && !together {
			lines = append(lines, "")
		}
		starts = append(starts, len(lines))
		if message.tool != nil {
			rendered, ok := known[message.tool]
			if !ok {
				rendered = toolLines(*message.tool, message.ts, width, m.toolView)
			}
			byTool[message.tool] = rendered
			lines = append(lines, rendered...)
		} else {
			lines = append(lines, m.messageLines(message, width)...)
		}
		afterTool = message.tool != nil
	}
	if cache != nil {
		*cache = chatRender{width: width, tools: m.toolView, lines: lines, starts: starts, byTool: byTool}
	}
	return lines, starts
}

func (m model) messageLines(message chatMessage, width int) []string {
	label, color := "You", dashBlue
	textColor := usageTextColor
	switch message.role {
	case transcript.RoleAssistant:
		label, color = emptyFallback(providerName(m.chat.provider), "Assistant"), providerColor(m.chat.provider)
	case transcript.RoleUser:
		textColor = usageBrightColor
	}
	header := dashPaint("▍", color, true) + dashPaint(label, color, true)
	if message.ts != nil {
		header += dashPaint("  "+message.ts.Local().Format("2006-01-02 15:04"), usageMutedColor, false)
	}
	lines := []string{header}
	for _, line := range chatWrap(message.text, max(width-2, 1)) {
		lines = append(lines, dashPaint("▍ ", color, false)+dashPaint(line, textColor, false))
	}
	return lines
}

// chatWrap strips control characters, expands tabs, and wraps text to width.
func chatWrap(text string, width int) []string {
	var wrapped []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = sanitizeProcessCommand(strings.ReplaceAll(line, "\t", "    "))
		if line == "" {
			wrapped = append(wrapped, "")
			continue
		}
		wrapped = append(wrapped, strings.Split(ansi.Wrap(line, width, ""), "\n")...)
	}
	return wrapped
}

func (m model) viewChat(contentRows int) string {
	if contentRows < 1 {
		return ""
	}
	var body []string
	switch {
	case !m.chat.details && m.chat.err != "":
		body = []string{dashPaint("Chat history unavailable: "+m.chat.err, dashRed, false)}
	case !m.chat.details && len(m.chat.messages) == 0 && m.chat.loading:
		body = []string{dashPaint("Reading transcript…", usageMutedColor, false)}
	case !m.chat.details && len(m.chat.messages) == 0:
		body = []string{dashPaint("No messages or tool calls in this session yet.", usageMutedColor, false)}
	default:
		lines := m.chatLines(m.chatInnerWidth())
		if len(lines) == 0 {
			lines = []string{dashPaint("Only tool calls so far, and they are hidden. Press t to show them.", usageMutedColor, false)}
		}
		start := min(m.chat.scroll, len(lines))
		body = lines[start:min(start+m.chatPageRows(), len(lines))]
	}
	title := "Chat"
	if m.chat.details {
		title = "Session details"
	}
	title += " (" + sanitizeProcessCommand(m.chat.title) + ")"
	if !m.chat.details && !m.chat.loadedAt.IsZero() {
		title += "  ·  " + activitySummary(m.chat.counts)
	}
	if contentRows < 3 {
		lines := make([]string, contentRows)
		for index := range lines {
			line := ""
			if index < len(body) {
				line = body[index]
			}
			lines[index] = dashFit(line, m.width, usagePanelColor)
		}
		return strings.Join(lines, "\n")
	}
	return strings.Join(dashBox(title, body, m.width, contentRows, providerColor(m.chat.provider)), "\n")
}

func (m model) chatFooter() string {
	if m.terminalStatus != "" {
		return statusFooter(m.terminalStatus, m.width)
	}
	if m.chat.details {
		return renderFooterKeys([]footerKey{{"esc", "back"}, {"c", "chat"}, {"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"r", "reload"}}, m.width)
	}
	keys := []footerKey{
		{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"g/G", "top/latest"}, {"t", m.toolView.nextAction()}, {"r", "reload"}, {"e", "export html"}, {"esc", "back"},
	}
	return renderFooterKeys(keys, m.width)
}
