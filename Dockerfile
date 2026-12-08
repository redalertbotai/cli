# syntax=docker/dockerfile:1

# Official redalert container image.
#
# glibc-based runtime is required: internal/slicer/ast links Tree-sitter via CGO,
# so scratch and alpine (musl) images are NOT supported.
#
# Build:  docker build -t redalert:local .
# Run:    docker run --rm redalert:local version

# ---------------------------------------------------------------------------
# Stage 1: builder (CGO enabled, Go 1.23, Debian Bookworm toolchain)
# ---------------------------------------------------------------------------
FROM golang:1.23-bookworm AS builder

ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown

ENV CGO_ENABLED=1

WORKDIR /src

# Resolve dependencies first to maximize layer cache reuse.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN go build -trimpath \
    -ldflags "-X github.com/redalertbotai/cli/internal/cli.Version=${VERSION} -X github.com/redalertbotai/cli/internal/cli.Commit=${COMMIT} -X github.com/redalertbotai/cli/internal/cli.Date=${DATE}" \
    -o /out/redalert ./cmd/redalert

# ---------------------------------------------------------------------------
# Stage 2: runtime (glibc-compatible, minimal, non-root)
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim AS runtime

# ca-certificates: TLS verification for https://api.redalertbot.ai and LLM endpoints.
# git: required by `redalert scan --diff` and `--staged` inside the container.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git \
    && rm -rf /var/lib/apt/lists/*

# Unprivileged user; UID/GID 10001 is fixed so volume permissions are predictable.
RUN groupadd --gid 10001 redalert \
    && useradd --uid 10001 --gid 10001 --create-home --shell /usr/sbin/nologin redalert

COPY --from=builder /out/redalert /usr/local/bin/redalert

# Scanned repository is expected to be mounted here (e.g. -v "$PWD:/workspace").
WORKDIR /workspace

USER redalert:redalert

ENTRYPOINT ["redalert"]
