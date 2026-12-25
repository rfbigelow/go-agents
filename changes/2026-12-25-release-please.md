# Change Request: Automate Releases with release-please

**Date:** 2026-12-25
**Status:** Accepted

## Ask

Move releases to the shared release workflow in `rfbigelow/ci-workflows`, and
drop pre-releases from branches, which are no longer needed.

## Analysis

Until now, each release-worthy PR bumped `agent.Version` by hand and CI tagged
the merge. release-please instead derives the version from Conventional Commit
subjects, which the PR title check already enforces, and collects changes in a
release PR. Merging that PR cuts the release.

Consequences:

1. `agent.Version` remains, and still matches the tag exactly, but
   release-please updates it. The generic updater is used, with a marker
   comment, because the built-in Go one doesn't accept a leading `v`.
2. Pre-releases (`-rc.N`) are gone. Consumers can use a commit pseudo-version.
3. The CI version check is removed: nobody bumps the version by hand.
4. Tests run on the release PR rather than again just before tagging. The
   branch must be up to date with `main` to merge, so the tested code is the
   released code. `always-update` keeps the release PR current with `main`.
5. A `CHANGELOG.md` is kept from the next release onwards. History continues
   from `v0.5.0`.
6. Releases carry no built files, because this is a library.

This supersedes the release process in `2026-07-03-semantic-versioning.md`.

## PEGS Impact

- **P4.5 (Versioned Releases):** new source of versions and release flow;
  pre-releases removed.
- **P5.5 (GitHub Actions):** records release-please and the GitHub App
  credential.
- No other requirements change.
