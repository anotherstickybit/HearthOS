# HearthOS

HearthOS is a home-server dashboard for qBittorrent and Plex. The repository currently contains the five-screen application shell, live system metrics, a Docker container manager with strict ownership controls, dedicated qBittorrent/Plex installation flows, single-user authentication, persistent settings, and a secure file manager.

## Local development

Prerequisites: current stable Go, Git, Make, Docker Desktop with Compose v2 and Buildx, golangci-lint, and curl for smoke checks.

Run natively:

```sh
make run
```

Open `http://127.0.0.1:8080`. A fresh data directory opens the setup wizard; create an owner password of at least 3 characters and no more than 72 bytes and choose at least one writable file root. There is no default password.

Run the authenticated smoke check in another terminal, using the password chosen during setup. On a fresh instance, the smoke check completes setup with this password and the default allowed root:

```sh
HEARTHOS_SMOKE_PASSWORD='your owner password' make smoke
```

Run through Docker:

```sh
make docker-up
HEARTHOS_SMOKE_PASSWORD='your owner password' make smoke
make docker-down
```

The native server defaults to `127.0.0.1:8080` and `./data`. The container listens on all interfaces only inside its isolated container network; Compose publishes it exclusively on `127.0.0.1:8080`. `make docker-up` supplies absolute host data/media paths so Compose projects created through the Docker socket bind the same host directories that HearthOS validates. The container retains its non-root UID and receives only the Docker socket's group through `HEARTHOS_DOCKER_GID` (default `0` for Docker Desktop); set this to the socket-owning group on other hosts. Docker socket access is effectively privileged.

## Application shell

The Russian-language UI exposes Dashboard, Applications, Downloads, Files, and Settings at `/dashboard`, `/applications`, `/downloads`, `/files`, and `/settings`. After authentication, the root path renders the dashboard. No application catalog or store route is included.

Dark and light themes follow the system preference initially and persist an explicit choice in the browser's `hearthos-theme` local-storage key. Shared Go templates provide navigation, cards, tables, badges, forms, dialogs, toasts, progress bars, tabs, empty/error/loading states, and log panels. Navigation uses htmx fragments; browser refreshes render the same page content as a full document.

htmx 2.0.8 and Alpine.js 3.14.9 are vendored under `internal/web/static/vendor/` with their licenses. All CSS, JavaScript, icons, and fonts are local or system-provided; the running application does not contact a CDN and requires no frontend build step. The live Downloads workflows remain server-rendered with htmx and Alpine.js; no SPA is required for this stage.

## Authentication and setup

Fresh installations require setup at `/setup`; subsequent visits use `/login`. The wizard reports Docker access, free-space, and writable-data checks before saving the bcrypt password hash in `data/auth.json` with owner-only permissions. No password or session secret is shipped with the application.

All pages and APIs require authentication except setup, login, static assets, and the non-sensitive health endpoints. Opaque sessions are held in server memory and expire after 12 hours by default, so a server restart requires signing in again. The `hearthos_session` cookie is `HttpOnly` and `SameSite=Lax`; set `auth.secure_cookies` or `HEARTHOS_AUTH_SECURE_COOKIES=true` when serving through HTTPS. Logout invalidates the current session, and changing the password revokes every other session. Repeated login failures are throttled per client IP.

State-changing requests require the session's CSRF token. Browser forms submit it as `csrf_token`, and htmx sends `X-CSRF-Token`; direct API clients must use the authenticated cookie and the same header.

## Settings

Settings are persisted in `data/settings.json` with owner-only permissions. General settings control allowed file roots and the metrics refresh interval. The qBittorrent URL/username/password and Plex URL/token are stored for their integrations; public API responses and rendered forms expose only whether a secret is already set. Leaving a secret field empty preserves its stored value. `GET /api/v1/settings` returns the redacted view, while `POST /api/v1/settings/general`, `/integrations`, and `/password` apply changes.

## Backup and restore

