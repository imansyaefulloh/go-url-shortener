# URL Shortener

A decoupled, horizontally scalable full-stack URL shortener built with **Go**, **React (Vite + TypeScript + Tailwind CSS)**, **PostgreSQL 16**, **Redis 7**, **Nginx**, and a full **Prometheus + Loki + Grafana Alloy + Grafana Tempo + Grafana** observability stack.

Designed for single-developer maintainability and high-throughput redirect workloads on a 2 vCPU / 8 GB RAM VPS.

---

## System Design Highlights

- **Decoupled Architecture:** Standalone Go API (`backend/`) and React SPA (`frontend/`) served behind an Nginx 1.29 edge container (`infra/nginx/edge.conf.template`).
- **Cache-Aside + Negative Caching + `singleflight`:** Redirects (`GET /{code}`) hit Redis first (`link:{code}`), cache missing/expired tombstones (`NOT_FOUND` / `EXPIRED`), and coalesce concurrent cache misses per replica with `singleflight` + `context.WithoutCancel`.
- **Write-Behind Click Counting & 3-Stage Graceful Shutdown:** Redirects push click events non-blockingly to a bounded channel (`10,000` capacity, `4` batching workers) into Redis (`clicks:{link_id}` + `clicks:dirty`). A 15s `ClickFlusher` runs an atomic Lua `ZPOPMIN` + `GETDEL` script and sorts IDs before batch-updating PostgreSQL. On `SIGTERM`/`SIGINT`, `backend` executes a 3-stage drain (`15s` HTTP drain -> `3s` channel/worker drain -> `7s` `DrainClicks`) within `stop_grace_period: 30s`.
- **Atomic Lua Fixed-Window Rate Limiting (6 Tiers):** Redis Lua `INCR` + `EXPIRE 60` across `anon_shorten`, `auth_shorten`, `redirect`, `auth`, `auth_refresh`, and `auth_manage`, with `TRUSTED_PROXY_CIDRS`-validated `X-Forwarded-For` extraction and fail-open behavior on Redis outages.
- **Redis-Backed Idempotency (`Idempotency-Key`):** `POST /api/v1/links` supports `SET NX` in-flight locking (`30s` TTL), `409` on concurrent duplicates, `422` on payload SHA-256 mismatch, and `24h` replay of `201 Created` responses.
- **Authentication & Session Rotation:** Argon2id password hashing (capped by a per-replica concurrency semaphore of `8`), `15m` HS256 JWT access tokens in memory, and `7d` opaque refresh tokens in `HttpOnly; SameSite=Lax` cookies with atomic Redis Lua rotation (`session:{sha256}`).
- **Horizontal Scaling:** Run `--scale backend=2` (or more) with zero port conflicts; Nginx uses `resolver 127.0.0.11` and `upstream backend_pool { zone ...; server backend:8080 resolve; keepalive 64; }`, while Prometheus scrapes all replicas via `dns_sd_configs` on internal `:9091/metrics`.
- **Production Observability:** OpenTelemetry Go SDK -> Prometheus (`:9091/metrics` + `k6` remote-write), OTLP/HTTP traces -> **Grafana Tempo** (`http://tempo:4318`), structured `slog` JSON logs (with `trace_id`/`span_id`) -> Grafana Alloy -> Loki (`168h` retention), and a pre-provisioned **URL Shortener Observability** Grafana dashboard.

---

## Architecture & Project Structure

```text
Client
  │
  ▼ (Prod: Host Nginx TLS -> 127.0.0.1:8088 | Dev: http://localhost:8088)
Nginx Edge (frontend/Dockerfile + infra/nginx/edge.conf.template)
  ├── /, /login, /register, /dashboard, /assets/*  ──▶ Static React SPA (dist/)
  ├── = /metrics                                   ──▶ 404 (blocked at edge)
  └── /api/*, /healthz, /readyz, /{code}           ──▶ upstream backend_pool (backend:8080)
                                                         ├── Redis 7 (cache, sessions, rate limit, idempotency, click buffer)
                                                         ├── PostgreSQL 16 (users, links, click_count)
                                                         └── :9091/metrics (internal) ──▶ Prometheus ──▶ Grafana (:3000)
                                                                                             ▲
                                                     Docker JSON stdout ──▶ Grafana Alloy ──▶ Loki
```

