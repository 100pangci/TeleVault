# syntax=docker/dockerfile:1.7

# Build the Vue frontend first. The output is embedded into the Go binary, so
# the runtime image contains no Node.js or static-file directory.
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build && test -f dist/index.html

FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
COPY --from=web /src/web/dist ./web/dist
COPY scripts/notices.sh ./scripts/
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
RUN mkdir -p /rootfs/data /rootfs/staging \
    && bash scripts/notices.sh /notices \
    && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
       go build -trimpath -ldflags="-s -w -X main.version=$VERSION" \
       -o /televault ./cmd/televault

FROM scratch
ARG VERSION=dev
LABEL org.opencontainers.image.title="TeleVault" \
      org.opencontainers.image.description="Self-hosted Telegram media archiver with a local web interface" \
      org.opencontainers.image.licenses="MPL-2.0" \
      org.opencontainers.image.version="$VERSION"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /televault /usr/bin/televault
COPY --from=build --chown=10001:10001 /rootfs/data /data
COPY --from=build --chown=10001:10001 /rootfs/staging /staging
COPY --from=build /notices /licenses/go
COPY LICENSE THIRD_PARTY.md /licenses/

# Zero-config defaults: serve the web interface on 0.0.0.0:8080 inside the
# container and keep all state under /data. Publish the port on host loopback
# unless a TLS reverse proxy or another container needs it.
ENV HOME=/data \
    TMPDIR=/data \
    TV_LISTEN=:8080 \
    TV_DATA=/data
USER 10001:10001
EXPOSE 8080
VOLUME ["/data", "/staging"]
ENTRYPOINT ["/usr/bin/televault"]
CMD ["serve"]
