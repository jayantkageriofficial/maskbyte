# go-clok

A server-layer firewall written in Go that sits in front of your services, monitors every configured port, and enforces a layered set of security rules backed by Redis.

---

## Features

| Rule | Description |
| --- | --- |
| **IP Banning** | Automatically bans IPs that violate any rule, with configurable TTLs |
| **TLS Fingerprinting (JA3 / JA4)** | Extracts JA3 and JA4 fingerprints from raw TLS ClientHello bytes before the handshake completes, enabling attacker tracking across IP changes |
| **Status-Code Banning** | Bans IPs that generate excessive `5xx` (server errors) or `4xx` (auth failures) responses within a rolling time window |
| **Dangerous HTTP Methods** | Blocks and bans clients using `TRACE`, `CONNECT`, or any other configured method |
| **SQL Injection Detection** | Scans URL paths, query parameters, request headers, and body for 20+ SQLi patterns; bans on first match |
| **Port Scan Detection** | Tracks distinct ports accessed per IP; bans when the count exceeds the configured threshold within a time window |
| **DDoS / Emergency Mode** | Monitors global request rate; activates emergency mode during traffic spikes — only known-good IPs retain access until traffic stabilises |
| **Header Validation** | Blocks requests with missing required headers (e.g. `Host`) or malformed `Content-Length` / `Content-Type` values |

All ban lists, counters, rate-limit windows, and emergency state are stored in **Redis**, so they are shared across multiple firewall instances and survive restarts.

---

## Architecture

```text
                     ┌──────────────────────────────────────────┐
  Client             │              go-clok Firewall             │          Upstream
────────►  TCP  ────►│                                          │────────► Service
                     │  1. TLS ClientHello peek (JA3/JA4)       │
                     │  2. IP ban check                          │
                     │  3. TLS fingerprint ban check             │
                     │  4. Port-scan detection                   │
                     │  5. TLS handshake (optional)              │
                     │  6. HTTP method check                     │
                     │  7. Header validation                     │
                     │  8. SQL injection scan                    │
                     │  9. Per-IP rate limit                     │
                     │  10. Global rate limit / emergency mode   │
                     │  11. Reverse proxy → upstream             │
                     │  12. Response status tracking + ban       │
                     └──────────────────────────────────────────┘
                                        │
                                        ▼
                                     Redis
                          (bans · counters · good IPs
                           rate limits · emergency flag)
```

Each port gets its own goroutine-driven TCP listener. After connection-level checks pass, the connection (optionally TLS-wrapped) is handed to a standard `net/http` server via a channel-backed `net.Listener`, keeping the HTTP layer clean and fully compatible with `httputil.ReverseProxy`.

---

## Project Structure

```text
go-clok/
├── cmd/
│   └── firewall/
│       └── main.go                 Entry point, signal handling
├── internal/
│   ├── config/
│   │   └── config.go               YAML config loading + defaults
│   ├── store/
│   │   └── redis.go                All Redis operations (bans, counters, emergency mode)
│   ├── fingerprint/
│   │   └── tls.go                  JA3 + JA4 fingerprint computation
│   ├── firewall/
│   │   └── firewall.go             Rule engine (all checks + banning logic)
│   └── proxy/
│       ├── conn.go                 peekConn · metaConn · chanListener
│       └── server.go               TCP listener + TLS + HTTP reverse proxy
├── config.example.yaml             Annotated example configuration
└── go.mod
```

---

## Requirements

- Go 1.23+
- Redis 7.0+ (uses `EXPIRENV` / Lua scripts)

---

## Getting Started

### 1. Clone and build

```bash
git clone https://github.com/your-org/go-clok.git
cd go-clok
go build -o firewall ./cmd/firewall
```

### 2. Configure

```bash
cp config.example.yaml config.yaml
```

Edit `config.yaml` to match your environment:

```yaml
redis:
  addr: "localhost:6379"

listeners:
  - port: 8080
    upstream: "http://localhost:3000"
    tls: false

  - port: 8443
    upstream: "http://localhost:3000"
    tls: true
    cert_file: "certs/server.crt"
    key_file: "certs/server.key"

good_ips:
  - "127.0.0.1"
  - "10.0.0.1"   # your monitoring/ops IP
```

### 3. Run

```bash
./firewall -config config.yaml
```

Or with `go run`:

```bash
go run ./cmd/firewall -config config.yaml
```

---

## Configuration Reference

### `redis`

| Key | Default | Description |
| --- | --- | --- |
| `addr` | `localhost:6379` | Redis server address |
| `password` | _(empty)_ | Redis password |
| `db` | `0` | Redis database number |

### `listeners[]`

| Key | Required | Description |
| --- | --- | --- |
| `port` | yes | TCP port to listen on |
| `upstream` | yes | Full URL of the upstream service (e.g. `http://localhost:3000`) |
| `tls` | no | Enable TLS termination on this port |
| `cert_file` | if TLS | Path to the PEM certificate file |
| `key_file` | if TLS | Path to the PEM private key file |

