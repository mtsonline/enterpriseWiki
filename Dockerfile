# Enterprise Wiki - multi-stage build of the non-root images "lite" (default)
# and "full" (docker build --target full).
# The build stages run on the build machine (BUILDPLATFORM) and cross-compile
# for the target (multi-arch images: linux/amd64, linux/arm64).
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:df75aada7d777a1df91caffb68473c444bd6c9704280d878e6d66b4f638a58d3 AS web
WORKDIR /src
COPY web/package.json web/package-lock.json web/
RUN cd web && npm ci --no-audit --no-fund
COPY web web
COPY plugins plugins
# shared with the server: the schema of the options of blocks
COPY internal/content/blockoptions.json internal/content/blockoptions.json
RUN cd web && node build.mjs

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS backend
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
# the SDK module is used through a replace directive (./sdk)
COPY sdk/go.mod sdk/go.sum sdk/
# retried: the module proxy occasionally drops connections
RUN for i in 1 2 3; do go mod download && exit 0; sleep 10; done; exit 1
COPY . .
COPY --from=web /src/web/dist web/dist
# the notices list exactly the bundled npm packages (written by build.mjs)
# with the license files from their packages
COPY --from=web /src/web/.build web/.build
COPY --from=web /src/web/node_modules web/node_modules
RUN go run ./tools/notices
# the databases of IP ranges for the statistics (DB-IP Lite, CC BY 4.0, only
# from download.db-ip.com, checked): countries and networks embedded into
# the program, cities into /usr/share/ewiki/geo of the image. The published
# images are built with GEODATA=1 (docker-publish.yml, and the image check
# of the CI); without it the image has none, and the statistics say so
ARG GEODATA=0
RUN mkdir -p /out/geo && if [ "$GEODATA" = 1 ]; then go run ./tools/geodata -cities /out/geo; fi
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/mtsonline/enterprisewiki/internal/version.Version=${VERSION}" \
      -o /out/ewiki ./cmd/ewiki

# ---------------------------------------------------------------- full
# Full image (ghcr.io/…/enterprisewiki:full): additionally the source code,
# the Go toolchain and node (without npm), so plugins installed in the
# administration or copied into /data/plugins are built into /data/bin (see
# internal/pluginmgr/image.go). Built for the target platform (native
# esbuild, Go toolchain of the target).
FROM node:26-alpine@sha256:df75aada7d777a1df91caffb68473c444bd6c9704280d878e6d66b4f638a58d3 AS node
# the frontend modules of the full image, for its platform (esbuild brings a
# native binary): plugins are built with build.mjs, so the image gets them
# without npm and without the type checker – both bring components of their
# own with known vulnerabilities and are not needed there (issue #315,
# decision of the project owner, 02.12.2026)
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund \
 && rm -rf node_modules/typescript node_modules/@typescript node_modules/.bin/tsc node_modules/.bin/tsserver

FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS full
# security fixes of Alpine reach the image at once, also before a new base
# image is published (the base stays pinned by digest); PACKAGES_REFRESH
# changes with every published build, so a cached layer never keeps old
# packages (docker-publish, image-watch)
ARG PACKAGES_REFRESH=none
RUN echo "packages refreshed: ${PACKAGES_REFRESH}" \
 && apk upgrade --no-cache \
 && apk add --no-cache ca-certificates tzdata poppler-utils postgresql19-client git bash libstdc++ libgcc libatomic \
 && adduser -D -H -u 10001 ewiki \
 && mkdir -p /data && chown ewiki /data
COPY --from=node /usr/local/bin/node /usr/local/bin/node
WORKDIR /opt/ewiki/src
COPY --from=node /src/web/node_modules web/node_modules
COPY go.mod go.sum ./
# the SDK module is used through a replace directive (./sdk)
COPY sdk/go.mod sdk/go.sum sdk/
# modules of the core, served as a local module proxy: builds work offline
# unless a plugin needs further modules
ENV GOMODCACHE=/opt/ewiki/gomod GOTOOLCHAIN=local
RUN for i in 1 2 3; do go mod download && exit 0; sleep 10; done; exit 1
COPY . .
RUN chmod -R a+rX /opt/ewiki
COPY --from=backend /out/ewiki /usr/local/bin/ewiki
COPY --from=backend /out/geo /usr/share/ewiki/geo
COPY docker/entrypoint.sh /usr/local/bin/entrypoint.sh
USER ewiki
WORKDIR /data
# published (set only by .github/workflows/docker-publish.yml) or
# self-built: the administration shows the matching update commands
ARG EWIKI_IMAGE_ORIGIN=self-built
ENV EWIKI_CONFIG=/data/config.yaml EWIKI_DOCKER=1 EWIKI_IMAGE=full EWIKI_DATA=/data \
    EWIKI_SOURCE=/opt/ewiki/src EWIKI_GOPROXY_FILE=/opt/ewiki/gomod/cache/download \
    EWIKI_IMAGE_ORIGIN=$EWIKI_IMAGE_ORIGIN
