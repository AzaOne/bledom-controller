#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"

unformatted=$(gofmt -l cmd internal)
if [[ -n "$unformatted" ]]; then
  printf 'Go files need formatting:\n%s\n' "$unformatted" >&2
  exit 1
fi

go mod verify
go run ./internal/server/webassets/cmd/syncweb
go vet ./...
CGO_ENABLED=1 go test -race ./...

version=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
commit=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)
mkdir -p build
for arch in amd64 arm64; do
  printf 'Building bledom-controller for linux/%s\n' "$arch"
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X 'main.version=$version' -X 'main.commit=$commit' -X 'main.date=$date_utc'" \
    -o "build/bledom-controller-linux-$arch" ./cmd/agent
done
