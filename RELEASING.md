# Releasing

Releases are automated by [release-please](https://github.com/googleapis/release-please) and [GoReleaser](https://goreleaser.com), both run by `.github/workflows/release.yaml`.

## One-time repository setup

1. Settings > Actions > General: enable "Allow GitHub Actions to create and approve pull requests". Without it release-please cannot open the release PR with `GITHUB_TOKEN`.
2. Settings > Code security: enable "Private vulnerability reporting", which `SECURITY.md` and the issue templates link to.
3. Leave release immutability off: GoReleaser uploads assets to the release that release-please already created.

## How a release happens

1. Conventional commits land on `main`.
2. release-please opens (and keeps updated) a `release: vX.Y.Z` pull request with the version bump and changelog.
3. Merging that PR creates the tag and the GitHub release. In the same workflow run, GoReleaser builds the `refinery` binary for linux and darwin (amd64 and arm64) and attaches the four plain binaries to that release. Alongside the binaries it publishes the checksums, their signature and SBOMs (below). No packages are published yet.

## What a release contains

- The four plain binaries: `refinery_Linux_x86_64`, `refinery_Linux_arm64`, `refinery_Darwin_x86_64`, `refinery_Darwin_arm64`.
- `checksums.txt`: SHA-256 of every binary.
- `checksums.txt.cosign.bundle`: keyless cosign signature of `checksums.txt` (Sigstore, signed by the release workflow's identity).
- `refinery_<version>_<os>_<arch>.sbom.json` (`{{ .Binary }}_{{ .Version }}_{{ .Os }}_{{ .Arch }}.sbom.json`, e.g. `refinery_0.1.0_linux_amd64.sbom.json`): a Syft SBOM per binary.
- A GitHub build-provenance attestation for every binary, listed in `checksums.txt`.

The README tells users how to verify a download against these.

## Before merging the release PR

By default the workflow uses only `GITHUB_TOKEN`, and pull requests created with it do not trigger other workflows, so CI does not run on the release PR. Run `make lint test audit` locally before merging.

Optional: to get CI on release PRs, create a fine-grained personal access token with contents and pull-requests read/write on this repository and store it as the repository secret `RELEASE_PLEASE_TOKEN`. The workflow uses it when present (`secrets.RELEASE_PLEASE_TOKEN || github.token`).

## Try the build locally

```sh
go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean
```

Output goes to `dist/`.
