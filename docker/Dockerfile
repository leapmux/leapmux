# syntax=docker/dockerfile:1

# Global ARGs. versions.env defines the versions, so no ARG has a default here.
ARG BASE_IMAGE
ARG GOLANG_VERSION
ARG NODE_VERSION

# ------------------------------------------------------------------
# Stage: Node.js (source for the pinned node runtime)
# ------------------------------------------------------------------
FROM --platform=${BUILDPLATFORM} node:${NODE_VERSION}-alpine AS node

# ------------------------------------------------------------------
# Stage: tools (the pinned build toolchain)
# ------------------------------------------------------------------
FROM --platform=${BUILDPLATFORM} golang:${GOLANG_VERSION}-alpine AS tools

# BusyBox ash runs each RUN below. `pipefail` makes a failed download fail
# the step. Without it, `curl ... | bash` would run an empty script and hide
# the failure of the Bun installer download. `curl | tar` is safe as well,
# because tar reads to EOF and fails on a truncated archive. Each download
# retries a transient failure (`--retry 10 --retry-all-errors`), because one
# 5xx answer of a release CDN would otherwise fail the image build.
SHELL ["/bin/ash", "-eo", "pipefail", "-c"]

ARG BUF_VERSION
ARG TASK_VERSION
ARG BUN_VERSION

WORKDIR /src

ENV GOCACHE=/root/.cache/go-build

# Copy the pinned Node.js runtime from the node stage
COPY --from=node /usr/local/bin/node /usr/local/bin/node

# Git supplies the spinner sources that Task requires.
# Go tool dependencies reside in isolated modules under tools/.
# Task builds and runs them through scripts/run-go-tool.mjs.
RUN apk add --no-cache bash curl git libatomic libgcc libstdc++ rsync && \
    curl -fsSL --retry 10 --retry-all-errors "https://github.com/go-task/task/releases/download/v${TASK_VERSION}/task_linux_$(uname -m | sed 's/x86_64/amd64/' | sed 's/aarch64/arm64/').tar.gz" | tar -xz -C /usr/local/bin task && \
    curl -fsSL --retry 10 --retry-all-errors -o /usr/local/bin/buf "https://github.com/bufbuild/buf/releases/download/v${BUF_VERSION}/buf-Linux-$(uname -m)" && chmod +x /usr/local/bin/buf

# Install Bun (pinned). The installer downloads Bun itself, without a retry.
RUN curl -fsSL --retry 10 --retry-all-errors https://bun.sh/install | BUN_INSTALL=/usr bash -s "bun-v${BUN_VERSION}"

# Import the restored Go snapshot into the same mount that the build uses.
# The caller supplies go-cache-input as a local named build context.
FROM tools AS go-cache-import

COPY --from=go-cache-input / /cache-input/
ARG GO_CACHE_IMPORT_TOKEN
RUN --mount=type=cache,target=${GOCACHE} \
    test -n "$GO_CACHE_IMPORT_TOKEN" && cp -a /cache-input/. "${GOCACHE}/"

# ------------------------------------------------------------------
# Stage: build everything via `task build-backend-docker`
# ------------------------------------------------------------------
FROM tools AS builder

# Copy all remaining source
COPY . .

# BuildKit passes every ARG to each later RUN. A per-commit value must
# therefore come after the toolchain layers above: a declaration before
# them runs the tool installation again on every commit.
ARG VERSION=dev
ARG COMMIT_HASH
ARG COMMIT_TIME
ARG GOFLAGS
ARG GO_CACHE_BUILD_TOKEN
# Import BuildKit's target values without defaults that override --platform.
ARG TARGETOS
ARG TARGETARCH

