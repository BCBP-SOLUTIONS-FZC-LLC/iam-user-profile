# Pin base images to SHA digests for reproducible, supply-chain-safe builds.
# Update with: make pin-base-images  (requires docker and network access)
# Current digests are tracked in .docker-digests; CI (validate-quality.yml,
# "Dockerfile base image digest check") fails when the two disagree — a bump to
# one (e.g. a Dependabot PR) must update the other.
FROM golang:1.26.10-alpine@sha256:9ce231b28998b32e116927c61aa5c406183061d4f3f2d61b292c88e7f6bdf7ca AS builder

WORKDIR /build

# hadolint ignore=DL3064
ENV GOPRIVATE="github.com/BCBP-SOLUTIONS-FZC-LLC/*"
# hadolint ignore=DL3064
ENV GONOSUMDB="github.com/BCBP-SOLUTIONS-FZC-LLC/*"

# hadolint ignore=DL3018
RUN apk add --no-cache git

# BUILD_VERSION is NOT linked into the binaries (there is no main.buildVersion
# package variable to -X into); both binaries read it from the environment at
# runtime — see the ENV BUILD_VERSION in the final stage below.
ARG BUILD_VERSION=dev
ARG SOURCE_DATE_EPOCH=0

COPY go.mod go.sum ./

RUN --mount=type=secret,id=go_private_token \
    TOKEN=$(cat /run/secrets/go_private_token 2>/dev/null || true) && \
    if [ -z "$TOKEN" ]; then echo "ERROR: go_private_token secret is missing or empty — pass --secret id=go_private_token,src=<token-file>"; exit 1; fi && \
    git config --global url."https://x-access-token:${TOKEN}@github.com/".insteadOf "https://github.com/" && \
    go mod download && \
    git config --global --unset url."https://x-access-token:${TOKEN}@github.com/".insteadOf

COPY --link . .

RUN CGO_ENABLED=0 GOOS=linux \
    SOURCE_DATE_EPOCH=${SOURCE_DATE_EPOCH} \
    go build -trimpath \
    -ldflags="-s -w" \
    -o bin/iam-user-profile ./cmd/server && \
    go build -trimpath \
    -ldflags="-s -w" \
    -o bin/reconciler ./cmd/reconciler

# Debian bookworm's current CA bundle for the runtime image. The pinned
# distroless static-debian12 image (still the latest upstream, checked
# 2026-10-21) ships ca-certificates 20250419~deb12u1; deb12u2 (DLA-4845-1)
# removes two distrusted roots, Comodo "AAA Certificate Services" and
# "emSign ECC Root CA - G3", and the Go binaries trust exactly this file for
# every outbound TLS connection. The Alpine builder's bundle is no substitute:
# it still carries the emSign root. Drop this stage, the COPY below and the
# .trivyignore entry once distroless ships deb12u2. Same fix as
# iam-org-membership 9bc235e.
FROM debian:bookworm-slim@sha256:7ff6ba31527b9e336162fa061746c366c4b2032f4d2cff2078bea43f78efe3f8 AS certs
# hadolint ignore=DL3008
RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates && \
    rm -rf /var/lib/apt/lists/*

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

ARG BUILD_VERSION=dev
ENV BUILD_VERSION=${BUILD_VERSION}

LABEL org.opencontainers.image.title="iam-user-profile" \
      org.opencontainers.image.source="https://github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile" \
      org.opencontainers.image.vendor="BCBP Solutions FZC LLC" \
      org.opencontainers.image.revision="${BUILD_VERSION}"

COPY --from=builder /build/bin/iam-user-profile /iam-user-profile
COPY --from=builder /build/bin/reconciler /reconciler
# Patched CA bundle (deb12u2) over distroless's deb12u1 — see the certs stage.
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

EXPOSE 8080 9090

ENTRYPOINT ["/iam-user-profile"]
