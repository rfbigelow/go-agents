# go-agents

A Go agent-harness library. Public surface is the single
`github.com/rfbigelow/go-agents/agent` package.

## Before every commit

Run the same Makefile targets CI runs (see CONTRIBUTING.md); CI will
reject a push that fails any of them:

```sh
make setup lint test build   # fix formatting with gofmt -w .
```

The gofmt check in `make lint` is the one that is easy to forget:
hand-aligned comment columns and trailing blank lines both fail it.

## Workflow conventions

- **Spec first (PEGS).** Requirements in `requirements/` are the source
  of truth; behavior changes keep them in sync. Requirement IDs (S2.x,
  S6.x, …) go in commit messages and PR bodies. Decisions made during
  implementation that resolve spec latitude are recorded in `changes/`
  (see existing files there for the format) with matching spec edits in
  the same PR.
- **Everything merges via PR** — `main` is protected, including for the
  maintainer. `gh pr merge --auto --squash` once CI is green.
- **PR titles are Conventional Commits** (`feat: ...`, `fix: ...`,
  `docs: ...`; `!` for breaking changes). CI checks them, and the squash
  merge must use the title as the commit subject.
- **Versioning.** release-please derives versions from commit subjects and
  keeps a release PR open; merging it cuts the release. Never edit
  `agent/version.go`, `CHANGELOG.md` or `.release-please-manifest.json` by
  hand, and never create tags by hand. Keep the `x-release-please-version`
  marker on the `Version` line.
- **Verification.** For library changes, also verify through the public
  package boundary using the `verify` skill (standalone consumer module),
  not just `go test`.
