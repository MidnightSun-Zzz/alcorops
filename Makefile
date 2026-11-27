SHELL := /bin/bash
APP_VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "0.1.0-dev")
BUILD_TIME  := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS     := -s -w -X github.com/alcorops/alcorops/internal/shared/version.Version=$(APP_VERSION) -X github.com/alcorops/alcorops/internal/shared/version.BuildTime=$(BUILD_TIME)

DIST_DIR    := dist
SKILL_NAME  := alcorops-model-deploy
SKILL_ZIP   := $(DIST_DIR)/$(SKILL_NAME).zip
DOCKER_TAG  ?= alcorops:dev

.PHONY: all vet test build-agent build-server build-linux package-skill docker-build docker-save clean

all: vet test build-linux package-skill

vet:
	go vet ./...

test:
	go test -race -v ./internal/...

build-agent:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/alcorops-agent ./cmd/agent

build-server:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/alcorops-server ./cmd/server

build-linux: build-agent build-server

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
	docker build -f deploy/server/Dockerfile -t $(DOCKER_TAG) .

docker-save: docker-build
	@mkdir -p $(DIST_DIR)
	docker save $(DOCKER_TAG) | gzip > $(DIST_DIR)/alcorops-server-image.tar.gz
	@echo "Saved offline image: $(DIST_DIR)/alcorops-server-image.tar.gz"

clean:
	rm -rf $(DIST_DIR)