```text
.
├── backend/                    # Go 1.25 API service (cmd/api, internal/{config,domain,handler,middleware,observability,repository,service}, migrations/)
├── frontend/                   # Vite 6 + React 19 + TypeScript + Tailwind CSS v4 SPA + multi-stage Nginx Dockerfile
├── infra/
│   ├── alloy/                  # Grafana Alloy Docker log shipping config
│   ├── grafana/provisioning/   # Pre-provisioned Prometheus/Loki datasources & URL Shortener dashboard
│   ├── loadtest/               # k6 stepped stress-test script (stress-ramp.js)
│   ├── loki/                   # Loki 168h retention + TSDB config
│   ├── nginx/                  # Compose edge template (edge.conf.template) & VPS host example (vps-host.conf.example)
│   └── prometheus/             # Prometheus dns_sd_configs scrape config
├── docs/                       # SPEC.md and task breakdown (docs/tasks/)
├── docker-compose.yml          # Base local stack (all 9 services + migrate init-container)
├── docker-compose.prod.yml     # Production overrides (ports !reset, required secrets, GOMEMLIMIT, mem_limit)
├── docker-compose.loadtest.yml # Load-test overrides (high RL_REDIRECT_RPM & RL_ANON_SHORTEN_RPM)
└── .env.example                # Shared environment variable template
```

---

## Prerequisites

- **Docker** and **Docker Compose v2.24+** (required for `ports: !reset []` in `docker-compose.prod.yml`)
- **Node.js 22+** and **npm** *(optional — only needed if running the Vite dev server locally outside Docker)*

---

## Local Development Setup

### Option 1: Full Docker Stack (Recommended / One-Command)

From a fresh clone, `docker-compose.yml` provides local dev defaults for every variable (no `.env` file required, though you can copy `.env.example` to `.env` to customize):

```bash
# Single backend instance
docker compose up -d --build

# Or horizontally scaled (2 backend replicas behind Nginx)
docker compose up -d --build --scale backend=2
```

Wait for `migrate` to exit `0` and `backend` + `nginx` to start, then access:

| Service | URL | Notes |
| --- | --- | --- |
| **App & Shortener Edge** | `http://localhost:8088` | React SPA + `/api/*` + `/{code}` |
| **Grafana** | `http://localhost:3000` | Default login: `admin` / `localdev` |
| **Prometheus** | `http://localhost:9090` | Targets & remote-write receiver |
| **Mailpit** | `http://localhost:8025` | Local SMTP inbox (`mailpit:1025`) for registration verification & password reset emails |
| **PostgreSQL 16** | `127.0.0.1:5432` | User/Pass/DB: `postgres`/`postgres`/`urlshortener` |
| **Redis 7** | `127.0.0.1:6379` | AOF persistence enabled (`everysec`) |

Verify health and readiness:

```bash
curl -i http://localhost:8088/healthz
curl -i http://localhost:8088/readyz
```

### Option 2: Frontend Hot Reload (Vite HMR)

When developing the React UI, run Postgres, Redis, Migrate, and Backend in Docker on `127.0.0.1:8080`, and run Vite locally on `http://localhost:5173` (which proxies `/api` to `127.0.0.1:8080`):

1. Start the backend on host port `8080` with `BASE_URL` pointing to `http://localhost:8080`:

   ```bash
   docker compose up -d postgres redis migrate
   docker compose build backend
   docker compose run --rm -p 127.0.0.1:8080:8080 -e BASE_URL="http://localhost:8080" backend
   ```

2. In a second terminal, start Vite:

   ```bash
   cd frontend
   npm install
   npm run dev
   ```

3. Open `http://localhost:5173`.

