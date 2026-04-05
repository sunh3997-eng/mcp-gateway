# ── Build stage ────────────────────────────────────────────────────────────
FROM golang:1.23-alpine AS builder

WORKDIR /app

# Download dependencies first (layer-cached unless go.mod/go.sum change).
COPY go.mod go.sum ./
RUN go mod download

# Copy source and build.  CGO is not needed because we use modernc.org/sqlite.
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
      -ldflags="-s -w" \
      -o /app/bin/gateway \
      ./cmd/gateway

# ── Runtime stage ───────────────────────────────────────────────────────────
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata

WORKDIR /app

COPY --from=builder /app/bin/gateway .
COPY configs/ configs/
COPY web/     web/

# Runtime data (SQLite files) is stored in /app/data – mount a volume here.
RUN mkdir -p data

EXPOSE 8080

ENTRYPOINT ["./gateway"]
