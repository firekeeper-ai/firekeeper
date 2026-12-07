package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/firekeeper-ai/firekeeper/internal/winterm"
)

// focusWindow raises the window hosting the given processes. Tests replace it.
var focusWindow = winterm.Focus

// focusReason is the stable, machine-readable cause in `focus --json`.
type focusReason string

const (
	focusReasonNone        focusReason = ""
	focusReasonNoWindow    focusReason = "no_window"
	focusReasonUnsupported focusReason = "unsupported"
	focusReasonFailed      focusReason = "failed"
)

// focusResult is the `focus --json` record.
type focusResult struct {
	PID     int         `json:"pid"`
	Focused bool        `json:"focused"`
	App     string      `json:"app,omitempty"`
	Reason  focusReason `json:"reason,omitempty"`
	Error   string      `json:"error,omitempty"`
}

// runFocus brings the terminal window that hosts a session's process to the
// front, for apps that drive Firekeeper from outside a terminal (such as a
// tray app). It walks from the PID up to the window that hosts it, the way
// the dashboard's switch does. Only Windows is supported.
func runFocus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("firekeeper focus", flag.ContinueOnError)
	fs.SetOutput(stderr)
	pid := fs.Int("pid", 0, "process id of the session, as `snapshot --json` reports it")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "firekeeper focus: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *pid <= 0 {
		fmt.Fprintln(stderr, "firekeeper focus: --pid must be a positive process id")
		return 2
	}

	result := focusResult{PID: *pid}
	app, err := focusWindow([]int{*pid})
	switch {
	case err == nil:
		result.Focused, result.App, result.Reason = true, app, focusReasonNone
	case errors.Is(err, winterm.ErrNoWindow):
		result.Reason, result.Error = focusReasonNoWindow, err.Error()
	case errors.Is(err, winterm.ErrUnsupported):
		result.Reason, result.Error = focusReasonUnsupported, err.Error()
	default:
		result.Reason, result.Error = focusReasonFailed, err.Error()
	}

	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(result); err != nil {
			fmt.Fprintf(stderr, "firekeeper focus: write JSON: %v\n", err)
			return 1
		}
	} else if result.Focused {
		fmt.Fprintf(stdout, "Raised %s\n", result.App)
	}
	if !result.Focused {
		fmt.Fprintf(stderr, "firekeeper focus: %s\n", result.Error)
		return 1
	}
	return 0
}
