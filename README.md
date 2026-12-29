# Firekeeper

**One terminal dashboard for all your coding agents.**

[![CI](https://github.com/firekeeper-ai/firekeeper/actions/workflows/ci.yml/badge.svg)](https://github.com/firekeeper-ai/firekeeper/actions/workflows/ci.yml)
[![License: Apache 2.0](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

See which agents are working or need attention, read their latest replies,
and check token usage without hunting through terminal tabs. Firekeeper
discovers **Claude Code, Codex, GitHub Copilot CLI, Kimi Code, OpenCode,
Gemini CLI, Cursor CLI, and Grok Build** running on your machine.

The CLI and terminal dashboard are free and open source (Apache 2.0). You
do not need a Firekeeper account, a server, or agent wrappers. Launch your
agents as usual, then open `firekeeper` beside them.

[Install](#install) · [First run](#first-run) ·
[What you can do next](#what-you-can-do-next) ·
[Documentation](docs/README.md)

## Install

Pick **one** method. Each installs a prebuilt `firekeeper` binary; Go is
not required. None of these install
[Firekeeper Menu Bar](https://firekeeper.ai/docs/menu-bar/) or sign you up
for the [Hosted dashboard](https://firekeeper.ai/docs/hosted/).

**macOS — Homebrew** (also works on Linux)

```sh
brew install firekeeper-ai/tap/firekeeper
```

**macOS or Linux — install script**

```sh
curl -fsSL https://raw.githubusercontent.com/firekeeper-ai/firekeeper/main/install.sh | sh
```

Installs to `~/.local/bin` without `sudo`. Follow the installer's `PATH`
hint if that directory is not on your path.

**Windows — PowerShell 5.1 or 7**

```powershell
irm https://raw.githubusercontent.com/firekeeper-ai/firekeeper/main/install.ps1 | iex
```

Installs to `%LOCALAPPDATA%\Programs\firekeeper` and adds it to your user
`PATH`. No administrator rights are needed.

Each method also adds `fk`, a short name for `firekeeper`. The scripts
download and execute code. For checksums, version pinning, source builds,
or uninstalling, see [Install](docs/install.md).

macOS is the main target. Windows 10 1809+ and 11 are supported, with
[platform differences](docs/reference.md#windows). Linux is best effort.

## First run

1. Start a supported agent in your project, or leave one running.
   Firekeeper launches an agent only when you choose Resume.
2. Open another terminal on the same machine, as the same user, and run
   `firekeeper` from any directory.
3. On the first interactive launch, **Machine settings** shows what is
   installed and where this machine is set to report. Press **Esc** to
   continue with the current settings. Later launches go straight to the
   dashboard.
4. **Processes** should list your running agents within a couple of
   seconds. Select a row to see its project, state, model, and tokens.

You do **not** need `login`, `serve`, or `daemon install` for this
dashboard. Reopen settings with `firekeeper setup`.

| Key | What to do |
| --- | --- |
| Up / Down | Select an agent |
| Enter | Inspect the selected session |
| `c`, then Esc | Read its conversation, then return |
| `s` | Jump to its terminal on macOS or Windows |
| `1` / `2` / `3` / `4` | Processes / Overview / Usage / Recent |
| `?` | Show all keyboard shortcuts |
| `q` | Quit; your agents keep running |

If a running agent is missing, see the
[missing-session checklist](https://firekeeper.ai/docs/troubleshooting/#missing-session).

![Firekeeper Processes view — sessions across Claude, Codex, and Copilot](docs/firekeeper-tui.gif)

## What you can do next

- **Follow work across projects.** Processes groups each agent with its
  child processes. [How to work with Firekeeper](https://firekeeper.ai/docs/how-to-work/)
  and [keyboard shortcuts](https://firekeeper.ai/docs/keyboard/).
- **Understand usage.** Overview and Usage summarize local tokens and
  available provider limits. [Understand usage](https://firekeeper.ai/docs/usage/).
- **Browse past sessions.** Press `4` for Recent, `/` to search, Enter to
  read a chat, `R` to resume.
- **Script against local data.** `firekeeper snapshot --json`,
  `firekeeper usage --json`, and the other read-only commands are listed
  in [CLI commands](docs/cli.md).
- **Show agent logos.** `firekeeper install-font` installs the optional
  logo font. [Logos](docs/logos.md).
- **Send sessions to a dashboard (optional).** Reporting is a separate
  workflow. Start with `firekeeper backfill --all --dry-run`, which
  uploads nothing. [Reporting](docs/reference.md#reporting).

## Privacy

Plain `firekeeper` uploads no session data and starts no daemon. Usage
lookups and release checks can contact the network: Codex limits go
through your own Codex CLI, Copilot plan details go to GitHub when a
token is available, Claude limits go to Anthropic when Claude Code is
signed in, and release builds ask GitHub for the latest version.
Uploading transcripts is opt-in, per agent, and only happens when you run
`report`, `backfill`, or `daemon`. Redaction is best effort.

Details: [PRIVACY.md](PRIVACY.md),
[what contacts the network](https://firekeeper.ai/docs/usage/#network),
and [what is uploaded](docs/reference.md#what-is-uploaded-and-what-is-not-caught).

<a id="the-dashboard-server"></a>
## Firekeeper Server and the web dashboard

The terminal dashboard does not need a server. Firekeeper Server
(`firekeeper-server`) is a separate commercial product that serves the
web dashboard. It is free to run for yourself on this machine, on
loopback, for one user. Remote or shared use needs a license. See
[Firekeeper Server](https://firekeeper.ai/docs/server/), the
[Hosted dashboard](https://firekeeper.ai/docs/hosted/), and
[server install from `serve`](docs/reference.md#installing-the-server-from-serve).

`firekeeper login` with no `--server` links this machine to the Hosted
dashboard. Pass `--server URL` for a self-hosted server.

## Documentation

- [Docs index](docs/README.md) — every topic and where it lives
- [Usage guides](https://firekeeper.ai/docs/) — quick start, workflows,
  usage, shortcuts, troubleshooting
- [Install](docs/install.md) · [CLI commands](docs/cli.md) ·
  [Reference](docs/reference.md) · [Development](docs/development.md)
- [HTTP API](docs/api.md) and [event schema](docs/event.schema.json)
- [PRIVACY.md](PRIVACY.md)

## Status

Firekeeper is an early-stage project. macOS is the main target, Linux is
best effort, and Windows is supported but has had the least real-world
use. Adapters and metadata handling evolve as the agent CLIs change. Bug
reports and requests for more agents are welcome as
[issues](https://github.com/firekeeper-ai/firekeeper/issues).

## License

Apache License 2.0. See [LICENSE](LICENSE), [NOTICE](NOTICE), and
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
