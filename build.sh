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

version=$(git describe --tags --match '[0-9]*.[0-9]*.[0-9]*' --long --always --dirty 2>/dev/null || echo dev)
mkdir -p build
for arch in amd64 arm64; do
  printf 'Building bledom-controller for linux/%s\n' "$arch"
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X 'bledom-controller/internal/version.description=$version'" \
    -o "build/bledom-controller-linux-$arch" ./cmd/agent
done
