package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/config"
	"github.com/firekeeper-ai/firekeeper/internal/daemon"
	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
	"github.com/firekeeper-ai/firekeeper/internal/version"
)

// configHome locates the home directory the config file is read from. It
// is replaced in tests so they never read a real config.
var configHome = os.UserHomeDir

// configFlags are the reporting flags that override the config file. Each
// pointer is nil for a command that lacks the flag.
type configFlags struct {
	fs        *flag.FlagSet
	server    *string
	token     *string
	providers *providerList
	interval  *time.Duration
	liveOnly  *bool
}

// applyReporterConfig copies the merged reporting settings into cfg.
func applyReporterConfig(cfg *reporter.Config, c config.Config) {
	cfg.Server = c.Server
	cfg.Token = c.Token
	cfg.Providers = c.Providers
	cfg.Exclude = c.Exclude
	cfg.RedactPaths = c.RedactPaths
	cfg.ScanEnded = c.ScanEnded
	cfg.ScanLookback = c.ScanLookback
	cfg.Version = version.Version
}

// tokenFlag registers --token.
func tokenFlag(fs *flag.FlagSet) *string {
	return fs.String("token", "", "ingest token for the dashboard server (default $"+config.EnvToken+" or the config file)")
}

// loadConfig merges defaults, the config file, the environment, and the
// flags actually given on the command line, in that order of precedence.
func loadConfig(f configFlags) (config.Config, error) {
	home, err := configHome()
	if err != nil {
		return config.Config{}, fmt.Errorf("find home directory: %w", err)
	}
	c, err := config.Load(config.Options{
		Home: home,
		Defaults: config.Config{
			Server:       reporter.DefaultServer,
			Interval:     daemon.DefaultInterval,
			ScanEnded:    true,
			ScanLookback: reporter.DefaultScanLookback,
		},
	})
	if err != nil {
		return c, err
	}
	var o config.Overrides
	if f.fs != nil {
		f.fs.Visit(func(fl *flag.Flag) {
			switch fl.Name {
			case "server":
				o.Server = f.server
			case "token":
				o.Token = f.token
			case "provider":
				o.Providers = *f.providers
			case "interval":
				o.Interval = f.interval
			case "live-only":
				scan := !*f.liveOnly
				o.ScanEnded = &scan
			}
		})
	}
	return c.Apply(o), nil
}

func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "show" {
		fmt.Fprintln(stderr, "Usage:\n  firekeeper config show   print the merged configuration with the token masked")
		if len(args) == 0 {
			return 2
		}
		if args[0] == "-h" || args[0] == "--help" {
			return 0
		}
		fmt.Fprintf(stderr, "firekeeper config: unknown command %q\n", args[0])
		return 2
	}
	const name = "firekeeper config show"
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the merged configuration as JSON")
	if code, ok := parseNoArgs(name, fs, args[1:], stderr); !ok {
		return code
	}
	c, err := loadConfig(configFlags{})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		return 1
	}
	if *asJSON {
		values := map[string]any{
			"server": c.Server, "token": config.MaskToken(c.Token), "providers": append([]transcript.Provider{}, c.Providers...),
			"interval": c.Interval.String(), "scan_ended": c.ScanEnded,
			"scan_lookback": c.ScanLookback.String(), "exclude": append([]string{}, c.Exclude...),
			"upload_limits": c.UploadLimits,
			"redact_paths":  append([]string{}, c.RedactPaths...), "telemetry_enabled": c.TelemetryEnabled,
			"telemetry_port": c.TelemetryPort, "claude_limits_enabled": c.ClaudeLimits,
			"claude_cloud_enabled": c.ClaudeCloud, "codex_cloud_enabled": c.CodexCloud,
			"grok_cloud_enabled": c.GrokCloud, "grok_cloud_api_key": config.MaskToken(c.GrokCloudKey),
		}
		if err := json.NewEncoder(stdout).Encode(values); err != nil {
			fmt.Fprintf(stderr, "%s: write JSON: %v\n", name, err)
			return 1
		}
	} else {
		writeConfig(stdout, c)
	}
	return 0
}

// writeConfig prints c as TOML-like text. The token is masked, and each
// setting with a layered source notes where it came from.
func writeConfig(w io.Writer, c config.Config) {
	if c.Path != "" {
		fmt.Fprintf(w, "# file: %s\n", c.Path)
	} else {
		fmt.Fprintln(w, "# file: none (using defaults and environment)")
	}
	src := func(key string) string {
		if source := c.Sources[key]; source != "" {
			return "  # " + source
		}
		return "  # default"
	}
	fmt.Fprintf(w, "server = %q%s\n", c.Server, src("server"))
	fmt.Fprintf(w, "token = %q%s\n", config.MaskToken(c.Token), src("token"))
	names := make([]string, len(c.Providers))
	for i, p := range c.Providers {
		names[i] = string(p)
	}
	fmt.Fprintf(w, "providers = %s%s\n", tomlList(names), src("providers"))
	fmt.Fprintf(w, "interval = %q%s\n", c.Interval.String(), src("interval"))
	fmt.Fprintf(w, "scan_ended = %t%s\n", c.ScanEnded, src("scan_ended"))
	fmt.Fprintf(w, "scan_lookback = %q%s\n", c.ScanLookback.String(), src("scan_lookback"))
	fmt.Fprintf(w, "upload_limits = %t%s\n", c.UploadLimits, src("upload_limits"))
	fmt.Fprintf(w, "exclude = %s\n", tomlList(c.Exclude))
	fmt.Fprintf(w, "\n[redact]\npaths = %s\n", tomlList(c.RedactPaths))
	fmt.Fprintf(w, "\n[telemetry]\nenabled = %t%s\nport = %d\n", c.TelemetryEnabled, src("telemetry"), c.TelemetryPort)
	fmt.Fprintf(w, "\n[claude_limits]\nenabled = %t%s\n", c.ClaudeLimits, src("claude_limits"))
	cloud := func(table string, on bool, interval time.Duration) {
		if interval == 0 {
			interval = cloudsync.DefaultPollInterval
		}
		fmt.Fprintf(w, "\n[%s]\nenabled = %t%s\ninterval = %q\n", table, on, src(table), interval.String())
	}
	cloud("claude_cloud", c.ClaudeCloud, c.ClaudeCloudInterval)
	cloud("codex_cloud", c.CodexCloud, c.CodexCloudInterval)
	cloud("grok_cloud", c.GrokCloud, c.GrokCloudInterval)
	fmt.Fprintf(w, "api_key = %q%s\n", config.MaskToken(c.GrokCloudKey), src("grok_cloud.api_key"))
}

func tomlList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = fmt.Sprintf("%q", s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