### Running Tests, Linters & Migrations

All Go builds, tests, and linters run inside Linux containers (`golang:1.25-bookworm` and `golangci/golangci-lint:v2.5.0`) attached to `url-shortener-net`:

**PowerShell 5.1 (Windows):**

```powershell
# Ensure postgres & redis are running
docker compose up -d postgres redis migrate

# Backend linter
docker run --rm -v "${PWD}\backend:/app" -w /app golangci/golangci-lint:v2.5.0 golangci-lint run ./...

# Backend unit + integration tests with race detector
docker run --rm --network url-shortener-net `
  -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" `
  -e REDIS_ADDR="redis:6379" `
  -v "${PWD}\backend:/app" -w /app `
  golang:1.25-bookworm go test -race -tags=integration ./...

# Frontend tests, lint, and production build
Set-Location frontend; npm test -- --run; npm run lint; npm run build; Set-Location ..
```

**Bash (Linux / macOS):**

```bash
docker compose up -d postgres redis migrate

docker run --rm -v "${PWD}/backend:/app" -w /app golangci/golangci-lint:v2.5.0 golangci-lint run ./...

docker run --rm --network url-shortener-net \
  -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" \
  -e REDIS_ADDR="redis:6379" \
  -v "${PWD}/backend:/app" -w /app \
  golang:1.25-bookworm go test -race -tags=integration ./...

(cd frontend && npm test -- --run && npm run lint && npm run build)
```

**Manual SQL Migration Rollback / Re-apply:**

```bash
docker compose run --rm migrate -path /migrations -database "postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" down 1
docker compose run --rm migrate -path /migrations -database "postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" up
```

---

## Environment Variables Reference

Copy `.env.example` to `.env` for custom local or production settings (`.env` is gitignored — never commit real credentials).

| Variable | Dev Default (`docker-compose.yml`) | Production Requirement (`docker-compose.prod.yml`) |
| --- | --- | --- |
| `APP_ENV` | `development` | Forced to `production` |
| `BASE_URL` | `http://localhost:8088` | Set to `https://<your-domain>` |
| `PORT` / `METRICS_PORT` | `8080` / `9091` | `8080` / `9091` (internal only) |
| `POSTGRES_USER` / `POSTGRES_DB` | `postgres` / `urlshortener` | Customize as needed |
| `POSTGRES_PASSWORD` | `postgres` | **Required** (`:?`) |
| `DATABASE_URL` | `postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable` | **Required** (`:?`); URL-encode special characters in password |
| `REDIS_ADDR` | `redis:6379` | `redis:6379` |
| `COOKIE_SECURE` | `false` | Forced to `"true"` |
| `JWT_SECRET` | `dev-insecure-jwt-secret-change-in-prod` | **Required** (`:?`), must be `>= 32` bytes and non-default |
| `CORS_ALLOWED_ORIGINS` | `http://localhost:5173,http://localhost:8088` | Set to `https://<your-domain>` |
| `TRUSTED_PROXY_CIDRS` | `127.0.0.1/32,::1/128,172.16.0.0/12,10.0.0.0/8,192.168.0.0/16` | Keep Docker/loopback CIDRs |
| `RL_ANON_SHORTEN_RPM` | `10` | Requests/min per IP |
| `RL_AUTH_SHORTEN_RPM` | `60` | Requests/min per user |
| `RL_REDIRECT_RPM` | `120` | Requests/min per IP |
| `RL_AUTH_RPM` | `10` | Requests/min per IP (`/login`, `/register`) |
| `RL_AUTH_REFRESH_RPM` | `60` | Requests/min per IP (`/refresh`, `/logout`) |
| `RL_AUTH_MANAGE_RPM` | `120` | Requests/min per user (`GET`/`DELETE /api/v1/links*`) |
| `GF_SECURITY_ADMIN_USER` | `admin` | **Required** (`:?`) |
| `GF_SECURITY_ADMIN_PASSWORD` | `localdev` | **Required** (`:?`) |
| `GF_AUTH_ANONYMOUS_ENABLED` | `false` | Keep `false` (login required) or `true` for public read-only Viewer |
| `SMTP_HOST` / `SMTP_PORT` | `mailpit` / `1025` | Set to your production SMTP relay host & port (`587`/`465`) |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | `""` | Set SMTP relay credentials if required |
| `SMTP_FROM` | `no-reply@urlshortener.local` | Set to your verified sender address |
| `PASSWORD_RESET_TTL_MINUTES` | `15` | One-time password reset token TTL in minutes |
| `EMAIL_VERIFICATION_TTL_MINUTES` | `60` | One-time registration email verification token TTL in minutes |
| `OTEL_TRACES_ENABLED` | `true` | Enable/disable OpenTelemetry trace export |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://tempo:4318` | OTLP/HTTP collector endpoint (`Tempo` in Compose) |
| `OTEL_TRACES_SAMPLER_RATIO` | `1.0` | Trace sampling ratio (`0.0`–`1.0`; `0.1` in `docker-compose.prod.yml`) |