The Settings backup tab creates versioned gzip/tar archives under `data/backups/`. Each archive has a format-versioned manifest and a SHA-256 checksum for every file. Backups include authentication/settings/import state, installation metadata, Compose files, and qBittorrent/Plex configuration; downloads, media files, and transcode data are excluded.

Use `GET /api/v1/backups` to list archives, `POST /api/v1/backups` to create one, and `GET /api/v1/backups/{id}/download` to download it. `POST /api/v1/backups/{id}/restore` requires the backup ID as confirmation. Restore validates the complete archive before changing files, stops if either managed application is running, and requires a HearthOS restart afterward. Restoring into a fresh data directory relocates application configuration and Compose paths into that directory.

## Downloads, media import, and Plex

The Downloads screen uses the authenticated qBittorrent Web API. It supports magnet links, `.torrent` files up to 16 MiB, queue progress and ETA, pause/resume, global transfer speeds and limits, and removal. The queue refreshes every five seconds without interrupting focused forms or open confirmations. Removing a torrent preserves its files by default; deleting data additionally requires the torrent hash as a separate confirmation. Public errors identify authentication and connection failures without exposing credentials.

`GET /api/v1/downloads` returns the queue, transfer information, import history, and category mappings. Mutations use `POST /api/v1/downloads/magnet`, `/file`, `/limits`, `/{hash}/actions/pause` or `resume`, and `DELETE /api/v1/downloads/{hash}`. `GET /api/v1/imports` returns persistent history, and `POST /api/v1/imports/{hash}/retry` retries a failed import or Plex scan.

Settings maps distinct qBittorrent categories to movie and series directories inside the allowed file roots. A restart-safe worker detects completed downloads, records the source and destination before mutation, and imports each hash once. Same-filesystem files move with a no-overwrite hard-link-and-remove operation. Cross-filesystem imports copy to a staging path, verify a checksum of the complete file tree, atomically commit the destination, and only then remove the source. Symlinks, special files, unsafe paths, duplicate destinations, full disks, permission failures, and partial copies leave source data in place and produce a visible retryable error.

After import, HearthOS discovers Plex library locations and triggers the matching section scan with `X-Plex-Token`. Tokens and qBittorrent passwords remain redacted from APIs, rendered forms, and request URLs. `GET /api/v1/media/summary` provides media-root free space and recent imports for the dashboard.

For a disposable local media environment:

```sh
make docker-media-up
make docker-media-down
```

The opt-in `media` profile adds qBittorrent at `http://127.0.0.1:18081` and Plex at `http://127.0.0.1:32400`, using only `./testdata/` directories and HearthOS test labels. Their containers are external/read-only in the application manager. Set a qBittorrent owner password in its WebUI (the initial temporary password is printed by `docker logs hearthos-test-qbittorrent`), then save `http://qbittorrent:8080` and those credentials in HearthOS Settings. Configure Plex movie/series libraries at `/testdata/media/movies` and `/testdata/media/series`, then save `http://plex:32400` and its token. Integration environment variables only provide defaults for a fresh `settings.json`; existing saved settings take precedence.

## File manager

The Files screen supports navigation, breadcrumbs, sizes, storage usage, folder creation, rename/move, confirmed deletion, upload, and download within configured roots. `GET /api/v1/files` lists a directory, `POST /api/v1/files/directories` creates one, `POST /api/v1/files/move` renames or moves an entry, and `DELETE /api/v1/files` deletes it. `POST /api/v1/files/upload` accepts one multipart `file`; `GET /api/v1/files/download` streams a file as an attachment.

Requests identify a root by its listed name and use paths relative to that root. Every operation resolves and validates the path server-side. Absolute-path escapes, `../` traversal, symlinks that leave a root, cross-root moves, and destination overwrites are rejected. Uploads stream through a temporary file and are completed without replacing an existing file; downloads are streamed rather than loaded into memory. The upload limit defaults to 1 GiB and is configured by `files.max_upload_bytes`.

## Docker application manager

