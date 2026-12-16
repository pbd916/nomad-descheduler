# Security

## Reporting a vulnerability

Please report it privately, not in a public issue: through a [private security advisory](https://github.com/pbd916/nomad-descheduler/security/advisories/new), or the contact in [`security.txt`](https://clementbernet.com/.well-known/security.txt). You should get an answer within a week.

## Supported versions

The latest release. A fix ships in a new release.

## What it is trusted with

`nomad-descheduler` runs with a token that reads the nodes, jobs and allocations of every namespace, and can stop any allocation: [`deploy/policy.hcl`](deploy/policy.hcl). In scope: a way to make it stop an allocation that its rules leave alone, to act beyond that policy, or to expose its token. Out of scope: what anyone who holds that token can do anyway. Whoever can submit a job in its namespace can take its identity, and so its token: [`deploy/`](deploy/nomad-descheduler.nomad.hcl) runs it in a namespace of its own, for the operators alone.

## What is checked

- `govulncheck` on every push and every Monday, against the Go release in `go.mod` and every dependency.
- Dependabot every week, for the Go modules, the actions and the Nomad release of the end-to-end test. The Nomad API client follows that release by hand.
- Actions pinned to a commit SHA, each job with only the permissions it needs.
- Release binaries built by CI from their tag, with their `SHA256SUMS`.
