package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/config"
	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/reader"
	"github.com/firekeeper-ai/firekeeper/pkg/redact"
)

// annotateRetry is how often tag and score ask again for a session the server
// does not have yet. Tests shorten it.
var annotateRetry = 3 * time.Second

// annotateWorkingDir is the directory a command without a session id looks in.
var annotateWorkingDir = os.Getwd

// annotationOutput is the JSON that tag and score print.
type annotationOutput struct {
	SessionID string `json:"session_id"`
	reporter.Annotations
}

// annotateCommand is what tag and score share: finding the session, sending
// the change, and printing what the server stores.
type annotateCommand struct {
	name           string
	fs             *flag.FlagSet
	provider       *string
	wait           *time.Duration
	asJSON         *bool
	stdout, stderr io.Writer
}

func newAnnotateCommand(name, usage string, stdout, stderr io.Writer) *annotateCommand {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "%s\n\nWithout SESSION_ID, the latest session in the current directory is used.\nWith nothing to change, prints what the dashboard server stores.\n\n", usage)
		fs.PrintDefaults()
	}
	return &annotateCommand{
		name: name, fs: fs, stdout: stdout, stderr: stderr,
		provider: fs.String("provider", "", "provider to search (codex, claude, copilot, kimi, opencode, gemini, cursor, grok)"),
		wait:     fs.Duration("wait", 30*time.Second, "how long to wait for the session to reach the server"),
		asJSON:   fs.Bool("json", false, "print the session's labels, score and link as JSON"),
	}
}

func (a *annotateCommand) fail(code int, format string, args ...any) int {
	fmt.Fprintf(a.stderr, a.name+": "+format+"\n", args...)
	return code
}

// parse reads flags anywhere among the arguments and returns the rest.
func (a *annotateCommand) parse(args []string) (positionals []string, code int, ok bool) {
	for {
		if err := a.fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, 0, false
			}
			return nil, 2, false
		}
		if a.fs.NArg() == 0 {
			return positionals, 0, true
		}
		positionals = append(positionals, a.fs.Arg(0))
		args = a.fs.Args()[1:]
	}
}

// labelKeyRE is the label key rule of docs/api.md.
var labelKeyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// runTag labels a session on the dashboard server.
func runTag(args []string, stdout, stderr io.Writer) int {
	a := newAnnotateCommand("firekeeper tag", "Usage: firekeeper tag [SESSION_ID] [KEY=VALUE ...] [flags]\n\nLabels a session on the dashboard server. KEY= removes a label.", stdout, stderr)
	runURL := a.fs.String("run-url", "", "link to the run in an experiment tracker, such as W&B or MLflow (\"\" removes it)")
	positionals, code, ok := a.parse(args)
	if !ok {
		return code
	}
	var id string
	patch := reporter.AnnotationPatch{Labels: map[string]*string{}}
	for _, arg := range positionals {
		k, v, isLabel := strings.Cut(arg, "=")
		if !isLabel {
			if id != "" {
				return a.fail(2, "%q is not KEY=VALUE, and only one session id is allowed", arg)
			}
			id = arg
			continue
		}
		if !labelKeyRE.MatchString(k) {
			return a.fail(2, "invalid label key %q: use lowercase letters, digits, dots, dashes and underscores", k)
		}
		if _, again := patch.Labels[k]; again {
			return a.fail(2, "label %q is given twice", k)
		}
		patch.Labels[k] = nil
		if v = strings.TrimSpace(v); v != "" {
			patch.Labels[k] = &v
		}
	}
	if hasSet(a.fs, "run-url") {
		patch.RunURL = runURL
	}
	return a.run(id, patch)
}

