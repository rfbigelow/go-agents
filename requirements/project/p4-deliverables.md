# P4: Tasks and Deliverables

## Deliverables

### P4.1: go-agents Library

**Description:** A Go module providing the Agent, Completer, and Tool Registry
components (S1.1–S1.4) with the functionality described in S2.
**Audience:** Agent application developers (G7.2).
**Acceptance:** All functional requirements in S2 are implemented and verified
per S6.

### P4.2: Unit Tests

**Description:** Full unit test coverage for the library. Tests verify all
functional requirements and serve as executable documentation of expected
behavior.
**Audience:** Library developers and contributors.
**Acceptance:** All tests pass. Coverage meets the project's standard (target:
comprehensive coverage of all public API paths and error conditions).

### P4.3: Documentation

**Description:** Go package documentation (godoc) for all public types,
functions, and interfaces. Sufficient for a developer to use the library
without reading the source.
**Audience:** Agent application developers (G7.2).
**Acceptance:** All exported symbols have doc comments. Package-level
documentation provides orientation and usage examples.

### P4.4: Example Applications

**Description:** Working agent applications that use the library to
demonstrate its capabilities and validate its API through real use
(dog-fooding). Serve as both tests of the library's ergonomics and
references for consumers. At minimum: one example exercising the core
agent loop with tool use (M6), and a separate example exercising
tool-level human approval (M3).
**Audience:** Library developers, potential future users.
**Acceptance:** Each example runs end-to-end against the live Anthropic
API and demonstrates idiomatic usage of the capability it targets.

### P4.5: Versioned Releases

**Description:** Tagged semantic versions of the module, published as GitHub
Releases with a changelog. Versions are derived from the Conventional Commit
subjects on `main`. An automated release pull request carries the next version,
including the `Version` constant in `agent/version.go`; merging it cuts the
release. All releases are stable and cut from `main`. The process is documented
in CONTRIBUTING.md ("Releases and versioning").
**Audience:** Library consumers resolving the module through the Go module
system.
**Acceptance:** A merge to `main` of a feature or fix opens or updates a
release pull request with the next version; merging that pull request yields a
matching `Version`, git tag, `CHANGELOG.md` entry and GitHub Release; other
merges create no release.

## Major Tasks

- Design and implement core abstractions (Agent, Completer, Tool interface)
- Implement agent loop with streaming
- Implement tool registration and dispatch
- Add progressive capabilities (HITL, extended thinking, deterministic logic,
  sub-agent composition, prompt caching)
- Build example application
- Write unit tests for each component as it is developed
- Write package documentation