# Build the backend binary via task (single source of truth).
# Build tools run natively because Bun's allocator fails under x64 QEMU on ARM.
# Only the final Go compilation uses the requested target platform.
# frontend/vite.config.ts sets Nitro's preset, so Nitro detects no preset of its own.
#
# Local builds retain these cache mounts. CI supplies the Go module mount through
# buildkit-cache-dance. The GitHub Actions exporter does not save cache mounts.
# See https://docs.docker.com/build/ci/github-actions/cache/#cache-mounts.
# CI does not supply a Bun mount. A cold Bun install took 3.7 seconds, less than the cache-dance
# build.
# Task downloads both dependency sets into the mounts below. Separate download layers are
# unnecessary.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=${GOCACHE} \
    --mount=type=cache,target=/root/.bun/install/cache \
    VERSION=${VERSION} COMMIT_HASH=${COMMIT_HASH} COMMIT_TIME=${COMMIT_TIME} GOFLAGS=${GOFLAGS} \
    task build-backend-docker GOOS=${TARGETOS} GOARCH=${TARGETARCH}

# ------------------------------------------------------------------
# Stage: export the Go build cache mount (the CI extraction reads it)
# ------------------------------------------------------------------
FROM builder AS go-cache-export

# A stage-local token reruns this copy without clearing the Go cache.
# --no-cache-filter clears persistent mounts before the build, including
# mounts shared with the builder stage, so it cannot refresh this export.
ARG GO_CACHE_EXPORT_TOKEN
RUN --mount=type=cache,target=${GOCACHE} \
    test -n "$GO_CACHE_EXPORT_TOKEN" && mkdir -p /out && cp -a "${GOCACHE}/." /out/

FROM scratch AS go-cache-files

COPY --from=go-cache-export /out/ /

# ------------------------------------------------------------------
# Stage 2: Runtime image with s6-overlay
# ------------------------------------------------------------------
FROM ${BASE_IMAGE}

ARG S6_OVERLAY_VERSION
ARG TARGETARCH

