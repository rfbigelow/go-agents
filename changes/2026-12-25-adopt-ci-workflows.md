# Change Request: Adopt Shared CI Workflows

**Date:** 2026-12-25
**Status:** Accepted

## Ask

Use the reusable workflows in `rfbigelow/ci-workflows` so that CI works the
same way here as in the developer's other projects.

## Analysis

The shared CI workflow only calls `make setup lint test build`, so the project
needs a Makefile. This reverses the earlier decision in P5.3 and
CONTRIBUTING.md to have no task runner. The Makefile only wraps the same Go
commands, so the standard toolchain remains the actual build system.

Consequences:

1. Tests now run with the race detector (`go test -race`).
2. Pull requests get an advisory AI review against `REVIEW.md`, which needs a
   `CLAUDE_CODE_OAUTH_TOKEN` repository secret.
3. PR titles must be Conventional Commits. This prepares for deriving versions
   from commits.
4. The required status check `build` is replaced by `ci / ci`, `version` and
   `pr-title / check`.

Releases are unchanged here: `Version` is still bumped by hand and checked in
CI. Moving to release-please, and dropping branch pre-releases, is a separate
change.

## PEGS Impact

- **P5.3 (Go Standard Toolchain):** allows a Makefile as a thin wrapper.
- **P5.5 (GitHub Actions):** records the shared workflows, PR title check, AI
  review and its credential.
- No other requirements change.
