# the parent folder may have a go.work that doesn't include this module
export GOWORK := "off"

postgres_image := env("RIVERCLI_TEST_POSTGRES_IMAGE", "postgres:18")
golangci_lint := "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0"

build:
	go build -o ./bin/rivercli ./cmd/rivercli

lint:
	go mod tidy -diff
	go run {{golangci_lint}} run ./...

fmt:
	go run {{golangci_lint}} fmt ./...

# Run every test against a throwaway Postgres container
test *args:
	#!/usr/bin/env bash
	set -euo pipefail
	container=$(docker run --rm -d -e POSTGRES_PASSWORD=postgres --tmpfs /var/lib/postgresql -p 127.0.0.1::5432 '{{postgres_image}}')
	trap 'docker rm -f "$container" >/dev/null' EXIT
	port=$(docker port "$container" 5432/tcp | cut -d: -f2)
	until docker exec "$container" pg_isready -q -h 127.0.0.1 -U postgres; do sleep 0.2; done
	export RIVERCLI_TEST_DATABASE_URL="postgres://postgres:postgres@127.0.0.1:$port/postgres?sslmode=disable"
	go test -race -count=1 {{args}} ./...

# The same tests against the newest River; go.mod holds the oldest one supported
test-latest-river:
	#!/usr/bin/env bash
	set -euo pipefail
	dir=$(mktemp -d)
	trap 'rm -rf "$dir"' EXIT
	cp go.mod go.sum "$dir"
	go get -modfile="$dir/go.mod" github.com/riverqueue/river@latest github.com/riverqueue/river/riverdriver/riverpgxv5@latest github.com/riverqueue/river/rivertype@latest
	just test -modfile="$dir/go.mod"

check: lint build test test-latest-river
