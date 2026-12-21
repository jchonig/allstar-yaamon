FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder
ARG TARGETOS
ARG TARGETARCH
ARG REPO_URL
# Set GO_COVER=1 to build a coverage-instrumented binary (make coverage-all).
ARG GO_COVER
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build ${GO_COVER:+-cover -coverpkg=./...} -ldflags "-s -w -X allstar-yaamon/internal/config.DefaultFooterURL=${REPO_URL}" -o yaamon .

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
# Upgrade base packages so fixes published after the base image was
# built (e.g. busybox CVE-2026-124747) are included.
RUN apk upgrade --no-cache && \
    apk add --no-cache ca-certificates tzdata curl shadow su-exec && \
    adduser -D -s /sbin/nologin -u 1000 yaamon && \
    mkdir -p /etc/yaamon /var/lib/yaamon && \
    chown yaamon:yaamon /etc/yaamon /var/lib/yaamon
COPY --from=builder /build/yaamon /usr/local/bin/yaamon
COPY docker-entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh
WORKDIR /etc/yaamon
EXPOSE 80 443
HEALTHCHECK --interval=10s --timeout=5s --start-period=15s \
    CMD curl -sf http://localhost:80/health || exit 1
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["/usr/local/bin/yaamon", "serve"]
