# Build Stage
FROM golang:1.26.8-alpine AS builder
WORKDIR /workspace/valluvapp

# Copy sibling shared repository (passed via --build-context shared=../shared)
COPY --from=shared shared/ /workspace/shared/shared/
COPY --from=shared dmodels/ /workspace/shared/dmodels/

# Copy valluvapp workspace for Go build
COPY go.work go.work
COPY go.mod go.sum* ./
COPY common/ ./common/
COPY core/ ./core/
COPY dmodelcore/ ./dmodelcore/
COPY logging/ ./logging/
COPY modules/ ./modules/
COPY persistence/ ./persistence/
COPY runner/ ./runner/
COPY themain/ ./themain/
COPY thesvcs/ ./thesvcs/

# Drop client module not part of server build (Option A)
RUN go work edit -dropuse=./theuserapp

# Download dependencies with BuildKit module cache mount
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

# Build central server binary (vapps)
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -ldflags "-s -w" -o /bin/vapps ./themain

# Final Minimal Runtime Stage (zero external network dependency)
FROM alpine:3.21
WORKDIR /app/core

# Copy root CA certificates directly from builder (avoids network-dependent apk download failures)
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

# Place core server binary into /app/core (system.env & logging.json are mounted from ../runtime at container start)
COPY --from=builder /bin/vapps /app/core/vapps

# Create mount point for dynamic tenant executables (/app/tenants/:mnemonic/:mnemonic)
RUN mkdir -p /app/tenants && \
    mkdir -p /app/logs && \
    chmod +x /app/core/vapps 

ENV VAPP_TENANT_DIR=/app/tenants

EXPOSE 9280

ENTRYPOINT ["/app/core/vapps"]
CMD ["startsvcs"]