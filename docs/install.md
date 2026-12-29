# Install and uninstall

These instructions install the Firekeeper CLI and its terminal dashboard
only. They do not install
[Firekeeper Menu Bar](https://firekeeper.ai/docs/menu-bar/) or sign you up
for the [Hosted dashboard](https://firekeeper.ai/docs/hosted/).

The same commands, plus pinning, checksums, and Windows verification, are
on the website: [Install the CLI](https://firekeeper.ai/docs/install/),
[Build from source](https://firekeeper.ai/docs/install/source/),
[Update and uninstall](https://firekeeper.ai/docs/install/update/).

## Choose one method

All three install a prebuilt binary. No Go toolchain is needed.

**macOS — Homebrew** (the tap formula also ships Linux builds)

```sh
brew install firekeeper-ai/tap/firekeeper
```

**macOS or Linux — install script**

```sh
curl -fsSL https://raw.githubusercontent.com/firekeeper-ai/firekeeper/main/install.sh | sh
```

Installs to `~/.local/bin` without `sudo`. Follow the installer's `PATH`
hint if that directory is not on your path. Pin a release with
`curl -fsSL https://raw.githubusercontent.com/firekeeper-ai/firekeeper/main/install.sh | sh -s -- --version vX.Y.Z`.

**Windows — PowerShell 5.1 or 7**

```powershell
irm https://raw.githubusercontent.com/firekeeper-ai/firekeeper/main/install.ps1 | iex
```

Installs to `%LOCALAPPDATA%\Programs\firekeeper` and adds it to your user
`PATH`. No administrator rights are needed. Pin a release by setting
`$env:FIREKEEPER_VERSION = 'vX.Y.Z'` before piping, or save the script and
run it with `-Version vX.Y.Z`.

The script commands download and execute code. You can inspect
[install.sh](../install.sh) or [install.ps1](../install.ps1) first, or
download a binary from
[GitHub Releases](https://github.com/firekeeper-ai/firekeeper/releases).

Check the install:

```sh
firekeeper --version
```

If the shell cannot find `firekeeper`, add the install directory to
`PATH`. On bash or zsh, for the current session:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

## The `fk` short name

Homebrew and both install scripts also add `fk`, a short name for
`firekeeper` (`fk login`, `fk report`). `firekeeper` keeps working.
The scripts skip `fk` if something by that name is already on your
`PATH`. Details:
[the fk short name](https://firekeeper.ai/docs/install/#the-fk-short-name).

## From source

Building from source requires Go 1.27.3 or newer, as declared in
[`go.mod`](../go.mod):

```sh
go build -o firekeeper .
# or
go install github.com/firekeeper-ai/firekeeper@latest
```

A build made this way reports its version as `dev` and never checks for
updates. See [development.md](development.md).

## Platforms

Releases cover macOS (Apple Silicon and Intel), Linux (amd64 and arm64),
and Windows 10 1809+ and 11 (amd64 and arm64). macOS is the main target.
Linux is best effort. Windows differences are in the
[reference](reference.md#windows).

## Update and uninstall

Release builds check GitHub for a newer version on interactive launch and
ask whether to update. Set `FIREKEEPER_NO_UPDATE_CHECK=1` to turn that
off. Full steps:
[Update and uninstall](https://firekeeper.ai/docs/install/update/).

If you installed the daemon, run `firekeeper daemon uninstall` first.
Removing the binary does not delete `~/.firekeeper`. Run
`firekeeper logout` before uninstalling if you want this machine's token
revoked on the server.

## Next

[Find your first session](../README.md#first-run).
