BINARY := hearthos
BUILD_DIR := build
VERSION ?= 0.9.0-rc.1
RELEASE_NAME := $(BINARY)-$(VERSION)-linux-arm64
RELEASE_DIR := $(BUILD_DIR)/release/$(RELEASE_NAME)
RELEASE_ARCHIVE := $(BUILD_DIR)/$(RELEASE_NAME).tar.gz
COMPOSE := docker compose -p hearthos-local -f compose.yaml

.PHONY: run docker-up docker-down docker-media-up docker-media-down test test-integration lint fmt build build-pi release deploy-pi smoke

run:
	go run ./cmd/hearthos

docker-up:
	mkdir -p data testdata/media
	HEARTHOS_HOST_DATA_DIR="$(CURDIR)/data" HEARTHOS_HOST_MEDIA_DIR="$(CURDIR)/testdata/media" HEARTHOS_UID=$$(id -u) HEARTHOS_GID=$$(id -g) $(COMPOSE) up --build -d

docker-down:
	HEARTHOS_HOST_DATA_DIR="$(CURDIR)/data" HEARTHOS_HOST_MEDIA_DIR="$(CURDIR)/testdata/media" $(COMPOSE) down --remove-orphans

docker-media-up:
	mkdir -p data testdata/media testdata/downloads testdata/qbittorrent/config testdata/plex/config testdata/plex/transcode
	HEARTHOS_HOST_DATA_DIR="$(CURDIR)/data" HEARTHOS_HOST_MEDIA_DIR="$(CURDIR)/testdata/media" HEARTHOS_UID=$$(id -u) HEARTHOS_GID=$$(id -g) HEARTHOS_QBITTORRENT_URL="http://qbittorrent:8080" HEARTHOS_PLEX_URL="http://plex:32400" $(COMPOSE) --profile media up --build -d

docker-media-down:
	HEARTHOS_HOST_DATA_DIR="$(CURDIR)/data" HEARTHOS_HOST_MEDIA_DIR="$(CURDIR)/testdata/media" $(COMPOSE) --profile media down --remove-orphans

test:
	go test -race ./...

test-integration:
	go test -tags=integration ./...

lint:
	@unformatted="$$(gofmt -l .)"; if [ -n "$$unformatted" ]; then \
		echo "Files need formatting:"; echo "$$unformatted"; exit 1; \
	fi
	go vet ./...
	golangci-lint run

fmt:
	gofmt -w .

build:
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 go build -trimpath -o $(BUILD_DIR)/$(BINARY) ./cmd/hearthos

build-pi:
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" \
		-o $(BUILD_DIR)/$(BINARY)-linux-arm64 ./cmd/hearthos

release: build-pi
	case "$(VERSION)" in *[!0-9A-Za-z._-]*) echo "Invalid VERSION: $(VERSION)" >&2; exit 2;; esac
	rm -rf "$(RELEASE_DIR)"
	mkdir -p "$(RELEASE_DIR)"
	cp $(BUILD_DIR)/$(BINARY)-linux-arm64 "$(RELEASE_DIR)/$(BINARY)"
	cp config.example.yaml packaging/config.pi.yaml packaging/hearthos.service packaging/install.sh packaging/deploy.sh "$(RELEASE_DIR)/"
	cd "$(RELEASE_DIR)" && sha256sum hearthos config.example.yaml config.pi.yaml hearthos.service install.sh deploy.sh > SHA256SUMS 2>/dev/null || \
		(cd "$(RELEASE_DIR)" && shasum -a 256 hearthos config.example.yaml config.pi.yaml hearthos.service install.sh deploy.sh > SHA256SUMS)
	tar -C "$(BUILD_DIR)/release" -czf "$(RELEASE_ARCHIVE)" "$(RELEASE_NAME)"
	cd "$(BUILD_DIR)" && sha256sum "$(RELEASE_NAME).tar.gz" > "$(RELEASE_NAME).tar.gz.sha256" 2>/dev/null || \
		(cd "$(BUILD_DIR)" && shasum -a 256 "$(RELEASE_NAME).tar.gz" > "$(RELEASE_NAME).tar.gz.sha256")
	@file "$(RELEASE_DIR)/$(BINARY)"
	@echo "Release candidate: $(RELEASE_ARCHIVE)"

deploy-pi: release
	test -n "$(PI_HOST)"
	test -n "$(PI_USER)"
	bash packaging/deploy.sh "$(RELEASE_ARCHIVE)" "$(PI_USER)@$(PI_HOST)"

smoke:
	@set -eu; \
	: "$${HEARTHOS_SMOKE_PASSWORD:?Set HEARTHOS_SMOKE_PASSWORD to the owner password}"; \
	work=$$(mktemp -d "$${TMPDIR:-/tmp}/hearthos-smoke.XXXXXX"); \
	trap 'rm -rf "$$work"' EXIT HUP INT TERM; \
	cookies="$$work/cookies"; \
	: > "$$cookies"; \
	curl --fail --silent --show-error --cookie-jar "$$cookies" --cookie "$$cookies" --output /dev/null http://127.0.0.1:8080/api/health; \
	curl --fail --silent --show-error --cookie-jar "$$cookies" --cookie "$$cookies" --output /dev/null http://127.0.0.1:8080/api/v1/health; \
	curl --fail --silent --show-error --location --cookie-jar "$$cookies" --cookie "$$cookies" --output "$$work/auth.html" http://127.0.0.1:8080/; \
	csrf=$$(sed -n 's/.*name="csrf_token" value="\([^"]*\)".*/\1/p' "$$work/auth.html"); \
	test -n "$$csrf"; \
	if grep -q 'action="/setup"' "$$work/auth.html"; then \
		allowed_root=$$(sed -n 's/.*<textarea name="allowed_roots"[^>]*>\([^<]*\)<\/textarea>.*/\1/p' "$$work/auth.html"); \
		test -n "$$allowed_root"; \
		curl --fail --silent --show-error --cookie-jar "$$cookies" --cookie "$$cookies" --output /dev/null \
			--data-urlencode "csrf_token=$$csrf" \
			--data-urlencode "password=$$HEARTHOS_SMOKE_PASSWORD" \
			--data-urlencode "password_confirmation=$$HEARTHOS_SMOKE_PASSWORD" \
			--data-urlencode "allowed_roots=$$allowed_root" \
			http://127.0.0.1:8080/setup; \
	else \
		curl --fail --silent --show-error --cookie-jar "$$cookies" --cookie "$$cookies" --output /dev/null \
			--data-urlencode "csrf_token=$$csrf" \
			--data-urlencode "password=$$HEARTHOS_SMOKE_PASSWORD" \
			http://127.0.0.1:8080/login; \
	fi; \
	for path in /api/metrics /api/v1/applications /api/v1/files /api/v1/settings /api/v1/backups; do \
		curl --fail --silent --show-error --cookie-jar "$$cookies" --cookie "$$cookies" --output /dev/null "http://127.0.0.1:8080$$path"; \
	done; \
	for path in / /dashboard /applications /downloads /files /settings; do \
		curl --fail --silent --show-error --cookie-jar "$$cookies" --cookie "$$cookies" --output /dev/null "http://127.0.0.1:8080$$path"; \
	done; \
	for path in /static/application.css /static/application.js /static/vendor/htmx.min.js /static/vendor/alpine.min.js; do \
		curl --fail --silent --show-error --cookie-jar "$$cookies" --cookie "$$cookies" --output /dev/null "http://127.0.0.1:8080$$path"; \
	done
