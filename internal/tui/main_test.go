package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/claudelimits"
)

// Claude limits are on by default, so no test may reach the real config,
// Keychain or network through refreshClaudeUsage.
func TestMain(m *testing.M) {
	runRexHelper()
	runCodexUsageHelper()
	runShareServerHelper()
	// Existing layout tests assert plain names; icon tests set their own mode.
	activeIconMode = iconsOff
	fontInstalled = func() bool { return false }
	recentSessionsSource = func(context.Context, time.Time, int) ([]recentSession, error) { return nil, nil }
	claudeLimitsSource = func() (claudelimits.Limits, bool, error) {
		return claudelimits.Limits{}, false, nil
	}
	iconSetupSource = func(context.Context) string { return "" }
	claudeCloudStatusSource = func() string { return "" }
	codexCloudStatusSource = func() string { return "" }
	grokUsageHome = func() (string, error) { return "", nil }
	grokCloudUsageDir = func() string { return "" }
	exportLookup = noServerLookup
	openLocalFile = func(string) error { panic("a test opened a file without replacing openLocalFile") }
	exportHome = func() (string, error) { return "", errors.New("test did not set exportHome") }
	os.Exit(m.Run())
}

// Install a copy of the test binary under the command name, even on Windows.
func installTestExecutable(t *testing.T, name string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), name+" bin #1")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), content, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}
