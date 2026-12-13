# SPDX-FileCopyrightText: 2026 Kate O'Grady
# SPDX-License-Identifier: AGPL-3.0-or-later

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build build-go web web-check e2e generate openapi test test-short lint vuln run

# The web UI is built first and embedded in the binary.
build: web build-go

build-go:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/linnet ./cmd/linnet

web:
	cd web && npm ci --no-audit --no-fund && npm run build
	find internal/web/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R web/build/. internal/web/dist/

# Type-check, format check and unit tests for the UI.
web-check:
	cd web && npm ci --no-audit --no-fund && npm run check && npm run lint && npm test

# Browser tests against the real binary on a throwaway data directory.
# First time: cd web && npx playwright install chromium (or set
# LINNET_E2E_CHROME to an installed Chrome/Chromium, e.g. on NixOS).
e2e: build
	cd web && npx playwright test

generate:
	sqlc generate

# The committed OpenAPI document (ADR 23); a test fails when it's stale.
openapi:
	go run ./cmd/linnet openapi > api/openapi.json

# Integration tests open a temporary SQLite database each; nothing to install.
test:
	go test -race -count=1 ./...

test-short:
	go test -short ./...

lint:
	golangci-lint run

vuln:
	govulncheck ./...

run: build
	./bin/linnet serve
