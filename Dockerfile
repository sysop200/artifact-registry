FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /out/artifact-registry ./cmd/registry

FROM alpine:3.20

RUN addgroup -S registry && adduser -S -G registry registry \
    && mkdir -p /var/lib/artifact-registry/blobs /etc/artifact-registry \
    && chown -R registry:registry /var/lib/artifact-registry /etc/artifact-registry

COPY --from=builder /out/artifact-registry /usr/local/bin/artifact-registry
COPY configs/config.yaml /etc/artifact-registry/config.yaml

USER registry
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/artifact-registry", "-config", "/etc/artifact-registry/config.yaml"]