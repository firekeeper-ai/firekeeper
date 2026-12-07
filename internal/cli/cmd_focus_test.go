package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/firekeeper-ai/firekeeper/internal/winterm"
)

func stubFocus(t *testing.T, fn func([]int) (string, error)) {
	t.Helper()
	prev := focusWindow
	focusWindow = fn
	t.Cleanup(func() { focusWindow = prev })
}

func TestFocusRejectsBadInput(t *testing.T) {
	stubFocus(t, func([]int) (string, error) {
		t.Fatal("focus must not run for invalid input")
		return "", nil
	})
	for _, test := range []struct {
		args   []string
		stderr string
	}{
		{nil, "--pid must be a positive"},
		{[]string{"--pid", "0"}, "--pid must be a positive"},
		{[]string{"--pid", "-4"}, "--pid must be a positive"},
		{[]string{"--pid", "abc"}, "invalid value"},
		{[]string{"--pid", "12", "extra"}, "unexpected argument"},
		{[]string{"--bogus"}, "not defined"},
	} {
		var out, errb bytes.Buffer
		if code := runFocus(test.args, &out, &errb); code != 2 || !strings.Contains(errb.String(), test.stderr) {
			t.Errorf("%v: code %d, stderr %q; want 2 and %q", test.args, code, errb.String(), test.stderr)
		}
		if out.Len() != 0 {
			t.Errorf("%v: stdout %q, want empty", test.args, out.String())
		}
	}
}

func TestFocusRaisesTheWindow(t *testing.T) {
	var got []int
	stubFocus(t, func(pids []int) (string, error) {
		got = pids
		return "Windows Terminal", nil
	})
	var out, errb bytes.Buffer
	if code := runFocus([]string{"--pid", "4242"}, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if !reflect.DeepEqual(got, []int{4242}) {
		t.Errorf("focused %v, want [4242]", got)
	}
	if out.String() != "Raised Windows Terminal\n" {
		t.Errorf("stdout %q", out.String())
	}
}

func TestFocusJSONReportsEachOutcome(t *testing.T) {
	for _, test := range []struct {
		name string
		app  string
		err  error
		code int
		want focusResult
	}{
		{"focused", "Console", nil, 0, focusResult{PID: 7, Focused: true, App: "Console"}},
		{"no window", "", winterm.ErrNoWindow, 1, focusResult{PID: 7, Reason: focusReasonNoWindow, Error: winterm.ErrNoWindow.Error()}},
		{"wrapped no window", "", errors.Join(errors.New("ctx"), winterm.ErrNoWindow), 1, focusResult{PID: 7, Reason: focusReasonNoWindow, Error: "ctx\n" + winterm.ErrNoWindow.Error()}},
		{"unsupported", "", winterm.ErrUnsupported, 1, focusResult{PID: 7, Reason: focusReasonUnsupported, Error: winterm.ErrUnsupported.Error()}},
		{"refused", "", errors.New("Windows refused to bring Console to the front"), 1, focusResult{PID: 7, Reason: focusReasonFailed, Error: "Windows refused to bring Console to the front"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stubFocus(t, func([]int) (string, error) { return test.app, test.err })
			var out, errb bytes.Buffer
			if code := runFocus([]string{"--pid", "7", "--json"}, &out, &errb); code != test.code {
				t.Fatalf("code %d, want %d (stderr %q)", code, test.code, errb.String())
			}
			var got focusResult
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", out.String(), err)
			}
			if got != test.want {
				t.Errorf("got %+v, want %+v", got, test.want)
			}
			if test.code != 0 && !strings.Contains(errb.String(), "firekeeper focus:") {
				t.Errorf("stderr %q, want the failure", errb.String())
			}
		})
	}
}

// Through the dispatcher, --json output carries schema_version and a failure
// still writes its record, so a caller can read the reason.
func TestFocusThroughDispatcherAddsSchemaVersion(t *testing.T) {
	stubFocus(t, func([]int) (string, error) { return "", winterm.ErrNoWindow })
	var out, errb bytes.Buffer
	code, ok := RunSubcommand([]string{"focus", "--pid", "9", "--json"}, &out, &errb)
	if !ok || code != 1 {
		t.Fatalf("ok %v code %d", ok, code)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode %q: %v", out.String(), err)
	}
	if got["schema_version"] != schemaVersion || got["reason"] != string(focusReasonNoWindow) || got["focused"] != false {
		t.Errorf("got %v", got)
	}
}
