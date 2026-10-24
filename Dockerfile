# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27.1 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG REVISION=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/deepworx/auspex/internal/metrics.Version=${VERSION} -X github.com/deepworx/auspex/internal/metrics.Revision=${REVISION}" \
    -o /out/auspex ./cmd/auspex

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/auspex /usr/local/bin/auspex
USER 65532:65532
EXPOSE 8080 8081
ENTRYPOINT ["/usr/local/bin/auspex"]
