# CLI commands

Running `firekeeper` with no subcommand starts the terminal dashboard.
Every command accepts `-h` or `--help`. `fk` is the same binary when the
installer added that short name.

This page lists the commands and flags the current CLI prints. Behavior,
defaults that come from the config file, and reporting semantics live in
the [reference](reference.md). Configuration keys live on the
[Config file](https://firekeeper.ai/docs/config/) page.

```text
Usage:
  firekeeper
  firekeeper <command> [args]
```

Read commands that support structured output accept `--json`.
`snapshot`, `recent`, and `export` also accept `--ndjson`. JSON objects
include `"schema_version": "1"`. Use `firekeeper <command> --schema` to
print the JSON Schema for that command's output. See
[machine-readable output and exit codes](reference.md#cli-machine-readable-output-and-exit-codes).

## Dashboard and local reads

These commands stay on this machine. They do not upload transcripts.

| Command | What it does |
| --- | --- |
| `firekeeper` | Open the terminal dashboard |
| `snapshot` | Print currently discovered sessions (`--json`, `--ndjson`) |
| `export` | Export local session events (`--session`, `--json` or `--ndjson`, `--no-text`) |
| `summary` | Print one session's totals: prompts, turns, tool calls, agent time, tokens (`SESSION_ID`, `--provider`, `--json`) |
| `turns` | Print per-turn transcript metrics without prompt text (`SESSION_ID`, `--provider`, `--json`) |
| `stats` | Print local transcript insights without prompt text (`--since`, `--provider` or `--all`, `--project`, `--json`) |
| `usage` | Print provider quota windows and reset times (`--json`) |
| `recent` | List recent sessions (`--json` or `--ndjson`, `--limit`, `--since`, `--provider`, `--project`) |
| `window` | Break the current 5-hour or weekly window down by session (`--provider`, `--week`, `--json`, `--html FILE`) |
| `setup` | Review machine setup (`--status` for a read-only summary) |
| `install-font` | Install the logo font the dashboard uses (`--remove` to undo) |
| `claude-limits` | Claude 5-hour and weekly limits, on by default (`enable`, `disable`, `status`) |
| `version` | Print the version, commit, and build date (also `--version`) |

### `snapshot`

```text
  -json
    	print sessions as a JSON array
  -ndjson
    	print one session per JSON line
```

### `export`

`export` writes normalized transcript events locally. It never uploads
anything. `--no-text` omits `text` and `raw` for a structural view
containing roles, tool calls, models, token counts, and event order.

```text
  -format string
    	output format (jsonl) (default "jsonl")
  -json
    	print events as a JSON array
  -ndjson
    	print one event per JSON line (default)
  -no-text
    	omit text and raw fields
  -provider string
    	provider to search (codex, claude, copilot, kimi, opencode, gemini, cursor, grok)
  -session string
    	provider-native session id
  -since duration
    	only search transcripts modified within this duration
```

`--session` is required.

### `summary`

```text
  -json
    	print the totals as JSON
  -provider string
    	provider to search (codex, claude, copilot, kimi, opencode, gemini, cursor, grok)
```

See [session activity](reference.md#session-activity).

### `turns`

```text
  -json
    	print per-turn metrics as JSON
  -provider string
    	provider to search (codex, claude, copilot, kimi, opencode, gemini, cursor, grok)
```

See [per-turn transcript metrics](reference.md#per-turn-transcript-metrics).

### `stats`

```text
  -all
    	include all providers
  -json
    	print findings and aggregates as JSON
  -project string
    	include this exact project name
  -provider string
    	provider to include
  -since string
    	include events from this duration ending now (for example 7d or 168h) (default "7d")
```

See [local usage insights](reference.md#local-usage-insights). Token
totals are not billed-cost estimates.

### `usage`

```text
  -json
    	print quota windows as JSON
```

Prints quota windows with reset times for Claude, Codex, and Copilot AI
credits, and Kimi and Grok Build local totals. Gemini, Cursor, and OpenCode
report no usage source. Grok Build has no quota lookup; `usage --json`
reports its local and cached cloud token history when that history exists.

### `recent`

```text
  -json
    	print recent sessions as JSON
  -limit int
    	maximum number of sessions (positive) (default 10)
  -ndjson
    	print one session per JSON line
  -project string
    	match an exact project name
  -provider value
    	filter by provider (repeatable)
  -since string
    	look back by a positive duration (for example 24h) (default "720h0m0s")
```

Defaults to 10 sessions from the last 30 days. Historical state is
`ENDED`, not a live process check. Codex and Claude Code
subagents are omitted.

### `window`

```text
  -all
    	combine all providers
  -from string
    	start of the review range (RFC3339)
  -html file
    	write the breakdown as a standalone HTML page to file and print its file:// URL
  -json
    	print the breakdown as JSON
  -provider value
    	provider to review (default claude)
  -since string
    	review a duration ending now (for example 24h or 7d)
  -to string
    	end of the review range (RFC3339)
  -week
    	review the weekly window instead of the 5-hour one
```

Claude and Codex windows end at the provider's own reset time and carry
its `used_percent`. Other providers, and `--all` entries without a quota
source, use a rolling window.

### `setup`

```text
  -status
    	show settings and daemon status without prompting
```

See [Machine settings](https://firekeeper.ai/docs/config/setup/).

### `install-font`

```text
  -no-terminal
    	do not edit the Ghostty config
  -remove
    	remove the installed font and the Ghostty setting instead
```

See [logos.md](logos.md). Windows has no `install-font` yet.

### `claude-limits`

```text
Usage:
  firekeeper claude-limits enable
  firekeeper claude-limits disable
  firekeeper claude-limits status [--json]
```

The lookup is on by default when a Claude Code sign-in is available.
See [Usage](reference.md#usage).

### `version`

Prints the version, commit, and build date. `firekeeper --version` does
the same. Source builds report `dev`.

## Optional reporting

Nothing is sent until you allow providers and point at a server. With no
`--server`, the default is the Hosted dashboard at
`https://dashboard.firekeeper.ai`. `report --dry-run` shows what would be
sent without opening a connection. Full workflow:
[Reporting](reference.md#reporting).

| Command | What it does |
| --- | --- |
| `report` | Upload session metadata and redacted transcripts once |
| `backfill` | Upload sessions already on this machine once (`--all`, `--provider`, `--claude-cloud`, `--codex-cloud`, or `--grok-cloud`) |
| `daemon` | Upload continuously; `install`, `uninstall`, `status`, `logs` |
| `login` | Link this machine to a dashboard server (`--server URL`) |
| `logout` | Revoke and remove this machine's stored token |
| `whoami` | Print the server, account, and machine the stored token belongs to |
| `tag` | Label an uploaded session, such as `task=parser-fix variant=baseline trial=1` |
| `score` | Record how an uploaded session went: pass or fail, a number, a note |
| `config` | Print the merged reporting configuration (`show`) |
| `serve` | Run the dashboard server (separate `firekeeper-server` binary) |

Provider names are `codex`, `copilot`, `kimi`, `claude`, `opencode`,
`gemini`, `cursor`, and `grok`. Every `--provider` flag accepts them in any case.

### `report`

```text
  -dry-run
    	print what would be uploaded without uploading
  -live-only
    	read only sessions whose process is running, not ended ones found in the transcript folders (default scan_ended in the config file)
  -provider value
    	upload this provider's sessions (repeatable); with none, nothing is uploaded
  -server string
    	dashboard server URL (default "https://dashboard.firekeeper.ai")
  -since duration
    	only read transcripts modified within this duration (for example 24h)
  -token string
    	ingest token for the dashboard server (default $FIREKEEPER_TOKEN or the config file)
```

### `backfill`

```text
  -after string
    	only import transcripts modified after this date (YYYY-MM-DD, local time)
  -all
    	import all supported providers found locally for this pass
  -claude-cloud
    	import Claude Code on the web sessions instead of local ones (uses your Claude Code login and Anthropic's internal API)
  -codex-cloud
    	import Codex cloud threads instead of local sessions (uses your Codex login and OpenAI's internal service)
  -dry-run
    	print the plan without uploading
  -grok-cloud
    	import Grok Build cloud agents instead of local sessions (needs an API key of type Grok Build)
  -limit int
    	import at most this many sessions, newest first
  -provider value
    	upload this provider's sessions (repeatable); with none, only the plan is shown
  -server string
    	dashboard server URL (default "https://dashboard.firekeeper.ai")
  -since duration
    	only import transcripts modified within this duration (for example 720h)
  -token string
    	ingest token for the dashboard server (default $FIREKEEPER_TOKEN or the config file)
  -yes
    	upload without asking for confirmation
```

`--claude-cloud`, `--codex-cloud` and `--grok-cloud` download from Anthropic,
OpenAI and xAI even with `--dry-run`, because the plan needs the events. Nothing goes to the
dashboard until you confirm. See
[cloud sessions](reference.md#claude-code-on-the-web-cloud-sessions),
[Codex cloud threads](reference.md#codex-cloud-threads) and
[Grok Build cloud agents](reference.md#grok-build-cloud-agents).

### `daemon`

```text
Usage:
  firekeeper daemon --provider NAME [flags]
  firekeeper daemon install [flags] [--dry-run]
  firekeeper daemon uninstall [--purge]
  firekeeper daemon status
  firekeeper daemon logs [-n LINES] [-f]
```

Foreground `daemon` flags: `--server`, `--provider` (repeatable),
`--interval` (default `15s`, minimum `5s`), `--live-only`, `--quiet`.
`install` takes the same reporting flags plus `--dry-run`. `uninstall`
accepts `--purge`. `status` and `logs` accept `--json`; `logs` also
accepts `-n` and `-f`. See [Daemon](reference.md#daemon).

### `login`, `logout`, `whoami`, `config`

```text
login:
  -name string
    	machine name to offer on the approval page (default: this host's name)
  -server string
    	dashboard server URL (default $FIREKEEPER_SERVER or the config file) (default "https://dashboard.firekeeper.ai")

whoami:
  -json
    	print server, account, and machine as JSON
```

`logout` takes no flags. `config show` prints the merged configuration
with the token masked. See
[Linking a machine](reference.md#linking-a-machine).

### `tag`, `score`

```text
Usage: firekeeper tag [SESSION_ID] [KEY=VALUE ...] [flags]
Usage: firekeeper score [SESSION_ID] [--pass | --fail] [--value N] [--note TEXT] [flags]

tag:
  -run-url string
        link to the run in an experiment tracker, such as W&B or MLflow ("" removes it)

score:
  -clear
        remove the whole score
  -fail
        the run failed
  -note string
        a short note ("" removes it)
  -pass
        the run succeeded
  -value float
        a number, such as the share of tests that pass

both:
  -json
        print the session's labels, score and link as JSON
  -provider string
        provider to search (codex, claude, copilot, kimi, opencode, gemini, cursor, grok)
  -wait duration
        how long to wait for the session to reach the server (default 30s)
```

`KEY=` removes a label. Without `SESSION_ID`, the latest session in the
current directory is used. With nothing to change, both print what the server
stores. See [Comparing runs](reference.md#comparing-runs).

### `serve`

Hands over to the separate `firekeeper-server` binary. Release builds can
offer to download a missing server after an explicit yes. Source builds
leave that offer off. See
[Installing the server from serve](reference.md#installing-the-server-from-serve).

## Experimental local telemetry

These commands stay on this machine. They do not upload.

| Command | What it does |
| --- | --- |
| `telemetry` | Opt-in Claude Code usage listener: `enable`, `disable`, `status` |
| `otel-listen` | Record local Claude Code OTLP usage on 127.0.0.1 |
| `otel-reconcile` | Compare an `otel-listen` file with transcript totals |

```text
telemetry:
  firekeeper telemetry enable
  firekeeper telemetry disable
  firekeeper telemetry status [--json]

otel-listen:
  -out string
    	JSONL file to append (default ~/.firekeeper/telemetry.jsonl)
  -port int
    	TCP port on 127.0.0.1 (default 4318)

otel-reconcile:
  -json
    	print the comparison as JSON
```

See [the research note](research/otel-telemetry.md).
