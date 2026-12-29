# syntax=docker/dockerfile:1

# The server image. The hook client and the plugin are not part of it; they are
# published with the releases.
#
#   docker build --build-arg VERSION=0.1.0 -t fleetwork .
#
# The build stages run on the build platform and cross-compile, so building the
# arm64 image needs no emulation.

ARG NODE_VERSION=24.24.0
ARG GO_VERSION=1.27.5
ARG ALPINE_VERSION=3.25

FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-alpine${ALPINE_VERSION} AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
# Vite writes to ../internal/frontend/dist.
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS build
ARG TARGETOS
ARG TARGETARCH
# The release tag, such as 0.1.0: the web interface names it as the oldest client
# to take, and offers a reload once the server has another one.
ARG VERSION=dev
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=web /src/internal/frontend/dist/ internal/frontend/dist/
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X fleetwork/internal/buildinfo.Version=$VERSION" \
    -o /out/fleetwork ./cmd/fleetwork \
 && mkdir /out/data

# No RUN instructions here: they would need emulation for a foreign platform.
FROM alpine:${ALPINE_VERSION}
LABEL org.opencontainers.image.title="Fleetwork" \
      org.opencontainers.image.description="Live plans and status of your coding agents" \
      org.opencontainers.image.source="https://git.skobk.in/skobkin/fleetwork" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/fleetwork /usr/local/bin/fleetwork
# A new named volume takes over this ownership. A bind mount must be given to
# 10001:10001 by hand.
COPY --from=build --chown=10001:10001 /out/data /data
VOLUME /data
USER 10001:10001
EXPOSE 8080
# Follows FW_LISTEN_ADDR; an address that listens everywhere is probed on loopback.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD \
    a="${FW_LISTEN_ADDR:-:8080}"; h="${a%:*}"; \
    case "$h" in ""|0.0.0.0|"[::]") h=127.0.0.1 ;; esac; \
    wget -q -O /dev/null "http://$h:${a##*:}/healthz" || exit 1
ENTRYPOINT ["fleetwork"]
CMD ["serve"]