// runScore records how a run went on the dashboard server.
func runScore(args []string, stdout, stderr io.Writer) int {
	a := newAnnotateCommand("firekeeper score", "Usage: firekeeper score [SESSION_ID] [--pass | --fail] [--value N] [--note TEXT] [flags]\n\nRecords how a session went on the dashboard server.", stdout, stderr)
	pass := a.fs.Bool("pass", false, "the run succeeded")
	failed := a.fs.Bool("fail", false, "the run failed")
	value := a.fs.Float64("value", 0, "a number, such as the share of tests that pass")
	note := a.fs.String("note", "", "a short note (\"\" removes it)")
	clearAll := a.fs.Bool("clear", false, "remove the whole score")
	positionals, code, ok := a.parse(args)
	if !ok {
		return code
	}
	if len(positionals) > 1 {
		return a.fail(2, "unexpected argument %q", positionals[1])
	}
	change := map[string]any{}
	if *pass && *failed {
		return a.fail(2, "use either --pass or --fail")
	}
	if *pass || *failed {
		change["passed"] = *pass
	}
	if hasSet(a.fs, "value") {
		if math.IsNaN(*value) || math.IsInf(*value, 0) {
			return a.fail(2, "--value must be a finite number")
		}
		change["value"] = *value
	}
	if hasSet(a.fs, "note") {
		change["note"] = *note
	}
	var patch reporter.AnnotationPatch
	switch {
	case *clearAll && len(change) > 0:
		return a.fail(2, "--clear cannot be combined with a score")
	case *clearAll:
		patch.Score = reporter.ClearScore
	case len(change) > 0:
		patch.Score = change
	}
	var id string
	if len(positionals) == 1 {
		id = positionals[0]
	}
	return a.run(id, patch)
}

func hasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) { found = found || f.Name == name })
	return found
}

func (a *annotateCommand) run(id string, patch reporter.AnnotationPatch) int {
	if *a.wait < 0 {
		return a.fail(2, "--wait must not be negative")
	}
	providers := reader.Registered()
	if strings.TrimSpace(*a.provider) != "" {
		provider, err := config.ParseProvider(*a.provider)
		if err != nil {
			return a.fail(2, "%v", err)
		}
		providers = []transcript.Provider{provider}
	}
	c, err := loadConfig(configFlags{})
	if err != nil {
		return a.fail(2, "%v", err)
	}
	if c.Token == "" && !reporter.IsLoopback(c.Server) {
		return a.fail(1, "labels and scores are kept on a dashboard server, and this machine is not logged in; run `firekeeper login`")
	}
	home, err := configHome()
	if err != nil {
		return a.fail(1, "find home directory")
	}
	machineID, err := session.MachineID(home)
	if err != nil {
		return a.fail(1, "%v", err)
	}
	redactPatch(&patch, redact.Options{HomeDir: home, Paths: c.RedactPaths})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// Only a session this machine has and may read is named to the server, so
	// an excluded one never is.
	var meta session.Meta
	var provider transcript.Provider
	if id != "" {
		meta, provider, err = findTranscriptSession(ctx, id, providers, time.Time{}, c.Exclude)
	} else {
		meta, provider, err = latestSessionHere(ctx, providers, c.Exclude)
	}
	if err != nil {
		if ctx.Err() != nil {
			return a.fail(130, "interrupted")
		}
		return a.fail(1, "%v", err)
	}
	if id == "" {
		fmt.Fprintf(a.stderr, "Using the latest session here: %s %s\n", meta.ID, printable(cmp.Or(meta.Title, meta.Name)))
	}

	stored, err := a.send(ctx, c, machineID, meta.ID, patch)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return a.fail(130, "interrupted")
	case errors.Is(err, reporter.ErrUnauthorized) && c.Token == "":
		return a.fail(1, "%s needs a token; run `firekeeper login --server %s`", c.Server, c.Server)
	case errors.Is(err, reporter.ErrUnauthorized):
		return a.fail(1, "%s does not accept the stored token; it may have been revoked. Run `firekeeper login` again.", c.Server)
	case errors.Is(err, reporter.ErrSessionNotUploaded):
		return a.fail(1, "nothing was saved: %s does not have session %s yet. Upload it with `firekeeper report --provider %s`, or keep `firekeeper daemon` running, and try again.", c.Server, meta.ID, provider)
	default:
		return a.fail(1, "%v", err)
	}
	if *a.asJSON {
		err = json.NewEncoder(a.stdout).Encode(annotationOutput{SessionID: meta.ID, Annotations: stored})
	} else {
		err = printAnnotations(a.stdout, meta, stored)
	}
	if err != nil {
		return a.fail(1, "write output: %v", err)
	}
	return 0
}

