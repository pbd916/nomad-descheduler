# nomad-descheduler

[![CI](https://img.shields.io/github/actions/workflow/status/pbd916/nomad-descheduler/ci.yml?branch=main&label=CI&style=flat-square)](https://github.com/pbd916/nomad-descheduler/actions/workflows/ci.yml)
![Go 1.27.5](https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go&logoColor=white&style=flat-square)
![Coverage 99%](https://img.shields.io/badge/coverage-99%25-brightgreen?style=flat-square)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue?style=flat-square)](LICENSE)

Nomad places an allocation once. When a node fails, Nomad moves its allocations to the nodes that are left. When the node comes back, or a new one joins, nothing moves them out again. A service that ran one instance per node on three nodes can keep two of its instances on one node for as long as they run, and lose both if that node fails.

`nomad-descheduler` finds the service groups that run more than one allocation on a node while another node could take one. It stops one allocation per group and lets Nomad's scheduler place it again. It runs once and exits; a periodic job runs it again. By default it only logs what it would do.

## How it decides

A run lists the nodes and the live allocations of service jobs. For each task group that runs more than one allocation on a node, it reads the job and its latest deployment, and leaves the group alone when:

- the job is stopped or gone, or `nomad-descheduler.skip = "true"` is in the meta of the job or of the group;
- the group mounts volumes, host or CSI, or has a sticky ephemeral disk, which tie its allocations to their nodes;
- a deployment of the job is under way;
- the group runs fewer or more allocations than its count, or one of them is not running, is unhealthy, or is younger than `-min-age`;
- the node it would move one from is ineligible or draining, which is its operator's business;
- no eligible node can run the group, or the group is already as even as the eligible nodes allow: 4 allocations on 3 nodes leave 2 on one of them;
- Nomad itself placed one of the group's newest allocations on a node that already ran one, and no node with room to take one has changed since. Nomad had no better node then, so stopping an allocation again would only restart it.

A node could take a group when it is ready, eligible and not draining, is in the job's node pool and datacenters, and has every driver the group uses. Constraints, affinities, spreads and free resources are the scheduler's call, and are not checked. A move that the scheduler undoes is not repeated: the last rule above stops it.

Otherwise the run plans to stop the newest allocation on the node that runs the most. It moves the most stacked groups first, up to `-max-moves` per run, and one allocation per group per run: the next run sees where Nomad put it. The namespaces take turns, so that the jobs of one cannot take every move of a run.

A run can last several minutes, so it reads the nodes and the group again right before it stops an allocation, and leaves the group alone if a rule above now says so. A group whose job or deployment cannot be read is left alone too: the run goes on with the others, then exits with code 1.

## How it moves an allocation

It stops the allocation, as `nomad alloc stop` does, and Nomad places a replacement. Nomad's scheduler already scores down the nodes that run allocations of the same job, so the replacement usually goes to a node that runs fewer. The run then waits for the replacement to run, up to `-timeout`, before the next move. A replacement that fails, or does not run in time, ends the moves of its namespace: the run goes on with the other namespaces, then exits with code 1. Any other error of Nomad while it moves allocations ends the run at once. If Nomad puts the replacement back on the same node, the run logs a warning.

It keeps no state between runs, marks no node ineligible, and changes no job.

## Running it

Take a Linux binary, AMD64 or ARM64, from a [release](https://github.com/pbd916/nomad-descheduler/releases), and check it against the release's `SHA256SUMS`. Or build it from a clone, with Go 1.27.5 or later:

```sh
go build ./cmd/nomad-descheduler
./nomad-descheduler                  # logs what it would do
./nomad-descheduler -dry-run=false   # does it
```

It reaches Nomad as the `nomad` CLI does, through `NOMAD_ADDR`, `NOMAD_TOKEN`, `NOMAD_REGION` and the `NOMAD_CACERT` family of variables. CI tests it against the Nomad release in [`e2e/Dockerfile`](e2e/Dockerfile), which Dependabot keeps current.

| Flag | Default | |
|---|---|---|
| `-dry-run` | `true` | Log the moves without stopping anything. |
| `-max-moves` | `5` | Most allocations to stop in one run. |
| `-min-age` | `15m` | Leave a group alone until all its allocations are this old. |
| `-timeout` | `5m` | How long a replacement may take to run. |
| `-namespace` | `*` | Namespace to look in, or `*` for all of them. `NOMAD_NAMESPACE` does not apply: Nomad sets it in every task, to the task's own namespace. |
| `-version` | | Print the version and exit. |

It exits with 0 after a run, 1 when a run fails, and 2 on a wrong flag.

## Running it on Nomad

[`deploy/nomad-descheduler.nomad.hcl`](deploy/nomad-descheduler.nomad.hcl) runs it every ten minutes, as a dry run until you change its argument. It reaches Nomad through the Task API socket with its workload identity, so it needs no token. Attach [the policy it needs](deploy/policy.hcl) to the job, then run the job:

```sh
nomad namespace apply nomad-descheduler
nomad acl policy apply -namespace nomad-descheduler -job nomad-descheduler \
  nomad-descheduler deploy/policy.hcl
nomad job run deploy/nomad-descheduler.nomad.hcl
```

The policy reads nodes, jobs and allocations in every namespace, and holds `alloc-lifecycle`, which stopping an allocation needs. Nomad gives it to any job named `nomad-descheduler` in the `nomad-descheduler` namespace, so let only the operators submit jobs there. The job expects the binary on its clients, at `/usr/local/bin/nomad-descheduler`.

## Development

```sh
task check                          # gofmt, go vet, staticcheck, unit tests, govulncheck
NOMAD_BIN=/path/to/nomad task e2e   # the end-to-end test
```

[CONTRIBUTING.md](CONTRIBUTING.md) says what to install, and how a change gets in. The end-to-end test starts a Nomad server and three clients on 127.0.0.1, with ACLs on, and runs the descheduler with the token of [`deploy/policy.hcl`](deploy/policy.hcl). It plays the case the tool is for: three allocations on one node, two nodes join, and two runs spread them, one move each. The workload is the test binary itself, run by the `raw_exec` driver. Nomad clients need root on Linux, so CI and `task e2e` build the test binary and run it with `sudo`.

## License

[MIT](LICENSE).
