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

FROM alpine:3.20@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc
RUN apk add --no-cache ca-certificates tzdata curl shadow su-exec && \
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
