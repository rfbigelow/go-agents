# Standard CI contract: setup, lint, test, build.
# CI only runs `make setup lint test build`. Keep tool choices here, not in CI.

.PHONY: setup lint test build

setup:
	go mod download

lint:
	@unformatted="$$(gofmt -l .)"; \
	  if [ -n "$$unformatted" ]; then echo "gofmt needed:" >&2; echo "$$unformatted" >&2; exit 1; fi
	go vet ./...

test:
	go test -race ./...

# This is a library: compile everything, including examples, but keep no output.
build:
	go build ./...
