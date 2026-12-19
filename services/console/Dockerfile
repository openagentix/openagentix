# syntax=docker/dockerfile:1
# Build context is the repository root: docker build -f services/console/Dockerfile .
# build-context: .
#
# Base images are pinned by digest (the multi-platform index; the tag each digest was taken from is in the comment above it).
# To update: docker buildx imagetools inspect <tag>, copy the "Digest:" line here.

# node:26 (Lithium, Active LTS since 2026-10-28)
FROM --platform=$BUILDPLATFORM node:26@sha256:7cac8c49096be811e6fd4b965ace0998580f863837b09ad882cc236c461ac48a AS web
# package.json carries "packageManager": "pnpm@<version>+sha512.<hash>", so corepack fetches exactly that pnpm and checks its hash
# The node:26 image does not ship corepack (Node 25 and later dropped it), so install it at a pinned version first
ARG COREPACK_VERSION=0.37.0
ENV COREPACK_ENABLE_DOWNLOAD_PROMPT=0
RUN npm install -g corepack@${COREPACK_VERSION} && corepack enable
WORKDIR /src/console
COPY console/package.json console/pnpm-lock.yaml console/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY console/ ./
RUN pnpm build

# golang:1.25
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY services/console/ ./
COPY --from=web /src/console/build ./web/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/console ./cmd/console

# gcr.io/distroless/static:nonroot
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/console /console
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/console"]
