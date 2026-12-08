# HearthOS Development Plan

## Purpose

Build the home-server dashboard described in `HomeHub — roadmap и план разработки.md` and implement the MVP screens in `hearthos-dashboard.kui.fig`.

The delivery order is deliberately adjusted to the requested workflow:

1. Develop and test every feature on this Apple Silicon Mac.
2. Test the application both natively and in Docker at `http://localhost:8080`.
3. Cross-build and verify a local release candidate.
4. Only after all local gates pass, install on the Raspberry Pi.
5. Run HearthOS alongside CasaOS, complete Pi acceptance, and migrate only after explicit approval.

The relevant source roadmap Pi acceptance checks are retained, but grouped into the final Pi stages rather than performed during each development stage.

## Fixed technical decisions

- Go, chi, official Docker SDK, gopsutil, structured logging with `slog`.
- Go templates + htmx + Alpine.js + SSE. Do not introduce an SPA without a separate user decision after the media stage.
- YAML/JSON local state; add SQLite only if a demonstrated requirement justifies it. No CGO.
- The product name is **HearthOS**. Use `hearthos` for the binary, Go command, service/account names, and `com.hearthos` for Docker labels.
- Local state in `./data/`; Pi configuration in `/etc/hearthos/` and state in `/var/lib/hearthos/`.
- Docker Compose projects are owned through the `com.hearthos.app=<slug>` label.
- Containers without that label, including every CasaOS container, are strictly read-only. Enforce this in backend authorization, not only by hiding UI buttons.
- Russian UI; English code and comments; atomic conventional commits.
- No automatic removal of CasaOS, Deluge, Plex, existing containers, or user data.

## MVP scope

The MVP has exactly two installable/manageable applications:

- **qBittorrent** for torrent downloads.
- **Plex** for the media library and playback.

Included: dashboard, qBittorrent/Plex lifecycle management, downloads, automatic media import, Plex scanning, file manager, authentication, settings, backup, and Raspberry Pi deployment.

Excluded until a separate post-MVP decision:

- App store, generic application catalog, catalog navigation, and catalog APIs.
- Additional application templates such as Jellyfin, Radarr, Sonarr, Filebrowser, Pi-hole, or Nextcloud.
- User-supplied/custom Compose import and a general-purpose app-store architecture.
- Additional torrent clients, including Deluge, beyond recognizing existing containers as read-only.

The two media applications use dedicated built-in Compose definitions and setup forms. Do not build a generic template/catalog engine for only these two applications.

## Local environments

### Native Mac development

Use `go run ./cmd/hearthos` for fast feedback and real macOS metrics. Docker Desktop supplies the Docker socket and runs integration-test containers.

### Docker-based local acceptance

Add a multi-stage `Dockerfile` and `compose.yaml` so the built application can be tested as a container. Mount the Docker Desktop socket and only the local `./data/` and test-media directories.

A container reports metrics from its Linux environment, not real Mac CPU/RAM/temperature. Therefore:

- use native mode for Mac host-metric checks;
- use Docker mode for application behavior, Docker orchestration, packaging, and Linux smoke tests;
- verify physical temperature, SSD, and real resource usage only on the Pi.

### Ports and data

- HearthOS: `127.0.0.1:8080` until authentication is complete.
- CasaOS on the Pi remains on port `80`.
- Local integration services receive unique ports that do not conflict with HearthOS.
- Use only disposable `./data/`, `./testdata/`, and local Docker volumes during development.
- Keep credentials, tokens, generated state, media, and build output out of Git.

## Commands to provide

These are planned targets, not commands that already exist in the empty repository.

| Command | Purpose |
|---|---|
| `make run` | Run natively with hot manual restart and local config |
| `make docker-up` | Build and start HearthOS through local Docker Compose |
| `make docker-down` | Stop only HearthOS's local Compose resources |
| `make test` | Run unit tests |
| `make test-integration` | Run Docker/testcontainers integration tests |
| `make lint` | Run formatting checks, `go vet`, and golangci-lint |
| `make build` | Build the native binary |
| `make build-pi` | Cross-build `linux/arm64` with CGO disabled |
| `make smoke` | Run health, authentication, API, and UI smoke checks |
| `make release` | Produce versioned binaries, checksums, and Pi deployment files |
| `make deploy-pi PI_HOST=... PI_USER=...` | Deploy only after the local release gate passes |

Every integration test must create uniquely named, test-labeled resources and clean up only resources it created.

---

## Stage 0 — Prepare the repository and safe local environment

