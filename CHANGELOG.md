# Changelog

The changes an operator would notice, release by release. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Spreads the allocations of a service group that share a node when another node could run one: it stops one allocation per group and run, and lets Nomad place it again. Dry-run by default.
- A periodic job, and the ACL policy, that run it on Nomad with its workload identity.
- `-version`, which prints the version the binary was built from.
- Linux binaries for amd64 and arm64, with their checksums, on each release.
