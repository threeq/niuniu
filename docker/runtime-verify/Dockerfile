FROM golang:1.25-bookworm

ENV DEBIAN_FRONTEND=noninteractive
ENV GOTOOLCHAIN=local

# go test for this repo compiles cgo-backed packages (imageopt/webp) and the
# workspace-creation tests expect git on PATH.
RUN apt-get update && apt-get install -y --no-install-recommends \
        git \
        ca-certificates \
        gcc \
        libc6-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