---

## Production Deployment (Linux VPS + Host Nginx + Certbot TLS)

This setup targets a 2 vCPU / 8 GB RAM Linux VPS running an existing host Nginx with Certbot TLS.

### 1. Configure Production `.env`

```bash
git clone <your-repo-url> url-shortener
cd url-shortener
cp .env.example .env
```

Generate strong secrets and update `.env`:

```bash
# Example secret generation
openssl rand -hex 32   # Use for JWT_SECRET (>= 32 bytes)
openssl rand -hex 24   # Use for POSTGRES_PASSWORD and GF_SECURITY_ADMIN_PASSWORD
```

Ensure `.env` sets:

```env
BASE_URL=https://short.example.com
CORS_ALLOWED_ORIGINS=https://short.example.com
POSTGRES_USER=postgres
POSTGRES_PASSWORD=<strong-pg-password>
POSTGRES_DB=urlshortener
DATABASE_URL=postgres://postgres:<url-encoded-pg-password>@postgres:5432/urlshortener?sslmode=disable
JWT_SECRET=<strong-jwt-secret-min-32-chars>
GF_SECURITY_ADMIN_USER=<admin-user>
GF_SECURITY_ADMIN_PASSWORD=<strong-grafana-password>
GF_AUTH_ANONYMOUS_ENABLED=false
```

### 2. Validate & Start the Production Stack

```bash
# Validate merged compose configuration (fails if required secrets are missing)
docker compose -f docker-compose.yml -f docker-compose.prod.yml config --quiet

# Build and start with 2 backend replicas
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --build --scale backend=2
```

What `docker-compose.prod.yml` enforces:
- Removes host port bindings (`ports: !reset []`) from `postgres`, `redis`, and `prometheus` so only `nginx` (`127.0.0.1:8088`) and `grafana` (`127.0.0.1:3000`) bind to loopback.
- Forces `APP_ENV=production`, `COOKIE_SECURE=true`, and `GOMEMLIMIT=300MiB` on `backend`.
- Sets `NGINX_XFF_HEADER="$$proxy_add_x_forwarded_for"` on the Compose Nginx edge so it preserves the real client IP passed by your host Nginx.
- Applies container memory limits (`backend: 384m`, `postgres: 512m`, `redis: 256m`, `nginx: 64m`, `prometheus: 256m`, `loki: 256m`, `alloy: 128m`, `grafana: 256m`), keeping idle usage well under 2 GB.

### 3. Configure Host Nginx & Certbot TLS

Use `infra/nginx/vps-host.conf.example` as your starting point:

```bash
sudo cp infra/nginx/vps-host.conf.example /etc/nginx/sites-available/url-shortener.conf
# Edit server_name values (e.g., short.example.com and grafana.short.example.com)
sudo nano /etc/nginx/sites-available/url-shortener.conf

sudo ln -s /etc/nginx/sites-available/url-shortener.conf /etc/nginx/sites-enabled/url-shortener.conf
sudo nginx -t && sudo systemctl reload nginx

# Provision TLS certificates
sudo certbot --nginx -d short.example.com -d grafana.short.example.com
sudo systemctl status certbot.timer
```