The Applications screen lists running and stopped Docker containers with state, health, image, ports, ownership, CPU, and memory summaries. Selecting a container shows its details and recent logs; the log viewer uses Server-Sent Events with reconnection and closes its stream when leaving the page.

`GET /api/v1/applications` and `GET /api/v1/applications/{id}` return container summaries and details. Recent logs are available at `GET /api/v1/applications/{id}/logs?tail=100`, with a live stream at `GET /api/v1/applications/{id}/logs/stream`. Log tails are limited to 500 lines and each read or stream is limited to 1 MiB.

Managed containers support `POST /api/v1/applications/{id}/actions/start`, `stop`, `restart`, and `remove`. Removal never removes Docker volumes. The backend rechecks the `com.hearthos.app=<slug>` label immediately before every mutation and uses the inspected immutable container ID. Every mutation against an external container returns `403 Forbidden`, including direct API requests that bypass the disabled UI controls. External containers remain visible and their details and logs remain readable.

## qBittorrent and Plex installation

The Applications screen provides only the two built-in setup flows. qBittorrent uses the pinned `lscr.io/linuxserver/qbittorrent:5.1.4` image; Plex uses `lscr.io/linuxserver/plex:1.42.1`. HearthOS checks the registry manifest for the current Linux architecture before starting either project.

qBittorrent setup configures its web and torrent ports, download directory, PUID, PGID, and WebUI password. After the container starts, HearthOS initializes the `admin` password (or reuses the current password for an existing configuration), saves the API connection in Settings, and verifies access to the download queue before reporting success. Native installations use `127.0.0.1:<web_port>`; the Docker Compose setup uses `host.docker.internal:<web_port>` with a host-gateway mapping. The WebUI password is stored only in `settings.json`, not in installation metadata. The download directory keeps the same absolute path inside the container so native imports and migrated configurations can access it. Plex setup configures config, transcode and media directories, PUID/PGID, and an optional one-time claim token. Plex runs with Docker host networking on its standard ports (web UI on 32400), so it advertises the server's LAN address and local clients connect directly instead of through Plex Relay; `web_port` may be omitted or `32400`, and `discovery_port`/`dlna_port` are ignored. Plex installations created before this change keep their bridge network and ports when updated; uninstall (which preserves configuration and media) and install again to switch them. On Docker Desktop, host networking must be enabled in its settings for Plex to be reachable. Plex mounts the media directory read-only at the same absolute path inside the container, preserving existing library paths during migration. Paths must be absolute; missing directories are created and checked for the required access. Download/media paths must not overlap application configuration or contain HearthOS's own data directory.

HearthOS writes `compose.yaml` and `installation.json` only under `./data/apps/qbittorrent/` or `./data/apps/plex/`. Compose projects and containers use the stable `hearthos-qbittorrent` and `hearthos-plex` names. The adapter executes `docker compose` with explicit argument arrays, never a shell command built from setup values. Installation state and user parameters survive HearthOS restarts; an interrupted installation is marked failed and its project is cleaned up when ownership can be verified.

`POST /api/v1/installations/{slug}` accepts the setup parameters, including `webui_password` for qBittorrent, and `GET /api/v1/installations/{slug}` returns status without the Plex claim token or qBittorrent WebUI password. `POST /api/v1/installations/{slug}/update` accepts an `image` with another tag from the same built-in image repository. It checks ARM64 availability, recreates the container, verifies running/health state, and restores the prior Compose file and installation metadata after a failure or interrupted update. Foreign image repositories and arbitrary Compose imports remain unavailable.

`POST /api/v1/installations/{slug}/uninstall` removes only the owned Compose project. It preserves configuration, downloads, media, and generated files. Deleting those files requires a separate `POST /api/v1/installations/{slug}/data/delete` request after uninstall, explicit config/data selections, and the application slug as confirmation. Compose down is refused if an external container is present in the project.

## Live metrics

