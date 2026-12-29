# Development

This page is the GitHub-side guide for building, testing, and releasing
the Firekeeper CLI. Day-to-day agent and contributor rules live in
[AGENTS.md](../AGENTS.md). User install steps live in
[install.md](install.md).

## Requirements

Go 1.27.3 or newer, as declared in [`go.mod`](../go.mod). Optional:
[just](https://github.com/casey/just).

```sh
go build -o firekeeper .
go run .
```

If `just` is installed, `just run`, `just test`, `just check`, and
`just --list` wrap the common commands.

A source build reports its version as `dev` and never checks for updates.
Release builds set version information with `-ldflags` (see
[`.goreleaser.yaml`](../.goreleaser.yaml)).

## Checks

Run these before handing off a change:

```sh
gofmt -w .
go build ./...
go vet ./...
GOOS=windows go vet ./...
GOOS=darwin go vet ./...
go test -race ./...
git diff --check
```

`just check` runs formatting, vet, tests, and the whitespace check.
GitHub CI runs a wider set, including Windows, installer tests, and a
GoReleaser snapshot. See [AGENTS.md](../AGENTS.md) and
[`.github/workflows/ci.yml`](../.github/workflows/ci.yml).

When changing shell scripts, run `shellcheck` on each touched script.

## Architecture

```text
firekeeper/
├── main.go                 dashboard, or a subcommand from internal/cli
├── internal/cli/           subcommand dispatch and one file per command
├── internal/tui/           terminal dashboard
├── internal/session/       process discovery and session linking
├── internal/transcript/    per-provider transcript readers
├── internal/reporter/      opt-in upload, redaction, offsets
├── pkg/                    public event, redact, and contract packages
└── docs/                   this documentation, plus the landing site
```

The longer code map is in [AGENTS.md](../AGENTS.md). Running `firekeeper`
with no subcommand must stay free of daemons, proxies, wrapper commands,
and uploads. Transcript reporting is an explicit set of subcommands.
`serve` hands over to the separate `firekeeper-server` binary, whose
source is not in this repository.

Treat provider data (`~/.codex`, `~/.copilot`, `~/.claude`,
`~/.kimi-code`, OpenCode's database, `~/.gemini`, `~/.cursor`, `~/.grok`) as private
user data.

## Contributing

Bug reports and requests for more agents are welcome as
[issues](https://github.com/firekeeper-ai/firekeeper/issues). Keep user
docs in the files named by [docs/README.md](README.md). Installation and
configuration for the website live under `docs/landing/docs/install/` and
`docs/landing/docs/config/`. The Markdown reference remains the detailed
technical documentation; link to it rather than copying the full command
list into several places.

## Release process

Pushing a `v*` tag publishes a GitHub release with binaries and
checksums. Tags with a suffix, such as `v0.1.0-rc1`, publish as
prereleases and do not update the Homebrew tap. See
[`.github/workflows/release.yml`](../.github/workflows/release.yml) and
[`.goreleaser.yaml`](../.goreleaser.yaml).

The tap is [firekeeper-ai/homebrew-tap](https://github.com/firekeeper-ai/homebrew-tap).
The formula installs `firekeeper` and a `fk` symlink. The tap repository
and its token are owner setup.

Release archives include `LICENSE`, `NOTICE`, `README.md`, and
`THIRD_PARTY_NOTICES.md`. After changing dependencies, regenerate the
notices with `just notices`.

The public, binaries-only server releases repository is
`firekeeper-ai/firekeeper-server-releases`. The layout `serve` expects is
in the [reference](reference.md#release-layout-contract).