> **Note:** `infra/nginx/vps-host.conf.example` sets `proxy_set_header X-Forwarded-For $remote_addr;` (overwriting any spoofed client `X-Forwarded-For` header at the outer perimeter) and configures `proxy_buffer_size 16k` for long `Location` headers.

---

## Load Testing with `k6` & Live Observability

The load-test suite (`infra/loadtest/stress-ramp.js`) runs `grafana/k6` on `url-shortener-net` against `http://nginx:80` and streams `k6_vus` + HTTP metrics directly to Prometheus (`--out experimental-prometheus-rw`).

Each run:
1. Executes `setup()` with a fresh `Idempotency-Key` (`POST /api/v1/links` twice) to verify `201` replay and increment `idempotency_replay_total`.
2. Seeds links (`2` in `MODE=ratelimit`, `100` in `MODE=throughput`) and warms Redis.
3. Fires `TARGET_REQUESTS` (`GET /{code}` with `redirects: 0`, capped at `MAX_VUS=50`) and asserts `X-Cache: HIT` ratios and latency thresholds.

### 1. Rate-Limit Verification (`MODE=ratelimit`)

Run against the **default** stack (`RL_REDIRECT_RPM=120`) to trigger HTTP `429` spikes in Grafana:

**PowerShell 5.1:**

```powershell
docker compose up -d --scale backend=2
docker run --rm --network url-shortener-net `
  -e BASE_URL="http://nginx:80" `
  -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" `
  -e MODE=ratelimit `
  -e TARGET_REQUESTS=300 `
  -v "${PWD}\infra\loadtest:/scripts" `
  grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js
```

**Bash:**

```bash
docker compose up -d --scale backend=2
docker run --rm --network url-shortener-net \
  -e BASE_URL="http://nginx:80" \
  -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" \
  -e MODE=ratelimit \
  -e TARGET_REQUESTS=300 \
  -v "${PWD}/infra/loadtest:/scripts" \
  grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js
```

### 2. Max-Throughput Stepped Ramp (`1` -> `1,000,000` Requests)

Start the stack with `docker-compose.loadtest.yml` (which raises `RL_REDIRECT_RPM=10000000` and `RL_ANON_SHORTEN_RPM=10000` so the rate-limiter middleware stays active without throttling the benchmark):

```bash
docker compose -f docker-compose.yml -f docker-compose.loadtest.yml up -d --scale backend=2
```

Run a single target (e.g. `100000` or `1000000`) or step through `1, 10, 100, 1000, 10000, 100000, 1000000`:

**PowerShell 5.1 (Stepped Ramp):**

```powershell
foreach ($n in @(1, 10, 100, 1000, 10000, 100000, 1000000)) {
  Write-Host "=== Running TARGET_REQUESTS=$n ==="
  docker run --rm --network url-shortener-net `
    -e BASE_URL="http://nginx:80" `
    -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" `
    -e MODE=throughput `
    -e TARGET_REQUESTS="$n" `
    -v "${PWD}\infra\loadtest:/scripts" `
    grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js
}
```

**Bash (Stepped Ramp):**

```bash
for n in 1 10 100 1000 10000 100000 1000000; do
  echo "=== Running TARGET_REQUESTS=$n ==="
  docker run --rm --network url-shortener-net \
    -e BASE_URL="http://nginx:80" \
    -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" \
    -e MODE=throughput \
    -e TARGET_REQUESTS="$n" \
    -v "${PWD}/infra/loadtest:/scripts" \
    grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js
done
```

Expected `MODE=throughput` thresholds:
- `http_req_duration{name:GET /{code}}` `p(95) < 20ms`
- `redirect_cache_hit` `rate > 0.90`
- `http_req_failed` `rate < 0.01`

