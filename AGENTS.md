# Instructions for coding agents

`nomad-descheduler` spreads the allocations of a Nomad service group that share a node when other nodes could run them. Read "How it decides" in the [README](README.md) before changing what it moves.

## When implementing

- **Security is non-negotiable.** Treat every input, boundary, token, TLS setting, Nomad API response, namespace isolation rule, dependency, flag and workflow permission as hostile: fail closed, enforce least privilege, avoid implicit trust, and cover security invariants with tests before finishing. Never relax a check, a permission or a workflow boundary to make a change pass.
- **Keep a running list of taste and design decisions.** Non-negotiable on every implementation task: while implementing, keep a running list of the taste and design decisions you run into that were not in the user's prompt, and output them at the end alongside the other options you considered for each one.

## Commits

- **Conventional Commits:** `type(scope): subject`, lower case, imperative. Types: `feat`, `fix`, `docs`, `ci`, `build`, `refactor`, `test`, `chore`. A body when the reason is not obvious from the diff.
- **One concern per commit.** Code, its tests, and the documentation that follows are separate commits, in that order.
- **No AI attribution.** No `Co-Authored-By` trailer, no "Generated with" line, in commits or pull requests.

## Before committing

```sh
task check                          # gofmt, go vet, staticcheck, unit tests, govulncheck
NOMAD_BIN=/path/to/nomad task e2e   # when what it moves, or how, changes
```

Without Task, run the commands of `Taskfile.yml`. `task check` runs the race detector everywhere but on Windows, where it needs cgo. Say what you could not run.

## Rules of the code

- **Stateless.** A run reads the cluster, acts, and exits. No state file, no Nomad variable: what a run needs, the cluster tells it.
- **The scheduler places.** The descheduler stops an allocation and lets Nomad place it again. It never marks a node ineligible and never changes a job.
- **Every group left alone is logged with its reason.** A new rule gets its reason, a case in `TestDecide`, and its line in the README's "How it decides".
- **Dry-run by default.**
- **The Nomad API client has no tags.** It is pinned to the commit of a Nomad release, and Dependabot ignores it. Bump it with the Nomad version in `e2e/Dockerfile`: `go get github.com/hashicorp/nomad/api@<release commit>`.
- **The README's badges are static.** CI fails when the Go badge is not the version in `go.mod`, or when coverage falls below the coverage badge. New code comes with its tests; raise the badge when coverage rises.
- **YAML files start with `---`.** Actions are pinned to a commit SHA, with the version in a trailing comment.
- **Comments explain why,** not what.
