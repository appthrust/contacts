# syntax=docker/dockerfile:1

# SPA output is architecture-independent; build natively without QEMU.
FROM --platform=$BUILDPLATFORM oven/bun:1.4.1-alpine AS spa-builder
WORKDIR /workspace/web
COPY web/ ./
RUN --mount=type=secret,id=NODE_AUTH_TOKEN,required=true \
    NODE_AUTH_TOKEN="$(cat /run/secrets/NODE_AUTH_TOKEN)" bun install --frozen-lockfile
RUN bun run build:image

FROM --platform=$BUILDPLATFORM docker.io/golang:1.27.3 AS server-source
WORKDIR /workspace
ARG TARGETOS
ARG TARGETARCH
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/server ./cmd/server

FROM server-source AS nova-server
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags='-s -w -X main.visionBuild=nova-vision' -o /out/contacts-server ./cmd/server

FROM server-source AS haiku-server
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags='-s -w -X main.visionBuild=haiku-vision' -o /out/contacts-server ./cmd/server

FROM server-source AS haiku-jp-server
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags='-s -w -X main.visionBuild=haiku-jp-vision' -o /out/contacts-server ./cmd/server

FROM server-source AS server-builder
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags='-s -w' -o /out/contacts-server ./cmd/server

# No JavaScript runtime is needed: the Go server serves the SPA and the API.
FROM gcr.io/distroless/static:nonroot AS runtime
COPY --from=spa-builder /workspace/web/dist /srv/contacts
USER 65532
EXPOSE 8080
ENTRYPOINT ["/contacts-server"]

FROM runtime AS nova-vision
COPY --from=nova-server /out/contacts-server /contacts-server

# Legacy deployments use the original Chat Completions gateway.
FROM runtime AS contacts
COPY --from=server-builder /out/contacts-server /contacts-server

FROM runtime AS haiku-jp-vision
COPY --from=haiku-jp-server /out/contacts-server /contacts-server

# Keep Global Haiku as the default for builds without --target.
FROM runtime AS haiku-vision
COPY --from=haiku-server /out/contacts-server /contacts-server
