# SPDX-FileCopyrightText: 2026 Kate O'Grady
# SPDX-License-Identifier: AGPL-3.0-or-later

# Linnet as one static binary in a distroless image: no shell, no package
# manager, runs as an unprivileged user. All state is in /data.
#
#   docker build --build-arg VERSION=$(git describe --tags --always) -t linnet .
#
# The build stages run on the build machine's platform and cross-compile,
# so `docker buildx build --platform linux/arm64` is quick.

FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=web /src/web/build/ internal/web/dist/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/linnet ./cmd/linnet \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/linnet /linnet
# Owned by the image's nonroot user and private to it. A new named volume
# copies this ownership and mode; a bind mount needs them set on the host.
COPY --from=build --chown=65532:65532 --chmod=0700 /out/data /data
ENV LINNET_DATA_DIR=/data \
    LINNET_LISTEN_ADDR=:8080 \
    LINNET_INSTALL=container
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s CMD ["/linnet", "healthcheck"]
ENTRYPOINT ["/linnet"]
CMD ["serve"]
