# Releasing

Releases are automated by [release-please](https://github.com/googleapis/release-please) and [GoReleaser](https://goreleaser.com), both run by `.github/workflows/release.yaml`.

## One-time repository setup

1. Settings > Actions > General: enable "Allow GitHub Actions to create and approve pull requests". Without it release-please cannot open the release PR with `GITHUB_TOKEN`.
2. Settings > Code security: enable "Private vulnerability reporting", which `SECURITY.md` and the issue templates link to.
3. Leave release immutability off: GoReleaser uploads assets to the release that release-please already created.

## How a release happens

1. Conventional commits land on `main`.
2. release-please opens (and keeps updated) a `release: vX.Y.Z` pull request with the version bump and changelog.
3. Merging that PR creates the tag and the GitHub release. In the same workflow run, GoReleaser builds the linux and darwin (amd64 and arm64) archives, attaches them, and signs `checksums.txt` keylessly with cosign (`checksums.txt.sigstore.json`).

## Before merging the release PR

By default the workflow uses only `GITHUB_TOKEN`, and pull requests created with it do not trigger other workflows, so CI does not run on the release PR. Run `make lint test audit` locally before merging.

Optional: to get CI on release PRs, create a fine-grained personal access token with contents and pull-requests read/write on this repository and store it as the repository secret `RELEASE_PLEASE_TOKEN`. The workflow uses it when present (`secrets.RELEASE_PLEASE_TOKEN || github.token`).

## Try the build locally

```sh
go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean --skip=sign
```

Output goes to `dist/`.

## Verifying a release

```sh
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/sergiught/jira-refinery/\.github/workflows/release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
sha256sum --ignore-missing -c checksums.txt
```
