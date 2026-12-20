# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project

HearthOS is a single-user home-server dashboard (Go, chi router, Go templates + htmx + Alpine.js + SSE) for managing qBittorrent and Plex on a Raspberry Pi, running alongside CasaOS. There is no frontend build step and no SPA — templates and vendored JS live under `internal/web/`.

## Commands

```sh
make run                # go run ./cmd/hearthos (127.0.0.1:8080, data dir ./data)
make test               # go test -race ./...
make test-integration   # go test -tags=integration ./... (requires Docker)
make lint               # gofmt check + go vet + golangci-lint
make fmt                # gofmt -w .
make build              # CGO_ENABLED=0 build into build/hearthos
make build-pi           # cross-build linux/arm64 (VERSION var)
make release VERSION=0.9.0-rc.1   # versioned linux/arm64 archive + checksums in build/
make smoke              # authenticated smoke check; needs HEARTHOS_SMOKE_PASSWORD
make docker-up / docker-down      # compose project "hearthos-local"
make docker-media-up / docker-media-down   # adds qBittorrent+Plex test containers (media profile)
make deploy-pi VERSION=... PI_HOST=... PI_USER=...
```

Run a single test: `go test -race -run TestName ./internal/server`. Integration tests are gated behind the `integration` build tag (`internal/docker`, `internal/torrent`, `internal/apps`).

## Architecture

- `cmd/hearthos/main.go` is the composition root: it loads config, constructs every service (docker, apps, backup, settings, files, auth, media, metrics), wires them into `server.NewHandler`, and runs two background goroutines (media import worker, metrics collector) with graceful shutdown.
- `internal/server/` holds the HTTP layer: chi router, one file per feature area (`applications.go`, `downloads.go`, `files.go`, `installations.go`, `settings.go`, `backups.go`, `metrics.go`, `auth.go`, `hardening.go`), plus shared `views.go`/page rendering. API routes are `/api/v1/...`; health/metrics also have unversioned aliases.
- Each domain package (`internal/docker`, `torrent`, `plex`, `metrics`, `apps`, `files`, `media`, `backup`, `auth`, `settings`, `config`) sits behind a narrow interface and provides a `fake.go` test double (FakeClient, FakeProvider, etc.) used by unit tests. External clients (Docker socket, qBittorrent, Plex) are injected via factories in `main.go`, so tests never touch real services.
- `internal/domain/errors.go` defines the shared sentinel errors (`ErrNotFound`, `ErrValidation`, `ErrConflict`, `ErrForbidden`, ...) that handlers map to the JSON error envelope with codes, safe messages, and request IDs.
- Persistence is JSON/YAML under `./data/`: `config.yaml`, `auth.json`, `settings.json`, `backups/`, `apps/<slug>/` (compose.yaml + installation.json). Settings responses redact secrets (only a "set" flag is exposed); an empty secret field in a form preserves the stored value.
- Auth: fresh installs go through `/setup` wizard; sessions are in-memory (lost on restart); CSRF token required on all mutations (`csrf_token` field for forms, `X-CSRF-Token` header for API clients).

## Conventions (from DEVELOPMENT_PLAN.md)

- Russian UI text; English code and comments; atomic conventional commits.
- Fixed stack decisions: Go + chi + Docker SDK + gopsutil + slog. No CGO, no SQLite unless demonstrated, no SPA without an explicit user decision, no generic app-store/catalog engine — the only installable apps are qBittorrent and Plex with built-in pinned Compose definitions.
- Docker ownership is enforced by the `com.hearthos.app=<slug>` label rechecked immediately before every mutation; containers without it (including CasaOS) are strictly read-only, enforced in the backend, not just by hiding UI controls. Never build shell command strings from user input — `docker compose` is invoked with explicit argument arrays.
- Resource safety: tests may only create/modify/delete uniquely named resources labeled `com.hearthos.test=<test-name>`; cleanup targets exactly those, never broad patterns or global prune.
- Config precedence: env vars (`HEARTHOS_*`) override `data/config.yaml` defaults; values saved through Settings persist in `data/settings.json` and take precedence on later starts. `./data` and `./testdata` are git-ignored.

## Releases

Pushing a `v*` tag runs the GitHub Actions release workflow (tests + vet + linux/arm64 archive with checksum). Tags with a hyphen (e.g. `v0.9.0-rc.1`) are prereleases. The Pi installer (`packaging/install-from-github.sh`) verifies checksums and preserves `/etc/hearthos/config.yaml` and `/var/lib/hearthos` across updates; deployment is always explicit, never automatic.