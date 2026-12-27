# Changelog

The changes an operator would notice, release by release. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.0.7] - 2026-12-27

### Changed

- A replacement that fails, or does not run in time, ends the moves of its namespace, not the whole run. The run still exits with 1.

### Fixed

- Reads the nodes and the group again right before each stop: a run that waited minutes for a replacement could stop an allocation that its rules had come to leave alone, such as one of a job opted out in the meantime.
- A job or a deployment that cannot be read no longer ends the run for every other job. The run still exits with 1.

## [0.0.6] - 2026-12-26

### Changed

- The code is under the MIT license. Releases up to 0.0.5 stay under Apache 2.0.

## [0.0.5] - 2026-12-20

### Fixed

- Spreads uneven groups such as 2-2-0 on three nodes when a node returns, and no longer counts ineligible nodes running allocations as targets that can take more.
- Guards same-evaluation placements that share a `CreateIndex` against unnecessary restarts, ignores changes on nodes that are already full, and breaks tie picks by allocation ID.
- Clamps a zero `X-Nomad-Index` to 1 in blocking queries so waiting on a replacement cannot spin without blocking.
- Ignores `NOMAD_NAMESPACE` on the Nomad API client and rejects an empty `-namespace` flag.
- Disables automatic restarts and reschedules in `deploy/nomad-descheduler.nomad.hcl` so a failed run waits for the next periodic tick.

## [0.0.4] - 2026-12-16

### Changed

- Nothing that an operator would notice: the code is reorganised, and runs as before.

## [0.0.3] - 2026-12-16

### Changed

- The job of `deploy/` runs in a namespace of its own, `nomad-descheduler`: Nomad gives the policy to any job of its name in its namespace, and in `default` that was anyone who could submit a job there. Create the namespace, attach the policy there, and stop the job in `default`.
- The namespaces take turns in the moves of a run, so that the jobs of one cannot take every move from the others.

## [0.0.2] - 2026-12-16

### Fixed

- Leaves alone the groups with a sticky ephemeral disk: Nomad places their replacement back on the same node, so a move only restarted them.

## [0.0.1] - 2026-12-16

### Added

- Spreads the allocations of a service group that share a node when another node could run one: it stops one allocation per group and run, and lets Nomad place it again. It runs as a dry run by default.
- A periodic job, and the ACL policy, that run it on Nomad with its workload identity.
- `-version`, which prints the version the binary was built from.
- Linux binaries for AMD64 and ARM64, with their checksums, on each release.

[Unreleased]: https://github.com/pbd916/nomad-descheduler/compare/v0.0.7...HEAD
[0.0.7]: https://github.com/pbd916/nomad-descheduler/compare/v0.0.6...v0.0.7
[0.0.6]: https://github.com/pbd916/nomad-descheduler/compare/v0.0.5...v0.0.6
[0.0.5]: https://github.com/pbd916/nomad-descheduler/compare/v0.0.4...v0.0.5
[0.0.4]: https://github.com/pbd916/nomad-descheduler/compare/v0.0.3...v0.0.4
[0.0.3]: https://github.com/pbd916/nomad-descheduler/compare/v0.0.2...v0.0.3
[0.0.2]: https://github.com/pbd916/nomad-descheduler/compare/v0.0.1...v0.0.2
[0.0.1]: https://github.com/pbd916/nomad-descheduler/releases/tag/v0.0.1