# Install s6-overlay. Docker uses amd64/arm64, but the s6-overlay releases
# use x86_64/aarch64, so the script maps the architecture name first.
# curl downloads both archives and retries a transient failure, and apt
# retries a failed fetch (Acquire::Retries). Alpine needs ca-certificates for
# HTTPS, and curl only for this step, so the virtual package .s6-fetch removes
# it again; BusyBox supplies an xz-capable tar.
# Ubuntu needs these packages:
# - ca-certificates.
# - curl.
# - xz-utils.
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    case "${TARGETARCH}" in \
      amd64) S6_ARCH=x86_64 ;; \
      arm64) S6_ARCH=aarch64 ;; \
      *)     S6_ARCH="${TARGETARCH}" ;; \
    esac && \
    if [ -f /etc/alpine-release ]; then \
      apk add --no-cache ca-certificates && \
      apk add --no-cache --virtual .s6-fetch curl; \
    else \
      apt-get -o Acquire::Retries=10 update && apt-get -o Acquire::Retries=10 install -y --no-install-recommends ca-certificates curl xz-utils \
      && rm -rf /var/lib/apt/lists/*; \
    fi && \
    curl -fsSL --retry 10 --retry-all-errors -o /tmp/s6-overlay-noarch.tar.xz \
      "https://github.com/just-containers/s6-overlay/releases/download/v${S6_OVERLAY_VERSION}/s6-overlay-noarch.tar.xz" && \
    curl -fsSL --retry 10 --retry-all-errors -o /tmp/s6-overlay-${S6_ARCH}.tar.xz \
      "https://github.com/just-containers/s6-overlay/releases/download/v${S6_OVERLAY_VERSION}/s6-overlay-${S6_ARCH}.tar.xz" && \
    tar -C / -Jxpf /tmp/s6-overlay-noarch.tar.xz && \
    tar -C / -Jxpf /tmp/s6-overlay-${S6_ARCH}.tar.xz && \
    rm /tmp/s6-overlay-*.tar.xz && \
    if [ -f /etc/alpine-release ]; then apk del .s6-fetch; fi

# Install runtime dependencies:
# - ca-certificates supplies TLS certificate validation.
# - tzdata supplies timezone data.
# - git supports worktrees and branches. It reports repository status also.
# - bash and zsh supply terminal shells.
# - ncurses supplies the xterm-256color terminfo entry.
# apt retries a fetch that fails (Acquire::Retries), because apt-get update
# reports an unreachable mirror only as a warning, and the install then
# fails with "Unable to locate package".
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    if [ -f /etc/alpine-release ]; then \
      apk add --no-cache \
        ca-certificates tzdata \
        git bash zsh ncurses; \
    else \
      apt-get -o Acquire::Retries=10 update && apt-get -o Acquire::Retries=10 install -y --no-install-recommends \
        ca-certificates tzdata \
        git bash zsh ncurses-base \
      && rm -rf /var/lib/apt/lists/*; \
    fi

# Copy binary and short alias
COPY --from=builder /src/leapmux /usr/local/bin/leapmux
RUN ln -s /usr/local/bin/leapmux /usr/local/bin/lmx

# Copy the startup scripts. s6 runs the command of the container through
# leapmux-switch (S6_CMD_ARG0), which runs it as the account that the
# container uses, and preserves its exit status. The command is the default,
# leapmux-start, which prepares and runs the daemon of LEAPMUX_MODE, or a
# command after the image name. `docker exec` does not pass through the switch.
COPY --chmod=0755 docker/rootfs/usr/local/bin/leapmux-switch /usr/local/bin/leapmux-switch
COPY --chmod=0755 docker/rootfs/usr/local/bin/leapmux-start /usr/local/bin/leapmux-start
ENV S6_CMD_ARG0=/usr/local/bin/leapmux-switch
# The command receives the signal that stops the container, and the container
# stops when the command exits. Without this, s6 kills the command 3 seconds
# after the signal (S6_KILL_GRACETIME), whatever time `docker stop` allows, and
# a daemon that still drains its connections or persists its state loses that
# work.
ENV S6_CMD_RECEIVE_SIGNALS=1

# Create the unprivileged leapmux account that runs LeapMux, and the default
# roots of its files (DefaultConfigRoot and DefaultDataRoot in
# backend/util/accountpaths). UID and GID 1000 match the first account of most
# Linux hosts. Ubuntu ships an ubuntu account with UID 1000, so the build
# removes it. The leapmux account owns these directories:
# - Its home directory and the two roots, so that a new named volume takes
#   this ownership, and Docker creates no parent of a mount point as root.
# - /run, because s6-overlay stops when /run belongs to another account and
#   the container cannot gain the privileges to fix it, as under
#   `--security-opt no-new-privileges`.
RUN if [ -f /etc/alpine-release ]; then \
      addgroup -g 1000 leapmux && \
      adduser -D -u 1000 -G leapmux -h /home/leapmux -s /bin/bash leapmux; \
    else \
      userdel --remove ubuntu && \
      groupadd --gid 1000 leapmux && \
      useradd --uid 1000 --gid 1000 --create-home --home-dir /home/leapmux --shell /bin/bash leapmux; \
    fi && \
    mkdir -p /home/leapmux/.config/leapmux /home/leapmux/.local/share/leapmux /etc/leapmux && \
    touch /etc/leapmux/container-installation && \
    chown -R leapmux:leapmux /home/leapmux && \
    chown leapmux:leapmux /run

EXPOSE 4327
# One volume holds the whole home directory: LeapMux's files in its two roots,
# and the files that developer tools writes elsewhere in the home. A volume
# that the operator mounts at a root, or at the home directory, takes the place
# of its part. A declared volume for each root instead would put the roots in
# anonymous volumes when the operator mounts only the home directory.
VOLUME ["/home/leapmux"]

# Kubernetes verifies runAsNonRoot only for a numeric user.
USER 1000:1000

ENTRYPOINT ["/init"]
CMD ["/usr/local/bin/leapmux-start"]