### Work

- [x] Verify Go stable, Git, Make, Docker Desktop, Docker Compose v2, and Docker Buildx.
- [x] Confirm Docker can run an ARM64 Linux container and that `docker compose version` works.
- [x] Initialize the Go module and adapt the roadmap's package layout to two built-in media applications; omit catalog/store packages.
- [x] Add `.gitignore` entries for `data/`, build output, local secrets, editor files, and temporary test media.
- [x] Add example configuration without real credentials.
- [x] Create the base Makefile, Dockerfile, and Compose file.
- [x] Bind the development server to localhost and `./data/` by default.
- [x] Document the rule that tests may mutate only HearthOS-labeled test resources.

### Exit criteria

- [x] Docker Desktop successfully runs a disposable ARM64 container.
- [x] `make run` starts a placeholder server on `127.0.0.1:8080`.
- [x] `make docker-up` starts the same placeholder through Docker.
- [x] Restarting either mode preserves local test configuration and does not touch unrelated containers.

## Stage 1 — Backend foundation and configuration

### Work

- [x] Implement YAML configuration with environment-variable overrides and validation.
- [x] Add `slog`, request logging, panic recovery, request IDs, timeouts, and graceful shutdown.
- [x] Add embedded static/template serving and consistent error responses.
- [x] Implement `GET /api/health` and API versioning conventions.
- [x] Define domain errors and map not-found, validation, conflict, unavailable, and internal errors correctly.
- [x] Add fake implementations and the initial unit-test structure.
- [x] Configure formatting, `go vet`, golangci-lint, and race-enabled tests.

### Exit criteria

- [x] Invalid configuration fails at startup with a useful message.
- [x] Health checks work in native and Docker modes.
- [x] Shutdown stops HTTP listeners and background workers without leaked goroutines.
- [x] `make test`, `go test -race ./...`, and `make lint` pass.

## Stage 2 — Implement the design system and application shell

Use the `.fig` file as the visual reference. The MVP implements Dashboard, Applications, Downloads, Files, and Settings in dark and light themes. The Catalog artboard is a post-MVP reference only and has no route or navigation item.

### Work

- [x] Extract shared colors, typography, spacing, radii, borders, icon sizes, and progress/status styles into reusable CSS tokens.
- [x] Use locally built/vendored CSS and JavaScript assets; do not depend on a CDN at runtime.
- [x] Build the shared Go-template layout, header, navigation, content containers, and active-page states.
- [x] Implement reusable cards, tables, buttons, badges, forms, dialogs, toasts, progress bars, tabs, and log panels.
- [x] Implement dark and light themes with a persisted user preference.
- [x] Add loading, empty, error, success, disabled, and confirmation states to shared components.
- [x] Create the five MVP routes with fake view models so the complete navigation can be reviewed before backend integration.
- [x] Use **HearthOS** consistently in the logo, navigation, page titles, and user-facing text.
- [x] Check keyboard navigation, visible focus, contrast, dialogs, and usable narrow-screen behavior.

### Exit criteria

- [ ] All five MVP screens can be opened locally and visually compared with the corresponding design screens in both themes.
- [x] No Catalog/app-store link or placeholder is exposed in the MVP navigation.
- [x] Shared components are reused rather than duplicated page by page.
- [x] Browser refreshes and htmx fragment updates produce consistent markup.
- [x] No external CDN request is required after startup.

All five screens and both themes were verified in Chrome in native and Docker modes. Comparison with the source design remains pending because the referenced `.fig` file is not present in the repository.

## Stage 3 — Live metrics and dashboard

### Work

- [x] Implement `MetricsProvider` with gopsutil and a deterministic fake.
- [x] Collect CPU, RAM, disk usage, network throughput, and available temperature data.
- [x] Handle unsupported temperature sensors and unavailable disks without breaking the whole snapshot.
- [x] Implement `GET /api/metrics` and `GET /api/metrics/stream`, with snapshots every two seconds by default.
- [x] Add SSE reconnect, backoff, client-disconnect cleanup, and bounded slow-client behavior.
- [x] Connect the dashboard's metric cards and resource bars to live data.
- [x] Add application, downloads, and media summary regions; keep them backed by explicit empty/fake states until their real stages.
- [x] Make refresh intervals configurable and avoid overlapping metric collections.

### Exit criteria

- [x] Native mode displays changing real Mac metrics; Docker mode displays valid Linux-environment metrics.
- [x] SSE recovers after a server restart and does not leak workers when browser tabs close.
- [x] Missing temperature or permission errors are shown as degraded data, not a server crash.
- [x] Unit tests cover calculations and provider failures; browser smoke checks pass in both themes.

