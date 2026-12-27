# Contributing

Issues and pull requests are welcome. A report of a cluster where `nomad-descheduler` moved the wrong allocation, or none, helps as much as code: the bug form asks for what it needs, above all the log of the run.

By taking part, you agree to the [code of conduct](CODE_OF_CONDUCT.md). Report a vulnerability privately, as [SECURITY.md](SECURITY.md) says, not in an issue.

## Setup

- Go, at the version in [`go.mod`](go.mod). Go 1.21 or later downloads it by itself.
- [Task](https://taskfile.dev/installation/), which runs the checks: `go install github.com/go-task/task/v3/cmd/task@latest`, or your package manager. Without it, run the commands of [`Taskfile.yml`](Taskfile.yml) by hand.
- For the end-to-end test, a Nomad binary at the version in [`e2e/Dockerfile`](e2e/Dockerfile), from [releases.hashicorp.com](https://releases.hashicorp.com/nomad/).

## Before opening a pull request

```sh
task check                          # gofmt, go vet, staticcheck, unit tests, govulncheck
NOMAD_BIN=/path/to/nomad task e2e   # when what it moves, or how, changes
```

CI runs both on every pull request. On Linux, `task e2e` asks for `sudo`: Nomad clients need root there. CI also fails when coverage falls below the badge in the README: new code comes with its tests.

A change to what it moves keeps the [rules of the code](AGENTS.md#rules-of-the-code), which hold for people as well as agents. A new reason to leave a group alone gets its log line, a case in `TestDecide`, and its line in the README's "How it decides".

## Commits and pull requests

- [Conventional Commits](https://www.conventionalcommits.org/): `type(scope): subject`, lower case, imperative, as `git log` shows.
- One concern per commit: code, its tests, and the documentation that follows are separate commits, in that order.
- A pull request says what changes, why, and how it was checked. When an operator would notice the change, it dates its own release in [CHANGELOG.md](CHANGELOG.md): its lines go under the new version, `## [x.y.z] - YYYY-MM-DD`.
- A push straight to `main` adds its line, if any, to the last release, without a new version. "Unreleased" stays empty.
- Pull requests are merged with rebase, so that each commit lands as it is.

## Releasing

1. Merge the pull request that dates the new version in `CHANGELOG.md`.
2. Tag the last commit of `main` and push the tag: `git tag v0.1.0 && git push origin v0.1.0`.

The [release workflow](.github/workflows/release.yml) builds the Linux binaries for AMD64 and ARM64, writes their `SHA256SUMS`, and publishes the release. A binary's `-version` prints its tag.
