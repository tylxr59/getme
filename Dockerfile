# syntax=docker/dockerfile:1
# Builds on the host's architecture and cross-compiles, so multi-arch
# images build fast without emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/getme ./cmd/getme \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/getme /usr/local/bin/getme
COPY --from=build --chown=65532:65532 /out/data /data
ENV GETME_DATA_DIR=/data GETME_ADDR=:8080
VOLUME /data
EXPOSE 8080
# Starts as root only to adopt /data's owner (or PUID/PGID), then getme drops
# to that user before opening anything. See cmd/getme/privileges_linux.go.
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD ["getme", "healthcheck"]
ENTRYPOINT ["getme"]