Verified in Chrome against native macOS and Docker on Linux/ARM64, including live updates, both themes, degraded temperature data, navigation and tab-close cleanup, and automatic reconnection after a server restart.

## Stage 4 — Docker application manager

### Work

- [x] Implement `DockerClient` with the official SDK plus an in-memory fake.
- [x] Add container list, details, state, health, image, ports, ownership, and resource summaries.
- [x] Add start, stop, restart, and remove operations only for HearthOS-managed containers.
- [x] Add log retrieval and SSE log streaming with cancellation and output limits.
- [x] Connect the Applications table, details panel, action buttons, confirmations, and log viewer.
- [x] Return `403 Forbidden` for every mutation targeting an unlabeled/external container.
- [x] Add testcontainers-go tests for listing, lifecycle operations, logs, ownership checks, and cleanup.

### Exit criteria

- [x] A disposable HearthOS-labeled container can be fully controlled from `localhost:8080`.
- [x] An unlabeled container is visible but cannot be changed through either UI or direct API calls.
- [x] Log streaming stops cleanly on disconnect and container exit.
- [x] Unit and Docker integration tests pass without leaving test containers behind.

Verified in Chrome against native macOS and Docker on Linux/ARM64 in both themes, including live logs, navigation cleanup, every lifecycle action, readable Russian success notifications, and `403 Forbidden` responses for all direct external-container mutations. Race-enabled unit tests, testcontainers-go integration tests, lint, build, and HTTP smoke checks pass; disposable test resources were removed.

## Stage 5 — qBittorrent and Plex installation

### Work

- [x] Add two dedicated built-in Compose definitions: `qbittorrent` and `plex`; do not add a catalog or generic app-template subsystem.
- [x] Pin tested ARM64-compatible image versions and make updates explicit.
- [x] Add dedicated setup forms: qBittorrent ports/download path/PUID/PGID and Plex ports/config/transcode/media paths/claim-token flow where required.
- [x] Validate ports, paths, required values, existing installations, and ARM64 image availability before installation.
- [x] Generate Compose files only under `./data/apps/qbittorrent/` and `./data/apps/plex/`, using stable `hearthos-qbittorrent` and `hearthos-plex` project names.
- [x] Implement Compose up/down through a narrow adapter using explicit argument arrays, never shell interpolation of user input.
- [x] Apply HearthOS ownership labels and persist installation state and user parameters.
- [x] Handle image-pull and startup failures with readable errors and cleanup of partial projects.
- [x] Make data deletion a separate, explicit, confirmed operation; normal uninstall preserves configs, downloads, and media.
- [x] Show install progress and resulting status on the Applications screen, with only qBittorrent and Plex setup actions.

### Exit criteria

- [x] qBittorrent and Plex install and run locally through their dedicated setup flows.
- [x] Occupied ports, invalid paths, repeat installs, unavailable ARM64 images, and pull failures produce safe, understandable errors.
- [x] Both applications survive HearthOS restart and remain manageable.
- [x] Uninstall never removes external containers and does not delete application configuration, downloads, or media unless separately confirmed.

Verified with real ARM64 qBittorrent 5.1.4 and Plex 1.42.1 containers, including web readiness, persistent installation state, safe uninstall, and confirmed deletion of disposable data. Native and Docker browser flows passed in dark and light themes with validation, narrow-screen layout, restart persistence, readable Russian notifications, and no console errors. Race-enabled unit tests, Docker integration tests, lint, native/ARM64 builds, and HTTP smoke checks pass; test resources were removed.

## Stage 6 — Authentication, first-run setup, settings, and file manager

### Authentication and setup

- [x] Add single-user setup with a bcrypt password hash; never ship a default password.
- [x] Add opaque server-side sessions, expiration, logout, cookie `HttpOnly`/`SameSite`, and `Secure` when HTTPS is enabled.
- [x] Protect all pages and APIs except the minimal setup/login/static routes and non-sensitive health endpoint.
- [x] Add CSRF protection to state-changing requests and basic login rate limiting.
- [x] Add first-run checks for Docker access, free space, and writable data directories.
- [x] Implement Settings for password changes, allowed file roots, integrations, and refresh intervals.

### File manager

