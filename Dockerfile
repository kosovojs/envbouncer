FROM --platform=$BUILDPLATFORM golang:1-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH TARGETVARIANT VERSION=dev
RUN set -eu; \
    case "$TARGETVARIANT" in v7) export GOARM=7;; v6) export GOARM=6;; esac; \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/envbouncer ./cmd/envbouncer

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/kosovojs/envbouncer"
COPY --from=build /out/envbouncer /usr/local/bin/envbouncer
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/envbouncer"]
