# Firekeeper documentation

The Firekeeper CLI is a free, open-source terminal dashboard for coding
agents running on your machine. Install it, start your agents as usual,
and run `firekeeper` in another terminal. No Firekeeper account or server
is needed.

**New here?** Start with the [README](../README.md): install, first run,
and the first useful result. Then use this index for everything else.

Two tiers:

- **Free and open source (Apache 2.0):** the Firekeeper CLI, including the
  terminal dashboard, the local CLI tools, and the opt-in reporting commands
  (`login`, `report`, `backfill`, `daemon`, `whoami`, `logout`,
  `tag`, `score`).
- **Licensed, opt-in (not Apache 2.0):**
  [Firekeeper Menu Bar](https://firekeeper.ai/docs/menu-bar/), a macOS menu
  bar app; and the web dashboard, served by
  [Firekeeper Server](https://firekeeper.ai/docs/server/). The web dashboard
  is free in free local mode (this machine, loopback, one user, no license
  key); remote or shared use needs a Personal, Team, or Enterprise license.
  The [Hosted dashboard](https://firekeeper.ai/docs/hosted/) is the same web
  dashboard, operated by Lucky Daisy: buy a license, open the signup link
  emailed to the license address, sign in, then run `firekeeper login`.

Installing the CLI does not install Firekeeper Menu Bar or sign you up for
the Hosted dashboard.

## Start here

| Topic | Where |
| --- | --- |
| What Firekeeper is | [README](../README.md), [About](https://firekeeper.ai/docs/about/) |
| Install, update, uninstall | [install.md](install.md), [website install](https://firekeeper.ai/docs/install/) |
| First session | [README first run](../README.md#first-run), [Quick start](https://firekeeper.ai/docs/quick-start/) |
| Everyday workflow | [How to work with Firekeeper](https://firekeeper.ai/docs/how-to-work/) |
| Keyboard and mouse | [Keyboard shortcuts](https://firekeeper.ai/docs/keyboard/), [reference: dashboard](reference.md#terminal-dashboard) |
| Troubleshooting | [Troubleshooting](https://firekeeper.ai/docs/troubleshooting/) |

## Using the dashboard

| Topic | Where |
| --- | --- |
| Processes, Overview, Usage, Recent, chat | [reference: terminal dashboard](reference.md#terminal-dashboard) |
| Usage data and network lookups | [Understand usage](https://firekeeper.ai/docs/usage/), [reference: Usage](reference.md#usage) |
| Supported agents and data folders | [Providers and data](https://firekeeper.ai/docs/config/providers/), [session discovery](reference.md#how-session-discovery-works) |
| Agent logos | [logos.md](logos.md) |
| Windows differences | [reference: Windows](reference.md#windows) |
| Machine settings | [Machine settings](https://firekeeper.ai/docs/config/setup/) |
| Config file | [Config file](https://firekeeper.ai/docs/config/) |

## Commands and reporting

| Topic | Where |
| --- | --- |
| Every command and flag | [cli.md](cli.md) |
| Read-only local commands (`snapshot`, `export`, `usage`, `recent`, `summary`, `turns`, `stats`, `window`) | [cli.md](cli.md), [reference](reference.md) |
| Optional transcript upload | [reference: reporting](reference.md#reporting) |
| What is uploaded, and what redaction misses | [reference](reference.md#what-is-uploaded-and-what-is-not-caught), [PRIVACY.md](../PRIVACY.md) |
| Daemon at login | [reference: daemon](reference.md#daemon) |
| HTTP API and event schema | [api.md](api.md), [event.schema.json](event.schema.json) |
| Public Go packages | [pkg/README.md](../pkg/README.md) |
| Firekeeper Server | [reference: serve](reference.md#installing-the-server-from-serve), [website](https://firekeeper.ai/docs/server/) |

## Privacy, internals, and contributing

| Topic | Where |
| --- | --- |
| What the client reads, writes, and sends | [PRIVACY.md](../PRIVACY.md) |
| Local OpenTelemetry receiver | [research/otel-telemetry.md](research/otel-telemetry.md), [reference](reference.md#experimental-local-opentelemetry-receiver) |
| Build, test, architecture, release | [development.md](development.md), [AGENTS.md](../AGENTS.md) |
| Website source | [landing/](landing/) |

## Editing and previewing the website

The usage guides live in [landing/docs/](landing/docs/). Each guide is a
static `index.html` with shared styles in `docs.css`. No build step is
required. Pages read without JavaScript; `search.js` only adds the search
box, and it indexes the pages linked from the `/docs/` sidebar (plus
`/download/`) when a reader first opens it, so there is no index to
rebuild. Keep the sidebar, header, and previous/next links consistent on
every page when adding one, include the `search.js` script tag, and add
its URL to [landing/sitemap.xml](landing/sitemap.xml).

Installation and configuration for the website live under
`landing/docs/install/` and `landing/docs/config/`. The Markdown files in
this directory are the GitHub-side docs: [install.md](install.md) for
install commands, [cli.md](cli.md) for commands, and
[reference.md](reference.md) for dashboard, reporting, and configuration
detail. Link to those rather than copying the full command reference.

Serve `docs/landing` as the site root so absolute links and assets
resolve. For example, from the repository root with Python 3 installed:

```sh
python3 -m http.server 8000 --bind 127.0.0.1 --directory docs/landing
```

Open `http://localhost:8000/docs/`. Stop the preview with Ctrl+C.
The existing [Cloudflare Pages workflow](../.github/workflows/landing.yml)
publishes this directory on changes merged to `main`; no separate docs
deployment is needed.
