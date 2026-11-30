# HearthOS

HearthOS is a home-server dashboard for qBittorrent and Plex. The repository currently contains the Stage 2 application shell with five screens backed by fake view models.

## Local development

Prerequisites: current stable Go, Git, Make, Docker Desktop with Compose v2 and Buildx, golangci-lint, and curl for smoke checks.

Run natively:

```sh
make run
```

Open `http://127.0.0.1:8080` or run `make smoke` in another terminal.

Run through Docker:

```sh
make docker-up
make smoke
make docker-down
```

The native server defaults to `127.0.0.1:8080` and `./data`. The container listens on all interfaces only inside its isolated container network; Compose publishes it exclusively on `127.0.0.1:8080`.

## Application shell

The Russian-language UI exposes Dashboard, Applications, Downloads, Files, and Settings at `/dashboard`, `/applications`, `/downloads`, `/files`, and `/settings`. The root path renders the dashboard. No application catalog or store route is included.

Dark and light themes follow the system preference initially and persist an explicit choice in the browser's `hearthos-theme` local-storage key. Shared Go templates provide navigation, cards, tables, badges, forms, dialogs, toasts, progress bars, tabs, empty/error/loading states, and log panels. Navigation uses htmx fragments; browser refreshes render the same page content as a full document.

htmx 2.0.8 and Alpine.js 3.14.9 are vendored under `internal/web/static/vendor/` with their licenses. All CSS, JavaScript, icons, and fonts are local or system-provided; the running application does not contact a CDN and requires no frontend build step. The current data is demonstrational and does not perform Docker, torrent, file, or settings mutations.

## Configuration

The server loads `./data/config.yaml` when present. A missing default file is allowed; a file named explicitly with `HEARTHOS_CONFIG` must exist. Unknown YAML fields, multiple documents, invalid addresses, non-positive timeouts, and invalid logging values fail at startup.

Copy `config.example.yaml` to `data/config.yaml` to change local settings. Environment variables take precedence over YAML:

- `HEARTHOS_CONFIG`
- `HEARTHOS_LISTEN_ADDR`
- `HEARTHOS_DATA_DIR`
- `HEARTHOS_LOG_LEVEL`
- `HEARTHOS_LOG_FORMAT`
- `HEARTHOS_READ_HEADER_TIMEOUT`
- `HEARTHOS_READ_TIMEOUT`
- `HEARTHOS_WRITE_TIMEOUT`
- `HEARTHOS_IDLE_TIMEOUT`
- `HEARTHOS_SHUTDOWN_TIMEOUT`

Duration values use Go syntax such as `5s` or `1m`. Log formats are `text` and `json`; log levels are the standard `slog` levels.

Both modes use the host's `./data` directory. Local test media belongs in `./testdata/media`. Both paths are excluded from Git.

## HTTP conventions

Health is available at `GET /api/health` and its versioned alias `GET /api/v1/health`. Resource APIs added in later stages belong under `/api/v1`. API errors use a consistent JSON envelope with an error code, safe message, and request ID. Every response also carries `X-Request-ID`.

Other available commands:

```sh
make test
make lint
make build
make build-pi
```

`make test` enables the race detector. `make lint` checks formatting, runs `go vet`, and runs golangci-lint.

## Resource safety

Tests and local checks may create, modify, or remove only uniquely named resources that they created and labeled `com.hearthos.test=<test-name>`. Cleanup must select those exact resources, never broad name patterns or global prune commands.

Docker Compose applications owned by HearthOS use `com.hearthos.app=<slug>`. Containers without that label, including CasaOS containers, are strictly read-only. `make docker-down` targets only the `hearthos-local` Compose project and does not remove volumes or host data.