- [x] Restrict every operation to configured roots.
- [x] Implement listing, navigation, sizes, folder creation, rename/move, delete, upload, and download.
- [x] Prevent traversal, absolute-path escapes, symlink escapes, unsafe destination overwrite, and cross-root moves unless explicitly supported.
- [x] Stream large downloads/uploads, enforce configurable upload limits, and use temporary files plus atomic completion where possible.
- [x] Connect the Files screen, breadcrumbs, folder tree, storage indicator, actions, and confirmations.

### Exit criteria

- [x] Direct unauthenticated API requests are rejected, expired sessions stop working, and CSRF checks reject invalid mutations.
- [x] Tests cover `../../` traversal and symlink escapes for every file operation.
- [x] A local disposable media tree can be managed, but files outside allowed roots remain inaccessible.
- [x] A fresh `./data/` directory launches the setup wizard and finishes without manual config edits.

Verified with race-enabled unit tests and Docker integration tests covering session expiry, CSRF, file workflows, upload limits, overwrite prevention, and traversal/symlink attacks against every file operation. Native and Docker browser acceptance passed setup, login/logout, password changes, redacted persistent settings, real upload/download and file mutations, both themes, and 390-pixel mobile layouts. Docker restart preserved credentials and settings; lint, authenticated smoke checks, and native/ARM64 builds pass.

## Stage 7 — Downloads, media automation, and Plex integration

### Work

- [x] Implement `TorrentClient` and a qBittorrent Web API adapter with authentication and typed errors.
- [x] Add magnet/file submission, list/progress/ETA, removal with separate delete-data confirmation, global speeds, and speed limits.
- [x] Implement the Downloads screen and dashboard download widget, including auto-import status and recent history.
- [x] Add configurable category mappings for movies and series.
- [x] Build a persistent, restart-safe completed-download worker with idempotent import records.
- [x] Validate torrent-derived paths and prevent imports outside the media roots.
- [x] Move on the same filesystem when possible; otherwise copy and verify before removing any source data.
- [x] Implement Plex library discovery/scan triggering with token-based configuration and secret redaction.
- [x] Add media-library free-space and recently imported items to the dashboard.
- [x] Add a local Docker Compose media profile with qBittorrent, a compatible Plex test instance, and disposable download/media directories.
- [x] Use fakes for deterministic automation tests and a small legal test download/sample video for manual integration tests.

### Exit criteria

- [x] The local happy path works: add download -> completion detected -> imported to correct media folder -> Plex scan requested -> item visible in the test library.
- [x] Restarting HearthOS during/after completion does not duplicate or lose imports.
- [x] qBittorrent outage, bad Plex token, full disk, permission failure, duplicate import, and partial copy have visible errors and safe retry behavior.
- [x] No failed import silently deletes source data.
- [x] Decide with the user whether htmx remains sufficient; do not start an SPA implicitly.

Verified with a legal sample video through the real Docker qBittorrent/Plex flow: completion import, restart recovery without duplicates, Plex scan, and visible H.264/AAC library metadata. Failure tests cover qBittorrent outages, rejected Plex tokens, duplicate destinations, injected full-disk/permission/partial-copy failures, symlink escapes, and safe retries. Native and Docker Chrome flows passed live queue refresh, pause/resume, speed limits, delete-data confirmation, dashboard history/storage, secret redaction, both themes, and 390-pixel layouts with no browser exceptions. Race-enabled unit tests, Docker integration tests, lint, authenticated smoke checks, and native/ARM64 builds pass. The existing htmx/Alpine.js UI is sufficient for this stage; no SPA was introduced.

## Stage 8 — qBittorrent/Plex updates, backup, and hardening

### Work

- [x] Add qBittorrent/Plex image update, recreate, health verification, and previous-configuration rollback on failure.
- [x] Keep custom Compose import and arbitrary application installation out of the MVP.
- [x] Implement versioned backup archives for HearthOS state and qBittorrent/Plex configuration, with manifests and checksums.
- [x] Test restore into a fresh local data directory before considering backup complete.
- [x] Add security headers, request/body limits, secret redaction, and authorization checks to every mutation.
- [x] Review SSE hubs and background workers for leaks, backpressure, and graceful shutdown.
- [x] Measure idle memory and binary size; investigate if approaching the 50 MB RAM or 30 MB binary targets.
- [x] Complete error/empty/loading states and light/dark visual polish across all screens.

### Exit criteria

- [x] qBittorrent and Plex updates succeed, and simulated failed updates restore the prior working configuration.
- [x] A backup restores both applications' metadata and settings into a clean local instance.
- [x] The MVP exposes no custom Compose, generic install, or catalog endpoint that could bypass ownership protections.
- [x] Security, integration, race, lint, and browser regression checks pass.

