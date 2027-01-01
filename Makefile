# Development entrypoints for the varve executable.
#
# Release artifacts are CGO-free per CONTRIBUTING.md. Build metadata is
# injected here so version and capability output identifies the running build.

BIN := bin/varve
PKG := ./cmd/varve

VERSION ?= $(shell git describe --tags --match 'v*' --exact-match HEAD 2>/dev/null || echo 0.5.0-dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell git log -1 --format=%cI 2>/dev/null || echo unknown)

LDFLAGS := -s -w \
	-X main.version=$(VERSION) \
	-X main.commit=$(COMMIT) \
	-X main.buildDate=$(DATE)

GOFMT := $(shell go env GOROOT)/bin/gofmt
OVERMIND_SOCKET ?= /tmp/varve-overmind-$(shell id -u).sock

export CGO_ENABLED := 0

.PHONY: build release-dry-run ui ui-check ui-deps install run test test-localstack test-fake-gcs vet fmt fmt-check generate generate-check check race clean dev dev-start dev-stop dev-status help

## ui: rebuild the embedded UI bundle in internal/ui/dist
ui: ui-deps
	npm run build --prefix ui

## ui-check: rebuild the bundle and exercise the embedded-UI build
ui-check: ui
	go test -tags embedui ./internal/ui

ui-deps:
	@test -d ui/node_modules || npm ci --prefix ui

## build: rebuild the UI bundle, then compile the executable into bin/
build: ui
	go build -tags embedui -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) $(PKG)

## release-dry-run: build archives and checksums from a clean clone of HEAD
release-dry-run:
	./scripts/release/build.sh

## install: install varve into $(go env GOPATH)/bin, on PATH
install: ui
	go install -tags embedui -trimpath -ldflags '$(LDFLAGS)' $(PKG)

## run: build and run; pass arguments with ARGS="status"
run: build
	./$(BIN) $(ARGS)

## test: run the module test suite
test:
	go test ./...

## test-localstack: require and run the pre-provider LocalStack integration gate
test-localstack:
	VARVE_REQUIRE_LOCALSTACK=1 go test -count=1 ./internal/service -run '^TestBucketRefreshAgainstLocalStack$$'

## test-fake-gcs: require and run the native GCS emulator integration gate
test-fake-gcs:
	VARVE_REQUIRE_FAKE_GCS=1 go test -count=1 ./internal/service -run '^(TestBucketRefreshAgainstFakeGCSServer|TestBucketInventoryAgainstFakeGCSServer)$$'

## vet: run the standard vet analyzers
vet:
	go vet ./...

## fmt: format all Go sources in place
fmt:
	$(GOFMT) -w cmd internal

## fmt-check: fail if any Go source is unformatted
fmt-check:
	@unformatted=$$($(GOFMT) -l cmd internal); \
	if [ -n "$$unformatted" ]; then \
		echo "unformatted files:"; echo "$$unformatted"; exit 1; \
	fi

## generate: regenerate OpenAPI types, command-line help and reference pages, and sqlc queries
generate: ui-deps
	go run ./internal/storage/optiongen api/v1/cli/commands
	go run ./internal/contracttool bundle --tree api/v1 --out api/v1
	go generate ./internal/apiv1 ./internal/cli ./internal/server
	go run ./internal/sqlite/schemagen internal/sqlite/schema.gen.sql
	go tool sqlc generate -f internal/sqlite/sqlc.yaml
	npm run generate:api:v1 --prefix ui

