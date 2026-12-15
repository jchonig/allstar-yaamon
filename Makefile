APP      := yaamon

# Overridable by coverage-all to build an instrumented image.
BUILD_TAG  ?= yaamon:dev
BUILD_ARGS ?=
VERSION  := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
REPO_URL := $(shell git remote get-url origin 2>/dev/null | sed 's|git@github.com:|https://github.com/|;s|\.git$$||')

# Builder image for tests, lint, and deps — Debian-based so the race detector works.
BUILDER := golang:1.27

# Mount the host Go module and build caches so Docker runs don't re-download modules.
GOMODCACHE := $(shell go env GOMODCACHE 2>/dev/null || echo $(HOME)/go/pkg/mod)
GOCACHE    := $(shell go env GOCACHE    2>/dev/null || echo $(HOME)/.cache/go-build)

DOCKER_GO := docker run --rm \
  -v "$(CURDIR):/src" \
  -v "$(GOMODCACHE):/go/pkg/mod" \
  -v "$(GOCACHE):/root/.cache/go-build" \
  -w /src \
  $(BUILDER)

PLAYWRIGHT_IMAGE := mcr.microsoft.com/playwright:v1.66.0-jammy

# Linter images, pinned so local runs, the pre-commit hook and CI agree.
GOLANGCI_LINT_IMAGE := golangci/golangci-lint:v2.16.0
MARKDOWNLINT_IMAGE  := davidanson/markdownlint-cli2:v0.24.2

# Security scanners, pinned like the linters. TRIVY_CACHE keeps Trivy's
# vulnerability database between runs; TRIVY_ARGS adds options such as
# `--format sarif --output trivy.sarif` (CI uses it for code scanning).
GOVULNCHECK_VERSION := v1.11.0
TRIVY_IMAGE         := aquasec/trivy:0.77.0
TRIVY_CACHE         ?= $(HOME)/.cache/trivy
TRIVY_ARGS          ?=
TRIVY := docker run --rm \
  -v "$(CURDIR):/src" \
  -v "$(TRIVY_CACHE):/root/.cache/trivy" \
  -w /src \
  $(TRIVY_IMAGE)

# Coverage: raw data goes under COVER_DIR; `make coverage-all` fails when
# the combined unit + integration total drops below COVERAGE_MIN percent.
# It runs the integration suite on a fresh database (not test/data), so
# the total is the same locally and in CI.
# Raise COVERAGE_MIN whenever coverage goes up.
COVER_DIR    := test/coverage
COVERAGE_MIN := 60

# Image the integration targets run; coverage-all swaps in an
# instrumented build and mounts GOCOVERDIR into the container.
TEST_IMAGE ?= yaamon:dev
TEST_COVER ?=
TEST_DATA  ?= test/data

# Names and credentials used by the integration test setup.
TEST_NET             := yaamon-test-net
TEST_SUT             := yaamon-sut
TEST_ADMIN_PASSWORD  := testpassword
TEST_VIEWER_PASSWORD := viewerpassword

.PHONY: all build build-multi test test-unit coverage coverage-all lint lint-go lint-md deps check \
        scan vulncheck scan-config scan-image \
        check-whitespace check-tidy check-docs-index docs-index compile run stop logs watch \
        test-integration test-integration-basepath test-integration-basepath-fresh test-puid e2e e2e-dev snapshot \
        test-deb-integration test-deb \
        install-hooks install-service uninstall-service version clean cleanall

## Default — build the yaamon Docker image for the current platform.
all: build

