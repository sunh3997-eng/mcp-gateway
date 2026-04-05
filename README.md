# MCP Gateway

A production-ready **unified proxy / gateway** for [Model Context Protocol](https://modelcontextprotocol.io) (MCP) tool calls — the Kong/Nginx of the MCP ecosystem.

## Architecture

```
                          ┌─────────────────────────────────────────────┐
                          │               MCP Gateway :8080              │
                          │                                              │
  Client ──POST /mcp/*──► │ ┌──────────┐  ┌────────────┐  ┌─────────┐ │
                          │ │  Auth MW │─►│ RateLimit  │─►│  Proxy  │ │
                          │ │ JWT/OIDC │  │  (Redis)   │  │ Handler │ │
                          │ └──────────┘  └────────────┘  └────┬────┘ │
                          │                                     │      │
                          │                    ┌────────────────┘      │
                          │                    ▼                        │
                          │          ┌──────────────────┐              │
                          │          │  Upstream Router  │              │
                          │          │  (path-prefix)    │              │
                          │          └────┬─────────┬────┘              │
                          │               │         │                    │
                          │        ┌──────▼──┐ ┌───▼─────┐            │
                          │        │ MCP Srv │ │ MCP Srv │            │
                          │        │ /search │ │  /files │            │
                          │        └─────────┘ └─────────┘            │
                          │                                              │
                          │  Audit Log ──► SQLite   Billing ──► SQLite  │
                          └─────────────────────────────────────────────┘

  GET /health        – liveness probe (no auth)
  GET /api/stats     – usage statistics (auth required)
  GET /             – web dashboard SPA
```

## Quick Start

### Prerequisites

- Go 1.23+
- Docker & Docker Compose (for containerised run)

### Run locally

```bash
# 1. Download dependencies
go mod tidy

# 2. Edit the config (set jwt_secret, upstream URLs)
vi configs/gateway.yaml

# 3. Build & run (requires Redis on localhost:6379 — or set skip_auth: true for dev)
make run
```

### Run with Docker Compose

```bash
# Start gateway + Redis
make docker-up

# Tail logs
docker compose logs -f gateway

# Stop
make docker-down
```

The gateway is available at `http://localhost:8080`.

## Configuration (`configs/gateway.yaml`)

| Field | Default | Description |
|---|---|---|
| `server.port` | `8080` | HTTP listen port |
| `auth.jwt_secret` | _(required)_ | HMAC-SHA256 key for HS256 JWT validation |
| `auth.issuer` | `` | Expected `iss` claim (optional) |
| `auth.audience` | `` | Expected `aud` claim (optional) |
| `auth.skip_auth` | `false` | Bypass authentication (dev only) |
| `redis.addr` | `localhost:6379` | Redis address for rate limiting |
| `sqlite.path` | `data/gateway.db` | SQLite file path |
| `rate_limit.default_daily_limit` | `500` | Free-tier daily quota |
| `rate_limit.tiers` | `{}` | Named tiers → daily limit (matched via JWT `tier` claim) |
| `upstreams[].name` | _(required)_ | Upstream identifier |
| `upstreams[].url` | _(required)_ | Upstream base URL |
| `upstreams[].path_prefix` | _(required)_ | Gateway path prefix to match |
| `upstreams[].strip_prefix` | `false` | Strip prefix before forwarding |
| `upstreams[].timeout_seconds` | `30` | Per-request timeout |

### Example upstream config

```yaml
upstreams:
  - name: search
    url: "http://search-mcp:3000"
    path_prefix: "/mcp/search"
    strip_prefix: true     # POST /mcp/search/rpc → http://search-mcp:3000/rpc
```

## API Reference

### `POST /mcp/*`

Proxies JSON-RPC 2.0 MCP requests to the matching upstream.

**Headers required:**
- `Authorization: Bearer <jwt>` — HS256 JWT signed with `auth.jwt_secret`
- `Content-Type: application/json`

**Response headers set by gateway:**
- `X-RateLimit-Limit` — daily quota
- `X-RateLimit-Remaining` — calls remaining today

**Rate limit exceeded (429):**
```json
{"jsonrpc":"2.0","error":{"code":-32029,"message":"daily rate limit exceeded"}}
```

**Upstream not found (502):**
```json
{"jsonrpc":"2.0","error":{"code":-32002,"message":"no upstream configured for path /mcp/unknown"}}
```

---

### `GET /health`

No authentication required.

```json
{"status":"ok","time":"2026-04-05T12:00:00Z"}
```

---

### `GET /api/stats`

Requires authentication. Returns aggregate usage metrics.

```json
{
  "total_calls": 12345,
  "calls_today": 678,
  "top_users": [
    {"user_id": "alice", "calls_today": 300, "calls_total": 5000}
  ],
  "recent_calls": [
    {
      "timestamp": "2026-04-05T12:00:00Z",
      "user_id": "alice",
      "method": "tools/list",
      "upstream": "search",
      "status_code": 200,
      "latency_ms": 42
    }
  ]
}
```

---

### `GET /`

Serves the web dashboard SPA (`web/dashboard.html`).

## Generating a Test JWT

```go
token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
    "sub":  "alice",
    "tier": "pro",
    "exp":  time.Now().Add(time.Hour).Unix(),
    "iss":  "https://auth.example.com",
    "aud":  jwt.ClaimStrings{"mcp-gateway"},
})
signed, _ := token.SignedString([]byte("change-me-in-production-use-32-chars-min"))
```

## Running Tests

```bash
make test
# or
go test ./... -v -race
```

## Project Layout

```
mcp-gateway/
├── cmd/gateway/main.go          Entry point, wires everything together
├── internal/
│   ├── config/config.go         YAML config loader
│   ├── auth/oauth2.go           JWT Bearer token middleware
│   ├── ratelimit/limiter.go     Redis-backed daily quota (in-memory fallback)
│   ├── audit/logger.go          Async SQLite audit writer
│   ├── billing/meter.go         Per-user call counter + stats queries
│   └── proxy/handler.go         MCP reverse proxy core
├── configs/gateway.yaml         Example configuration
├── web/dashboard.html           Single-page usage dashboard
├── Dockerfile                   Multi-stage CGO-free build
├── docker-compose.yml           Gateway + Redis
└── Makefile                     build / run / test / docker targets
```