The dashboard collects CPU, memory, configured disks, network throughput, uptime, host details, and available temperature sensors. A shared collector refreshes every two seconds by default, so browser streams and API requests do not start overlapping system collections. Missing sensors, permission failures, and unavailable disks degrade only the affected fields.

`GET /api/metrics` returns the latest JSON snapshot. `GET /api/metrics/stream` provides the same snapshots over Server-Sent Events; versioned `/api/v1/...` aliases are also available. The browser reconnects with exponential backoff and closes its stream during navigation or page shutdown. Each subscriber has a bounded queue that retains fresh updates without allowing a slow client to grow memory without limit.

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
- `HEARTHOS_METRICS_REFRESH_INTERVAL`
- `HEARTHOS_METRICS_DISK_PATHS` (comma-separated)
- `HEARTHOS_AUTH_SESSION_TTL`
- `HEARTHOS_AUTH_SECURE_COOKIES` (`true` or `false`)
- `HEARTHOS_FILES_ALLOWED_ROOTS` (comma-separated)
- `HEARTHOS_FILES_MAX_UPLOAD_BYTES`
- `HEARTHOS_HOST_DATA_DIR` and `HEARTHOS_HOST_MEDIA_DIR` (Docker daemon host paths; set automatically by `make docker-up`)
- `HEARTHOS_QBITTORRENT_URL`, `HEARTHOS_QBITTORRENT_USERNAME`, `HEARTHOS_QBITTORRENT_PASSWORD`
- `HEARTHOS_QBITTORRENT_BOOTSTRAP_HOST` (hostname used to configure qBittorrent after installation; defaults to `127.0.0.1`, Compose sets `host.docker.internal`)
- `HEARTHOS_PLEX_URL`, `HEARTHOS_PLEX_TOKEN`, and optional `HEARTHOS_PLEX_CLAIM` for the disposable media profile

Duration values use Go syntax such as `5s` or `1m`. Log formats are `text` and `json`; log levels are the standard `slog` levels. Metrics disk paths default to `/`; add the SSD or media mount paths relevant to the host in `metrics.disk_paths`. Authentication and file values provide initial defaults; changes saved through Settings persist in `data/settings.json` and take precedence on later starts. Allowed roots may be absolute paths or paths relative to the server working directory, and are canonicalized when saved.

Both modes use the host's `./data` directory. Local test media belongs in `./testdata/media`. Both paths are excluded from Git.

## HTTP conventions

Health is available at `GET /api/health` and its versioned alias `GET /api/v1/health`. Resource APIs added in later stages belong under `/api/v1`. API errors use a consistent JSON envelope with an error code, safe message, and request ID. Every response also carries `X-Request-ID`.

Responses include a restrictive content security policy, frame/MIME/referrer protections, and cross-origin isolation headers. Request targets are limited to 8 KiB, headers to 32 KiB, and ordinary mutation bodies to 2 MiB; torrent and file uploads retain their dedicated streaming limits. Authentication, CSRF validation, and backend ownership authorization remain mandatory on every applicable mutation.

Other available commands:

```sh
make test
make test-integration
make lint
make build
make build-pi
```

`make test` enables the race detector. `make lint` checks formatting, runs `go vet`, and runs golangci-lint. `go run ./cmd/hearthos --version` and release binaries report their build version.

## GitHub releases and Raspberry Pi installation

Pushing a tag named `v*` runs the GitHub Actions release workflow. It runs the tests and `go vet`, builds the Linux/ARM64 archive and checksum, and publishes them to GitHub Releases. Tags containing a hyphen, such as `v0.9.0-rc.1`, are marked as prereleases.

On a 64-bit ARM Raspberry Pi with Docker Engine, the Compose plugin, and a `docker` group already installed, install the latest stable release from the public GitHub repository with:

```sh
curl -fsSL https://raw.githubusercontent.com/anotherstickybit/HearthOs/main/packaging/install-from-github.sh | bash -s -- latest
```

Install a specific release, including a prerelease, by passing its tag instead:

