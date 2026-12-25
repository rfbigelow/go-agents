# Contributing

This is a personal project built to practice the
[PEGS](requirements/README.md) requirements method. The repository is public for
reference and learning, but **it is not open to outside contributions at this
time** — unsolicited pull requests and issues may be closed without review.

The rest of this document records the development workflow for the maintainer.

## Prerequisites

- Go 1.26 or later (the module's `go` directive; CI pins to it via
  `go-version-file: go.mod`).

## Local checks

CI runs the project's Makefile targets through the shared workflows in
[ci-workflows](https://github.com/rfbigelow/ci-workflows). The targets are thin
wrappers around the standard Go toolchain (see requirement P5.3); run them
locally before pushing:

```sh
make setup lint test build
```

| Target  | Runs                                     |
|---------|------------------------------------------|
| `setup` | `go mod download`                        |
| `lint`  | `gofmt -l .` (must be empty), `go vet ./...` |
| `test`  | `go test -race ./...`                    |
| `build` | `go build ./...`                         |

Two more checks run only in CI: a PR title check and an AI review against
[REVIEW.md](REVIEW.md). The AI review is advisory and doesn't block merging.

If `make lint` reports unformatted files, format them in place:

```sh
gofmt -w .
```

## Pull request workflow

`main` is a protected branch: direct pushes are rejected (including for
admins), so every change — including the maintainer's own — goes through a
pull request.

```sh
git checkout -b my-change
# ...make changes, commit...
git push -u origin my-change
gh pr create --fill --title "feat: add my change"
gh pr merge --auto --squash   # merges automatically once CI is green
```

PR titles must be [Conventional Commits](https://www.conventionalcommits.org),
such as `feat: ...`, `fix: ...` or `docs: ...`, with `!` before the colon for
breaking changes. The title becomes the squash commit's subject, which decides
the next version (see "Releases and versioning" below).

### Branch protection rules on `main`

- A pull request is required for every change.
- The CI checks `ci / ci` and `pr-title / check` must pass before merging,
  and the branch must be up to date with `main` first.
- No approving review is required — the maintainer may merge their own PR once
  CI is green.
- Force-pushes and branch deletion are blocked.

## Releases and versioning

The module follows [semantic versioning](https://semver.org). Releases are
automated with [release-please](https://github.com/googleapis/release-please),
through the shared release workflow in
[ci-workflows](https://github.com/rfbigelow/ci-workflows#releases). The next
version comes from the commit subjects on `main` since the last release:

| Commit subject                | In changelog | Before 1.0 | From 1.0 |
|-------------------------------|--------------|------------|----------|
| `feat!:`, `fix!:`, ...        | yes          | minor      | major    |
| `feat:`                       | yes          | minor      | minor    |
| `fix:`                        | yes          | patch      | patch    |
| `docs:`, `chore:`, `ci:`, ... | no           | none       | none     |

### Cutting a release

1. Merge changes as usual. A `feat:` or `fix:` opens or updates the release PR,
   which bumps `Version` in `agent/version.go`, `.release-please-manifest.json`
   and `CHANGELOG.md`.
2. When ready to release, merge the release PR once its checks pass. The
   release workflow tags the squash commit (e.g. `v0.6.0`) and publishes a
   GitHub Release with the changelog entry as its notes.

### Rules and caveats

- Never edit the version or create version tags by hand. `Version` always
  matches the git tag and Go module version exactly (leading `v`).
- Tags served by the Go module proxy are cached forever. Never delete and
  re-create a tag; ship a new patch version instead.
- Pre-releases are not supported. To try unreleased changes from another
  module, use `go get github.com/rfbigelow/go-agents@<commit>`.

## Requirements

This project follows the PEGS method; see
[requirements/](requirements/README.md) for the full specification. Changes to
behavior should keep the requirements in sync.
