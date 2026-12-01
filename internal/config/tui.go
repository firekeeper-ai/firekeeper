package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/firekeeper-ai/firekeeper/pkg/event"
)

// Tab identifies a dashboard view in the config file.
type Tab string

const (
	TabProcesses Tab = "processes"
	TabOverview  Tab = "overview"
	TabUsage     Tab = "usage"
)

// TUI contains display preferences only; none enable reporting or services.
type TUI struct {
	StartupTab        Tab              `toml:"startup_tab" json:"startup_tab"`
	Tabs              []Tab            `toml:"tabs" json:"tabs"`
	UsageProvider     event.Provider   `toml:"usage_provider" json:"usage_provider"`
	OverviewProviders []event.Provider `toml:"overview_providers" json:"overview_providers"`
	ProcessesSummary  bool             `toml:"processes_summary" json:"processes_summary"`
	ProcessesDetails  bool             `toml:"processes_details" json:"processes_details"`
	ProcessesRecent   bool             `toml:"processes_recent" json:"processes_recent"`
	UsageCards        bool             `toml:"usage_cards" json:"usage_cards"`
	UsageDays         bool             `toml:"usage_days" json:"usage_days"`
	UsageDetails      bool             `toml:"usage_details" json:"usage_details"`
	UsageProjects     bool             `toml:"usage_projects" json:"usage_projects"`
}

func DefaultTUI() TUI {
	return TUI{
		StartupTab:        TabProcesses,
		Tabs:              []Tab{TabProcesses, TabOverview, TabUsage},
		UsageProvider:     event.ProviderCodex,
		OverviewProviders: []event.Provider{event.ProviderCodex, event.ProviderCopilot, event.ProviderClaude, event.ProviderKimi},
		ProcessesSummary:  true, ProcessesDetails: true, ProcessesRecent: true,
		UsageCards: true, UsageDays: true, UsageDetails: true, UsageProjects: true,
	}
}

func (c TUI) Clone() TUI {
	c.Tabs = slices.Clone(c.Tabs)
	c.OverviewProviders = slices.Clone(c.OverviewProviders)
	return c
}

func (c TUI) Validate() error {
	allowed := DefaultTUI()
	if len(c.Tabs) == 0 {
		return fmt.Errorf("config: tui.tabs must contain at least one tab")
	}
	seen := map[Tab]bool{}
	for _, tab := range c.Tabs {
		if !slices.Contains(allowed.Tabs, tab) || seen[tab] {
			return fmt.Errorf("config: tui.tabs requires unique names: processes, overview, usage")
		}
		seen[tab] = true
	}
	if !seen[c.StartupTab] {
		return fmt.Errorf("config: tui.startup_tab must name a visible tab in tui.tabs")
	}
	if !slices.Contains(allowed.OverviewProviders, c.UsageProvider) {
		return fmt.Errorf("config: tui.usage_provider must be codex, copilot, claude or kimi")
	}
	providers := map[event.Provider]bool{}
	for _, p := range c.OverviewProviders {
		if !slices.Contains(allowed.OverviewProviders, p) || providers[p] {
			return fmt.Errorf("config: tui.overview_providers requires unique names: codex, copilot, claude, kimi")
		}
		providers[p] = true
	}
	return nil
}

// SaveTUI preserves unrelated settings and comments. Unusual TOML layouts
// which the line editor cannot safely handle are rejected before writing.
func SaveTUI(path string, preferences TUI) error {
	if err := preferences.Validate(); err != nil {
		return err
	}
	var encoded strings.Builder
	if err := toml.NewEncoder(&encoded).Encode(preferences); err != nil {
		return fmt.Errorf("config: encode TUI preferences: %w", err)
	}
	var wanted map[string]any
	if _, err := toml.Decode(encoded.String(), &wanted); err != nil {
		return fmt.Errorf("config: encode TUI preferences: %w", err)
	}
	var original map[string]any
	return edit(path, true, func(lines []string) []string {
		// edit already checked the input's syntax.
		_, _ = toml.Decode(strings.Join(lines, "\n"), &original)
		delete(original, "tui")
		start, end := tableSpan(lines, "[tui]")
		if start < 0 {
			lines = append(lines, "", "[tui]")
			start, end = len(lines)-1, len(lines)
		}
		body := slices.Clone(lines[start+1 : end])
		for _, line := range strings.Split(strings.TrimSpace(encoded.String()), "\n") {
			key, value, _ := strings.Cut(line, "=")
			body = setLiteral(body, strings.TrimSpace(key), strings.TrimSpace(value))
		}
		out := append(slices.Clone(lines[:start+1]), body...)
		return append(out, lines[end:]...)
	}, func(parsed map[string]any) bool {
		if !reflect.DeepEqual(parsed["tui"], wanted) {
			return false
		}
		delete(parsed, "tui")
		return reflect.DeepEqual(parsed, original)
	})
}
