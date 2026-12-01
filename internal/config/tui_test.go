package config

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

func TestTUILoadDefaultsAndOverrides(t *testing.T) {
	for _, body := range []string{"", "[tui]\n", "[tui]\nstartup_tab = \"usage\"\nusage_cards = false\n"} {
		t.Run(body, func(t *testing.T) {
			home := t.TempDir()
			if body != "" {
				writeConfig(t, home, body)
			}
			c, err := Load(Options{Home: home, Getenv: env(nil)})
			if err != nil {
				t.Fatal(err)
			}
			want := DefaultTUI()
			if strings.Contains(body, "startup_tab") {
				want.StartupTab, want.UsageCards = TabUsage, false
			}
			if !reflect.DeepEqual(c.TUI, want) {
				t.Fatal("TUI defaults or partial overrides differ")
			}
			if len(c.Providers) != 0 || c.TelemetryEnabled || c.ClaudeCloud {
				t.Fatal("display settings enabled reporting or services")
			}
		})
	}
}

func TestTUIRejectsInvalidConfig(t *testing.T) {
	for _, body := range []string{
		`tabs = []`,
		`tabs = ["usage", "usage"]`,
		`tabs = ["settings"]`,
		`tabs = ["usage"]`,
		`startup_tab = "unknown"`,
		`usage_provider = "cursor"`,
		`overview_providers = ["codex", "codex"]`,
		`overview_providers = ["unknown"]`,
		`usage_cards = "false"`,
		`usage_card = false`,
		`tabs = [`,
	} {
		t.Run(body, func(t *testing.T) {
			home := t.TempDir()
			writeConfig(t, home, "[tui]\n"+body)
			if _, err := Load(Options{Home: home, Getenv: env(nil)}); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}

func TestSaveTUIPreservesOtherSettings(t *testing.T) {
	home := t.TempDir()
	const before = "# reporting stays untouched\nproviders = [\"claude\"]\n# keep this comment\n[redact]\npaths = [\"/private/work\"]\n"
	path := writeConfig(t, home, before+"[tui]\n# display comment\nstartup_tab = \"processes\"\n\n[github]\napp_id = 123\n")
	want := DefaultTUI()
	want.StartupTab, want.Tabs = TabUsage, []Tab{TabUsage, TabProcesses}
	want.UsageProvider, want.UsageDays = event.ProviderClaude, false
	want.OverviewProviders = []event.Provider{}
	for range 2 {
		if err := SaveTUI(path, want); err != nil {
			t.Fatal(err)
		}
		got, err := Load(Options{Home: home, Getenv: env(nil)})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.TUI, want) {
			t.Fatal("saved preferences did not round trip")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, kept := range []string{before, "# display comment", "[github]\napp_id = 123"} {
			if !strings.Contains(string(data), kept) {
				t.Fatal("save changed unrelated settings or removed a comment")
			}
		}
	}
}

func TestSaveTUIRefusesUnsafeEdits(t *testing.T) {
	for _, body := range []string{
		"[tui]\nusage_cards =",
		"tui = { startup_tab = \"processes\" }\n",
		"[tui] # inline header comment\nstartup_tab = \"processes\"\n",
		"[tui]\nunknown = true\n",
		"[tui]\n\"startup_tab\" = \"processes\"\n",
		"title = \"\"\"\n[tui]\nstartup_tab = \"processes\"\n\"\"\"\n",
	} {
		t.Run(body, func(t *testing.T) {
			path := writeConfig(t, t.TempDir(), body)
			if err := SaveTUI(path, DefaultTUI()); err == nil {
				t.Fatal("unsafe edit accepted")
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != body {
				t.Fatal("failed save changed the file")
			}
		})
	}
}

func TestSaveTUICreatesFileAndValidates(t *testing.T) {
	home := t.TempDir()
	path := DefaultPath(home)
	if err := SaveTUI(path, TUI{}); err == nil {
		t.Fatal("invalid preferences saved")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("invalid save created a file")
	}
	if err := SaveTUI(path, DefaultTUI()); err != nil {
		t.Fatal(err)
	}
	c, err := Load(Options{Home: home, Getenv: env(map[string]string{EnvConfig: path})})
	if err != nil || !reflect.DeepEqual(c.TUI, DefaultTUI()) {
		t.Fatal("new file could not be loaded through FIREKEEPER_CONFIG")
	}
}

func FuzzTUIConfig(f *testing.F) {
	for _, seed := range []string{"", "[tui]\nstartup_tab = \"usage\"", "[tui]\ntabs = []", "[tui]\nusage_days = false", "[tui]\nstartup_tab = 1"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		layout := file{TUI: DefaultTUI()}
		if _, err := toml.Decode(body, &layout); err != nil {
			return
		}
		if err := layout.TUI.Validate(); err != nil {
			return
		}
		var encoded strings.Builder
		if err := toml.NewEncoder(&encoded).Encode(layout.TUI); err != nil {
			t.Fatal("valid preferences could not be encoded")
		}
		var roundTrip TUI
		if _, err := toml.Decode(encoded.String(), &roundTrip); err != nil || roundTrip.Validate() != nil {
			t.Fatal("valid preferences did not round trip")
		}
	})
}