When finished, restore default rate limits:

```bash
docker compose up -d --scale backend=2
```

### 3. Watching Live Metrics & Logs in Grafana & Prometheus

- **Grafana (`http://localhost:3000`):**
  1. Log in (default: `admin` / `localdev`). Grafana opens on its Home page, not the dashboard.
  2. Navigate to **Dashboards -> URL Shortener -> URL Shortener Observability**, or open it directly at `http://localhost:3000/d/url-shortener-overview/url-shortener-observability` (auto-refreshes every `5s`).
  3. Observe live panels during traffic or `k6` runs:
     - **Request Rate (RPS)** & **Active k6 VUs (`k6_vus`)**
     - **HTTP Latency Percentiles (`p50`, `p95`, `p99`)**
     - **Redirect Cache Hit Ratio** (`redirect_cache_total`)
     - **Rate Limit Rejections (`429/s`)** (`rate_limit_rejected_total`)
     - **Idempotency Replays (`5m`)** (`idempotency_replay_total`)
     - **Click Flush Lag (`max(click_flush_lag_seconds)`)** & **Click Events Dropped (`5m`)** (`click_events_dropped_total`)
     - **Container CPU & Memory Usage** (`cAdvisor`) & **Host CPU & Memory Usage** (`Node Exporter`)
     - **PostgreSQL `pgxpool` Connections** (`pgxpool_*`) & **Backend Structured Logs** (Loki, filterable by `request_id`)
  4. **Why some panels show "No data" when idle:** `Active k6 VUs` only populates while `k6` is running; `Rate Limit Rejections`, `Idempotency Replays`, and `Click Events Dropped` only appear when those events occur; and `rate(...[1m])` panels (RPS / Latency) drop back to `0` 1 minute after manual clicks stop.

- **Prometheus (`http://localhost:9090`):**
  1. Prometheus starts with an empty query bar (it is a query engine, not a dashboard).
  2. Paste a PromQL query into the **Expression** box — e.g. `http_requests_total`, `redirect_cache_total`, or `pgxpool_total_conns` — click **Execute**, and switch to the **Graph** tab to view the chart.
  3. Check **Status -> Target health** (`http://localhost:9090/targets`) to verify all `backend` replicas are `UP`.

- **Distributed Traces in Grafana Tempo (`http://localhost:3000/explore`):**
  1. Open Grafana **Explore** (`http://localhost:3000/explore`) and select the **Tempo** datasource.
  2. Click **Search** (or filter by Service Name `url-shortener` / Span Name `GET /{code}`) to inspect request waterfalls (`HTTP` -> `LinkService.Resolve` -> `redis.GetLink` / `postgres.FindByCode` / `redis.SetLinkNX`, or `auth.argon2` / `smtp.SendPasswordReset`).
  3. **Logs <-> Traces Correlation:** Every traced HTTP response includes an `X-Trace-ID` header, and backend JSON logs include `trace_id` and `span_id`. In **Loki** (`Explore`), expand any log line and click **TraceID** to jump straight into Tempo; in **Tempo**, click **Logs for this span** to jump to matching Loki logs.

### 4. How Data Flows to Grafana

Prometheus acts as the time-series database (similar to InfluxDB) for all numeric metrics, and Loki stores structured logs. Grafana itself does not store data—it queries Prometheus (PromQL) and Loki (LogQL) to render charts and log panels.

