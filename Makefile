BINARY := hearthos
BUILD_DIR := build
COMPOSE := docker compose -p hearthos-local -f compose.yaml

.PHONY: run docker-up docker-down test test-integration lint fmt build build-pi smoke

run:
	go run ./cmd/hearthos

docker-up:
	mkdir -p data testdata/media
	HEARTHOS_HOST_DATA_DIR="$(CURDIR)/data" HEARTHOS_HOST_MEDIA_DIR="$(CURDIR)/testdata/media" HEARTHOS_UID=$$(id -u) HEARTHOS_GID=$$(id -g) $(COMPOSE) up --build -d

docker-down:
	HEARTHOS_HOST_DATA_DIR="$(CURDIR)/data" HEARTHOS_HOST_MEDIA_DIR="$(CURDIR)/testdata/media" $(COMPOSE) down --remove-orphans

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
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" \
		-o $(BUILD_DIR)/$(BINARY)-linux-arm64 ./cmd/hearthos

smoke:
	@curl --fail --silent --show-error http://127.0.0.1:8080/api/health
	@curl --fail --silent --show-error http://127.0.0.1:8080/api/v1/health
	@curl --fail --silent --show-error --output /dev/null http://127.0.0.1:8080/api/metrics
	@curl --fail --silent --show-error --output /dev/null http://127.0.0.1:8080/api/v1/applications
	@for path in / /dashboard /applications /downloads /files /settings; do \
		curl --fail --silent --show-error --output /dev/null "http://127.0.0.1:8080$$path" || exit 1; \
	done
	@curl --fail --silent --show-error --output /dev/null http://127.0.0.1:8080/static/application.css
	@curl --fail --silent --show-error --output /dev/null http://127.0.0.1:8080/static/application.js
	@curl --fail --silent --show-error --output /dev/null http://127.0.0.1:8080/static/vendor/htmx.min.js
	@curl --fail --silent --show-error --output /dev/null http://127.0.0.1:8080/static/vendor/alpine.min.js
