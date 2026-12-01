# --- Stage 1: Build ---
FROM --platform=$BUILDPLATFORM golang:1.25.1-trixie AS builder

RUN apt-get update && apt-get install -y git

WORKDIR /app

ARG TARGETOS
ARG TARGETARCH

COPY go.mod go.sum ./

# Try to copy pre-built binaries if they exist in the build directory.
# This is used by the GitHub Actions workflow to speed up image creation.
# We use a wildcard to avoid failure if the build directory is empty.
COPY build/bledom-controller-${TARGETOS}-${TARGETARCH}* /app/build/

RUN --mount=type=cache,target=/go/pkg/mod \
    if [ -f /app/build/bledom-controller-${TARGETOS}-${TARGETARCH} ]; then \
        echo "Pre-built binary found for ${TARGETOS}/${TARGETARCH}, skipping cache-heavy steps"; \
    else \
        go mod download; \
    fi

COPY . .

# Use cache mounts for the go build cache and module cache.
# This makes subsequent builds significantly faster.
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    if [ -f /app/build/bledom-controller-${TARGETOS}-${TARGETARCH} ]; then \
        echo "Using pre-built binary for ${TARGETOS}/${TARGETARCH}"; \
        cp /app/build/bledom-controller-${TARGETOS}-${TARGETARCH} /app/bledom-controller; \
        chmod 0755 /app/bledom-controller; \
    else \
        echo "Building from source..."; \
        go run ./internal/server/webassets/cmd/syncweb && \
        VERSION=$(git describe --tags --match '[0-9]*.[0-9]*.[0-9]*' --long --always --dirty 2>/dev/null || echo dev) && \
        CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
        -ldflags="-s -w -X 'bledom-controller/internal/version.description=${VERSION}'" \
        -o /app/bledom-controller \
        ./cmd/agent/main.go && \
        chmod 0755 /app/bledom-controller; \
    fi

# --- Stage 2: Runtime Assets ---
FROM alpine:3.22 AS runtime-assets

RUN apk add --no-cache ca-certificates

# --- Stage 3: Final Image ---
FROM scratch

# MQTT over TLS and similar outbound connections need a CA bundle.
COPY --from=runtime-assets /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

WORKDIR /app

ENV DBUS_SYSTEM_BUS_ADDRESS=unix:path=/var/run/dbus/system_bus_socket

COPY --from=builder /app/bledom-controller /app/bledom-controller

COPY ./patterns ./patterns

EXPOSE 8080

ENTRYPOINT ["/app/bledom-controller"]