```mermaid
flowchart LR
    subgraph Traffic["1. Incoming Traffic"]
        User["User / Browser"]
        K6["k6 Load Test"]
    end

    subgraph App["2. Application & Data Layer"]
        Nginx["Nginx Edge (:8088)"]
        Backend["Go Backend Replicas (:8080)"]
        Redis["Redis 7 (Cache / Rate Limit / Clicks)"]
        PG["PostgreSQL 16 (Persistent DB)"]
    end

    subgraph Telemetry["3. Collection & Storage"]
        MetricsEP["OTel Prometheus Endpoint (:9091/metrics)"]
        DockerLogs["Docker JSON stdout"]
        Alloy["Grafana Alloy"]
        CAdvisor["cAdvisor (:8080)<br/>Container CPU/RAM"]
        NodeExp["Node Exporter (:9100)<br/>Host CPU/RAM"]

        Prom["Prometheus (:9090)<br/>Time-Series DB"]
        Loki["Loki (:3100)<br/>Log Storage"]
    end

    subgraph UI["4. Visualization"]
        Grafana["Grafana (:3000)<br/>Charts (PromQL) & Logs (LogQL)"]
    end

    User -->|"HTTP Request"| Nginx
    K6 -->|"HTTP Requests"| Nginx
    Nginx -->|"proxy_pass"| Backend
    Backend <--> Redis
    Backend <--> PG

    Backend -->|"OTel SDK records counters & histograms"| MetricsEP
    Prom -->|"Scrapes every 5s (Pull)"| MetricsEP
    Prom -->|"Scrapes every 5s (Pull)"| CAdvisor
    Prom -->|"Scrapes every 5s (Pull)"| NodeExp

    K6 -->|"Remote Write (Push k6_vus)"| Prom

    Backend -->|"slog JSON logs"| DockerLogs
    DockerLogs -->|"Reads container logs"| Alloy
    Alloy -->|"Pushes log streams"| Loki

    Grafana -->|"PromQL queries (Charts)"| Prom
    Grafana -->|"LogQL queries (Logs panel)"| Loki
```

Step-by-step for a redirect request (e.g., `GET /abc123`):
1. **Request arrives:** A browser or `k6` hits `http://localhost:8088/abc123`; **Nginx** proxies it to one of the **Go Backend** replicas on `:8080`.
2. **Backend handles request & records telemetry:**
   - The handler checks rate limits, resolves `abc123` from **Redis** (or **PostgreSQL** on a miss), and returns `302 Found`.
   - **Metrics:** The **OpenTelemetry Go SDK** increments in-memory counters and histograms exposed at internal `:9091/metrics`.
   - **Logs:** The request logger (`slog`) writes one structured JSON line to `stdout` (`request_id`, `status`, `latency_ms`, `cache_status`).
3. **Collection & storage:**
   - **Prometheus** **pulls (scrapes)** `:9091/metrics` from every `backend` replica, plus **cAdvisor** and **Node Exporter**, every `5s` (`k6` also **pushes** `k6_vus` via remote-write during load tests).
   - **Grafana Alloy** reads the Docker JSON logs and **pushes** them to **Loki**.
4. **Visualization:** **Grafana** queries **Prometheus** (PromQL) for the RPS, latency, cache-hit, and CPU/RAM charts, and queries **Loki** (LogQL) for the live structured logs panel.

---

## Inspecting Redis

Use `redis-cli` inside the running `redis` container to inspect cached redirects, active sessions, rate-limit windows, idempotency locks, and buffered click counts.

### Interactive Shell & Health Check

```bash
# Open an interactive redis-cli prompt
docker compose exec redis redis-cli

# Quick one-off checks
docker compose exec redis redis-cli PING
docker compose exec redis redis-cli DBSIZE
docker compose exec redis redis-cli INFO memory
```

### Key Patterns

| Key Pattern | Purpose | TTL / Lifecycle |
| --- | --- | --- |
| `link:{code}` | Cached link JSON, `NOT_FOUND`, or `EXPIRED` sentinel | Up to `24h` (or remaining link TTL) / `60s` tombstone |
| `session:{sha256}` | Hashed refresh token -> `user_id` | `7d` (rotated atomically on `/refresh`) |
| `pwdreset:{sha256}` | Hashed password reset token -> `user_id` | `15m` (single-use, consumed atomically via `GETDEL`) |
| `pwdreset:cooldown:{user_id}` | Active per-user email send cooldown (`1`) | Capped exponential backoff (`60s` → `2m` → `4m` → ... max `1h`) |
| `pwdreset:attempts:{user_id}` | Password reset email send counter | `24h` window (cleared on successful reset or SMTP failure) |
| `rl:{tier}:{identifier}` | Fixed-window rate-limit counter | `60s` |
| `idem:{scope}:{key}` | Idempotency lock (`IN_PROGRESS:{hash}`) or cached `201` response | `30s` in-flight / `24h` completed |
| `clicks:{link_id}` | Buffered write-behind click delta | Deleted atomically on 15s flush (`GETDEL`) |
| `clicks:dirty` | Sorted set (`ZSET`) of `link_id`s awaiting flush (score = Unix timestamp) | Popped in batches of `500` every `15s` (`ZPOPMIN`) |