// send applies patch, asking again for up to --wait while the server does not
// have the session: the daemon uploads a new one within its interval.
func (a *annotateCommand) send(ctx context.Context, c config.Config, machineID, sessionID string, patch reporter.AnnotationPatch) (reporter.Annotations, error) {
	deadline := time.Now().Add(*a.wait)
	for waiting := false; ; waiting = true {
		reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		stored, err := reporter.Annotate(reqCtx, c.Server, c.Token, machineID, sessionID, patch, nil)
		cancel()
		left := time.Until(deadline)
		if !errors.Is(err, reporter.ErrSessionNotUploaded) || left <= 0 {
			return stored, err
		}
		if !waiting {
			fmt.Fprintf(a.stderr, "Waiting up to %s for the session to be uploaded…\n", *a.wait)
		}
		select {
		case <-ctx.Done():
			return stored, ctx.Err()
		case <-time.After(min(annotateRetry, left)):
		}
	}
}

// redactPatch scrubs the text a person typed the same way transcripts are
// scrubbed. A label is redacted with its key, which can mark a secret.
func redactPatch(patch *reporter.AnnotationPatch, opts redact.Options) {
	for k, v := range patch.Labels {
		if v != nil {
			clean, _ := redact.String(k+"="+*v, opts)
			clean = strings.TrimPrefix(clean, k+"=")
			patch.Labels[k] = &clean
		}
	}
	if score, ok := patch.Score.(map[string]any); ok {
		if note, ok := score["note"].(string); ok {
			score["note"], _ = redact.String(note, opts)
		}
	}
	if patch.RunURL != nil {
		clean, _ := redact.String(*patch.RunURL, opts)
		patch.RunURL = &clean
	}
}

// latestSessionHere returns the top-level session with the latest activity
// that ran in the current directory.
func latestSessionHere(ctx context.Context, providers []transcript.Provider, exclude []string) (session.Meta, transcript.Provider, error) {
	dir, err := annotateWorkingDir()
	if err != nil {
		return session.Meta{}, "", errors.New("find the current directory; pass a session id instead")
	}
	here, hereErr := os.Stat(dir)
	sameDir := func(cwd string) bool {
		if cwd == "" {
			return false
		}
		if filepath.Clean(cwd) == filepath.Clean(dir) {
			return true
		}
		info, err := os.Stat(cwd)
		return err == nil && hereErr == nil && os.SameFile(here, info)
	}
	var best session.Meta
	var bestProvider transcript.Provider
	for _, provider := range providers {
		enumerator, ok := exportEnumerate(provider)
		if !ok {
			continue
		}
		// One provider's damaged files must not hide another's sessions.
		metas, err := enumerator.Enumerate(ctx, reader.EnumerateOptions{Skip: func(m session.Meta) bool {
			return !sameDir(m.CWD) || exportSkipReason(m, exclude) != ""
		}})
		var warning *session.Warning
		if err != nil && !errors.As(err, &warning) {
			return session.Meta{}, "", fmt.Errorf("enumerate %s: %w", provider, err)
		}
		for _, m := range metas {
			if m.Subagent || m.ParentID != "" || !sameDir(m.CWD) || exportSkipReason(m, exclude) != "" {
				continue
			}
			if best.ID == "" || activityTime(m).After(activityTime(best)) {
				best, bestProvider = m, provider
			}
		}
	}
	if best.ID == "" {
		return best, "", errors.New("no session found in this directory; pass a session id (firekeeper recent lists them)")
	}
	return best, bestProvider, nil
}

func activityTime(m session.Meta) time.Time {
	if m.LastActivityAt != nil {
		return *m.LastActivityAt
	}
	return m.UpdatedAt
}

func printAnnotations(w io.Writer, meta session.Meta, stored reporter.Annotations) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(name, value string) {
		if value != "" {
			fmt.Fprintf(tw, "%s\t%s\n", name, printable(value))
		}
	}
	row("Session", meta.ID)
	row("Title", cmp.Or(meta.Title, meta.Name))
	var labels []string
	for _, k := range slices.Sorted(maps.Keys(stored.Labels)) {
		labels = append(labels, k+"="+stored.Labels[k])
	}
	row("Labels", cmp.Or(strings.Join(labels, ", "), "—"))
	result := "—"
	if s := stored.Score; s != nil {
		var parts []string
		if s.Passed != nil {
			parts = append(parts, map[bool]string{true: "passed", false: "failed"}[*s.Passed])
		}
		if s.Value != nil {
			parts = append(parts, strconv.FormatFloat(*s.Value, 'g', -1, 64))
		}
		if len(parts) > 0 {
			result = strings.Join(parts, ", ")
		}
	}
	row("Score", result)
	if stored.Score != nil {
		row("Note", stored.Score.Note)
	}
	row("Run link", stored.RunURL)
	return tw.Flush()
}
