# SPDX-FileCopyrightText: 2026 Kate O'Grady
# SPDX-License-Identifier: AGPL-3.0-or-later

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build generate test test-short lint vuln run

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/linnet ./cmd/linnet

generate:
	sqlc generate

# Integration tests use Testcontainers, or LINNET_TEST_DATABASE_URL if set.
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
