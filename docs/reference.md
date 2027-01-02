# Firekeeper reference

The full reference for the terminal dashboard, session reporting, the daemon and configuration. New here? Start with the [README](../README.md). Commands and flags are listed in [cli.md](cli.md). The docs index is [docs/README.md](README.md).

## Supported providers

What each provider supports, the limits of each, and the provider data folder
overrides are on the website, in
[Providers and data](https://firekeeper.ai/docs/config/providers/).

## Windows

Windows 10 (1809 or newer) and Windows 11 are supported, on amd64 and arm64,
from Windows PowerShell 5.1, PowerShell 7, Windows Terminal, or a classic
console. Setup is the same as elsewhere: [install](https://firekeeper.ai/docs/install/) with
`install.ps1`, then run `firekeeper`; `firekeeper daemon install`,
`firekeeper login`, and `firekeeper serve` work as described below. Nothing
needs administrator rights, Git Bash, or WSL, and `sqlite3` does not have to be
installed (Firekeeper reads provider databases itself when the command is
missing). Git must be on `PATH` for project names and file links, as on every
platform.

What differs from macOS and Linux:

- **Home directory.** `~` is `%USERPROFILE%`: provider data lives in
  `%USERPROFILE%\.codex`, `.claude`, `.copilot`, and so on, and Firekeeper's own
  files in `%USERPROFILE%\.firekeeper`. The same `CODEX_HOME`-style overrides
  apply. In `config.toml`, paths may start with `~\` as well as `~/`; write
  Windows paths in single quotes (`'C:\work\clients'`) or with forward slashes
  so TOML does not read `\` as an escape.
- **Process discovery** uses the Windows API instead of `ps` and `lsof`: a
  Toolhelp process snapshot, with command lines and working directories read
  from each process's environment block (`NtQueryInformationProcess` and
  `ReadProcessMemory`, on your own processes only). An elevated program or
  another user's is listed by name only. There is no TTY, so the TTY column
  shows `—`.
- **Open files cannot be listed**, which Codex discovery uses elsewhere to tell
  which thread a runtime holds. On Windows a Codex session, and after the
  sessions a Codex app-server, is matched to the
  newest thread in its working directory that changed in the last 24 hours, so
  a session you closed a moment ago in the same directory can be shown for a
  runtime still open there. The other providers match by command line, logs,
  or working directory first and behave the same; only Copilot CLI's last-resort
  open-file match is unavailable.
- **Terminal switching** raises the terminal window, not the tab; see
  [Processes](#processes). Herdr pane focus is not attempted on Windows.
- **File permissions.** Windows has no `0600` mode bits. `config.toml`, which
  may hold a dashboard token, and `state.json` rely on the default permissions
  of your profile folder, which admit you, administrators, and SYSTEM.
- **Redaction** matches your home directory and `redact.paths` the way
  Windows does, ignoring case and either separator: `C:\Users\you`,
  `c:\users\YOU`, `C:/Users/you`, `/c/Users/you`, WSL's `/mnt/c/Users/you`,
  `file:///c%3A/Users/you` and other percent-encoded text
  (`C%3A%5CUsers%5Cyou`), `\\localhost\c$\Users\you` and its long-path form
  `\\?\UNC\localhost\c$\Users\you`, escaped backslashes
  (`C:\\Users\\you`, as in JSON text inside a tool call), and an 8.3 short
  name such as `C:\Users\YOURNA~1`, including the hashed kind (`YO1F2B~1`)
  and the real short name Windows reports for the path.
- **`exclude` directory globs ignore case** on Windows, and either separator
  matches, so `C:\Users\you\clients` also excludes a session in
  `c:/users/you/Clients/acme`.
- **Agents inside WSL** run on the Linux side, so Firekeeper for Windows does
  not see them. Install the Linux build inside WSL to monitor those.
- **The binaries are not code-signed.** `install.ps1` downloads without
  SmartScreen's "downloaded from the internet" mark; a browser download of the
  zip may trigger a prompt.
- **Updates** re-run `install.ps1` for the new version instead of
  `install.sh`, with Windows PowerShell from the system directory (such as
  `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, never a
  `powershell` found on `PATH`), or `pwsh` from `PATH` when that is missing. The
  installer gets your environment minus `PSModulePath`, so updating from a
  PowerShell 7 session works too.
- **The login service** is a Task Scheduler task; see
  [Running the daemon at login](#running-the-daemon-at-login).
- **The dashboard server** for Windows is `firekeeper-server.exe`, from a
  `.zip` release asset (see [Release layout contract](#release-layout-contract)).
  Server releases published before Windows builds have no such asset, and
  `serve` then stops with `no Windows server build available for <version>`.

CI builds, vets, and tests Firekeeper on a Windows runner, including real
Task Scheduler registration and the PowerShell installer, but Windows has had
less everyday use than macOS. Please report what you find.

## Terminal dashboard

Firekeeper opens on Processes. Press the number shown beside a tab to open it directly.

- **Processes** — running agent harnesses and their session details.
- **Overview** — an at-a-glance panel per provider with data: quota meters and
  reset countdowns where a supported source exists (Codex limits, Copilot AI
  credits, and Claude limits when signed in), plus tokens today, over the last
  7 days, and lifetime. Kimi shows local token totals; use Kimi Code's `/usage`
  for its quota. Grok Build shows local and cached cloud token totals; the
  weekly pool is at grok.com/dashboard/usage. `r` refreshes every provider. It
  reads the same sources as Usage.
- **Usage** — provider limits where available, plus Codex, Copilot CLI, Kimi,
  Claude Code, and Grok Build token history and model usage.
- **[Recent](#recent)** lists up to 100 local sessions from the last 30 days,
  newest first, across all supported agents. It works while agents are running.

Provider usage lookups can leave the machine, but none uploads session data.
Codex usage starts a short-lived `codex app-server` and asks it for your
limits. Copilot usage, when a GitHub token is available, asks GitHub for plan
details. Claude limits use Claude Code's existing sign-in to ask Anthropic
for usage; disable this with `firekeeper claude-limits disable` (see
[Usage](#usage)). Release builds also check GitHub for updates on interactive
launch; set `FIREKEEPER_NO_UPDATE_CHECK=1` to disable that check.

### Global controls

| Key | Action |
| --- | --- |
| `1` / `2` / `3` / `4` | Open Processes / Overview / Usage / Recent |
| Tab / Shift+Tab | Next / previous view |
| `?` | Show all hotkeys; any key closes the list without running its action (Ctrl+C still quits) |
| `q` / Ctrl+C | Quit |

While editing a Usage or Recent filter, digits are part of the search.
Press Enter to keep the filter or Esc to clear it before switching tabs.

### Mouse

The dashboard captures the mouse (cell-motion reporting). Clicks, double-clicks,
the wheel, right-click menus, and drag or word selection map onto the keyboard
actions listed in `?`; none adds behavior the keyboard lacks. Copying a
selection writes the selected screen text to the clipboard, using the platform
tool when present and OSC 52 otherwise. Hold Shift (Option in iTerm2) while
dragging to bypass capture and use the terminal's own selection.

### Processes

The Processes tab is laid out as a dashboard. Summary panels across the top
count sessions by state (zero counts are dimmed and sessions that need input
are highlighted), show the running sessions' total tokens and an
input/output/cache split, break the
selected session's tokens into input,
output, cache read, and cache write, and show live tokens per provider and
the projects and branches in use. Input counts uncached input only. Codex
reports cached input as cache read, so its cache write stays 0. Copilot's
breakdown comes from full-session totals in read-only `session-store.db`,
including cache reads and writes when those columns are available. Older
stores provide input and output only. If the store is unavailable, Copilot
falls back to `model.model_call_success` events in the event-log tail.
Claude Code transcripts and Codex rollout `token_count` events are also read
from file tails, so those breakdowns can undercount very long sessions. Other
harnesses show the total only. A Claude Code session that has subagent
files warns that its measured total is likely low, because background
summary calls are not in the transcript. See [Claude Code subagent
undercount](#claude-code-subagent-undercount). Below them, the sessions
table lists each collapsed runtime on one row with its provider, project,
short session id, working directory, state, model, tokens, and uptime. A `+N`
beside the session id indicates additional sessions in the same runtime.
The selected row shows the model and, for Codex, Claude Code, and Copilot
CLI, the reasoning effort when the session records one. The Usage tab's
session panel shows the effort too. In Processes, Codex subagents (spawned
threads and Guardian reviews) appear as `└─ sub` rows under the Codex
session that owns them. Selecting a subagent row selects its runtime, so
`s` switches to that runtime's terminal. The Recent tab, idle Processes
list, and `firekeeper recent` omit these subagents, and Claude Code's.
A detail panel at the bottom shows the selected runtime's session metadata and
process tree, without duplicating them in the table. The providers panel hides
its comparison bar when only one provider is running. On smaller terminals
the summary and detail panels may be hidden, and lower-priority table columns
drop out.

Press Enter to inspect the same session that `c` opens. The scrollable view
shows session metadata, its [activity](#session-activity) (prompts, turns,
tool calls and agent time), and reads the local transcript for the six most recent
tool names and ten most recent distinct file paths targeted by edits, newest
first. Coverage depends on what the provider records. A path shows an
attempted edit and does not confirm that a write succeeded. Use Up / Down
or Page Up / Page Down to scroll, `r` to reload, `c` to read chat, and Esc
or Enter to return to Processes.

| Key | Action |
| --- | --- |
| Up / Down or `J` / `K` | Select runtime |
| Enter | Open session details and recent activity |
| Space | Expand session metadata and process tree when the bottom panel is hidden |
| `s` | Switch to terminal containing selected runtime |
| `c` | Open the selected session's chat history |
| Page Up / Page Down | Move through runtime groups |
| Home / End | Jump to first or last runtime |
| `r` | Refresh immediately |

When idle, Processes shows the first 10 recent sessions. Enter and `R` work
there too.

### Recent

Press `4` to open Recent. The list refreshes about every
30 seconds while open. It uses local transcript metadata, so a session can
appear here while it is still running. Recent, the idle Processes list, and
`firekeeper recent` omit Claude Code subagents and Codex subagents, including
Guardian reviews, before
applying the session limit. The dashboard also skips excluded projects
and sessions without a known working directory. On larger screens the lower
panel shows the selected ID, title, directory, and model when available.

| Key | Action |
| --- | --- |
| Up / Down or `k` / `j` | Select a session |
| Page Up / Page Down | Move one page |
| Home / End | Jump to the newest / oldest listed session |
| `/` | Filter by title, project, agent or ID. Use `project:NAME` for an exact project match |
| Enter while filtering / Esc | Keep / clear the filter |
| Enter | Open the selected chat. Double-click also opens it |
| `R` | Resume the selected session in a new tab. Also available on right-click |
| `r` | Refresh immediately |

Resume runs the agent's own CLI in the recorded working directory. In Rex,
Firekeeper uses `rex run` with the current pane's `REX_BLOCK` to target its
session. The `rex` command must be on PATH inside the pane. On macOS,
Ghostty, iTerm2 and Terminal.app use AppleScript. Terminal.app also needs
Accessibility permission. Other terminals show the command in the footer.
The agent must still be installed and able to reopen that session.

### Chat history

Press `c` on a Claude Code, Codex, Copilot, Kimi Code, OpenCode, Gemini CLI,
Cursor CLI, or Grok Build session to
read its conversation: your prompts, the assistant's replies, and the tools it
ran, newest at the bottom. Context the harness injects (environment blocks,
`AGENTS.md` instructions, slash-command wrappers) is left out. The transcript
is read locally and read-only, nothing is uploaded, and new messages appear on
the next two-second refresh while the view follows the latest message. Up/Down
scroll, Page Up/Page Down move a page, `g`/`G` jump to the first or latest
message, `r` reloads, and Esc, `c`, or `q` return to the previous view. The view keeps
the latest 1,000 messages and, counted apart, the latest 1,000 tool calls. An
OpenCode reply appears once it finishes.

Each tool call is one line with its tool and its command, file, or other main
input. `✓` means a result was recorded without an error, `✗` that the call
failed, and `○` that no result is recorded: the call is still running, or the
provider does not save results. A failed call also shows the last six lines of
its output. Press `t` to switch between this brief view, the full input and
output of every call, and the conversation without tool calls; the choice holds
until you quit. The full view keeps the start and end of an input or output
longer than 8 KiB; the HTML export has all of it.

A call counts as failed when the provider marks its result as an error or
records a nonzero exit code, which is then shown. Some commands exit nonzero
without anything being wrong, such as `grep` with no match. Tool calls made by
subagents are not shown.

#### Exporting a session as HTML

Press `e` in the chat view to save the whole session as one standalone HTML
page, the same page the dashboard server's **Export HTML** button gives. The
page holds every event (tool calls and output included), the files the
session changed, and the session's metadata; it opens offline and loads
nothing from the network. It is saved to `~/Downloads`, or to
`~/.firekeeper/exports` when there is no Downloads folder, as
`firekeeper-<provider>-<session id>.html`, replacing an earlier export of the
same session. The footer shows where it went for 15 seconds; press `o` or
click that notice to open the page in your default browser (`open` on macOS,
`xdg-open` on Linux, the file's associated app on Windows).

The page is rendered by `firekeeper-server share`, so export needs the
[dashboard server](#installing-the-server-from-serve) installed, found the
same way `firekeeper serve` finds it (`FIREKEEPER_SERVER_BIN`, beside
`firekeeper`, `PATH`, or `~/.local/bin`). Export works without a license key
and never downloads or installs anything: without the server, or with one too
old to have `share`, the footer says to run `firekeeper serve`. Nothing is
uploaded; the transcript goes only to that local process.

Every event and the session's paths pass through redaction, with your home
directory shortened to `~`, before the server sees them, and the server
redacts each event again. Original records are left out of the page.
Redaction is best effort, so read the page before you share it.

`firekeeper-server share` reads JSON values, one per line, on stdin and writes
the page to stdout. The first line is a header:

```json
{"session": {"session_id": "…", "provider": "claude", "origin": "local",
  "cwd": "~/src/app", "project": "app", "branch": "main", "model": "…",
  "state": "ENDED", "title": "…", "started_at": "RFC3339 or null",
  "last_activity_at": "RFC3339 or null", "event_count": 0,
  "tokens": {"input": 0, "output": 0, "cache": 0}},
 "files": [{"path": "main.go", "absolute": false, "first_seq": 0,
  "last_seq": 0, "changes": 1}]}
```

Every later line is one [event](event.schema.json), in order. The server
ignores header fields it does not know. It exits 0 with a finished page, 1
when the input is bad (a page cut short is marked incomplete), and 2 for a
usage error, which is also what a server from before `share` returns.

Terminal switching supports Ghostty (1.3+), Terminal.app, and iTerm2 on macOS.
Ghostty sessions are matched by working directory; Terminal.app and iTerm2 are
matched by TTY. macOS may request Automation permission on first use. Sessions
without a controlling TTY cannot be selected this way.
Firekeeper uses exact TTY matching when the installed Ghostty scripting API
provides it. Ghostty 1.3 does not expose TTYs, so after its first best-effort
working-directory match Firekeeper remembers the pane's stable ID for repeated
switches. The initial match remains ambiguous when multiple Ghostty panes share
the same working directory.

On Windows, `s` raises the window that hosts the selected runtime: Firekeeper
walks up from the runtime through the programs that started it until one owns a
visible window, such as Windows Terminal, a classic console window, or an
editor's integrated terminal. Windows has no TTY to match, and a Windows
Terminal window does not let other programs choose its tabs, so with several
tabs in one window you land in the right window and pick the tab yourself.
Windows may refuse to bring a window forward when Firekeeper is not the
foreground program.

### Usage

| Key | Action |
| --- | --- |
| Left / Right or `H` / `L` | Switch between Codex, Copilot, Kimi, Claude, and Grok Build |
| Up / Down | Select a historical session |
| Enter | Open the selected session's chat |
| Esc | Return to Usage, or clear the filter |
| `/` | Filter by title; sessions whose project or branch match follow |
| `project:NAME` | In the filter, show one project, as in `/project:firekeeper session`. Quote names with spaces. Repeat it for either of two projects |
| `p` | Add or remove the selected session's project (or click a project in the projects panel) |
| `t` / `a` | Sort by tokens or age (or click the TOKENS or AGO header). Press again to reverse, a third time for newest first |
| `r` | Refresh selected provider |

Usage history is available for Codex, Copilot CLI, Claude Code, Kimi
Code, and Grok Build. Local token totals can be incomplete and are not an
account-wide bill. Codex history is
read from local `state_5.sqlite`; Copilot history is read from local
`session-store.db`; Claude Code history is read from its transcripts; Grok
Build history is read from local `usage.json` files and, when `usage.json`
has no counts, from 1.x `turn_completed` lines, plus cached cloud-agent
transcripts under `~/.firekeeper/cloud/grok/`. Each browser is limited to
the 500 most recent sessions.
Usage overviews assign distinct, consistent colors to as many as 10 displayed
models per provider, including model totals and stacked daily bars.

Codex usage requires an authenticated Codex CLI installation. Firekeeper makes
a short-lived local stdio request to Codex when this view opens; it does not
require a persistent app server or changes to existing Codex commands. Codex
reads local rollout token deltas to render stable model colors in daily usage
bars. Very large rollout files are read from their newest 8 MiB, so oldest
tokens within that tail window can be undercounted.

Kimi usage reads local `usage.record` events from Kimi Code sessions under
`KIMI_CODE_HOME` (default `~/.kimi-code`). It shows session, model, input,
cache, output, and total token history. Kimi quota/reset data is exposed by
Kimi Code’s `/usage` flow; Firekeeper does not extract credentials or call
undocumented quota endpoints.

Claude limits (5-hour and weekly, with reset times) are not stored locally, so
Firekeeper asks for them, and this is on by default. When Claude Code is signed
in on this machine, Firekeeper reads that sign-in (`CLAUDE_CODE_OAUTH_TOKEN`,
the macOS Keychain item `Claude Code-credentials`, or
`CLAUDE_CONFIG_DIR/.credentials.json`, default `~/.claude/.credentials.json` on
Linux and Windows) and asks Anthropic's usage endpoint, the way Claude Code's
`/usage` does. With no sign-in it does nothing and shows nothing. The endpoint
is undocumented and can change without notice, so a failure only shows a short
note on the Claude panel. The token is used for that single request: it is not
stored, refreshed, logged, or uploaded, and Claude Code's own files are never
written. On macOS the Keychain may ask you to allow access the first time.
An expired sign-in is reported, not renewed; open `claude` once to renew it.
`firekeeper claude-limits status` shows what it can read, `disable` turns it
off, and `enable` turns it back on. The setting is `[claude_limits] enabled` in
`~/.firekeeper/config.toml`.

Claude Code usage reads assistant message usage from local transcripts under
`CLAUDE_CONFIG_DIR/projects` (default `~/.claude/projects`), read-only. It
shows session, model, input, cache read, cache write, output, and total token
history. Claude Code repeats a response's usage on every content block line,
so each message ID is counted once, including messages copied into a resumed
session. Requests Claude Code does not write to the transcript, such as title
generation, are not counted, so totals can be slightly below what Claude Code
reports. Plan limits and reset times come from the separate Claude limits
lookup described above, not from these transcripts.

#### Claude Code subagent undercount

Claude Code asks a model for a short status line for each running subagent.
Those `agent_summary` calls are not written to the transcript, so a session
that has files under `<session>/subagents/agent-*.jsonl` is likely
undercounted. Firekeeper does not estimate the missing tokens. It shows a
warning on the dashboard and sets `undercount_warning` on
`firekeeper snapshot --json`. Measured totals are unchanged, and the warning
is not uploaded. Why the calls exist is described in the
[Flamerix gist](https://gist.github.com/flamerix-ai/c3905705cc4205e5de3011fa2e74efce);
Firekeeper does not ship that hook. Exact accounting is being investigated
in [issue #21](https://github.com/firekeeper-ai/firekeeper/issues/21).

Copilot usage reads local history from read-only `session-store.db` and, when
an authenticated Copilot/GitHub CLI token is available, fetches plan AI-credit
allowance, remaining credits, and reset timing from GitHub. Token lookup honors
`COPILOT_GITHUB_TOKEN`, `GH_TOKEN`, and `GITHUB_TOKEN`, then `gh auth token`.
Local daily token bars are split and color-coded by model. Plan data is best
effort: it comes from an internal Copilot endpoint that is not a supported
API and may change or disappear. The local history alone is not an
account-wide quota.

Grok Build usage reads local session folders under `GROK_HOME` (default
`~/.grok`): `usage.json` in each 1.x session and each 2.x
`agent-host/sessions/<id>` folder. A session that 2.x took over from 1.x
adds the older folder's usage, because 2.x starts a new file. For each
folder, `usage.json` wins when it has counts; otherwise Firekeeper sums
`turn_completed` usage in that folder's `updates.jsonl`. Subagent sessions
are left out; the parent session's usage already includes them. Cached Grok
Build cloud agents in `~/.firekeeper/cloud/grok/` are included when that
cache exists. A late usage correction is an extra `turn_completed` line
with only the missing tokens, so the original line and the correction are
both counted, a run is not counted twice, and the correction is not an
extra turn. Input totals follow Grok Build's files: input includes cached
tokens, and the Usage tab splits cache from input the same way the rest of
Firekeeper does. Cloud agents name no model, so their tokens appear under
`unknown` in the daily chart and model totals. Firekeeper does not read a Grok
Build login or call a billing endpoint. The weekly usage pool is shown at
grok.com/dashboard/usage, not in local files, so the Usage tab shows token
history only.

### Session activity

The session details (Enter on Processes) and the title of the chat view (`c`,
or Enter on Recent) count what the agent did in one session. The web
dashboard's session page shows the same figures by the same rules, so sessions
of different agents and models can be compared:

- **Prompts**: what you sent. Context the harness adds (`AGENTS.md`,
  environment blocks, command wrappers) and Claude Code's "interrupted"
  notices are not counted.
- **Turns**: model responses. One prompt usually takes many. They are counted
  from the token usage logged per response, from replies for Copilot CLI,
  which logs usage per run, or from the count Grok Build logs per prompt. Cursor CLI does not record them, so it shows `—`.
- **Tool calls**: every call the transcript records, also when one record
  holds several.
- **Agent time**: from each prompt to its last reply, tool call or tool
  result. Time between prompts, and pauses over 30 minutes, are left out.
  Cursor CLI records no timestamps, so it shows `—`.

A session that used several models also gets a **By model** part in the session
details and on the web page, which add up to the totals. Agent time goes to the
model that replied or called the tool, including the wait for the tool's
result. Usage logged without a model, such as Copilot CLI's run total for
several models, is shown as not recorded. The chat title only says how many
models there were.

A Codex or Claude Code subagent is a session of its own, with its own counts.
Other subagents count only when the agent logs them in the same transcript, and
transcripts can be incomplete, so the counts can be low. A turn here is one
model response; `firekeeper turns`, below, prints one entry per prompt.

`firekeeper summary SESSION_ID [--provider P] [--json]` prints the same totals
for a session on this machine, running or finished, with its model, times and
tokens. `firekeeper recent` lists session ids. In the JSON, `turns` and
`agent_seconds` are `null` when the transcript does not record them, and
`tokens` has `input`, `output`, `cache_read` and `cache_write`. Tokens are the
sum of what the transcript logs and are zero for Cursor CLI, which logs none.
A session that used several models also gets a row per model, and the JSON
always has them in `models`, where an empty `model` means not recorded.
The title is printed, but no other transcript text. Nothing is uploaded.

### Per-turn transcript metrics

`firekeeper turns SESSION_ID [--provider P] --json` reads the session's local
transcript and prints one JSON object per user turn. Each object includes
start/end times and duration when available, prompt character count (never
prompt text), token totals and running context tokens, tool-call counts and
tool names, detected tool errors (also per tool, in `tool_errors_by_tool`) or
interruptions, and the model. `context_tokens` is the running sum of input,
cache-read, and cache-write tokens over every model call, a measure of prompt
volume rather than context size. `peak_context_tokens` is the largest single
call's input plus cache in the turn, the context size the model saw; Copilot
logs main-agent usage only as run totals, so its peak is that total.
Unknown or malformed transcript records remain in the stream as metadata and
do not start or split turns. Provider transcripts can be incomplete, so these
best-effort counts may be underreported. Nothing is uploaded.

### Local usage insights

`fk stats [--since 7d] [--provider P|--all] [--project NAME] --json` computes
local insights from normalized transcript events. It defaults to all registered
providers and the last seven days; `--provider` selects one provider, while
`--all` explicitly selects all providers. `--project` matches the project name
exactly. Durations accept Go duration syntax and integer day values such as
`7d`. The JSON contains threshold findings, token totals grouped by project,
provider and model (`unknown` when an event names none), and a weekday/hour
activity histogram whose timezone is in `rhythm_timezone` (UTC). A provider
that cannot be listed, or a session that cannot be read, is skipped with a
warning on stderr and named in `notes`; with `--provider`, a provider that
cannot be listed fails the command instead.

Finding `kind` values are stable: `context_growth` measures the session's peak
context size, the largest single model call's input plus cache (threshold
150,000 tokens; not reported for Copilot, which logs only run totals),
`tool_reliability` measures one tool's error ratio in a session (threshold
0.20, with at least five calls of that tool; `tool` names it and `samples` is
its call count),
`attention` measures median time from one observed turn's end to the next user
turn (threshold 300 seconds), `rhythm` measures peak turns in a UTC
weekday/hour bucket (threshold four), and `spend` measures session token total
(threshold 1,000,000). Each finding includes `session_id`, `metric`, numeric
`value` and `threshold`, plus provider, project and unit. These are local,
best-effort transcript metrics, not ground-truth attention states, account
quotas, or billed costs. In particular, transcript activity cannot establish
whether a provider's five-hour limit was reached. Prompt text is never included
in output, and nothing is uploaded.

### How session discovery works

Firekeeper scans local processes every two seconds with `ps` and collapses
related processes into runtime groups. The scan requests full command lines on
macOS and Linux so long installation paths do not hide harness names. Windows
has neither `ps` nor `lsof`, so Firekeeper reads the process list, command
lines, and working directories through the Windows API instead; see
[Windows](#windows) for what that changes. Sessions
that are not running are not discovered this way. Past sessions still
appear in Recent, the idle Processes list, Usage history, and
`firekeeper recent` from local transcripts. Uploading those past sessions
to a dashboard server is [`backfill`](#backfill).

Each process is recognized by its program or entry point (for example
`codex`, `kimi`, or `node` running the `@moonshot-ai/kimi-code` package), never
by a name that appears somewhere else in its command line. Firekeeper reads
the real argument list where the system provides one (macOS `kern.procargs2`
and Linux `/proc/<pid>/cmdline`, arguments only, never the environment) and
otherwise splits the `ps` command line; Windows command lines are split with
the system's quoting rules. The subcommand gives each process a role:

- **Session:** what you work in. Always listed; a session that can't be linked
  to its session file is listed with a "not found" message.
- **Server:** hosts sessions for other clients (`codex app-server`,
  `opencode serve`, `web` and `acp`, `kimi web` and `acp`, `claude mcp serve`).
  Listed only while it holds a session no session row claimed, such as a
  Codex Desktop chat; an empty server is not listed.
- **Tool:** a one-off command such as `login`, `doctor`, `export`, `mcp` or
  `update`. Never listed and never linked.

A session started by a server or tool gets its own row; servers and tools a
session starts are part of its row. When an unrecognized flag comes before
the subcommand, Firekeeper can't tell whether the next word is that flag's
value, so the process is treated as a session rather than hidden. A session
started some other way, such as through a wrapper script or `node -e`, is not
recognized and not shown: please report it with its command line (with paths
and ids scrubbed) so its launcher can be added.

States describe the latest event Firekeeper can see, not ground truth, and
agent CLIs can change their on-disk formats between releases. The
[Providers and data page](https://firekeeper.ai/docs/config/providers/) lists
exactly what is read for each one, and what each version needs.

A running session is linked to its session file in this order: an explicit
id on its command line, which is never replaced by a guess, even when no
session with that id exists (the row then shows "not found"); open files,
where the provider keeps one open; and otherwise the most recent unclaimed
session in the process's working directory. The directory match is a guess,
made only for session rows, and each session goes to one row; two sessions
started in one directory can be paired the wrong way round. Servers are
linked only to sessions they hold open themselves.

- **Codex:** uses `codex resume <id>` and `codex exec resume <id>` when the id
  is a UUID (a session name, `--last` and the picker are matched by
  directory; `codex fork <id>` names the session being forked from, so it is
  never used as the fork's id). It locates open rollout files and
  thread-writer locks with `lsof` and queries `~/.codex/state_5.sqlite`
  read-only for session metadata. A CLI claims the thread its app-server
  holds, by working directory, and the server then doesn't show it.
  Codex.app's window and helpers are not Codex sessions; its app-server is
  listed while it holds a chat no CLI claimed. On Windows, where open files
  can't be listed, recently updated threads are matched by directory,
  session rows first and then servers, so a server can show the wrong recent
  chat and Firekeeper's own usage probe can briefly show a Desktop chat
  during a Usage refresh.
- **Kimi Code:** maps session rows to their working directory and reads the
  session `state.json` files under `KIMI_CODE_HOME` without modifying them.
  `kimi` and `kimi -p` are linked only to a session updated after the
  process started, so an old session isn't shown as `ACTIVE`; `kimi -c` is
  linked to the newest session that existed when it started, Kimi Code's
  rule for `--continue`. Each session goes to one row, newest process first.
  `kimi -S <id>` is matched by directory for now, because Kimi Code's session
  id format isn't documented. `kimi web` and `kimi acp` are servers and are
  not listed, because Firekeeper reads no evidence of the sessions they host.
  The archived Python Kimi CLI (`~/.kimi`) is not recognized; `kimi migrate`
  copies its sessions into Kimi Code.
- **Copilot CLI:** uses an explicit `--session-id` or `--resume` id when the
  command line has one, and otherwise maps runtime PIDs to
  `~/.copilot/session-state` and reads `workspace.yaml`, `events.jsonl`, and
  `session-store.db` without modifying them. The Copilot desktop app and the
  Copilot SDK's background runtime are not the CLI.
- **Claude Code:** uses an explicit `--session-id` or `--resume` id when the
  command line has one, and otherwise maps the runtime's working directory to
  its project folder under `~/.claude/projects` and picks the most recently
  written unclaimed transcript there. A runtime that starts a new
  conversation (no `--continue` or `--resume`) only takes a transcript
  written since it started; until its first message it shows as "New
  session". Several Claude Code runtimes in one
  directory may be matched to the wrong transcript. Transcripts are read,
  never modified. `claude mcp serve` is a server; `daemon`, `mcp`, `doctor`
  and the other helper subcommands are tools.
- **OpenCode:** uses an explicit `--session`/`-s` id when the command line has
  one, and otherwise matches the runtime's working directory to the session
  directories in OpenCode's database and picks the most recently updated
  session there. Several OpenCode runtimes in one directory, or one started
  with a directory argument from elsewhere, may be matched to the wrong
  session. `opencode serve`, `web` and `acp` are servers and are not listed,
  because Firekeeper reads no evidence of the sessions they host; the other
  helper subcommands are tools. The database is read, never modified, with
  `sqlite3 -readonly` when `sqlite3` is on `PATH` and in-process otherwise.
  `NEEDS INPUT` is never reported
  for OpenCode, because its permission prompts are not in the database.
- **Gemini CLI:** recognizes `gemini` and the node process it relaunches as
  one runtime; the `mcp`, `extensions`, `skills`, `hooks`, and `gemma`
  subcommands are tools and are not listed. It uses an explicit
  `--session-id`, or a `--resume` session id, when the command line has one,
  and otherwise maps the runtime's working directory to its project folder
  under `~/.gemini/tmp` (through `~/.gemini/projects.json`) and picks the most
  recently written session log there. Several Gemini CLI runtimes in one
  directory may be matched to the wrong log. Logs are read, never modified.
  Gemini CLI records tool calls only after they finish, so a tool call
  waiting for approval shows as `ACTIVE`, and `NEEDS INPUT` is never reported.
- **Cursor CLI:** recognizes `cursor-agent` and the bundled node process it
  runs (under `~/.local/share/cursor-agent/versions`) as one runtime;
  `login`, `status`, `update`, `mcp`, and the other helper subcommands are
  tools and are not listed. It uses a `--resume` chat id when the command line
  has one, and otherwise maps the runtime's working directory to its project
  folder under `~/.cursor/projects` and its chat folder under
  `~/.cursor/chats`, and picks the most recently written chat there. Several
  Cursor CLI runtimes in one directory may be matched to the wrong chat.
  Chat titles and models are read from each chat's `store.db` with
  `sqlite3 -readonly` (or in-process when `sqlite3` is not installed).
  Nothing is modified. Approval prompts are not recorded, so a tool call
  waiting for approval shows as `ACTIVE`, and `NEEDS INPUT` is never reported.
- **Grok Build:** recognizes `grok`, its npm package's node process, and the
  copy of itself named `agent` in Grok's own folder. `grok agent`, `worker`
  and other background processes are servers, and `login`, `mcp`, `update` and
  the other helper subcommands are tools; neither is listed on its own. Grok
  Build lists its open windows in `~/.grok/active_sessions.json`, which names
  the process of each session. A `--resume` or `--session-id` id on the
  command line comes next. A run in neither, such as `grok -p`, is matched by
  working directory and start time, so several in one directory may be matched
  to the wrong session. Subagents are part of the session that started them.
  Sessions of Grok Build 1.x are read from `~/.grok/sessions` and report
  `NEEDS INPUT` for approvals and questions. Those of 2.x, which former Cursor
  agents share, are read from `~/.grok/agent-host/sessions` with
  `sqlite3 -readonly` (or in-process when `sqlite3` is not installed); approval
  prompts are not recorded there, so `NEEDS INPUT` is never reported. Nothing
  is modified. Grok Build's cloud agents are not on this machine and are not
  shown, but they can be [imported](#grok-build-cloud-agents) to a dashboard
  server.

Provider data folder overrides, such as `CODEX_HOME`, are described in
[Providers and data](https://firekeeper.ai/docs/config/providers/#provider-data-folders).

Discovery is also callable without the TUI through
`internal/session.Discover(ctx, opts)` and, from the shell, through
`firekeeper snapshot --json`. Both list the same rows as the dashboard
(sessions, and servers only while they hold an unclaimed session; never
tools or empty servers) and return normalized session metadata,
including the project basename (Git root or working directory) and a stable
UUID stored in `~/.firekeeper/machine-id`, created on first use. Provider
enrichment failures return usable runtime metadata with a warning.

All monitoring stays local. Firekeeper does not proxy prompts or replace agent
clients.

## Experimental: local OpenTelemetry receiver

`firekeeper telemetry enable` writes Claude Code's telemetry environment into
`~/.claude/settings.json` and turns on a listener in the Firekeeper daemon.
The listener binds to `127.0.0.1` only, appends `api_request` usage to
`~/.firekeeper/telemetry.jsonl`, and does not upload it or record prompt
text. It is off until you enable it. With telemetry for a session, the
dashboard shows the exact total and a breakdown of background calls that
are not in the transcripts. Without it, transcript totals stay as they are,
a session with subagent files keeps the undercount warning, and the
dashboard says that `firekeeper telemetry enable` gets exact totals.
`otel-listen` and `otel-reconcile` are the same store, for a one-off capture.
See [docs/research/otel-telemetry.md](research/otel-telemetry.md).

## CLI machine-readable output and exit codes

Every command accepts `-h` or `--help`. Read commands that support structured
output accept `--json`; `snapshot`, `recent`, and `export` also accept
`--ndjson` to write one record per line. JSON objects include
`"schema_version": "1"`. Array outputs use an object envelope with the
original records under `sessions`, `turns`, `reports`, or `events`, as
appropriate; the records' existing fields are unchanged. Use
`firekeeper <command> --schema` to print the JSON Schema for that command's
output. Add `--ndjson` for a per-record schema; `export` defaults to NDJSON
unless `--json` is specified.

Exit codes:

| Code | Meaning |
| --- | --- |
| `0` | Command completed successfully. |
| `1` | Runtime or operational failure (for example unavailable local data or a failed request). |
| `2` | Invalid command line, arguments, or configuration. |
| `3` | `daemon status`: the service is not running. |
| `130` | Interrupted with Ctrl-C during a long-running operation. |

## Reporting

Reporting is a set of explicit subcommands: `report`, `backfill`, `daemon`,
`login`, `logout`, `whoami`, `tag`, `score`, `config`, and `snapshot`. `report`, `backfill`,
and `daemon` send session metadata and full transcripts to a dashboard server
that speaks the [open API](api.md). Nothing is sent until you allow
providers with `--provider`, `backfill --all`, the `FIREKEEPER_PROVIDERS`
variable, or the config file, and point at a server. Provider names are
`codex`, `copilot`, `kimi`, `claude`, `opencode`, `gemini`, `cursor`, and
`grok`;
every `--provider` flag (including `window`'s), the variable, and the config
file accept them in any case. With no `--server`, the
default is the [Hosted dashboard](https://firekeeper.ai/docs/hosted/) at
`https://dashboard.firekeeper.ai`; pass `--server URL` for a self-hosted
Firekeeper Server. `report --dry-run` shows what would be sent without opening a
connection. Agent CLIs never depend on any of these commands.

```sh
firekeeper snapshot --json            # print currently discovered sessions as JSON
firekeeper report --dry-run           # show what one upload pass would read
firekeeper report --provider codex --provider copilot
firekeeper backfill --all --dry-run   # plan importing all supported local history
firekeeper backfill --all             # confirm, then import past sessions
firekeeper daemon --provider codex    # report every 15 seconds until stopped
firekeeper daemon install             # detect providers and run the daemon at login
firekeeper login                      # link this machine without copying a token
firekeeper whoami                     # server, account and machine this machine reports as
firekeeper logout                     # revoke and remove this machine's token
firekeeper config show                # print the merged configuration, token masked
```

`export` writes normalized transcript events locally and never uploads
anything. See [cli.md](cli.md#export). `serve` hands over to the separate
`firekeeper-server` binary and exits with status 2 when it cannot find it
and no install offer applies (see the
[README](../README.md#the-dashboard-server)).

### Comparing runs

To compare models, prompts or settings on the same work, label each session and
record how it went. Both are stored on the dashboard server, next to the
uploaded session, so they need a linked machine (`firekeeper login`) and a
server that supports them. Firekeeper Server shows the runs side by side on its
Compare page.

```sh
firekeeper tag SESSION_ID task=parser-fix variant=baseline trial=1
firekeeper score SESSION_ID --pass --value 0.92 --note "12 of 13 tests"
firekeeper tag SESSION_ID --run-url https://wandb.ai/me/parser/runs/abc
firekeeper tag SESSION_ID             # print what is stored
```

`task`, `variant` and `trial` are conventions; any lowercase key works. A test
script can score the run it just checked. Without a session id, both commands
use the latest session in the current directory and say which one that is, so
pass the id when several agents run in one directory:

```sh
if go test ./...; then firekeeper score --pass; else firekeeper score --fail; fi
```

If the session has not been uploaded yet, they wait up to `--wait` (30 seconds)
for the daemon to send it, and then exit with status 1 without saving. They
never upload a transcript. Notes, label values and links are redacted like
transcripts. Only sessions found on this machine can be named, and never
excluded ones. The dashboard can label and score any uploaded session.

### Installing the server from `serve`

When `serve` cannot find `firekeeper-server`, it can offer to install it.
This is off unless a release source is configured. Release builds set that
source (see [`.goreleaser.yaml`](../.goreleaser.yaml)); plain `go build`
and `go run` leave it off. Until a source is configured, `serve` prints
its instructions and exits with status 2, as above.

When on, the offer is made only if stdin and stderr are terminals and neither
`CI` nor `FIREKEEPER_NO_PROMPT` is set. Otherwise `serve` behaves as if it were
off, with no network use. The prompt is:

```text
firekeeper-server is not installed. Download it from <host> and install it to <dir>? [y/N]
```

The default is no. Only `y` or `yes` proceeds; then Firekeeper looks up the
latest release, downloads the archive for your OS and architecture, checks its
SHA-256 against the release's `checksums.txt`, extracts only the
`firekeeper-server` file (`firekeeper-server.exe` from the zip on Windows), installs it atomically, runs `firekeeper-server
version` once, and hands over to it. Any failed check installs nothing. It
never uses `sudo`.

`<dir>` is the directory of the running `firekeeper` (symlinks resolved) if
that is writable, otherwise `~/.local/bin` (created; a `PATH` hint is printed
if it is not on your `PATH`). Firekeeper never writes into a Homebrew
folder: a Cellar, `/opt/homebrew`, `/home/linuxbrew/.linuxbrew`, or the prefix
in `HOMEBREW_PREFIX` (set by `brew shellenv`; ignored when it is `/`, `/usr`,
`/usr/local`, or your home folder, which other software shares). If
Homebrew installed `firekeeper` (it resolves into a Homebrew Cellar), it
offers to run `brew install firekeeper-ai/tap/firekeeper-server` instead, and
downloads directly only if `brew` is not installed.

Release builds of `firekeeper` have the offer switched on, pointing at
`firekeeper-ai/firekeeper-server-releases`. Builds made with plain `go build`
leave it off. To try it against another release server, or to turn it on in
such a build, point it at one:

```sh
FIREKEEPER_SERVER_RELEASES_URL=https://releases.example/firekeeper-server firekeeper serve
```

Setting `FIREKEEPER_SERVER_RELEASES_URL` enables the offer. The URL must be
https; plain http is accepted only for `127.0.0.1`, `::1` and `localhost`, and
only through this variable. Redirects to non-https are refused. The release config
bakes the default in with `-ldflags "-X
github.com/firekeeper-ai/firekeeper/internal/serverinstall.ReleasesURL=..."`; the
environment variable wins over it.

#### Updating the server from `serve`

When `serve` finds a server, it asks the release source for the latest version
(one unauthenticated GET, 2 second timeout, nothing about you or your
sessions), runs `firekeeper-server version`, and, if the release is newer,
offers:

```
firekeeper-server update available: 0.4.0 -> 0.5.0
  1) Update now
  2) Not now
  3) Skip this version
Choose [2]:
```

Enter or anything unknown is "not now". `3` stops the offer for that release
until a newer one appears (remembered in `~/.firekeeper/server-update.json`).
`1` installs the same way as the first install (SHA-256 checked against
`checksums.txt`, archive layout enforced) over the existing file, or runs
`brew upgrade` when the server lives in a Homebrew Cellar. It then starts the
new server. If you copied the server directly into a protected Homebrew
prefix, `serve` reports the newer version and starts the existing server.
Move the binary outside the prefix to update it in place.

Before it replaces the file, it keeps a copy. After the install it runs the
new server's `license --json`; if that says `not covered by this build` (the
release is newer than the license's update period, so the server would refuse
to start), the old file is put back and `serve` says so. If the directory is
not writable, or the server is not named `firekeeper-server`
(`firekeeper-server.exe` on Windows), nothing is
changed and `serve` continues with what it has.

It never runs for `serve --help` or the operator commands (`token`,
`account`, `admin`, `invite`, `prices`), when a build has no release source,
when `FIREKEEPER_SERVER_BIN` names the server, in CI, when stdin or stderr is
not a terminal, or when `FIREKEEPER_NO_PROMPT` or `FIREKEEPER_NO_UPDATE_CHECK`
is set.

#### Release layout contract

For whoever publishes the server (task A6). The repository is the public,
binaries-only `firekeeper-ai/firekeeper-server-releases`.

- Latest release: `https://api.github.com/repos/firekeeper-ai/firekeeper-server-releases/releases/latest`,
  read for `tag_name` (for example `v1.4.0`; letters, digits and `._+-` only).
- Assets, at
  `https://github.com/firekeeper-ai/firekeeper-server-releases/releases/download/<tag>/<asset>`:
  - `firekeeper-server_<version>_<os>_<arch>.tar.gz`, where `<version>` is the
    tag without a leading `v`, `<os>` is `darwin` or `linux`, and `<arch>` is
    `amd64` or `arm64`. The archive holds exactly two regular files at its
    top level: `firekeeper-server` and `LICENSE`. Any other entry, a link, a
    nested or absolute path, or a duplicate makes the client reject it.
  - `firekeeper-server_<version>_windows_<arch>.zip` for Windows, where
    `<arch>` is `amd64` or `arm64` (for example
    `firekeeper-server_0.8.0_windows_amd64.zip` and
    `firekeeper-server_0.8.0_windows_arm64.zip`). The zip holds, at its top
    level, the regular file `firekeeper-server.exe` and optionally `LICENSE`,
    under the same rules as the tar.gz. GoReleaser produces this layout from
    `binary: firekeeper-server` with a `format_overrides` entry of `zip` for
    `windows`.
  - `checksums.txt` in `sha256sum` format (`<hex>  <asset>` per line), with a
    line for every archive. A missing line or a mismatch aborts the install.
    On Windows a missing line for the zip means the release has no Windows
    build, and the client says `no Windows server build available for <tag>`.
- Size caps: 200 MB for the archive and for each entry.

For a custom base URL `B` (the override or `-X` value, anything other than the
production repository), the same files are served from `B/latest` (JSON with
`tag_name`) and `B/download/<tag>/<asset>`.

### What is uploaded and what is not caught

For each allowed provider, per session, Firekeeper sends metadata (provider,
session id, working directory, project name, Git repository identity when available (host/owner/repo from
the branch tracking remote or a single fetch remote), branch, model, state, title,
timestamps, event count, token totals; for a Codex or Claude Code subagent also its parent
session id and the agent's name and role, and for a forked Codex thread the
session id it was forked from) and every transcript event: prompts,
assistant replies, tool calls and their output, plus each event's original
record (`raw`). Tool output over 64 KiB is cut in `text` but kept in `raw`.
Machine details (machine id, host name, and OS) go with each request.

About every 10 minutes the daemon also reads the usage limits of each allowed
provider that has them (Claude, Codex, and Copilot), the same way as the
[Usage](#usage) tab, and sends the plan name, the percentage used, and the
reset time of each window, so the web dashboard can show them. The sign-ins it
reads are never uploaded. `upload_limits = false` in the config file turns this
off, and `firekeeper claude-limits disable` leaves out Claude. `report` and
`backfill` never send limits.

Sessions are never read when their working directory is unknown, when the
directory or any parent up to its Git root contains a `.firekeeper-ignore`
file, or when the directory, its Git root, or one of the repository's remotes
matches `exclude` in the config file. The decision is made before the
transcript is located, so an excluded transcript is never opened, and each
skipped session is printed with the reason, in dry runs too.

**Redaction is best effort, not a guarantee.** Every event passes through it
before leaving your machine. It replaces common, well-formed secret shapes
with `[REDACTED:kind]` markers: AWS access key IDs, GitHub tokens, `sk-` style
API keys, bearer tokens, PEM private keys, JWTs, and `KEY=value` assignments
whose key names mention SECRET, TOKEN, PASSWORD, or KEY. It rewrites your home
directory to `~` and replaces configured private paths.

It does **not** reliably catch passwords written in prose, secrets in unusual
formats, values split across lines or events, encoded or encrypted data,
source code, customer data, or anything else that is sensitive without looking
like a credential. Treat uploaded transcripts as sensitive, and only upload to
a server you control and trust. The server stores the text and the original
records, and whoever operates it, or holds its database file or a backup, can
read all of it.

Other limits to know about:

- `report` and `daemon` look back only `scan_lookback` (24 hours by default)
  for sessions that are not running, so a session that ended earlier than
  that, for example while the daemon was stopped for days, waits for a
  `backfill`. With `--live-only` or `scan_ended = false` they see only
  sessions running at the time of a pass.
- Kimi Code subagent logs, OpenCode subagent
  sessions, Gemini CLI subagent logs, and Cursor CLI subagent transcripts are
  not imported. Grok Build subagent sessions are not either, but the usage of
  the session that started them includes theirs. The local undercount warning for Claude Code subagents is not
  uploaded. See [Claude Code subagent undercount](#claude-code-subagent-undercount).
- A Cursor CLI session whose workspace directory no longer exists is not
  uploaded: Cursor's transcripts do not record the directory, so Firekeeper
  finds it on disk, and without it the exclusion rules cannot be checked.
- Provider file formats are read as found and change between CLI releases.
  Parsers keep records they cannot interpret as `meta` events, but the text
  shown for those events may be thin.
- The macOS terminal switch, and the launchd service, are macOS only. Linux is
  best effort: process discovery and the transcript readers use `ps`, `lsof`,
  and plain files, and the systemd user service has not been tested on real
  hardware. Windows has its own discovery, window switch, locks, and login
  service; see [Windows](#windows) for what differs.

### Report

`report` runs one pass: it discovers running sessions, reads transcript
events added since the last pass, redacts them, and uploads them to a
dashboard server in batches of at most 500 events. It prints one line per
session with event, batch, duplicate, and redaction counts, never transcript
text.

It then looks in the transcript folders of each allowed provider for sessions
that are not running, such as a scripted `-p` run that started and ended
between passes, and uploads what is new in them with state `ENDED`. It
compares each transcript's size and modification time with the saved read
offsets, so a transcript already uploaded is not read again, and a running
session is read once, not twice. The search covers transcripts modified in
the last `scan_lookback` (default 24 hours, combined with `--since` when
that is shorter); older history is `backfill`'s job. One pass reads at most
50 such sessions, newest first, and spends at most 10 seconds on them; the
rest wait for the next pass. The exclusion rules apply before a transcript is
opened, as for running sessions, and providers that are not allowed are not
searched. `--live-only`, or `scan_ended = false` in the config file, turns
this off and reads running sessions only.

| Flag | Meaning |
| --- | --- |
| `--server URL` | Dashboard server. Default `https://dashboard.firekeeper.ai`, `$FIREKEEPER_SERVER`, or the config file. |
| `--provider NAME` | Upload this provider's sessions. Repeatable. Names: `codex`, `copilot`, `kimi`, `claude`, `opencode`, `gemini`, `cursor`, `grok`. |
| `--dry-run` | Read and redact, print counts, upload nothing. |
| `--since DURATION` | Skip transcript files not modified within the duration, for example `24h`. |
| `--live-only` | Read only sessions whose process is running; skip ended sessions found in the transcript folders. Default `scan_ended` in the config file (on). |
| `--token TOKEN` | Ingest token for the server. Default `$FIREKEEPER_TOKEN`, then the config file. |

Every flag here except `--dry-run` and `--since` can also come from the
environment or the config file; `--live-only` comes from the file only, as
`scan_ended` (see [Configuration](#configuration)).

Upload is opt-in. With no provider from a flag, the environment, or the config
file, `report` uploads nothing and behaves like `--dry-run`; in that case the
dry run covers every provider that has a transcript reader. A dry run never
opens a network connection and never moves read offsets.

Read offsets live in `~/.firekeeper/state.json` and advance only after the
server accepts a batch, so an interrupted pass can be rerun without losing
or duplicating events. A transcript that shrinks is re-read from the start;
the server drops events it already has. `report`, `daemon`, and `backfill`
share these offsets: each takes a lock on `~/.firekeeper/state.lock` while it
loads or saves them, so they can run at the same time without one moving
another's offsets backwards. A pass that cannot get the lock within 30
seconds fails with a message saying so.

### Backfill

`backfill` imports the sessions already on this machine, including ones that
have ended, in one pass, then exits. Run it once when you start using the
dashboard; `daemon` or `report` keeps new activity flowing afterwards.

```sh
firekeeper backfill --all --dry-run              # detect providers and print the plan
firekeeper backfill --all                        # print the plan, ask, upload all detected providers
firekeeper backfill --all --yes                  # upload without the confirmation prompt
firekeeper backfill --provider codex             # import only Codex
```

It first prints a plan per provider: sessions, files, bytes, an estimated
event and request count, and the range of last-activity dates, plus how many
sessions were excluded or are already fully uploaded. The plan holds counts
and dates only, never transcript text. Uploading needs `--all`, `--provider`,
or a configured provider allowlist, and a `y` at the confirmation prompt;
without a terminal to ask on, `backfill` refuses unless `--yes` is given. With
no provider opt-in, or with `--dry-run`, it prints the plan and stops without
opening a network connection.

`--all` detects Codex, Copilot, Kimi Code, Claude Code, OpenCode, Gemini CLI,
Cursor CLI, and Grok Build from their local data directories or executables on `PATH`, honoring provider home
overrides. It allows those providers for this pass, replacing any configured allowlist
without changing the config file. Use either `--all` or `--provider`, not
both. After `login`, the saved server and token are used automatically.
Each Claude Code subagent transcript is imported as a session of its own,
linked to the session that started it, with the id
`<session id>.agent-<agent id>`. Whatever excludes that session excludes its
subagents too. Kimi Code subagent logs, OpenCode subagent
sessions, Gemini CLI subagent logs, Cursor CLI subagent transcripts, and Grok
Build subagent sessions are not imported. Cursor's editor writes its Agents window sessions to the same
transcript folders, so `backfill` imports those too.

Sessions upload newest first, so the dashboard is useful early, with one
progress line per session on stderr. Uploads go through the same redaction,
batching, and offsets as `report`, so Ctrl-C or a failure can be rerun to
resume, running it twice uploads nothing the second time, and a later
`report` or `daemon` pass sends only new events. A failed request that looks
transient is retried with backoff (1, 2, 4, then 8 seconds); after 5 failed
requests in a row the pass stops. Ended sessions show as `ENDED`; a session
that is still running keeps the state discovery reports for it.

| Flag | Meaning |
| --- | --- |
| `--server URL` | Dashboard server. Default `https://dashboard.firekeeper.ai`, `$FIREKEEPER_SERVER`, or the config file. |
| `--provider NAME` | Import this provider's sessions. Repeatable. Names: `codex`, `copilot`, `kimi`, `claude`, `opencode`, `gemini`, `cursor`, `grok`. |
| `--all` | Import all supported providers found locally, for this pass only. |
| `--claude-cloud` | Import Claude Code on the web sessions instead of local ones. See [Cloud sessions](#claude-code-on-the-web-cloud-sessions). Not with `--all` or `--provider`. |
| `--codex-cloud` | Import Codex cloud threads instead of local sessions. See [Codex cloud threads](#codex-cloud-threads). Not with `--claude-cloud`, `--all` or `--provider`. |
| `--grok-cloud` | Import Grok Build cloud agents instead of local sessions. See [Grok Build cloud agents](#grok-build-cloud-agents). Not with the other cloud flags, `--all` or `--provider`. |
| `--since DURATION` | Only import transcripts modified within the duration, for example `720h`. |
| `--after YYYY-MM-DD` | Only import transcripts modified after this local date. Use `--since` or `--after`, not both. |
| `--limit N` | Import at most N sessions, newest first. Run again to continue. |
| `--dry-run` | Print the plan, upload nothing. |
| `--yes` | Upload without asking. Required when input is not a terminal. |
| `--token TOKEN` | Ingest token for the server. Default `$FIREKEEPER_TOKEN`, then the config file. |

Sessions are excluded exactly as by `report`, and the plan lists each one
with the reason. For Codex and Copilot sessions whose working directory is in
the provider's local database, the check happens before the transcript is
opened; otherwise the start of the transcript (at most 64 KiB) is read to
learn the directory, and nothing more of an excluded transcript is read.
Claude Code also reads at most 64 KiB to learn the directory; unknown directories
are excluded. Historical Claude metadata uses the first available branch and
model in that head, with file modification time as last activity.

#### Claude Code on the web (cloud sessions)

Sessions you ran on claude.ai/code have no files on your machine, so
`--all` cannot see them. `--claude-cloud` imports them:

```sh
firekeeper backfill --claude-cloud --dry-run    # download, then print the plan
firekeeper backfill --claude-cloud              # print the plan, ask, upload
```

How it works, and what you should know first:

- **It downloads before it plans.** It signs in with your own Claude Code
  login and makes read-only requests to
  `api.anthropic.com` for your session list and each session's events. Even
  with `--dry-run` it downloads, because the plan needs the events; nothing
  goes to the dashboard until you confirm. Run `claude` and sign in first if it
  says there is no login.
- **Where the login comes from.** On macOS, the keychain item Claude Code
  created (`Claude Code-credentials`), falling back to the file below. On
  Linux and Windows, Claude Code's own `~/.claude/.credentials.json`
  (`CLAUDE_CONFIG_DIR/.credentials.json` when that is set). Only
  `claudeAiOauth.accessToken` and `claudeAiOauth.expiresAt` are read; the
  refresh token is not. The organization id comes from `~/.claude.json`.
  Both files are read, never written. Firekeeper never refreshes the token:
  when it has expired, the import stops with a message to run `claude` once,
  which refreshes it.
- **It uses an undocumented API.** That is the internal API behind the web
  app. It can change or stop working without notice; when it does, backfill
  stops with an error rather than guessing. Check that Anthropic's terms allow
  this use of your account. A session list or one session's events are limited
  to 1,000 pages and 128 MiB of responses; exceeding either limit is reported
  as an error rather than importing a partial result.
- **Your login stays local.** The token is held in memory for the run and sent
  only to `api.anthropic.com`, with redirects refused. It is never logged,
  saved, or uploaded.
- **A local cache.** Sessions are written, unredacted like any transcript on
  disk, to `~/.firekeeper/cloud/claude/`, not to `~/.claude`. On Unix the
  cache directory is mode `0700` and files are mode `0600`; on Windows the
  cache inherits its parent directory's ACL, with no separate owner-only ACL
  set by Firekeeper. Redaction happens as it does for every upload. A rerun
  downloads a session again only when it changed, and uploads only its new
  events. The cache remains until you delete the folder; the next run
  downloads again, and the server drops events it already has.
- **What is imported.** Prompts, replies, tool calls and results, and
  sub-agent messages (shown as meta). Session plumbing (control messages,
  rate limits, environment logs) is dropped. The dashboard shows the cloud
  session id, its title, model, and branch. The API does not report a
  working directory, so the project is the session's GitHub repository and
  the directory is the virtual path `/claude-cloud/<owner>/<repo>` (just
  `/claude-cloud` for a session with no repository). If the API provides a
  directory, it is shown instead; neither form is looked up on this machine.
  `--since`, `--after`, and `--limit` work as above; `.firekeeper-ignore`
  and `exclude` match local paths, so they do not apply to cloud sessions,
  and local Git metadata is not attached.

#### Claude projects

`--claude-cloud` also imports the sessions of your Claude projects (the beta
with a project chat and threads). Claude's session list leaves them out, so
Firekeeper asks for your projects, then for the sessions in each one:

- **What is imported.** Each project's chat and the sessions of its threads,
  archived projects included. The first 200 projects and the first 200 threads
  of each are read; a warning says when either limit was reached.
- **Grouping.** A thread carries its project chat as parent session, so a
  dashboard that shows session trees groups threads under the chat.
- **Messages read as you saw them.** Prompts are shown without the project's
  markup, posted replies are shown as assistant messages, and text the project
  adds for Claude is shown as system. The original record is still uploaded,
  redacted, with each event.
- **Requests.** One for the projects, one per project, and one per session in
  them on every backfill, plus downloads for what changed. The daemon asks
  about fewer sessions at a time; see below.
- **Problems stay separate.** If projects cannot be read, for example because
  your account has none, a warning says so and the other sessions are imported.
- **The daemon keeps them in sync** whenever `[claude_cloud]` is on, as the
  next section describes. There is no separate switch.

#### Keeping cloud sessions in sync from the daemon

The daemon can import cloud sessions as they happen. It is off until you
turn it on in `~/.firekeeper/config.toml`, and `claude` must also be in
`providers`:

```toml
providers = ["claude"]

[claude_cloud]
enabled = true      # default false
interval = "15m"    # time between cloud passes; default 15m, minimum 10m
```

Restart the daemon after editing the file. Each cloud pass lists your
sessions once, looks through your Claude projects, downloads at most 25
sessions that are new or changed since the last
pass (a session updated before the daemon started is included when it falls
within `scan_lookback`; use `backfill --claude-cloud` for older history), and
uploads only the new events through the same redaction and batching as
everything else. A pass that leaves sessions for later runs again after a
minute. Ordinary sessions that did not change cost one list request and no
downloads.

Claude gives no update times for the sessions in a project, so each one has to
be asked about. A pass asks for the projects, for the threads of each, and then
about at most 50 sessions that are new or changed in the last 24 hours and 25
quieter ones, which take turns. A thread that wakes up after a quiet day can
therefore take a few passes to appear when you have many. Project warnings,
such as reaching the 200-thread limit, are logged once and shown on the
Overview tab. If your account has no access to projects, that is only logged.

Failures never stop the daemon. No login, an expired login, a refused login
(HTTP 401 or 403), rate limiting (429), a server error (5xx), no reply, and an
API that changed shape fail the whole pass, on the session list or on any
session's download: the pass stops at the first one rather than trying the
next session. Each is logged once, written to
`~/.firekeeper/claude-cloud-status.json`, and shown as a "Cloud sync" note on
the Claude card of the Overview tab. The next try waits the interval, then
doubles after each further failure up to 6 hours (a `Retry-After` from the
API can lengthen a wait, still to at most 6 hours), and the first clean pass returns to the
interval. Sessions downloaded before the stop are still uploaded. A problem
with one session only (deleted, HTTP 404, or unreadable) is a warning: the
rest of the pass continues, and that session is asked for once per pass,
after the normal interval, never the one-minute catch-up. The same credential rules apply as for
`backfill --claude-cloud` above.

#### Codex cloud threads

Threads you run with `codex --cloud` live on OpenAI's servers, so plain
`backfill` and the daemon's normal pass cannot see them. Import them once:

```sh
firekeeper backfill --codex-cloud --dry-run    # download, then print the plan
firekeeper backfill --codex-cloud              # print the plan, ask, upload
```

or let the daemon keep them in sync. It is off until you turn it on, and
`codex` must also be in `providers`:

```toml
providers = ["codex"]

[codex_cloud]
enabled = true      # default false
interval = "15m"    # default 15m, minimum 10m
```

- **Undocumented service.** Firekeeper reads your threads from the internal
  service the Codex CLI uses, `codex-cloud-backend.chatgpt.com`. OpenAI does
  not document it and can change it without notice; then the import fails with
  an error. Firekeeper only calls the methods that list threads and read their
  items.
- **Login.** It uses the ChatGPT login `codex login` saved in
  `~/.codex/auth.json` (or `CODEX_HOME`). An API key does not work, and a login
  kept in the system keyring cannot be read. The file is never written and the
  token never refreshed: when it expires, run `codex` once.
- **Which threads.** The ones the Codex CLI lists as cloud threads. Threads of
  other ChatGPT products on the same service are skipped.
- **What is imported.** Prompts, replies, commands with their output, file
  changes and MCP tool calls, for active and archived threads. Other item
  types are kept as empty markers. The service sends no token counts, so these
  sessions show none, and long command output may arrive already shortened.
- **Running threads.** A command or reply still in progress is uploaded once
  it has finished.
- **Schedule and failures** work as for Claude: at most 25 threads per pass,
  backoff up to 6 hours, and a "Cloud sync" note on the Codex card. The two
  syncs back off separately. The status file is
  `~/.firekeeper/codex-cloud-status.json`.
- **Cache.** Threads are cached, not redacted, in `~/.firekeeper/cloud/codex/`
  with the same permissions as the Claude cache. `exclude` and local Git
  metadata do not apply, since the paths are not on this machine.

#### Grok Build cloud agents

Cloud agents, which were Cursor's before Cursor became part of Grok Build, run
on xAI's servers. To import them, create an API key at
[grok.com/dashboard/api-keys](https://grok.com/dashboard/api-keys) and put it in
`~/.firekeeper/config.toml`. Choose the type **Grok Build**; the default, Grok
API, does not work. Make it a personal key that may run agents:

```toml
providers = ["grok"]

[grok_cloud]
api_key = "..."     # or $FIREKEEPER_GROK_API_KEY
enabled = true      # daemon: keep them in sync; default false
interval = "15m"    # default 15m, minimum 10m
```

The daemon picks this up when it restarts. To import once instead, or to fetch
agents older than the daemon looks back:

```sh
firekeeper backfill --grok-cloud --dry-run    # download, then print the plan
firekeeper backfill --grok-cloud              # print the plan, ask, upload
```

- **Service.** Firekeeper reads xAI's documented Cloud Agents API at
  `api.cursor.com`. It only reads; it never starts, changes or stops an agent.
- **Key.** The key is sent only to that API. It is never logged or uploaded, and
  `config show` masks it. Keep the config file private (`chmod 600`). The
  background service does not see your shell's environment, so it needs the key
  in the file.
- **What is imported.** Prompts, replies, tool calls with their results, and
  token counts, for active and archived agents. The API does not say which model
  ran, so sessions show no model and no cost. Token counts can arrive after a
  run finishes; a later sync appends them, and does not count a run twice.
  A usage request that fails is logged and retried for up to seven days.
  A correction is uploaded even when the agent is older than the daemon's
  lookback, as long as those new lines have not been sent, and the session's
  reported times stay the agent's own. Usage retries rotate through waiting
  agents and do not start the one-minute catch-up used for unfinished downloads.
- **Older runs.** xAI keeps the details of a run for a limited time. After that
  only its final reply and token counts can be imported, so turn the sync on
  before you need the history.
- **Running agents.** A run is uploaded once it has finished.
- **Rate limit.** The API allows 600 runs an hour. A longer history takes
  several backfills; each one continues where the last stopped.
- **Schedule and failures** work as for Claude: at most 25 agents and 25 runs per
  pass, and backoff up to 6 hours. A problem is written to the daemon log and to
  `~/.firekeeper/grok-cloud-status.json`.
- **Cache.** Agents are cached, not redacted, in `~/.firekeeper/cloud/grok/` with
  the same permissions as the Claude cache. `exclude` and local Git metadata do
  not apply.

### Linking a machine

On a server that supports linking, a machine connects without anyone copying a token:

```sh
firekeeper login                                  # the Hosted dashboard, https://dashboard.firekeeper.ai
firekeeper login --server https://dash.example    # a self-hosted Firekeeper Server
```

With no `--server` (and no `$FIREKEEPER_SERVER` or configured server),
`login` links this machine to the Hosted dashboard, which is operated by Lucky
Daisy. Access to it follows a purchased license: buy a license, open the signup
link emailed to the address the license is registered to, sign in, then run
`firekeeper login`. See [the Hosted dashboard](https://firekeeper.ai/docs/hosted/).

It prints a URL and a short code and waits. Open the URL (sign in if asked),
check that the page shows the same code, name the machine, and approve; the
command then finishes and stores an ingest token, bound to this machine and
your account, in `~/.firekeeper/config.toml` (or the file `$FIREKEEPER_CONFIG`
names) with mode `0600`, along with the server URL. Codes expire after 10
minutes and work once. `--name` suggests the machine name on the approval page
(default: the host name). On a server where nobody could approve the code,
`login` fails with the server's message.

```sh
firekeeper whoami   # server, account email and machine name; never the token
firekeeper logout   # revokes the token on the server if reachable, then removes it from the file
```

After that, `firekeeper report --provider codex` and
`firekeeper daemon install` use the stored server and token with no extra
flags. `login` never enables a provider: with none in the allowlist,
`report` and `daemon` upload nothing, whichever server is configured. `login`
refuses a plain `http://` server that is not on this machine, so a token never
crosses a network unencrypted; put HTTPS in front of a hosted server.
`logout` removes the token only from the config file; a token that comes from
`$FIREKEEPER_TOKEN` has to be unset there.

### Daemon

`daemon` runs the `report` pass in a loop, in the foreground, until it gets
Ctrl-C or `SIGTERM`. It is optional: nothing else in Firekeeper, and no
agent CLI, needs it running. Each cycle runs one pass and then sends a
heartbeat, so the dashboard shows the machine online even when there is
nothing new.

```sh
firekeeper daemon --provider codex --provider copilot
```

| Flag | Meaning |
| --- | --- |
| `--server URL` | Dashboard server. Default `https://dashboard.firekeeper.ai`, `$FIREKEEPER_SERVER`, or the config file. |
| `--provider NAME` | Upload this provider's sessions. Repeatable. The daemon refuses to start unless a provider comes from a flag, `$FIREKEEPER_PROVIDERS`, or the config file. |
| `--interval DURATION` | Time between passes. Default `15s`, minimum `5s`. |
| `--live-only` | Read only running sessions, as before transcript scanning. Default `scan_ended` in the config file (on). |
| `--quiet` | Log only to `~/.firekeeper/daemon.log`, not to stderr. |

- The provider allowlist works exactly as it does for `report`. Heartbeats
  list only sessions the pass was allowed to read, never sessions from
  other providers or ignored directories.
- Each pass also scans the transcript folders as `report` does, so sessions
  that start and end between passes, or while the laptop sleeps, are
  uploaded with state `ENDED`; they never show as active. The first pass
  after a start looks back `scan_lookback` (24 hours by default); later
  passes look only at transcripts modified since twice the interval before
  the previous pass began. The window moves on only after a pass that read
  every changed session without error, so sessions left over by the 50 per
  pass limit or the 10 second budget, or that failed to upload, are picked
  up next time. The window is kept in memory, not in `state.json`. The log
  shows counts, never paths.
- When a pass or heartbeat fails, including when any one session fails to
  upload, the daemon retries after 2 seconds, doubling up to 5 minutes,
  with each wait shortened by up to a quarter at random. The first
  successful cycle returns to the normal interval.
- The first Ctrl-C or `SIGTERM` lets the batch in flight finish, saves
  its offset, and exits without starting another. A second one exits at
  once. Offsets are saved after every batch, so even `kill -9` loses
  nothing; the next run re-sends at most the one unconfirmed batch, and
  the server drops the duplicates.
- Only one daemon runs per home directory. It holds an exclusive lock on
  `~/.firekeeper/daemon.lock`; a second one exits with an error. The lock
  is released when the process exits, however it exits.
- It logs to `~/.firekeeper/daemon.log`, and to stderr. The log carries
  counts, session ids, and errors, never transcript text. At 10 MiB it is
  rotated to `daemon.log.1`, and up to three old files (`.1` to `.3`) are
  kept.
- `daemon` itself does not detach. To run it in the background at login,
  install it as a service (below), or run it under `tmux` or `nohup`.

### Running the daemon at login

```sh
firekeeper daemon install
firekeeper daemon status
firekeeper daemon logs -f
firekeeper daemon uninstall
```

With no provider flags, `$FIREKEEPER_PROVIDERS`, or configured allowlist,
`daemon install` detects Codex, Copilot, Kimi Code, Claude Code, OpenCode,
Gemini CLI, Cursor CLI, and Grok Build from their existing local data directories or CLI
executables on `PATH`, honoring `CODEX_HOME`, `COPILOT_HOME`, `KIMI_CODE_HOME`,
`CLAUDE_CONFIG_DIR`, `XDG_DATA_HOME`, `GEMINI_CLI_HOME`,
`CURSOR_CONFIG_DIR`, and `GROK_HOME`. A provider whose override is not an absolute path is
skipped, with a message naming the variable.
Installing opts into transcript uploads for those detected providers; it prints
and saves the allowlist in the service definition. Use `--dry-run` to preview
it, or `--provider` to select providers explicitly. Environment and config-file
allowlists take precedence over detection, including an empty config-file
allowlist (which prevents installation). If no supported provider is detected,
installation stops with guidance. Rerun install after adding a provider.

`daemon install` takes the same `--server`, `--provider`, `--interval`, and
`--live-only` flags as `daemon`, writes the ones you pass into a per-user service
definition, and starts the service. Settings left to the config file are read
each time the daemon starts, so after editing the file, restart the service
(`install` again) to apply it. The service runs the binary you ran `install` with
(symlinks resolved) as `firekeeper daemon --quiet ...`, so after moving or
reinstalling Firekeeper, or to change flags, run `install` again; it
replaces the definition and restarts the service. `install` copies `PATH`,
`CODEX_HOME`, `COPILOT_HOME`, `KIMI_CODE_HOME`, `CLAUDE_CONFIG_DIR`,
`XDG_DATA_HOME`, `OPENCODE_DB`, `GEMINI_CLI_HOME`, `CURSOR_CONFIG_DIR`,
`GROK_HOME`, `XDG_CONFIG_HOME`, and `FIREKEEPER_CONFIG` from your shell into the definition
when they are set (not on Windows, where a task has no environment of its own;
see below). It refuses to install a temporary `go run` build. Nothing
here needs or uses `sudo`.

- macOS: writes `~/Library/LaunchAgents/dev.firekeeper.daemon.plist` and
  loads it with `launchctl bootstrap gui/$UID`. launchd restarts the daemon
  if it exits with an error, at most every 30 seconds, but not after a
  clean stop. Errors from before the daemon opens its log, such as another
  daemon holding the lock, go to `~/.firekeeper/daemon.stderr.log`.
- Windows: writes `~/.firekeeper/daemon-task.xml` and registers it with
  `schtasks` as the per-user task "Firekeeper Daemon", which starts at your
  logon, runs as you without elevation, and has no console window. Task
  Scheduler restarts the daemon every minute if it exits with an error, but
  not after a clean stop. The task cannot carry environment variables, so the
  daemon gets your user environment as Windows hands it to logon programs:
  variables you set persistently (`setx`, or System Properties) are seen, while
  ones you only exported in a PowerShell session are not. Task Scheduler keeps
  no output, so a failure before the daemon opens `daemon.log` is only visible
  by running `firekeeper daemon` in a terminal with the same flags.
- Linux (best effort, not yet tested on real hardware): writes
  `~/.config/systemd/user/firekeeper.service` (or under
  `$XDG_CONFIG_HOME`) and runs `systemctl --user daemon-reload`, `enable`,
  and `restart`. Startup errors go to `journalctl --user -u
  firekeeper.service`. User services stop when you log out unless lingering
  is enabled for your user (`loginctl enable-linger`), which Firekeeper
  does not do for you.

| Command | Meaning |
| --- | --- |
| `daemon install [flags] [--dry-run]` | Write the service definition and start it. `--dry-run` prints the file and the commands without writing or running anything. |
| `daemon uninstall [--purge]` | Stop the service and remove its definition. `~/.firekeeper` is left alone unless `--purge` is passed, which deletes the read offsets (`state.json`), the machine id, and the daemon's logs and lock file. |
| `daemon status` | Show whether the service is installed and running, its pid, and its last exit status. Exits 0 when running and 3 otherwise. |
| `daemon logs [-n LINES] [-f]` | Print the last lines of `~/.firekeeper/daemon.log` (default 50); `-f` keeps printing new lines, across rotations, until interrupted. |

`daemon` has no `--token` flag, and `install` never writes a token into a
service file. The daemon reads the ingest token from the config file, where
`firekeeper login` puts it, or from `$FIREKEEPER_TOKEN` when run by hand.

### Machine settings

`fk setup` is described on the website, in
[Machine settings](https://firekeeper.ai/docs/config/setup/).

### Configuration

`config.toml`, its keys and precedence, exclusions, and the files Firekeeper
writes are described on the website, in
[Config file](https://firekeeper.ai/docs/config/).
