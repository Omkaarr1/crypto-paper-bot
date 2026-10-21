# syntax=docker/dockerfile:1

# ---- build ----
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/firm ./cmd/firm

# ---- runtime ----
# Debian (glibc) so the host's Claude Code binary, mounted at /opt/claude, runs unchanged.
FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tzdata \
 && rm -rf /var/lib/apt/lists/* \
 && mkdir -p /app/data /home/firm && chmod 1777 /home/firm
COPY --from=build /out/firm /usr/local/bin/firm
COPY docker/claude-wrapper.sh /usr/local/bin/claude
COPY docker/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod 0755 /usr/local/bin/claude /usr/local/bin/entrypoint.sh
WORKDIR /app
ENV HOME=/home/firm \
    DATA_DIR=/app/data \
    ADDR=0.0.0.0:8080 \
    CLAUDE_BIN=/usr/local/bin/claude \
    DISABLE_AUTOUPDATER=1 \
    TZ=Asia/Kolkata
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["/usr/local/bin/firm", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
