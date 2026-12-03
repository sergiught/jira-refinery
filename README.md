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

Download the binary for your platform from the [latest release](https://github.com/sergiught/jira-refinery/releases/latest): `refinery_Linux_x86_64`, `refinery_Linux_arm64`, `refinery_Darwin_x86_64` or `refinery_Darwin_arm64`. For example:

```sh
curl -fsSLo refinery https://github.com/sergiught/jira-refinery/releases/latest/download/refinery_Linux_x86_64
chmod +x refinery
```

On macOS, clear the quarantine flag before the first run: `xattr -d com.apple.quarantine ./refinery`.

The checksums name the asset `refinery_Linux_x86_64`, so the snippet below downloads it under that name; verify it before renaming it to `refinery`. To verify the download, fetch `checksums.txt` and its signature bundle from the same release, then check the signature, the checksum and the build provenance:

```sh
base=https://github.com/sergiught/jira-refinery/releases/latest/download
curl -fsSLO "$base/checksums.txt"
curl -fsSLO "$base/checksums.txt.cosign.bundle"
curl -fsSLo refinery_Linux_x86_64 "$base/refinery_Linux_x86_64"

cosign verify-blob --bundle checksums.txt.cosign.bundle \
  --certificate-identity-regexp '^https://github.com/sergiught/jira-refinery/.github/workflows/release.yaml@refs/heads/main$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
sha256sum -c checksums.txt --ignore-missing   # macOS: shasum -a 256 -c checksums.txt --ignore-missing
gh attestation verify refinery_Linux_x86_64 --repo sergiught/jira-refinery
```

Windows is not supported (the Claude child process uses Unix process groups).

Then put `refinery` on your `PATH`. Generate shell completions with `refinery completion <bash|zsh|fish>`.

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

1. Run `refinery`.
2. Answer the setup prompts: your JIRA site, your email (for example `you@example.com`), an API token and, if needed, your story-size field. The browser opens the UI.

Run `refinery auth login` to re-run setup or to change the account.

Flags: `--config <path>` (config file), `--port <n>` (0 picks a random port), `--no-open` (do not open the browser). `refinery version` prints the version.

## Configuration

The config file is `$XDG_CONFIG_HOME/refinery/config.yaml`, or `~/.config/refinery/config.yaml` when `XDG_CONFIG_HOME` is unset. App data (a SQLite state database) lives in `$XDG_DATA_HOME/refinery`, or `~/.local/share/refinery`.

| Key | Default | Description |
| --- | --- | --- |
| `jira_url` | `https://your-company.atlassian.net` (placeholder, rejected until you change it) | Base URL of your JIRA Cloud site. Must be `https://` (`http://` only for localhost). |
| `default_board` | `0` | Board id to open at start. `0` or omitted means none. |
| `size_field` | `Story Points` | Story-size field: its display name or `customfield_NNNNN`. Required. |
| `claude_bin` | `claude` | Path to the `claude` binary. |
| `claude_model` | `sonnet` | Model passed to `claude`. Empty also means `sonnet`. |

Refinery runs `claude` with `--setting-sources ""`, so your `~/.claude/settings.json` (its `env`, `apiKeyHelper`, hooks, permissions) and CLAUDE.md are not loaded. Sign in with `claude` OAuth, or set auth through real environment variables.

## Credentials

Credentials are never stored in the config file. `refinery auth login` checks them against JIRA and saves them in the system keyring.

- `JIRA_EMAIL` and `JIRA_API_TOKEN` override the keyring when set.
- `refinery auth status` shows where the email and token come from, without printing them.
- `refinery auth logout` removes the saved credentials.
- With no system keyring available, only the environment variables are used.

## Security model

- The server listens on `127.0.0.1` only, and rejects requests whose `Host` is not `127.0.0.1` or `localhost` and cross-origin mutating requests.
- Each run generates a random UI key. The key appears only in the printed URL and is exchanged for a separate per-run random value in a `HttpOnly`, `SameSite=Strict` cookie named per port (`refinery-<port>`); API calls without that cookie are rejected.
- Claude runs headless with only `Read`, `Grep`, `Glob` and refinery's own MCP tools, in `dontAsk` permission mode, with a fixed empty working directory.
- Claude is denied reading refinery's config and data folders, common secret locations under your home folder (such as `~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.config` and `~/.claude`), and `/proc`.
- Claude is also denied files that commonly hold secrets inside the code folders you attach (such as `.env`, `*.pem`, `*.key`, `id_rsa*`, `.npmrc` and `.netrc`).
- The MCP tools only act on tickets of the current board and refuse to overwrite a pending edit.
- A Claude run is stopped after 15 minutes, and its whole process group is killed.
- Claude reaches refinery over a local MCP endpoint protected by a random per-run bearer token. The MCP config holding it is written with mode `0600` in a private temporary directory, so the token is not in the command line. The MCP tools only create local drafts and proposals; they do not write to JIRA.
- The environment passed to `claude` omits every variable whose name starts with `JIRA_` or `ATLASSIAN_`, and any variable whose value contains the resolved API token.
- Nothing is written to JIRA until you push a draft or an edit in the UI.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md). To try the UI without a real JIRA site, run `go run ./cmd/fakejira`, which serves a seeded fake JIRA and prints a sample config.

## Licence

[MIT](LICENSE).
