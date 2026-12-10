# AGENTS.md

## Overview
Ctiral is a Go CLI and HTTP server (`127.0.0.1:8090`) that deploys and manages containers with **Podman** (manual commands, GitHub App webhooks, remote push/pairing, pipelines with healthcheck rollback, Caddy/Nginx proxy sync, and Docker-to-Podman conversion).

> Note: `README.md` still references a `web/` panel, which was removed. This repository is Go-only.

## Commands
- **Test**: `go test ./...` (runs in <1s without touching Podman, Nginx, or GitHub).
- **Build**: `go build -o ctiral ./cmd/ctiral`
- **Run**: `go run ./cmd/ctiral --help`

## Architecture
- `cmd/ctiral/`: thin entrypoint wiring `cli.Run` with `docker.RunPodman`.
- `internal/cli/`: subcommand parsing and dispatch (`deploy`, `serve`, `check`, `nginx`, `convert`, `remote`, `push`, `hook`, `new`, `add`, etc.).
- `internal/api/`: `net/http` server (`/api/*`, `/github/*`), Bearer token + `HttpOnly` cookie auth, and webhook handlers.
- `internal/engine/`: deploy queue, pipeline steps, build/deploy orchestration, and HTTP healthcheck rollback.
- `internal/runtime/docker/`: **executes `podman`** (not Docker) via `exec.CommandContext` with timeouts; tags containers with `io.ctiral.managed=true`.
- `internal/config/`: `.ctiral.json` atomic state storage (`StateMu`) and regex input validators.
- `internal/storage/`: `.ctiral.db` SQLite WAL deploy & step history (`modernc.org/sqlite`, `SetMaxOpenConns(1)`).
- `internal/proxy/`: Caddy and Nginx config rendering, sync, and rollback.
- `internal/convert/`: `docker compose` / `docker run` to Podman converter.
- `internal/auth/`, `internal/git/`, `internal/github/`: auth/rate-limiting, git checkout, and GitHub App client.

## Conventions & Invariants
- **No shell execution**: invoke `podman`, `git`, and `nginx` with explicit argument slices via `exec.CommandContext`, never via `sh -c`.
- **Validate at boundaries**: validate names, images, repos, commits, branches, env keys, and domains with `config.*Pattern` before passing them to external commands or paths.
- **Security & permissions**: bind published ports to `127.0.0.1`; write `.ctiral.json` and temporary `--env-file` files with `0600` permissions. Never commit `.ctiral.json` or `.ctiral.db`.
- **Testability**: inject side effects via function/interface parameters (`docker.Runner`, `git.CheckoutFunc`, `github.Client`, `engine.HealthcheckBaseURL`) so tests stay fast and hermetic. Add unit tests for new non-trivial logic.
- **Minimal dependencies**: prefer Go stdlib (`net/http` routing, etc.); `modernc.org/sqlite` is the only direct third-party dependency.
- **Language**: user-facing CLI help and API error messages are in **Spanish**; code identifiers, comments, and Conventional Commit messages are in **English**.
