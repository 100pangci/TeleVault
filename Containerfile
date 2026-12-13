FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY scripts/notices.sh ./scripts/
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
RUN bash scripts/notices.sh /notices && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /televault ./cmd/televault
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /televault /usr/bin/televault
COPY --from=build /notices /licenses/go
COPY LICENSE THIRD_PARTY.md /licenses/
ENV HOME=/data TMPDIR=/data
USER 10001:10001
ENTRYPOINT ["/usr/bin/televault"]
CMD ["serve"]
