# Enterprise Wiki - multi-stage build of the non-root images "lite" (default)
# and "full" (docker build --target full).
# The build stages run on the build machine (BUILDPLATFORM) and cross-compile
# for the target (multi-arch images: linux/amd64, linux/arm64).
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:0b8e30cad39525bc7475b098af04fae90f37a981945a51bc129288087ec9129f AS web
WORKDIR /src
COPY web/package.json web/package-lock.json web/
RUN cd web && npm ci --no-audit --no-fund
COPY web web
COPY plugins plugins
# shared with the server: the schema of the options of blocks
COPY internal/content/blockoptions.json internal/content/blockoptions.json
RUN cd web && node build.mjs

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS backend
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
# retried: the module proxy occasionally drops connections
RUN for i in 1 2 3; do go mod download && exit 0; sleep 10; done; exit 1
COPY . .
COPY --from=web /src/web/dist web/dist
# the notices list exactly the bundled npm packages (written by build.mjs)
# with the license files from their packages
COPY --from=web /src/web/.build web/.build
COPY --from=web /src/web/node_modules web/node_modules
RUN go run ./tools/notices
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
FROM node:26-alpine@sha256:0b8e30cad39525bc7475b098af04fae90f37a981945a51bc129288087ec9129f AS node
# the frontend modules of the full image, for its platform (esbuild brings a
# native binary): plugins are built with build.mjs, so the image gets them
# without npm and without the type checker – both bring components of their
# own with known vulnerabilities and are not needed there (issue #315,
# decision of the project owner, 02.12.2026)
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund \
 && rm -rf node_modules/typescript node_modules/@typescript node_modules/.bin/tsc node_modules/.bin/tsserver

FROM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS full
# security fixes of Alpine reach the image at once, also before a new base
# image is published (the base stays pinned by digest); PACKAGES_REFRESH
# changes with every published build, so a cached layer never keeps old
# packages (docker-publish, image-watch)
ARG PACKAGES_REFRESH=none
RUN echo "packages refreshed: ${PACKAGES_REFRESH}" \
 && apk upgrade --no-cache \
 && apk add --no-cache ca-certificates tzdata poppler-utils git bash libstdc++ libgcc libatomic \
 && adduser -D -H -u 10001 ewiki \
 && mkdir -p /data && chown ewiki /data
COPY --from=node /usr/local/bin/node /usr/local/bin/node
WORKDIR /opt/ewiki/src
COPY --from=node /src/web/node_modules web/node_modules
COPY go.mod go.sum ./
# modules of the core, served as a local module proxy: builds work offline
# unless a plugin needs further modules
ENV GOMODCACHE=/opt/ewiki/gomod GOTOOLCHAIN=local
RUN for i in 1 2 3; do go mod download && exit 0; sleep 10; done; exit 1
COPY . .
RUN chmod -R a+rX /opt/ewiki
COPY --from=backend /out/ewiki /usr/local/bin/ewiki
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

# ---------------------------------------------------------------- lite
# Lite image (default, ghcr.io/…/enterprisewiki:latest): only the binary.
# Plugins can be enabled and disabled; installing needs the full image.
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS lite
# security fixes of Alpine reach the image at once, also before a new base
# image is published (the base stays pinned by digest); PACKAGES_REFRESH
# changes with every published build, so a cached layer never keeps old
# packages (docker-publish, image-watch)
ARG PACKAGES_REFRESH=none
RUN echo "packages refreshed: ${PACKAGES_REFRESH}" \
 && apk upgrade --no-cache \
 && apk add --no-cache ca-certificates tzdata poppler-utils \
 && adduser -D -H -u 10001 ewiki \
 && mkdir -p /data && chown ewiki /data
COPY --from=backend /out/ewiki /usr/local/bin/ewiki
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
