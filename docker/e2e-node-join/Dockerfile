#
# Docker image for the two real Niuniu desktop-equivalent instances (A and B)
# used by the node-join end-to-end test. Builds the real niuniu-server with the
# embedded SPA and the real niuniu-mcp binary, plus test-only helpers:
#   - /usr/local/bin/claude       deterministic fake Claude Code CLI that also
#                                 drives the real niuniu-mcp binary
#   - /usr/local/bin/e2e-uiproxy  allowlisted UI proxy for the Playwright tester
#
# The helper binaries are test-only; production defaults (loopback-bound
# unauthenticated server, localhost-only MCP) are NOT relaxed.

ARG NPM_REGISTRY=https://registry.npmmirror.com
ARG GOPROXY=https://goproxy.cn,direct

# --- 1. Frontend build ---------------------------------------------------------
FROM node:20-bookworm-slim AS web-build
ARG NPM_REGISTRY
WORKDIR /src/web
RUN npm install -g pnpm@9 --registry=${NPM_REGISTRY}
COPY server/web/package.json server/web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile --registry=${NPM_REGISTRY}
COPY server/web ./
RUN pnpm build

# --- 2. Go build ---------------------------------------------------------------
FROM golang:1.25-bookworm AS go-build
ARG GOPROXY
ENV GOPROXY=${GOPROXY}
ENV GOSUMDB=sum.golang.google.cn
WORKDIR /src
COPY go.work go.work.sum ./
COPY go-shared go-shared
COPY agent agent
COPY server server
COPY docker/e2e-node-join/helpers docker/e2e-node-join/helpers
# relay/ and desktop/ are workspace members but niuniu-server doesn't import them.
RUN mkdir -p relay desktop && \
    echo "module github.com/niuniu-dev/niuniu/relay" > relay/go.mod && \
    echo "go 1.25" >> relay/go.mod && \
    echo "module github.com/niuniu-dev/niuniu-desktop" > desktop/go.mod && \
    echo "go 1.25" >> desktop/go.mod

WORKDIR /src/server
RUN apt-get update && apt-get install -y gcc libc6-dev && rm -rf /var/lib/apt/lists/*
RUN go mod download
# Replace the embedded SPA with the one built in stage 1.
RUN rm -rf web/dist
COPY --from=web-build /src/web/dist web/dist
RUN CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags="-s -w" \
        -o /out/niuniu-server ./cmd/niuniu && \
    CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags="-s -w" \
        -o /out/niuniu-mcp ./cmd/niuniu-mcp

WORKDIR /src/docker/e2e-node-join/helpers
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
        -o /out/e2e-fake-claude ./fake-claude && \
    GOWORK=off CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
        -o /out/e2e-uiproxy ./uiproxy

# --- 3. Runtime ---------------------------------------------------------------
FROM debian:bookworm-slim AS runtime

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        git \
        python3 \
        sqlite3 \
        tini \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*

# Non-root user; HOME=/data so ~/.niuniu resolves into the mounted data volume.
RUN useradd --system --create-home --home-dir /data --uid 10001 niuniu \
 && mkdir -p /data/.niuniu/workspaces /e2e-shared \
 && chown -R niuniu:niuniu /data /e2e-shared
ENV HOME=/data
ENV NIUNIU_EDITION=personal

COPY --from=go-build /out/niuniu-server /usr/local/bin/niuniu-server
COPY --from=go-build /out/niuniu-mcp /usr/local/bin/niuniu-mcp
COPY --from=go-build /out/e2e-fake-claude /usr/local/bin/claude
COPY --from=go-build /out/e2e-uiproxy /usr/local/bin/e2e-uiproxy
COPY docker/e2e-node-join/entrypoint.sh /usr/local/bin/e2e-entrypoint.sh
RUN chmod +x /usr/local/bin/e2e-entrypoint.sh /usr/local/bin/claude /usr/local/bin/e2e-uiproxy

USER niuniu
WORKDIR /data
EXPOSE 3000

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/e2e-entrypoint.sh"]
