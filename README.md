# HearthOS

HearthOS is a home-server dashboard for qBittorrent and Plex. The repository currently contains the Stage 0 placeholder server.

## Local development

Prerequisites: current stable Go, Git, Make, Docker Desktop with Compose v2 and Buildx, and curl for smoke checks.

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

The native server defaults to `127.0.0.1:8080` and `./data`. Set `HEARTHOS_LISTEN_ADDR` or `HEARTHOS_DATA_DIR` to override those values. The container listens on all interfaces only inside its isolated container network; Compose publishes it exclusively on `127.0.0.1:8080`.

Both modes use the host's `./data` directory. Local test media belongs in `./testdata/media`. Both paths are excluded from Git. `config.example.yaml` documents the configuration shape without credentials; YAML loading and validation are implemented in Stage 1.

Other available commands:

```sh
make test
make lint
make build
make build-pi
```

## Resource safety

Tests and local checks may create, modify, or remove only uniquely named resources that they created and labeled `com.hearthos.test=<test-name>`. Cleanup must select those exact resources, never broad name patterns or global prune commands.

Docker Compose applications owned by HearthOS use `com.hearthos.app=<slug>`. Containers without that label, including CasaOS containers, are strictly read-only. `make docker-down` targets only the `hearthos-local` Compose project and does not remove volumes or host data.
