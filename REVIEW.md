# Review guide

The AI reviewer reads this file. Keep it short and specific to this project.

## Blockers (must fix before merge)

- Bugs: wrong results, crashes, unhandled errors, races, goroutine leaks.
- Security: secrets in code, injection, unchecked input at trust boundaries.
- Missing tests for new behavior or bug fixes.
- Behavior changes in `agent/` that contradict `requirements/`, or that leave
  the matching requirement out of date.
- Spec latitude resolved during implementation without a record in `changes/`.
- Breaking changes to the public `agent` API that the PR doesn't call out.
- Hand edits to the version in `agent/version.go`, `CHANGELOG.md` or
  `.release-please-manifest.json`: release-please owns them.
- New direct dependencies without a justification (E3.2).

## Worth mentioning (not blocking)

- Naming, readability, simpler alternatives.
- Docs or comments that no longer match the code.
- Requirement IDs (S2.x, S6.x, ...) missing from the PR description.

## Ignore

- Formatting and anything `make lint` already enforces.
- Existing files in `changes/`: they are immutable history.
