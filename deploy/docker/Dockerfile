# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /app/web
COPY web/package*.json ./
RUN npm ci
COPY CHANGELOG.md /app/CHANGELOG.md
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=1.3.0
ARG COMMIT=release
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /app/internal/server/dist ./internal/server/dist
RUN OS="${TARGETOS:-$(go env GOOS)}" && \
    ARCH="${TARGETARCH:-$(go env GOARCH)}" && \
    CGO_ENABLED=0 GOOS="$OS" GOARCH="$ARCH" go build \
    -ldflags="-s -w -X mooncast/internal/updater.Version=${VERSION} -X mooncast/internal/updater.Commit=${COMMIT}" \
    -o /out/mooncast ./cmd/mooncast && \
    machine_hex=$(dd if=/out/mooncast bs=1 skip=18 count=2 2>/dev/null | od -An -tx1 | tr -d ' \n') && \
    case "$ARCH" in \
      arm64) expected=b700 ;; \
      amd64) expected=3e00 ;; \
      *) echo "error: unsupported TARGETARCH=$ARCH" >&2; exit 1 ;; \
    esac && \
    if [ "$machine_hex" != "$expected" ]; then \
      echo "error: ELF e_machine mismatch for $ARCH: got $machine_hex, expected $expected" >&2; \
      exit 1; \
    fi

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata curl \
    && mkdir -p /data
ENV TZ=Asia/Shanghai \
    MOONCAST_DATA=/data \
    MOONCAST_LISTEN=:5220
VOLUME ["/data"]
EXPOSE 5220
COPY --from=go-builder /out/mooncast /usr/local/bin/mooncast
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:5220/api/v1/health || exit 1
ENTRYPOINT ["/usr/local/bin/mooncast"]