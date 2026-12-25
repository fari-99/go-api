# Production image of the task commands (cmd/tasks/commands.go <command>).
# Build from the repo root:
#   docker build -f cmd/tasks/Dockerfile -t go-api-tasks .
#   docker run --env-file prod.env go-api-tasks handler-file-management-event

# BUILDER: has the source and the Go toolchain, never shipped
FROM golang:1.27 AS builder

WORKDIR /src
COPY . .
# vendor/ is used automatically when present
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/commands ./cmd/tasks

# RUNTIME: only the binary and what it needs. ffmpeg/ffprobe are for media_transcode jobs.
FROM debian:trixie-slim

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates tzdata ffmpeg && \
    rm -rf /var/lib/apt/lists/* && \
    useradd --system --uid 10001 --no-create-home --shell /usr/sbin/nologin app && \
    install -d -o app /data/storages

ENV APP_NAME=go-api

WORKDIR /app
COPY --from=builder /out/commands /app/commands
# read relative to the working directory, see modules/configs/permissions.go
COPY modules/configs/rbac_model.conf /app/modules/configs/rbac_model.conf

# a mounted /data/storages must be writable by uid 10001
USER app

# config comes from the container env (--env-file / environment), .env is not in the image
ENTRYPOINT ["/app/commands"]
CMD ["--help"]