Verified with real qBittorrent and Plex image updates, injected recreation/health failures with rollback and restart recovery, and restoration into a fresh data directory preserving HearthOS settings plus both applications' metadata/configuration with relocated Compose paths. Native and Docker Chrome acceptance passed update, backup/download/confirmed-restore flows, both themes, and 390-pixel layouts with no browser exceptions. Race-enabled unit tests, uncached Docker integration tests, lint, authenticated smoke checks, and native/ARM64 builds pass. Idle Docker memory was 16.73 MiB; the native binary is 19,629,890 bytes and the statically linked stripped Linux/ARM64 binary is 13,041,824 bytes.

## Stage 9 — Local release-candidate gate

Do not deploy to the Pi until every applicable item passes.

### Clean local verification

- [x] Start from a clean checkout and documented setup steps.
- [x] Run `make test`, `go test -race ./...`, `make test-integration`, and `make lint`.
- [x] Run the full UI flow in native mode and again with `make docker-up`.
- [x] Complete first-run setup, login/logout, both themes, metrics, qBittorrent/Plex installation and control, file operations, media import, updates, backup, and restore.
- [x] Restart HearthOS and Docker Desktop; verify qBittorrent, Plex, and their state recover correctly.
- [x] Rehearse Plex migration using a disposable copy of a Plex configuration and verify that the library remains intact.
- [x] Verify direct API attempts to mutate an external container still fail.
- [x] Check browser console, server logs, error messages, and leaked/orphaned local test resources.
- [x] Record known limitations explicitly; do not hide failing acceptance checks.

### Build verification

- [x] Build a CGO-disabled `linux/arm64` binary and confirm its architecture with `file`.
- [x] Build and smoke-test the local Linux ARM64 Docker image.
- [x] Produce a versioned release archive containing the binary, example config, systemd unit, install/deploy scripts, and checksums.
- [ ] Optionally rehearse the systemd installer in a local UTM Ubuntu Server ARM64 VM; Docker alone is not a reliable systemd acceptance environment.
- [x] Record the tested release version/checksum as the only artifact eligible for Pi installation.

Verified locally on 2026-12-08 as `0.9.0-rc.1`. The only artifact eligible for a future Pi installation is `build/hearthos-0.9.0-rc.1-linux-arm64.tar.gz`, SHA-256 `82fd85f5e80e75cf6faa33bc800899b31f763309e897267fdc286f98f3cd63c5` (4,996,781 bytes). Its packaged binary is a statically linked Linux/ARM64 executable and reports `HearthOS 0.9.0-rc.1`; all packaged and external checksums pass, and the `hearthos:0.9.0-rc.1` Linux ARM64 image passes the version smoke check.

Native and Docker browser acceptance passed real qBittorrent/Plex installation and control, legal sample download/import/library scans, updates, backup/download/confirmed restore, restart recovery, external-container mutation denial, both themes, and fresh 390-pixel layouts without browser exceptions or console errors. The final backup fixes snapshot concurrently changing files and keep restore staging/rollback inside the writable data directory. Race-enabled tests, uncached integration tests, lint, and authenticated smoke checks pass. Disposable Stage 9 containers, networks, browser, and web seed were removed.

Known limitations: the optional UTM/systemd rehearsal was not performed, and no Raspberry Pi deployment or hardware acceptance was attempted. Docker acceptance is not systemd acceptance.

## Stage 10 — Install and accept on Raspberry Pi

This stage begins only after Stage 9 is complete. Initial actions are read-only except for adding HearthOS's own files and service.

### Preflight and backup

- [ ] Confirm 64-bit Raspberry Pi OS/Linux, ARM64, Docker, Compose v2, SSH access, SSD mount, free space, and port `8080` availability.
- [ ] Record CasaOS, Plex, Deluge/qBittorrent, Docker, and systemd state before changes.
- [ ] Back up existing service/application configurations and record SSD paths and PUID/PGID ownership.
- [ ] Define the Pi address, SSH user, allowed media roots, and rollback location without embedding secrets in Git.
- [ ] Do not change or restart existing media containers during installation.

### Installation

