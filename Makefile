SHELL := /bin/bash
APP_VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "0.1.0-dev")
BUILD_TIME  := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS     := -s -w -X github.com/alcorops/alcorops/internal/shared/version.Version=$(APP_VERSION) -X github.com/alcorops/alcorops/internal/shared/version.BuildTime=$(BUILD_TIME)
# Node agent upgrades compare semver versions; bump AGENT_VERSION whenever agent code changes.
AGENT_VERSION ?= v0.1.1
AGENT_LDFLAGS := -s -w -X github.com/alcorops/alcorops/internal/shared/version.Version=$(AGENT_VERSION) -X github.com/alcorops/alcorops/internal/shared/version.BuildTime=$(BUILD_TIME)

DIST_DIR    := dist
SKILL_NAME  := alcorops-model-deploy
SKILL_VERSION ?= v0.1.0
SKILL_ZIP   := $(DIST_DIR)/$(SKILL_NAME)-$(SKILL_VERSION).zip
DOCKER_TAG  ?= alcorops:latest

.PHONY: all vet test web-install web-typecheck web-build web-dev build-agent build-agent-amd64 build-agent-arm64 build-agents build-server build-server-arm64 build-linux build-linux-arm64 package-skill docker-build docker-build-amd64 docker-build-arm64 docker-save docker-save-amd64 docker-save-arm64 clean

all: vet test web-typecheck build-linux package-skill

vet:
	go vet ./...

test:
	go test -race -v ./internal/...

web-install:
	pnpm --dir web install --frozen-lockfile

web-typecheck:
	pnpm --dir web typecheck

web-build:
	pnpm --dir web build

web-dev:
	pnpm --dir web dev

build-agent:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(AGENT_LDFLAGS)" -o $(DIST_DIR)/alcorops-agent ./cmd/agent
	@printf '%s\n%s\n' "$(AGENT_VERSION)" "$(BUILD_TIME)" > $(DIST_DIR)/alcorops-agent.version

build-agent-amd64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(AGENT_LDFLAGS)" -o $(DIST_DIR)/alcorops-agent-linux-amd64 ./cmd/agent
	@printf '%s\n%s\n' "$(AGENT_VERSION)" "$(BUILD_TIME)" > $(DIST_DIR)/alcorops-agent-linux-amd64.version

build-agent-arm64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(AGENT_LDFLAGS)" -o $(DIST_DIR)/alcorops-agent-linux-arm64 ./cmd/agent
	@printf '%s\n%s\n' "$(AGENT_VERSION)" "$(BUILD_TIME)" > $(DIST_DIR)/alcorops-agent-linux-arm64.version

build-agents: build-agent-amd64 build-agent-arm64

build-server: web-build
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags embedweb -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/alcorops-server ./cmd/server

build-server-arm64: web-build
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags embedweb -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/alcorops-server-linux-arm64 ./cmd/server

build-linux: build-agent build-server

build-linux-arm64: build-agent-arm64 build-server-arm64

package-skill:
	@mkdir -p $(DIST_DIR)
	@rm -f $(SKILL_ZIP)
	@TMPDIR=$$(mktemp -d); \
	trap 'rm -rf "$$TMPDIR"' EXIT; \
	mkdir -p "$$TMPDIR/$(SKILL_NAME)"; \
	cp -R skills/$(SKILL_NAME)/. "$$TMPDIR/$(SKILL_NAME)/"; \
	mkdir -p "$$TMPDIR/$(SKILL_NAME)/templates"; \
	cp -R templates/. "$$TMPDIR/$(SKILL_NAME)/templates/"; \
	find "$$TMPDIR" -name '.DS_Store' -o -name '._*' -delete; \
	(cd "$$TMPDIR" && COPYFILE_DISABLE=1 zip -rq "$(CURDIR)/$(SKILL_ZIP)" "$(SKILL_NAME)")
	@echo "Packaged standalone skill: $(SKILL_ZIP)"

docker-build:
	docker build --build-arg APP_VERSION=$(APP_VERSION) --build-arg AGENT_VERSION=$(AGENT_VERSION) --build-arg BUILD_TIME=$(BUILD_TIME) -f deploy/server/Dockerfile -t $(DOCKER_TAG) .

docker-build-amd64:
	docker build --platform linux/amd64 --build-arg APP_VERSION=$(APP_VERSION) --build-arg AGENT_VERSION=$(AGENT_VERSION) --build-arg BUILD_TIME=$(BUILD_TIME) -f deploy/server/Dockerfile -t $(DOCKER_TAG) .

docker-build-arm64:
	docker build --platform linux/arm64 --build-arg APP_VERSION=$(APP_VERSION) --build-arg AGENT_VERSION=$(AGENT_VERSION) --build-arg BUILD_TIME=$(BUILD_TIME) -f deploy/server/Dockerfile -t $(DOCKER_TAG) .

docker-save: docker-build
	@mkdir -p $(DIST_DIR)
	docker save $(DOCKER_TAG) | gzip > $(DIST_DIR)/alcorops-server-image.tar.gz
	@echo "Saved offline image: $(DIST_DIR)/alcorops-server-image.tar.gz"

docker-save-amd64: docker-build-amd64
	@mkdir -p $(DIST_DIR)
	docker save $(DOCKER_TAG) | gzip > $(DIST_DIR)/alcorops-server-image.tar.gz
	@echo "Saved offline linux/amd64 image: $(DIST_DIR)/alcorops-server-image.tar.gz"

docker-save-arm64: docker-build-arm64
	@mkdir -p $(DIST_DIR)
	docker save $(DOCKER_TAG) | gzip > $(DIST_DIR)/alcorops-server-image-arm64.tar.gz
	@echo "Saved offline linux/arm64 image: $(DIST_DIR)/alcorops-server-image-arm64.tar.gz"

clean:
	rm -rf $(DIST_DIR) web/dist