VOLUME ["/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10m CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["serve"]

# ---------------------------------------------------------------- pkcs11
# Helper image for the key store driver "pkcs11" (ghcr.io/…/enterprisewiki:
# pkcs11): only ewiki-pkcs11, which loads the PKCS#11 module of an HSM. It
# runs as a user of its own, next to the wiki, and shares a socket with it
# (docs: Security, keys in an HSM). glibc, because the modules of HSM
# vendors are built for it; the module itself is mounted by the operator.
FROM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS pkcs11-build
WORKDIR /src
# the helper uses only the standard library: nothing is downloaded
COPY go.mod go.sum ./
# the SDK module is used through a replace directive (./sdk)
COPY sdk/go.mod sdk/go.sum sdk/
COPY cmd/ewiki-pkcs11 ./cmd/ewiki-pkcs11
COPY internal/keys/p11proto ./internal/keys/p11proto
RUN GOPROXY=off GOFLAGS=-mod=mod CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/ewiki-pkcs11 ./cmd/ewiki-pkcs11

FROM ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd AS pkcs11
# The base image ships /usr/bin/pebble, a service manager that this image
# never runs and no package owns; it is removed so that its Go runtime
# cannot bring known vulnerabilities into the image.
ARG PACKAGES_REFRESH=none
RUN echo "packages refreshed: ${PACKAGES_REFRESH}" \
 && apt-get update && apt-get -y upgrade && rm -rf /var/lib/apt/lists/* \
 && rm -f /usr/bin/pebble \
 && groupadd -g 10002 ewiki-pkcs11 && useradd -u 10002 -g 10002 -M -s /usr/sbin/nologin ewiki-pkcs11 \
 && install -d -o 10002 -g 10002 -m 0755 /run/ewiki-pkcs11
# the program belongs to root: the helper's own user cannot replace it
COPY --from=pkcs11-build --chown=0:0 --chmod=0755 /out/ewiki-pkcs11 /usr/local/bin/ewiki-pkcs11
COPY --chown=0:0 --chmod=0644 cmd/ewiki-pkcs11/include/NOTICE /usr/share/doc/ewiki-pkcs11/NOTICE
USER ewiki-pkcs11
ENTRYPOINT ["/usr/local/bin/ewiki-pkcs11"]

# ---------------------------------------------------------------- lite
# Lite image (default, ghcr.io/…/enterprisewiki:latest): only the binary.
# Plugins can be enabled and disabled; installing needs the full image.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS lite
# security fixes of Alpine reach the image at once, also before a new base
# image is published (the base stays pinned by digest); PACKAGES_REFRESH
# changes with every published build, so a cached layer never keeps old
# packages (docker-publish, image-watch)
ARG PACKAGES_REFRESH=none
RUN echo "packages refreshed: ${PACKAGES_REFRESH}" \
 && apk upgrade --no-cache \
 && apk add --no-cache ca-certificates tzdata poppler-utils postgresql19-client \
 && adduser -D -H -u 10001 ewiki \
 && mkdir -p /data && chown ewiki /data
COPY --from=backend /out/ewiki /usr/local/bin/ewiki
COPY --from=backend /out/geo /usr/share/ewiki/geo
COPY docker/entrypoint.sh /usr/local/bin/entrypoint.sh
USER ewiki
WORKDIR /data
# published (set only by .github/workflows/docker-publish.yml) or
# self-built: the administration shows the matching update commands
ARG EWIKI_IMAGE_ORIGIN=self-built
ENV EWIKI_CONFIG=/data/config.yaml EWIKI_DOCKER=1 EWIKI_IMAGE=lite EWIKI_DATA=/data \
    EWIKI_IMAGE_ORIGIN=$EWIKI_IMAGE_ORIGIN
VOLUME ["/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["serve"]
