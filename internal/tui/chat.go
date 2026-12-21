package tui

import (
	"fmt"
	"regexp"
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
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/kimi"
	_ "github.com/firekeeper-ai/firekeeper/internal/transcript/opencode"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

// chat.go renders the c view: the user and assistant messages of the selected
// session, read locally through the provider's transcript reader. Tool calls,
// tool output, and context the harness injects are left out. While open it
// re-reads new transcript lines on every process poll and follows the latest
// message unless the user has scrolled up.

const chatMaxMessages = 1000

type chatMessage struct {
	role transcript.Role
	text string
	ts   *time.Time
}

// chatState is the open chat view. offsets track how far each transcript file
// has been read so polls only parse new lines.
type chatState struct {
	open     bool
	details  bool
	activity sessionActivity
	rootPID  int
	provider event.Provider
	meta     session.Meta
	title    string
	messages []chatMessage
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
		if len(paths) == 0 {
			located, err := source.Locate(meta)
			if err != nil {
				result.err = err
				return result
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
			if c.details {
				for _, e := range events {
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
		if event.Role != transcript.RoleUser && event.Role != transcript.RoleAssistant {
			continue
		}
		text := strings.TrimSpace(event.Text)
		if text == "" || (event.Role == transcript.RoleUser && chatInjectedContext(text)) {
			continue
		}
		messages = append(messages, chatMessage{role: event.Role, text: text, ts: event.TS})
	}
	return messages
}

var chatTagBlock = regexp.MustCompile(`(?s)^<([A-Za-z][\w-]*)[^>]*>.*</([A-Za-z][\w-]*)>$`)

// chatInjectedContext reports whether a user-role message is context the
// harness added rather than something the user typed: environment and
// instruction blocks, and command wrappers, each a single tag-wrapped block.
func chatInjectedContext(text string) bool {
	if strings.HasPrefix(text, "# AGENTS.md instructions") {
		return true
	}
	match := chatTagBlock.FindStringSubmatch(text)
	return match != nil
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
	m.chat.paths = msg.paths
	m.chat.offsets = msg.offsets
	m.chat.messages = append(m.chat.messages, msg.messages...)
	if extra := len(m.chat.messages) - chatMaxMessages; extra > 0 {
		m.chat.messages = append([]chatMessage(nil), m.chat.messages[extra:]...)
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
	var lines []string
	assistant := providerName(m.chat.provider)
	if assistant == "" {
		assistant = "Assistant"
	}
	for index, message := range m.chat.messages {
		if index > 0 {
			lines = append(lines, "")
		}
		label, color := "You", dashBlue
		if message.role == transcript.RoleAssistant {
			label, color = assistant, providerColor(m.chat.provider)
		}
		header := dashPaint("▍", color, true) + dashPaint(label, color, true)
		if message.ts != nil {
			header += dashPaint("  "+message.ts.Local().Format("2006-01-02 15:04"), usageMutedColor, false)
		}
		lines = append(lines, header)
		textColor := usageTextColor
		if message.role == transcript.RoleUser {
			textColor = usageBrightColor
		}
		for _, line := range chatWrap(message.text, max(width-2, 1)) {
			lines = append(lines, dashPaint("▍ ", color, false)+dashPaint(line, textColor, false))
		}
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
		body = []string{dashPaint("No user or assistant messages in this session yet.", usageMutedColor, false)}
	default:
		lines := m.chatLines(m.chatInnerWidth())
		start := min(m.chat.scroll, len(lines))
		body = lines[start:min(start+m.chatPageRows(), len(lines))]
	}
	title := "Chat"
	if m.chat.details {
		title = "Session details"
	}
	title += " (" + sanitizeProcessCommand(m.chat.title) + ")"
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
		{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"g/G", "top/latest"}, {"r", "reload"}, {"e", "export html"}, {"esc", "back"},
	}
	return renderFooterKeys(keys, m.width)
}
