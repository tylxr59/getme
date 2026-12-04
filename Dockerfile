# syntax=docker/dockerfile:1
# Builds on the host's architecture and cross-compiles, so multi-arch
# images build fast without emulation.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/getme ./cmd/getme \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/getme /usr/local/bin/getme
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV GETME_DATA_DIR=/data GETME_ADDR=:8080
VOLUME /data
EXPOSE 8080
USER nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD ["getme", "healthcheck"]
ENTRYPOINT ["getme"]