## Build the Docker image.
build:
	docker build \
	  --build-arg TARGETOS=linux \
	  --build-arg TARGETARCH=$(shell uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/') \
	  --build-arg REPO_URL=$(REPO_URL) \
	  $(BUILD_ARGS) \
	  -t $(BUILD_TAG) .

## Build multi-arch Docker image (requires buildx).
build-multi:
	docker buildx build --platform linux/amd64,linux/arm64 --build-arg REPO_URL=$(REPO_URL) -t yaamon:dev .

## Full test suite: pre-commit checks → unit tests → build image → integration tests → e2e.
test: check test-unit build test-integration test-puid e2e

## Run unit tests inside Docker.
test-unit:
	$(DOCKER_GO) go test ./... -race -count=1

## Run unit tests with coverage of all packages (calls across packages count).
## Writes coverage.out and coverage.html and prints the total.
coverage:
	rm -rf $(COVER_DIR) && mkdir -p $(COVER_DIR)/unit
	$(DOCKER_GO) sh -c "go test ./... -count=1 -cover -coverpkg=./... -args -test.gocoverdir=/src/$(COVER_DIR)/unit && scripts/coverage-report.sh $(COVER_DIR)/unit"

## Combined coverage: unit tests plus the integration suite run against a
## coverage-instrumented image. Fails below COVERAGE_MIN percent.
coverage-all:
	rm -rf $(COVER_DIR) && mkdir -p $(COVER_DIR)/unit $(COVER_DIR)/integration
	chmod a+w $(COVER_DIR)/integration
	$(DOCKER_GO) go test ./... -count=1 -cover -coverpkg=./... -args -test.gocoverdir=/src/$(COVER_DIR)/unit
	$(MAKE) build BUILD_ARGS="--build-arg GO_COVER=1" BUILD_TAG=yaamon:cover
	$(MAKE) test-integration TEST_IMAGE=yaamon:cover TEST_COVER=$(COVER_DIR)/integration TEST_DATA=$(COVER_DIR)/data
	$(DOCKER_GO) scripts/coverage-report.sh $(COVER_DIR)/unit,$(COVER_DIR)/integration $(COVERAGE_MIN)

## Run all linters inside Docker: Go code and Markdown.
lint: lint-go lint-md

## Lint Go code (configured in .golangci.yml), integration tests included.
lint-go:
	docker run --rm \
	  -v "$(CURDIR):/src" \
	  -v "$(GOMODCACHE):/go/pkg/mod" \
	  -w /src \
	  $(GOLANGCI_LINT_IMAGE) golangci-lint run ./...

## Lint every Markdown file (configured in .markdownlint-cli2.yaml).
lint-md:
	docker run --rm -v "$(CURDIR):/workdir" $(MARKDOWNLINT_IMAGE) "**/*.md"

## Run all security scans: Go vulnerabilities, config files, and the image.
scan: vulncheck scan-config scan-image

## Report known vulnerabilities in code paths YAAMon actually calls.
vulncheck:
	$(DOCKER_GO) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

## Scan Dockerfiles and the tree for misconfigurations and leaked secrets.
## Accepted findings are listed, with reasons, in .trivyignore.
scan-config:
	$(TRIVY) fs --quiet --exit-code 1 --scanners misconfig,secret \
	  --skip-dirs e2e/node_modules --skip-dirs test/data $(TRIVY_ARGS) .

## Scan the built image for fixable HIGH and CRITICAL vulnerabilities in
## Alpine packages and the yaamon binary.
scan-image: build
	docker save $(BUILD_TAG) -o .trivy-image.tar
	$(TRIVY) image --quiet --exit-code 1 --scanners vuln \
	  --severity HIGH,CRITICAL --ignore-unfixed \
	  --input .trivy-image.tar $(TRIVY_ARGS); \
	  status=$$?; rm -f .trivy-image.tar; exit $$status

## Tidy and verify go.mod/go.sum inside Docker.
deps:
	$(DOCKER_GO) sh -c "go mod tidy && go mod verify"

## Check for trailing whitespace in tracked source files.
check-whitespace:
	@if git grep -In '[[:blank:]]$$' -- '*.go' '*.html' '*.yaml' '*.yml' '*.md'; then \
	  echo "ERROR: trailing whitespace found (see above)"; exit 1; \
	fi
	@echo "Whitespace OK."

## Verify go.mod and go.sum are tidy (fails if go mod tidy would make changes).
check-tidy:
	$(DOCKER_GO) sh -c 'git config --global --add safe.directory /src && go mod tidy && STATUS=$$(git diff go.mod go.sum) && test -z "$$STATUS" || (echo "go.mod/go.sum changed after go mod tidy:"; git diff go.mod go.sum; exit 1)'

## Regenerate docs/README.md table of contents from the docs tree.
docs-index:
	./scripts/gen-docs-index.sh

## Fail if docs/README.md is out of date with the docs tree.
check-docs-index:
	@./scripts/gen-docs-index.sh
	@STATUS=$$(git diff docs/README.md); \
	if [ -n "$$STATUS" ]; then \
	  echo "docs/README.md is out of date — run 'make docs-index' and commit the result"; \
	  git diff docs/README.md; \
	  exit 1; \
	fi
	@echo "docs/README.md OK."

## Run all pre-commit checks: whitespace, module tidy, docs index, and lint.
check: check-whitespace check-tidy check-docs-index lint

## Install git pre-commit hook that runs 'make check' before every commit.
install-hooks:
	@printf '#!/bin/sh\nmake -C "$(CURDIR)" check\n' > .git/hooks/pre-commit
	@chmod +x .git/hooks/pre-commit
	@echo "pre-commit hook installed."

## Cross-compile for the dev container (linux, native arch, no CGO).
## While 'make watch' is running, this triggers a fast container restart instead of a full image rebuild.
compile:
	$(DOCKER_GO) sh -c "CGO_ENABLED=0 GOOS=linux go build -ldflags \"-s -w -X allstar-yaamon/internal/config.DefaultFooterURL=$(REPO_URL) -X allstar-yaamon/internal/version.Version=$(VERSION)\" -o test/yaamon ."

## Start the server in the background on http://localhost:8080.
## test/config/ is mounted read-only at /etc/yaamon; test/data/ persists the DB at /var/lib/yaamon.
## Override credentials: TEST_ADMIN_PASSWORD=xxx TEST_VIEWER_PASSWORD=xxx make run
run:
	mkdir -p test/data
	docker compose -f test/docker-compose.yml up -d --build

## Stop the server.
stop:
	docker compose -f test/docker-compose.yml down

## Follow server logs.
logs:
	docker compose -f test/docker-compose.yml logs -f

## Start docker-compose in foreground watch mode.
## Automatically rebuilds the image when Go sources or templates change.
## For faster iteration, run 'make compile' in a second terminal to do a
## binary-only swap (sync+restart) without a full image rebuild.
watch:
	docker compose -f test/docker-compose.yml watch

## Integration tests: start the yaamon container and a Go test runner on a shared
## Docker network. test/data/ is preserved after the run for post-failure inspection.
test-integration:
	@docker rm -f $(TEST_SUT) 2>/dev/null; \
	docker network rm $(TEST_NET) 2>/dev/null; \
	mkdir -p $(TEST_DATA) && chmod a+w $(TEST_DATA); \
	docker network create $(TEST_NET); \
	docker run -d \
	  --name $(TEST_SUT) \
	  --network $(TEST_NET) \
	  -v "$(CURDIR)/test/config:/etc/yaamon:ro" \
	  -v "$(CURDIR)/$(TEST_DATA):/var/lib/yaamon" \
	  -e YAAMON_STATE_FILE=/etc/yaamon/state.yaml \
	  -e YAAMON_APPLY_RESET_PASSWORDS=1 \
	  -e TEST_ADMIN_PASSWORD=testpassword \
	  -e TEST_VIEWER_PASSWORD=viewerpassword \
	  $(if $(TEST_COVER),-v "$(CURDIR)/$(TEST_COVER):/coverdata" -e GOCOVERDIR=/coverdata) \
	  $(TEST_IMAGE); \
	echo "Waiting for server..."; \
	if ! timeout 30 sh -c 'until docker exec $(TEST_SUT) curl -sf http://localhost/health >/dev/null 2>&1; do sleep 1; done'; then \
	  echo "Server did not start in 30s — container logs:"; \
	  docker logs $(TEST_SUT); \
	  docker stop $(TEST_SUT) >/dev/null 2>&1; \
	  docker rm   $(TEST_SUT) >/dev/null 2>&1; \
	  docker network rm $(TEST_NET) >/dev/null 2>&1; \
	  exit 1; \
	fi; \
	echo "Server ready. Running integration tests..."; \
	docker run --rm \
	  --network $(TEST_NET) \
	  -v "$(CURDIR):/src" \
	  -v "$(GOMODCACHE):/go/pkg/mod" \
	  -v "$(GOCACHE):/root/.cache/go-build" \
	  -w /src \
	  -e YAAMON_TEST_URL=http://$(TEST_SUT):80 \
	  -e TEST_ADMIN_PASSWORD=testpassword \
	  -e TEST_VIEWER_PASSWORD=viewerpassword \
	  $(BUILDER) \
	  go test ./integration_tests/... -count=1 -v -tags=integration -timeout=120s; \
	EXIT=$$?; \
	docker stop $(TEST_SUT) >/dev/null 2>&1; \
	docker rm   $(TEST_SUT) >/dev/null 2>&1; \
	docker network rm $(TEST_NET) >/dev/null 2>&1; \
	exit $$EXIT

## Run integration tests with server.base_path=/yaamon to verify sub-path routing.
TEST_NET_BP  := yaamon-test-bp-net
TEST_SUT_BP  := yaamon-sut-bp
test-integration-basepath: build
	@docker rm -f $(TEST_SUT_BP) 2>/dev/null; \
	docker network rm $(TEST_NET_BP) 2>/dev/null; \
	mkdir -p test/data-bp && chmod a+w test/data-bp; \
	docker network create $(TEST_NET_BP); \
	docker run -d \
	  --name $(TEST_SUT_BP) \
	  --network $(TEST_NET_BP) \
	  -v "$(CURDIR)/test/config-basepath:/etc/yaamon:ro" \
	  -v "$(CURDIR)/test/data-bp:/var/lib/yaamon" \
	  -e YAAMON_STATE_FILE=/etc/yaamon/state.yaml \
	  -e YAAMON_APPLY_RESET_PASSWORDS=1 \
	  -e TEST_ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e TEST_VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  yaamon:dev; \
	echo "Waiting for base-path server..."; \
	if ! timeout 30 sh -c 'until docker exec $(TEST_SUT_BP) curl -sf http://localhost/health >/dev/null 2>&1; do sleep 1; done'; then \
	  echo "Server did not start in 30s — container logs:"; \
	  docker logs $(TEST_SUT_BP); \
	  docker stop $(TEST_SUT_BP) >/dev/null 2>&1; \
	  docker rm   $(TEST_SUT_BP) >/dev/null 2>&1; \
	  docker network rm $(TEST_NET_BP) >/dev/null 2>&1; \
	  exit 1; \
	fi; \
	echo "Server ready. Running base-path integration tests..."; \
	docker run --rm \
	  --network $(TEST_NET_BP) \
	  -v "$(CURDIR):/src" \
	  -v "$(GOMODCACHE):/go/pkg/mod" \
	  -v "$(GOCACHE):/root/.cache/go-build" \
	  -w /src \
	  -e YAAMON_TEST_URL=http://$(TEST_SUT_BP):80 \
	  -e YAAMON_TEST_BASEPATH_URL=http://$(TEST_SUT_BP):80 \
	  -e YAAMON_TEST_BASEPATH=/yaamon \
	  -e TEST_ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e TEST_VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  $(BUILDER) \
	  go test ./integration_tests/... -count=1 -v -tags=integration -run TestBasePath -timeout=120s; \
	EXIT=$$?; \
	docker stop $(TEST_SUT_BP) >/dev/null 2>&1; \
	docker rm   $(TEST_SUT_BP) >/dev/null 2>&1; \
	docker network rm $(TEST_NET_BP) >/dev/null 2>&1; \
	exit $$EXIT

## Run base-path integration tests against a fresh server with no users (tests setup guard).
TEST_NET_BP_FRESH  := yaamon-test-bp-fresh-net
TEST_SUT_BP_FRESH  := yaamon-sut-bp-fresh
test-integration-basepath-fresh: build
	@docker rm -f $(TEST_SUT_BP_FRESH) 2>/dev/null; \
	docker network rm $(TEST_NET_BP_FRESH) 2>/dev/null; \
	rm -rf test/data-bp-fresh && mkdir -p test/data-bp-fresh && chmod a+w test/data-bp-fresh; \
	docker network create $(TEST_NET_BP_FRESH); \
	docker run -d \
	  --name $(TEST_SUT_BP_FRESH) \
	  --network $(TEST_NET_BP_FRESH) \
	  -v "$(CURDIR)/test/config-basepath-fresh:/etc/yaamon:ro" \
	  -v "$(CURDIR)/test/data-bp-fresh:/var/lib/yaamon" \
	  yaamon:dev; \
	echo "Waiting for fresh base-path server..."; \
	if ! timeout 30 sh -c 'until docker exec $(TEST_SUT_BP_FRESH) curl -sf http://localhost/health >/dev/null 2>&1; do sleep 1; done'; then \
	  echo "Server did not start in 30s — container logs:"; \
	  docker logs $(TEST_SUT_BP_FRESH); \
	  docker stop $(TEST_SUT_BP_FRESH) >/dev/null 2>&1; \
	  docker rm   $(TEST_SUT_BP_FRESH) >/dev/null 2>&1; \
	  docker network rm $(TEST_NET_BP_FRESH) >/dev/null 2>&1; \
	  exit 1; \
	fi; \
	echo "Server ready. Running fresh base-path integration tests..."; \
	docker run --rm \
	  --network $(TEST_NET_BP_FRESH) \
	  -v "$(CURDIR):/src" \
	  -v "$(GOMODCACHE):/go/pkg/mod" \
	  -v "$(GOCACHE):/root/.cache/go-build" \
	  -w /src \
	  -e YAAMON_TEST_URL=http://$(TEST_SUT_BP_FRESH):80 \
	  -e YAAMON_TEST_BASEPATH_FRESH_URL=http://$(TEST_SUT_BP_FRESH):80 \
	  -e YAAMON_TEST_BASEPATH=/yaamon \
	  $(BUILDER) \
	  go test ./integration_tests/... -count=1 -v -tags=integration -run TestBasePathFresh -timeout=60s; \
	EXIT=$$?; \
	docker stop $(TEST_SUT_BP_FRESH) >/dev/null 2>&1; \
	docker rm   $(TEST_SUT_BP_FRESH) >/dev/null 2>&1; \
	docker network rm $(TEST_NET_BP_FRESH) >/dev/null 2>&1; \
	exit $$EXIT

## Verify PUID/PGID entrypoint: start container as uid/gid 1234, confirm server
## starts healthy and PID 1 runs as that uid.
TEST_SUT_PUID := yaamon-sut-puid
TEST_PUID     := 1234
TEST_PGID     := 1234
test-puid: build
	@docker rm -f $(TEST_SUT_PUID) 2>/dev/null; \
	docker network rm $(TEST_NET)-puid 2>/dev/null; \
	mkdir -p test/puid-data; \
	docker network create $(TEST_NET)-puid; \
	docker run -d \
	  --name $(TEST_SUT_PUID) \
	  --network $(TEST_NET)-puid \
	  -v "$(CURDIR)/test/config:/etc/yaamon:ro" \
	  -v "$(CURDIR)/test/puid-data:/var/lib/yaamon" \
	  -e YAAMON_STATE_FILE=/etc/yaamon/state.yaml \
	  -e TEST_ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e TEST_VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  -e PUID=$(TEST_PUID) \
	  -e PGID=$(TEST_PGID) \
	  yaamon:dev; \
	echo "Waiting for server with PUID=$(TEST_PUID) PGID=$(TEST_PGID)..."; \
	if ! timeout 30 sh -c 'until docker exec $(TEST_SUT_PUID) curl -sf http://localhost/health >/dev/null 2>&1; do sleep 1; done'; then \
	  echo "FAIL: server did not start — container logs:"; \
	  docker logs $(TEST_SUT_PUID); \
	  docker stop $(TEST_SUT_PUID) >/dev/null 2>&1; \
	  docker rm   $(TEST_SUT_PUID) >/dev/null 2>&1; \
	  docker network rm $(TEST_NET)-puid >/dev/null 2>&1; \
	  rm -rf test/puid-data; \
	  exit 1; \
	fi; \
	ACTUAL_UID=$$(docker exec $(TEST_SUT_PUID) sh -c 'grep "^Uid:" /proc/1/status | cut -f2'); \
	ACTUAL_GID=$$(docker exec $(TEST_SUT_PUID) sh -c 'grep "^Gid:" /proc/1/status | cut -f2'); \
	FAIL=0; \
	if [ "$$ACTUAL_UID" != "$(TEST_PUID)" ]; then \
	  echo "FAIL: expected uid=$(TEST_PUID), got uid=$$ACTUAL_UID"; FAIL=1; \
	fi; \
	if [ "$$ACTUAL_GID" != "$(TEST_PGID)" ]; then \
	  echo "FAIL: expected gid=$(TEST_PGID), got gid=$$ACTUAL_GID"; FAIL=1; \
	fi; \
	docker stop $(TEST_SUT_PUID) >/dev/null 2>&1; \
	docker rm   $(TEST_SUT_PUID) >/dev/null 2>&1; \
	docker network rm $(TEST_NET)-puid >/dev/null 2>&1; \
	rm -rf test/puid-data; \
	if [ "$$FAIL" = "1" ]; then exit 1; fi; \
	echo "PASS: server running as uid=$$ACTUAL_UID gid=$$ACTUAL_GID"

## e2e starts from an empty database (seeded from test/config/state.yaml),
## so results don't depend on what earlier test runs left behind.
E2E_DATA := test/data-e2e

## End-to-end browser tests: starts a fresh SUT, runs Playwright, then tears down.
e2e: build
	@docker rm -f $(TEST_SUT) 2>/dev/null; \
	docker network rm $(TEST_NET) 2>/dev/null; \
	rm -rf $(E2E_DATA) && mkdir -p $(E2E_DATA) && chmod a+w $(E2E_DATA); \
	docker network create $(TEST_NET); \
	docker run -d \
	  --name $(TEST_SUT) \
	  --network $(TEST_NET) \
	  -v "$(CURDIR)/test/config:/etc/yaamon:ro" \
	  -v "$(CURDIR)/$(E2E_DATA):/var/lib/yaamon" \
	  -e YAAMON_STATE_FILE=/etc/yaamon/state.yaml \
	  -e TEST_ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e TEST_VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  yaamon:dev; \
	echo "Waiting for server..."; \
	if ! timeout 30 sh -c 'until docker exec $(TEST_SUT) curl -sf http://localhost/health >/dev/null 2>&1; do sleep 1; done'; then \
	  echo "Server did not start in 30s — container logs:"; \
	  docker logs $(TEST_SUT); \
	  docker stop $(TEST_SUT) >/dev/null 2>&1; \
	  docker rm   $(TEST_SUT) >/dev/null 2>&1; \
	  docker network rm $(TEST_NET) >/dev/null 2>&1; \
	  exit 1; \
	fi; \
	echo "Server ready. Running Playwright tests..."; \
	docker run --rm \
	  --network $(TEST_NET) \
	  -v "$(CURDIR)/e2e:/e2e" \
	  -w /e2e \
	  -e YAAMON_URL=http://$(TEST_SUT):80 \
	  -e ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  -e CI \
	  $(PLAYWRIGHT_IMAGE) \
	  sh -c "npm install --silent && npx playwright test"; \
	EXIT=$$?; \
	docker stop $(TEST_SUT) >/dev/null 2>&1; \
	docker rm   $(TEST_SUT) >/dev/null 2>&1; \
	docker network rm $(TEST_NET) >/dev/null 2>&1; \
	exit $$EXIT

## Run Playwright tests against the already-running dev server (make run).
e2e-dev:
	docker run --rm \
	  -v "$(CURDIR)/e2e:/e2e" \
	  -w /e2e \
	  -e YAAMON_URL=http://host.docker.internal:8080 \
	  -e ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  $(PLAYWRIGHT_IMAGE) \
	  sh -c "npm install --silent && npx playwright test"

## Local GoReleaser snapshot (builds all release artifacts without publishing).
snapshot:
	goreleaser release --snapshot --clean

## Run integration tests against the installed .deb package.
## Expects a dist/*_linux_amd64.deb to already exist (run 'make snapshot' or the goreleaser CI step first).
test-deb-integration:
	@DEB=$$(ls dist/*_linux_amd64.deb 2>/dev/null | head -1) && \
	test -n "$$DEB" || { echo "No amd64 .deb in dist/ — run 'make snapshot' first"; exit 1; }; \
	docker build --build-arg DEB=$$DEB -t yaamon:deb-test -f test/Dockerfile.deb .; \
	docker rm -f $(TEST_SUT) 2>/dev/null; \
	docker network rm $(TEST_NET) 2>/dev/null; \
	mkdir -p test/data && chmod a+w test/data; \
	docker network create $(TEST_NET); \
	docker run -d \
	  --name $(TEST_SUT) \
	  --network $(TEST_NET) \
	  -v "$(CURDIR)/test/config:/etc/yaamon:ro" \
	  -v "$(CURDIR)/test/data:/var/lib/yaamon" \
	  -e YAAMON_STATE_FILE=/etc/yaamon/state.yaml \
	  -e YAAMON_APPLY_RESET_PASSWORDS=1 \
	  -e TEST_ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e TEST_VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  yaamon:deb-test; \
	echo "Waiting for .deb server..."; \
	if ! timeout 30 sh -c 'until docker exec $(TEST_SUT) curl -sf http://localhost/health >/dev/null 2>&1; do sleep 1; done'; then \
	  echo "Server did not start in 30s — container logs:"; \
	  docker logs $(TEST_SUT); \
	  docker stop $(TEST_SUT) >/dev/null 2>&1; \
	  docker rm   $(TEST_SUT) >/dev/null 2>&1; \
	  docker network rm $(TEST_NET) >/dev/null 2>&1; \
	  exit 1; \
	fi; \
	echo "Server ready. Running integration tests against .deb..."; \
	docker run --rm \
	  --network $(TEST_NET) \
	  -v "$(CURDIR):/src" \
	  -v "$(GOMODCACHE):/go/pkg/mod" \
	  -v "$(GOCACHE):/root/.cache/go-build" \
	  -w /src \
	  -e YAAMON_TEST_URL=http://$(TEST_SUT):80 \
	  -e TEST_ADMIN_PASSWORD=$(TEST_ADMIN_PASSWORD) \
	  -e TEST_VIEWER_PASSWORD=$(TEST_VIEWER_PASSWORD) \
	  $(BUILDER) \
	  go test ./integration_tests/... -count=1 -v -tags=integration -timeout=120s; \
	EXIT=$$?; \
	docker stop $(TEST_SUT) >/dev/null 2>&1; \
	docker rm   $(TEST_SUT) >/dev/null 2>&1; \
	docker network rm $(TEST_NET) >/dev/null 2>&1; \
	exit $$EXIT

## Build a GoReleaser snapshot (.deb only, no Docker) and run integration tests against it.
test-deb:
	goreleaser release --snapshot --clean --skip=docker
	$(MAKE) test-deb-integration

## Install and enable systemd service on a Linux host (not for Docker installs).
install-service:
	sudo cp contrib/yaamon.service /etc/systemd/system/
	sudo systemctl daemon-reload
	sudo systemctl enable yaamon
	sudo systemctl start yaamon
	@echo "Service started. Check: sudo systemctl status yaamon"

uninstall-service:
	sudo systemctl stop yaamon    || true
	sudo systemctl disable yaamon || true
	sudo rm -f /etc/systemd/system/yaamon.service
	sudo systemctl daemon-reload

## Remove build artifacts.
clean:
	rm -rf coverage.out coverage.html $(COVER_DIR)

## Remove build artifacts and test state (DB, WAL files).
cleanall: clean
	rm -rf test/data/

version:
	@echo $(VERSION)
