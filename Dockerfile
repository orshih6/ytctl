# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X github.com/orshih6/ytctl/internal/cli.version=$VERSION" -o /out/ytctl ./cmd/ytctl

# CA certificates and /tmp, nothing else; runs as uid 65532.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ytctl /usr/local/bin/ytctl
EXPOSE 8818
ENTRYPOINT ["ytctl"]
CMD ["mcp", "--http", ":8818"]
