# 🖥️ Entry Points (Cmd)

This directory contains the main application entry points, including HTTP servers, task runners, and CLI commands.

## 📁 Command Overview

### 🌐 Servers (`servers/`)
- **Main Server**: The primary HTTP server entry point in `cmd/servers/main/main.go`.
- **Server Tests**: Integrated tests for server initialization and routing in `main_test`.

### ⚡ Tasks (`tasks/`)
- **Background Workers**: Entry points for background task processing (e.g., consumer for message queues).
- **Scheduled Jobs**: Commands intended to be run by a scheduler (like cron).

---

## 🛠️ Running the Commands
To run the main server:
```bash
go run cmd/servers/main/main.go
```

To run a specific background task:
```bash
go run ./cmd/tasks <command>

# example: the file management queue consumer
go run ./cmd/tasks handler-file-management-event

# list all commands
go run ./cmd/tasks --help
```

## 🐳 Docker images
Build from the repo root. Each image holds only the compiled binary and the files it reads at runtime (no source, Go toolchain, git or `.env`) and runs as a non-root user (uid 10001).

```bash
docker build -f cmd/servers/main/Dockerfile -t go-api .
docker build -f cmd/tasks/Dockerfile -t go-api-tasks .
docker build -f cmd/servers/main_test/Dockerfile -t go-api-test .   # routes without login, never expose it

docker run --env-file prod.env -v /path/to/storages:/data/storages go-api
docker run --env-file prod.env -v /path/to/storages:/data/storages go-api-tasks handler-file-management-event
```

- `.env` is not copied into the image, so pass the config with `--env-file` or `-e`.
- With `STORAGE_DRIVER=local`, the mounted storage folder must be writable by uid 10001.
