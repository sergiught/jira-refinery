# Contributing

Thanks for helping out. Please read the [Code of Conduct](CODE_OF_CONDUCT.md) first.

## Setup

You need Go (the version in `go.mod`) and `make`. Run `make` to list the targets.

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

The lint, audit, format and secrets tools are installed at pinned versions into `$(go env GOPATH)/bin` the first time you use them.

To work without a real JIRA site, run `go run ./cmd/fakejira` and use the sample config it prints.

## Pull requests

- Keep a change focused, and add or update tests.
- Run `make lint test audit` before opening the PR.
- Use [Conventional Commits](https://www.conventionalcommits.org/) for the PR title (for example `feat: add x`, `fix: handle y`). A check enforces it, and [release-please](https://github.com/googleapis/release-please) builds the changelog and version from the titles of merged PRs.
- Never put credentials, API tokens, emails or your JIRA site URL in code, tests, issues or PRs.

Report security problems privately, as described in [SECURITY.md](SECURITY.md).
