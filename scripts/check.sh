#!/usr/bin/env bash
# The gate: format, vet, build, test. Same script in CI.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin"

echo "== gofmt"
bad="$(gofmt -l .)"
if [ -n "$bad" ]; then echo "gofmt needed on:"; echo "$bad"; exit 1; fi
echo "== go vet"
go vet ./...
echo "== go build"
mkdir -p output
go build -o output/droidyard ./cmd/droidyard 2>/dev/null || echo "(no cmd/droidyard yet, skipping binary build)"
go build ./...
echo "== go test"
go test -race ./...
echo "OK"
