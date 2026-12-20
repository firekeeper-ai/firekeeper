package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/firekeeper-ai/firekeeper/internal/parallel"
	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/codex"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
)

func runGraph(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("firekeeper graph", flag.ContinueOnError)
	fs.SetOutput(stderr)
	noText := fs.Bool("no-text", false, "omit session titles and final-reply excerpts")
	if err := fs.Parse(flagsBeforePositionals(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	id := os.Getenv("CODEX_THREAD_ID")
	if fs.NArg() == 1 {
		id = fs.Arg(0)
	}
	if fs.NArg() > 1 || !session.ValidUUID(id) {
		fmt.Fprintln(stderr, "firekeeper graph: supply one Codex session ID (see firekeeper recent --provider codex), or set CODEX_THREAD_ID")
		return 2
	}
	cfg, err := loadConfig(configFlags{})
	if err != nil {
		fmt.Fprintf(stderr, "firekeeper graph: load config: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	source := codex.Source{}
	metas, err := source.Enumerate(ctx, reader.EnumerateOptions{Skip: func(m session.Meta) bool {
		return reporter.SkipReason(m, cfg.Exclude) != ""
	}})
	if err != nil {
		var warning *session.Warning
		if !errors.As(err, &warning) {
			fmt.Fprintf(stderr, "firekeeper graph: enumerate Codex sessions: %v\n", err)
			return 1
		}
		fmt.Fprintf(stderr, "firekeeper graph: warning: %v\n", warning)
	}
	nodes, err := agentTree(metas, id)
	if err != nil {
		fmt.Fprintf(stderr, "firekeeper graph: %v\n", err)
		return 1
	}
	if nodes[0].meta.ParentID != "" {
		fmt.Fprintln(stderr, "firekeeper graph: parent unavailable; showing the visible subtree")
	}
	if !*noText {
		parallel.Bounded(len(nodes), func(i int) {
			if ctx.Err() == nil {
				nodes[i].reply, nodes[i].readErr = codex.LatestFinalReply(nodes[i].meta)
			}
		})
	}
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "firekeeper graph: interrupted")
		return 1
	}
	var diagram strings.Builder
	diagram.WriteString("flowchart TD\n")
	for i, node := range nodes {
		if node.readErr != nil {
			fmt.Fprintf(stderr, "firekeeper graph: reply unavailable for %s: %v\n", node.meta.ID, node.readErr)
		}
		fmt.Fprintf(&diagram, "    a%d[\"%s\"]\n", i, node.label(*noText))
		if i != 0 {
			fmt.Fprintf(&diagram, "    a%d --> a%d\n", node.parent, i)
		}
	}
	if _, err := io.WriteString(stdout, diagram.String()); err != nil {
		fmt.Fprintf(stderr, "firekeeper graph: write Mermaid: %v\n", err)
		return 1
	}
	return 0
}

type graphNode struct {
	meta    session.Meta
	parent  int // index of the parent node, -1 for the first node
	reply   string
	readErr error
}

// Follow only recorded spawn links. A user fork can share a parent's
// history and directory without being part of its agent tree.
func agentTree(metas []session.Meta, id string) ([]graphNode, error) {
	byID := make(map[string]session.Meta, len(metas))
	children := make(map[string][]string)
	for _, m := range metas {
		key := strings.ToLower(m.ID)
		byID[key] = m
		parent := strings.ToLower(m.ParentID)
		if parent != "" {
			children[parent] = append(children[parent], key)
		}
	}
	root, ok := byID[strings.ToLower(id)]
	if !ok {
		return nil, errors.New("Codex session not found in accessible local history")
	}
	for hops := 0; root.ParentID != ""; hops++ {
		parent, ok := byID[strings.ToLower(root.ParentID)]
		if !ok {
			break
		}
		if hops >= len(byID) {
			return nil, errors.New("cycle in recorded Codex parent IDs")
		}
		root = parent
	}
	nodes := []graphNode{{meta: root, parent: -1}}
	for i := 0; i < len(nodes); i++ {
		ids := children[strings.ToLower(nodes[i].meta.ID)]
		sort.Strings(ids)
		for _, child := range ids {
			nodes = append(nodes, graphNode{meta: byID[child], parent: i})
		}
	}
	return nodes, nil
}

func (n graphNode) label(noText bool) string {
	name := session.FirstNonEmpty(graphText(n.meta.AgentName, 40), "Subagent")
	if n.meta.ParentID == "" {
		name = "Root agent"
	}
	if role := graphText(n.meta.AgentRole, 40); role != "" {
		name += " (" + role + ")"
	}
	lines := []string{name, n.meta.ID}
	if !noText {
		if title := graphText(n.meta.Title, 72); title != "" {
			lines = append(lines, title)
		}
		if reply := graphText(n.reply, 120); reply != "" {
			lines = append(lines, "Last reply: "+reply)
		}
	}
	for i, line := range lines {
		lines[i] = strings.ReplaceAll(ansi.Wrap(line, 46, ""), "\n", "<br/>")
	}
	return strings.Join(lines, "<br/>")
}

// Use typographic equivalents for characters that could introduce Mermaid
// syntax, HTML, entities, or Markdown in a quoted node label.
var graphPunctuation = strings.NewReplacer(
	"\"", "”", "<", "‹", ">", "›", "&", "＆", "#", "＃", "%", "％",
	"`", "′", "\\", "＼",
)

func graphText(s string, limit int) string {
	words := strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) })
	runes := []rune(strings.Join(words, " "))
	if len(runes) > limit {
		runes = append(runes[:limit-1], '…')
	}
	return graphPunctuation.Replace(string(runes))
}
