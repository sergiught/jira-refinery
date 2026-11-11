# Contributing

Thanks for helping out. Please read the [Code of Conduct](CODE_OF_CONDUCT.md) first.

## Quick start

You need Go (the version in `go.mod`) and `make`.

```sh
make tools   # install the pinned dev tools
make dev PORT=18777   # run against a fake Jira and fake Claude
make check   # run every local quality gate
```

`make dev` runs `scripts/dev.sh`: it builds `dist/fakejira` and `dist/fakeclaude`, writes `dist/dev/config.yaml` and runs refinery against the fakes, with its config and data under `dist/dev/`. Extra arguments after the port are passed to refinery (for example `scripts/dev.sh 18777 --no-open`).

## Setup

Run `make` to list the targets.

| Target | What it does |
| --- | --- |
| `make build` | Build `dist/refinery`. |
| `make run` | Build and run (`DIR=<code folder> PORT=<port>`). |
| `make test` | Run the tests with the race detector. |
| `make lint` | Run golangci-lint. |
| `make format` | Format the code with gofumpt. |
| `make audit` | Scan dependencies with govulncheck. |
| `make secrets` | Scan the git history with gitleaks. |
| `make clean` | Remove build output. |
| `make check` | Run every local quality gate. |
| `make format-check` | Fail if any file needs formatting. |
| `make tools` | Install the pinned dev tools. |
| `make cover` | Run the tests with coverage and print the total. |
| `make install` | Install refinery into `$(go env GOPATH)/bin`. |
| `make release-snapshot` | Build a local goreleaser snapshot (no publish, signing or SBOMs). |
| `make dev` | Run against a fake Jira and fake Claude (`PORT=<port>`). |

The lint, audit, format and secrets tools are installed at pinned versions into `$(go env GOPATH)/bin` the first time you use them.

## Running one test

```sh
go test ./internal/web/ -run TestName -v
```

## Fakes

To work without a real JIRA site or the `claude` CLI, use the two fakes (`make dev` wires them up for you).

- `cmd/fakejira` serves a seeded fake JIRA. Run `go run ./cmd/fakejira` (flag `-port`, default 7799) and use the sample config it prints.
- `internal/claude/fakeclaude` is a stand-in for the `claude` CLI, used in tests and by `make dev`. It replays the JSON lines of a script file and is controlled by environment variables:
  - `FAKECLAUDE_SCRIPT`: the script file to replay. `make dev` defaults it to `internal/claude/fakeclaude/demo.jsonl`.
  - `FAKECLAUDE_EXIT`: the exit code (default 0).
  - `FAKECLAUDE_ARGV`: a file to append the argv, working directory, stdin and environment to.
  - `FAKECLAUDE_STDERR`: a line to print to stderr.
  - `FAKECLAUDE_ORPHAN_PID`: a file to write the pid of a leftover child process to, so tests can clean it up.

## Pull requests

- Keep a change focused, and add or update tests.
- Run `make check` before opening the PR.
- Use [Conventional Commits](https://www.conventionalcommits.org/) for the PR title (for example `feat: add x`, `fix: handle y`). A check (`pr-title.yaml`) enforces it. PRs are squash-merged, so the title becomes the commit message, and [release-please](https://github.com/googleapis/release-please) builds the changelog and version from the titles of merged PRs. See [RELEASING.md](RELEASING.md) for how releases are cut.
- Never put credentials, API tokens, emails or your JIRA site URL in code, tests, issues or PRs.

Report security problems privately, as described in [SECURITY.md](SECURITY.md).