## generate-check: fail if committed generated output is stale
# Rate-card snapshots are excluded because their generators fetch live prices.
# The reference folder is compared with a fresh rendering before generate can
# rewrite or prune it, so a hand edit, a missing page or a stray page fails.
generate-check:
	go run ./internal/storage/optiongen -check api/v1/cli/commands
	go test -count=1 ./internal/contracttool -run '^TestCommittedBundles$$'
	scratch=$$(mktemp -d) && trap 'rm -rf "$$scratch"' EXIT && \
	go run ./internal/cli/helpgen -reference api/v1/cli.yaml api/v1/openapi.yaml "$$scratch" && \
	diff -r "$$scratch" docs/reference
	$(MAKE) --no-print-directory generate
	git diff --exit-code --name-only HEAD -- internal/apiv1/api.gen.go internal/cli/help.gen.go internal/server/bound_operations.gen.go api/v1/protocols.json api/v1/report-formats.json internal/sqlite/schema.gen.sql internal/sqlite/sqlcgen internal/sqlite/childsqlc ui/src/api/v1.gen.ts ui/src/api/vocabulary.gen.ts ui/src/api/optionFlags.gen.ts
	! git status --porcelain --untracked-files=all -- docs/reference | grep .

## check: the completed-slice gate from CONTRIBUTING.md
check: fmt-check vet test ui-check

## race: run the suite under the race detector (milestone gate); RACE_PACKAGES names a part of it
RACE_PACKAGES ?= ./...
race:
	CGO_ENABLED=1 go test -race -count=1 -timeout=40m $(RACE_PACKAGES)

## clean: remove build output
clean:
	rm -rf bin

## dev: run the API and development UI together in the foreground
dev:
	@test -f .env.dev || { echo "create .env.dev from .env.dev.example" >&2; exit 2; }
	@command -v overmind >/dev/null || { echo "overmind is required for development services" >&2; exit 2; }
	@trap '$(MAKE) --no-print-directory dev-stop; exit 130' INT; \
	trap '$(MAKE) --no-print-directory dev-stop; exit 143' TERM; \
	OVERMIND_SOCKET="$(OVERMIND_SOCKET)" overmind start --no-port & \
	wait $$!

## dev-start: start the API and development UI in the background
dev-start:
	@test -f .env.dev || { echo "create .env.dev from .env.dev.example" >&2; exit 2; }
	@command -v overmind >/dev/null || { echo "overmind is required for development services" >&2; exit 2; }
	OVERMIND_SOCKET="$(OVERMIND_SOCKET)" overmind start --daemonize --no-port

## dev-stop: stop the foreground or background development API and UI
dev-stop:
	@command -v lsof >/dev/null || { echo "lsof is required to stop unresponsive development services" >&2; exit 2; }
	@socket="$(OVERMIND_SOCKET)"; \
	OVERMIND_SOCKET="$$socket" overmind quit || true; \
	for _ in 1 2 3; do \
		if [ ! -S "$$socket" ]; then exit 0; fi; \
		sleep 1; \
	done; \
	pid="$$(lsof -t -- "$$socket" 2>/dev/null | head -n 1)"; \
	if [ -z "$$pid" ]; then \
		rm -f "$$socket"; \
		exit 0; \
	fi; \
	command="$$(ps -p "$$pid" -o args=)"; \
	case "$$command" in \
		"overmind start --no-port"|"overmind start --daemonize --no-port") ;; \
		*) echo "refusing to remove socket owned by $$command" >&2; exit 1 ;; \
	esac; \
	tmux_socket="$$(ps -o args= --ppid "$$pid" | sed -n 's/.*tmux -C -L \([^ ]*\).*/\1/p' | head -n 1)"; \
	echo "overmind did not stop; terminating unresponsive supervisor $$pid" >&2; \
	kill -TERM "$$pid" || true; \
	for _ in 1 2 3; do \
		if ! kill -0 "$$pid" 2>/dev/null; then break; fi; \
		sleep 1; \
	done; \
	if kill -0 "$$pid" 2>/dev/null; then kill -KILL "$$pid"; fi; \
	if [ -n "$$tmux_socket" ]; then tmux -L "$$tmux_socket" kill-server 2>/dev/null || true; fi; \
	rm -f "$$socket"

## dev-status: show whether the background development API and UI are running
dev-status:
	OVERMIND_SOCKET="$(OVERMIND_SOCKET)" overmind status

## help: list available targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## /  make /'