### `rules.status_ban`

Ban IPs that generate too many upstream error responses.

```yaml
rules:
  status_ban:
    enabled: true
    window_seconds: 60        # rolling window for counting
    bans:
      - codes: [500, 502, 503]
        threshold: 10         # ban after 10 occurrences in the window
        ban_duration_seconds: 3600
      - codes: [401, 403]
        threshold: 20
        ban_duration_seconds: 1800
```

### `rules.method_ban`

Block dangerous or unused HTTP methods.

```yaml
rules:
  method_ban:
    enabled: true
    blocked_methods: [TRACE, CONNECT]
    ban_duration_seconds: 86400
```

### `rules.sqli`

Ban IPs sending requests that match SQL injection patterns. Scans URL path, query string, non-trivial headers, and the request body.

```yaml
rules:
  sqli:
    enabled: true
    ban_duration_seconds: 86400   # 24 h
```

### `rules.port_scan`

Ban IPs that access an abnormal number of distinct ports in a short period.

```yaml
rules:
  port_scan:
    enabled: true
    port_threshold: 3         # ban after touching 3+ distinct ports
    window_seconds: 30
    ban_duration_seconds: 3600
```

### `rules.headers`

Block requests that omit required headers or send malformed values.

```yaml
rules:
  headers:
    enabled: true
    required_headers: [Host]
    ban_duration_seconds: 1800
```

`Content-Length` (must be a non-negative integer) and `Content-Type` (must contain `/`) are always validated when present.

### `rules.ddos`

Per-IP and global rate limiting, with automatic emergency mode.

```yaml
rules:
  ddos:
    enabled: true
    ip_rps_threshold: 100         # ban IP after N requests per window
    global_rps_threshold: 10000   # activate emergency mode above this
    window_seconds: 10
    emergency_duration_seconds: 300   # emergency mode auto-expires after 5 min
    ip_ban_duration_seconds: 3600
```

**Emergency mode** — when the global counter exceeds `global_rps_threshold`:

- A `emergency:active` key is written to Redis with a TTL of `emergency_duration_seconds`.
- Every new request from an IP **not** in the `goodips` set is dropped with `429 Too Many Requests`.
- Once the key expires, normal operation resumes automatically.

### `tls_fingerprint`

Independently ban TLS fingerprints (JA3 / JA4) detected on any rule violation.

```yaml
tls_fingerprint:
  enabled: true
  ban_duration_seconds: 86400
```

When enabled, every ban applied to an IP also bans the TLS fingerprint observed on that connection. This prevents the same client from bypassing an IP ban by switching IP addresses.

### `good_ips`

IPs that are always permitted, even during emergency mode. Seeded into the Redis `goodips` set at startup.

```yaml
good_ips:
  - "127.0.0.1"
  - "::1"
```

---

## Redis Key Schema

| Key pattern | Type | Purpose |
| --- | --- | --- |
| `ban:ip:{ip}` | String (TTL) | Banned IP → reason |
| `ban:fp:{fingerprint}` | String (TTL) | Banned TLS fingerprint → reason |
| `goodips` | Set | IPs always permitted |
| `cnt:status:{ip}:{code}:{bucket}` | String (TTL) | Status-code counter per IP per window |
| `scan:ports:{ip}` | Set (TTL) | Distinct ports accessed (port-scan detection) |
| `ratelimit:ip:{ip}:{bucket}` | String (TTL) | Per-IP request counter |
| `ratelimit:global:{bucket}` | String (TTL) | Global request counter |
| `emergency:active` | String (TTL) | Emergency mode flag |

---

## TLS Fingerprinting

### JA3

Computed from the raw TLS ClientHello before the handshake:

```text
md5( TLSVersion, Ciphers, Extensions, SupportedGroups, ECPointFormats )
```

All [GREASE](https://www.rfc-editor.org/rfc/rfc8701) values are stripped before hashing.

### JA4

A newer, more structured format:

```text
{proto}{version}{sni_flag}{cipher_count}{ext_count}{alpn}_{sorted_ciphers_sha256[:12]}_{sorted_exts+sigalgos_sha256[:12]}
```

Both fingerprints are stored in the request context and logged. When `tls_fingerprint.enabled` is `true`, any IP-level ban also bans the corresponding fingerprint.

---

## Manual Redis Operations

```bash
# List all banned IPs
redis-cli keys "ban:ip:*"

# Unban an IP
redis-cli del "ban:ip:1.2.3.4"

# List banned fingerprints
redis-cli keys "ban:fp:*"

# Check emergency mode
redis-cli exists emergency:active

# Disable emergency mode manually
redis-cli del emergency:active

# Add a trusted IP at runtime
redis-cli sadd goodips 203.0.113.5
```

---

## License

[MIT](LICENSE)