```sh
curl -fsSL https://raw.githubusercontent.com/anotherstickybit/HearthOs/main/packaging/install-from-github.sh | bash -s -- v0.9.0-rc.1
```

The installer verifies the archive checksum and invokes the existing systemd installer through `sudo`. Re-running it with a newer release updates the binary and service while preserving `/etc/hearthos/config.yaml` and `/var/lib/hearthos`. Updates are explicit; no background updater is installed. Use an SSH tunnel for first-run setup as described below.

To publish a new release from the repository:

```sh
git tag v0.9.0-rc.1
git push origin v0.9.0-rc.1
```

## Local release candidate

Build the versioned Linux/ARM64 release with:

```sh
make release VERSION=0.9.0-rc.1
```

The archive and its SHA-256 checksum are written to `build/`. It contains the statically linked binary, local and Pi example configurations, a systemd unit, install/deploy scripts, and checksums for every packaged file. Verify and extract it before installation:

```sh
cd build
shasum -a 256 --check hearthos-0.9.0-rc.1-linux-arm64.tar.gz.sha256
tar -tzf hearthos-0.9.0-rc.1-linux-arm64.tar.gz
```

Build and smoke-test the matching Linux/ARM64 image on an ARM64 Docker host:

```sh
docker buildx build --platform linux/arm64 --load \
  --build-arg VERSION=0.9.0-rc.1 -t hearthos:0.9.0-rc.1 .
docker run --rm hearthos:0.9.0-rc.1 --version
```

Do not deploy until the complete Stage 9 checklist in `DEVELOPMENT_PLAN.md` passes. Deploy only the exact tested archive to a prepared ARM64 Pi:

```sh
make deploy-pi VERSION=0.9.0-rc.1 PI_HOST=192.0.2.10 PI_USER=owner
```

Deployment verifies the archive, copies it over SSH, and invokes the installer with `sudo`. The installer requires Docker and its `docker` group, creates the dedicated `hearthos` system account, installs the binary and systemd unit, and grants Docker socket access. That access is effectively privileged. Existing `/etc/hearthos/config.yaml` and application data are preserved.

The default Pi configuration listens on all interfaces (`0.0.0.0:8080`), so the dashboard is reachable from every device on the LAN; complete the first-run setup wizard at `http://PI_HOST:8080`. Existing installs preserve `/etc/hearthos/config.yaml` across updates, so if you previously restricted the listen address, edit it there manually and restart the service. The service can write under `/var/lib/hearthos`; for an SSD or another external media root, the installer prompts for a media library path (or reads `HEARTHOS_MEDIA_PATH`) and writes the systemd drop-in `10-media-library.conf`, which makes the path writable inside the service sandbox and pre-fills the setup wizard's allowed roots. The path must be absolute, contain no spaces, and be outside system, home, and temporary directories. A missing directory is created for `hearthos`; an existing one keeps its ownership and permissions, so it must already be readable and writable by `hearthos`, otherwise the installer prints a warning and skips it. Your own `override.conf` is never modified. If setup is already complete, also add the path to the allowed file roots in Settings. To configure this by hand, run `systemctl edit hearthos`, add `ReadWritePaths=/mnt/ssd` under `[Service]`, update the allowed file roots, and restart the service. HTTPS deployments should also enable `auth.secure_cookies`.

A local systemd acceptance rehearsal requires a real ARM64 Linux VM; a Docker container is not a valid systemd test environment. Record the tested version and archive checksum as the only Pi-eligible artifact. Raspberry Pi installation remains a separate, explicit Stage 10 action.

## Resource safety

Tests and local checks may create, modify, or remove only uniquely named resources that they created and labeled `com.hearthos.test=<test-name>`. Cleanup must select those exact resources, never broad name patterns or global prune commands.

Docker Compose applications owned by HearthOS use `com.hearthos.app=<slug>`. Containers without that label, including CasaOS containers, are strictly read-only. `make docker-down` targets only the `hearthos-local` Compose project and does not remove volumes or host data.