- [ ] Deploy the exact Stage 9 artifact with `make deploy-pi PI_HOST=... PI_USER=...`.
- [ ] Create the dedicated HearthOS user/group, `/etc/hearthos/`, and `/var/lib/hearthos/` with least practical permissions.
- [ ] Grant Docker socket access deliberately and document that this access is effectively privileged.
- [ ] Install and enable `hearthos.service`; add sensible restart policy, logging, shutdown timeout, and systemd restrictions compatible with required paths/socket access.
- [ ] Initially access the wizard through an SSH tunnel to Pi port `8080`, then expose only the intended LAN interface after authentication is configured.
- [ ] Keep CasaOS on port `80` and HearthOS on `8080`.

### Pi acceptance checklist

- [ ] HearthOS starts, survives reboot, and returns healthy status without manual intervention.
- [ ] CPU, RAM, network, SSD usage, and Raspberry Pi temperature are correct.
- [ ] Idle HearthOS RAM is below 50 MB; inspect logs for recurring errors/restarts.
- [ ] CasaOS and all pre-existing containers are visible but every mutating API/UI action is denied.
- [ ] First-run setup, login, session expiry, settings, and file-root restrictions work on the Pi.
- [ ] Install/configure qBittorrent with distinct ports and the intended SSD paths; verify restart, uninstall, and downloaded-file PUID/PGID ownership.
- [ ] Connect the existing Plex instance without recreating its container and verify library scan triggering.
- [ ] Do not install a second Plex instance during parallel operation; defer Plex ownership migration to the approved cutover.
- [ ] Run the real media cycle: legal magnet through HearthOS -> SSD download -> media import -> Plex scan -> playback visibility on Apple TV.
- [ ] Verify unavailable-qBittorrent, bad-Plex-token, insufficient-space, and permission errors in the real environment where safely reproducible.
- [ ] Back up and restore HearthOS configuration on the Pi without affecting the media library.

If a critical Pi acceptance item fails, keep CasaOS running, fix the release locally, repeat the affected local gates, and deploy a new verified artifact.

## Stage 11 — Parallel operation and CasaOS cutover

### Parallel observation

- [ ] Run HearthOS on `8080` and CasaOS on `80` together for at least one week.
- [ ] Use HearthOS for the normal media workflow and record any missing functionality or regressions.
- [ ] Keep CasaOS available as the rollback path; do not remove old containers or data.

### Cutover, only after explicit user approval

- [ ] Make a final configuration backup and record CasaOS service/autostart state.
- [ ] Stop and disable CasaOS autostart using its documented mechanism.
- [ ] Follow the Stage 9 rehearsal to migrate the existing Plex configuration/media paths into HearthOS's Plex definition without deleting or reinitializing the Plex library.
- [ ] Move HearthOS to port `80`, restart it, and verify authentication and all routes there.
- [ ] Verify qBittorrent, Plex, downloads, storage, and Apple TV playback after a Pi reboot.
- [ ] Test rollback instructions: restore HearthOS to `8080` and re-enable CasaOS if needed.
- [ ] Leave CasaOS files and data in place until the user separately requests deletion; no automated uninstall.

### Final definition of done

- [ ] The Pi boots directly into a working HearthOS-managed setup.
- [ ] The torrent -> media-library -> Plex -> Apple TV workflow works without CasaOS.
- [ ] The user has run without CasaOS for one week without regressions.
- [ ] Backup, restore, update, and rollback procedures have been demonstrated.
- [ ] Setup, local development, testing, Pi deployment, and troubleshooting instructions are up to date.

## Testing rhythm for every stage

1. Add or update fake-based unit tests with the production change.
2. Run formatting, unit tests, and lint after each logical step.
3. Add Docker integration tests for real container behavior and negative ownership cases.
4. Exercise the actual browser flow, not only handlers or compiled templates.
5. Repeat the native and Docker smoke paths affected by the change.
6. Commit only a working vertical slice with an English conventional-commit message.
7. Do not move to the next stage while its exit criteria remain unmet.

## Primary risks and required safeguards

- **Existing server damage:** backend ownership checks, local disposable resources, no Pi changes before Stage 10, and no automatic CasaOS removal.
- **Docker socket privilege:** localhost binding during development, authentication/CSRF before LAN exposure, minimal mounts, and careful Pi service permissions.
- **File/data loss:** allowed roots, traversal/symlink tests, verified copies, no implicit source deletion, and separate delete-data confirmation.
- **ARM64 incompatibility:** manifest checks for the two built-in application definitions and ARM64 local/Pi artifact verification.
- **Partial installs/imports:** persistent state, idempotency, cleanup/rollback, and restart tests.
- **Resource pressure on Pi:** lightweight server-rendered UI, bounded SSE/log streaming, binary/RAM checks, and real load testing before cutover.
