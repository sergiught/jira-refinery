# refinery

[![CI](https://github.com/sergiught/jira-refinery/actions/workflows/main.yaml/badge.svg)](https://github.com/sergiught/jira-refinery/actions/workflows/main.yaml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

refinery is a local web UI that helps you turn JIRA Cloud epics into well-refined tickets with Claude. It runs on your machine, reads your epics and tickets from JIRA, lets you assess and discuss them with the `claude` CLI, and only writes to JIRA when you explicitly push a draft or an edit.

## Features

- Browse the epics and tickets of a JIRA board, with per-epic stats.
- Assess an epic's tickets with Claude and generate a standup summary.
- Chat with Claude about an epic or ticket. Claude can read the code folders you add in the UI.
- Claude can create draft tickets and propose edits to existing tickets. Nothing reaches JIRA until you review and push it.
- Split a ticket into smaller ones.

## Requirements

- A JIRA Cloud site and an [API token](https://id.atlassian.com/manage-profile/security/api-tokens).
- The [`claude` CLI](https://docs.claude.com/en/docs/claude-code) installed and logged in.
- Linux or macOS. Windows is not supported.
- Optional: a system keyring (to store your credentials). Without one, use environment variables.

## Install

### Release binaries

Download the archive for your platform (`refinery_<version>_<os>_<arch>.tar.gz`, for linux and darwin on amd64 and arm64) from the [releases page](https://github.com/sergiught/jira-refinery/releases), along with `checksums.txt`, `checksums.txt.sig` and `checksums.txt.pem`. Verify the checksums are signed by this repository's release workflow, then verify your archive:

```sh
cosign verify-blob \
  --certificate checksums.txt.pem \
  --signature checksums.txt.sig \
  --certificate-identity-regexp '^https://github.com/sergiught/jira-refinery/\.github/workflows/release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
sha256sum --ignore-missing -c checksums.txt
```

Then unpack the archive and put `refinery` on your `PATH`. Shell completions are in the archive's `completions/` folder, or generate them with `refinery completion <bash|zsh|fish>`.

### With Go

```sh
go install github.com/sergiught/jira-refinery/cmd/refinery@latest
```

### From source

```sh
git clone https://github.com/sergiught/jira-refinery
cd jira-refinery
make build   # writes dist/refinery
```

## Quick start

1. Run `refinery`. On first run it writes a config template to `~/.config/refinery/config.yaml` and exits.
2. Edit the file: set `jira_url` to your site (for example `https://your-company.atlassian.net`) and `size_field` to your story-size field.
3. Run `refinery auth login` and enter your JIRA email (for example `you@example.com`) and API token.
4. Run `refinery`. It prints a URL with a one-time key and opens it in your browser.

Flags: `--config <path>` (config file), `--port <n>` (0 picks a random port), `--no-open` (do not open the browser). `refinery version` prints the version.

## Configuration

The config file is `$XDG_CONFIG_HOME/refinery/config.yaml`, or `~/.config/refinery/config.yaml` when `XDG_CONFIG_HOME` is unset. App data (a SQLite state database) lives in `$XDG_DATA_HOME/refinery`, or `~/.local/share/refinery`.

| Key | Default | Description |
| --- | --- | --- |
| `jira_url` | `https://your-company.atlassian.net` (placeholder, rejected until you change it) | Base URL of your JIRA Cloud site. Must be `https://` (`http://` only for localhost). |
| `default_board` | `0` | Board id to open at start. `0` or omitted means none. |
| `size_field` | `Story Points` | Story-size field: its display name or `customfield_NNNNN`. Required. |
| `claude_bin` | `claude` | Path to the `claude` binary. |
| `claude_model` | empty | Model passed to `claude`. Empty uses claude's default. |

## Credentials

Credentials are never stored in the config file. `refinery auth login` checks them against JIRA and saves them in the system keyring.

- `JIRA_EMAIL` and `JIRA_API_TOKEN` override the keyring when set.
- `refinery auth status` shows where the email and token come from, without printing them.
- `refinery auth logout` removes the saved credentials.
- With no system keyring available, only the environment variables are used.

## Security model

- The server listens on `127.0.0.1` only, and rejects requests whose `Host` is not `127.0.0.1` or `localhost` and cross-origin mutating requests.
- Each run generates a random UI key. It is part of the printed URL, is exchanged for a `HttpOnly`, `SameSite=Strict` cookie, and API calls without the cookie are rejected.
- Claude runs headless with only `Read`, `Grep`, `Glob` and refinery's own MCP tools, in `dontAsk` permission mode, with a fixed empty working directory.
- Claude is denied reading refinery's config and data folders, common secret locations under your home folder (such as `~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.config` and `~/.claude`), and `/proc`.
- Claude reaches refinery over a local MCP endpoint protected by a random per-run bearer token. The MCP config holding it is written with mode `0600` in a private temporary directory, so the token is not in the command line. The MCP tools only create local drafts and proposals; they do not write to JIRA.
- The environment passed to `claude` omits every variable whose name starts with `JIRA_` or `ATLASSIAN_`, and any variable whose value contains the resolved API token.
- Nothing is written to JIRA until you push a draft or an edit in the UI.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md). To try the UI without a real JIRA site, run `go run ./cmd/fakejira`, which serves a seeded fake JIRA and prints a sample config.

## Licence

[MIT](LICENSE).
