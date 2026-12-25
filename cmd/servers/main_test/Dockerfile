# Image of the test server. Its routes have no login: never expose it publicly.
# Build from the repo root:
#   docker build -f cmd/servers/main_test/Dockerfile -t go-api-test .

# BUILDER: has the source and the Go toolchain, never shipped
FROM golang:1.27 AS builder

WORKDIR /src
COPY . .
# vendor/ is used automatically when present
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/servers/main_test

# RUNTIME: only the binary and the files it reads
FROM debian:trixie-slim

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates tzdata && \
    rm -rf /var/lib/apt/lists/* && \
    useradd --system --uid 10001 --no-create-home --shell /usr/sbin/nologin app && \
    install -d -o app /data/storages

ENV APP_NAME=go-api

WORKDIR /app
COPY --from=builder /out/server /app/server
# read relative to the working directory, see modules/configs/permissions.go
COPY modules/configs/rbac_model.conf /app/modules/configs/rbac_model.conf

# a mounted /data/storages must be writable by uid 10001
USER app

EXPOSE 8080

# config comes from the container env (--env-file / environment), .env is not in the image
CMD ["/app/server"]