### Useful Inspection Commands

```bash
# Scan keys safely without blocking Redis (replace pattern as needed)
docker compose exec redis redis-cli --scan --pattern "link:*"
docker compose exec redis redis-cli --scan --pattern "rl:*"
docker compose exec redis redis-cli --scan --pattern "idem:*"

# Inspect a cached short code and its remaining TTL (seconds)
docker compose exec redis redis-cli GET "link:YOUR_CODE"
docker compose exec redis redis-cli TTL "link:YOUR_CODE"

# Inspect pending write-behind clicks before the 15s PostgreSQL flush
docker compose exec redis redis-cli ZRANGE clicks:dirty 0 -1 WITHSCORES
docker compose exec redis redis-cli GET "clicks:YOUR_LINK_UUID"

# Stream live Redis commands in real time (dev/debugging only — avoid leaving enabled in production)
docker compose exec redis redis-cli MONITOR
```

---

## API Reference

| Method | Path | Auth | Rate-Limit Tier | Description |
| --- | --- | --- | --- | --- |
| `GET` | `/healthz` | Public | — | Liveness check (`200 OK`) |
| `GET` | `/readyz` | Public | — | Readiness check (pings Postgres & Redis; `200` / `503`) |
| `POST` | `/api/v1/auth/register` | Public | `auth` (IP) | Create unverified user and send single-use verification link via SMTP (`201`) |
| `POST` | `/api/v1/auth/verify-email` | Public | `auth` (IP) | Consume verification token (`GETDEL`), activate user, issue access JWT + refresh cookie (`200`) |
| `POST` | `/api/v1/auth/resend-verification` | Public | `auth` (IP) | Re-send verification link with capped exponential backoff (`200`, non-enumerating) |
| `POST` | `/api/v1/auth/login` | Public | `auth` (IP) | Log in (requires verified email; `403` if unverified), returns access JWT + refresh cookie |
| `POST` | `/api/v1/auth/refresh` | Cookie | `auth_refresh` (IP) | Rotate refresh cookie, returns new access JWT |
| `POST` | `/api/v1/auth/logout` | Cookie | `auth_refresh` (IP) | Revoke Redis session & clear refresh cookie (`204`) |
| `POST` | `/api/v1/auth/forgot-password` | Public | `auth` (IP) | Send single-use password reset link via SMTP (`200`, non-enumerating) |
| `POST` | `/api/v1/auth/reset-password` | Public | `auth` (IP) | Consume reset token (`GETDEL`) and update user password (`200`) |
| `POST` | `/api/v1/links` | Optional | `anon_shorten` (IP) / `auth_shorten` (User) | Shorten URL (`Idempotency-Key` supported; custom alias & `expires_at` require auth) |
| `GET` | `/api/v1/links` | Required | `auth_manage` (User) | List authenticated user's links (`?limit=20&offset=0`) |
| `GET` | `/api/v1/links/{id}` | Required | `auth_manage` (User) | Get link details for owner |
| `DELETE` | `/api/v1/links/{id}` | Required | `auth_manage` (User) | Soft-delete link + invalidate Redis cache (`204`) |
| `GET` | `/{code}` | Public | `redirect` (IP) | Redirect (`302`, `X-Cache: HIT\|MISS\|NEGATIVE`, `410` expired, `404` missing) |
