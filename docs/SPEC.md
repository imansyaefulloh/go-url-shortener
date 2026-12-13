# Spec: URL Shortener — V1

## Objective

Build a decoupled, solo-maintainable, horizontally scalable full-stack URL shortener (`backend/` in Go, `frontend/` in Vite + React + React Router + Tailwind CSS) backed by PostgreSQL and Redis, with structured JSON logging and production observability (OpenTelemetry + Prometheus + Loki + Grafana) orchestrated via Docker Compose.

This project serves two goals:
1. **VPS-Ready Portfolio Demo**: Ships production Docker Compose overrides and Nginx TLS/Certbot configuration ready to deploy on a single Linux VPS (2 vCPU / 8 GB RAM) so recruiters and hiring engineers can test it live.
2. **System-Design Interview Artifact**: Runnable locally in one command (`docker compose up --build`) and instrumented to demonstrate real production trade-offs: cache-aside redirects, negative caching, Redis-backed auth/session caching, atomic Lua rate limiting, Redis-backed idempotency, write-behind click counting, structured correlation logging, live Grafana dashboards, and a stepped `1` → `1,000,000` request `k6` stress-testing suite.

### User Stories & Acceptance Criteria

- **Anonymous Quick-Shorten (Recruiter Demo)**
  - As an unauthenticated visitor, I can paste a long `http://` or `https://` URL (up to `2,048` bytes) and receive a working short URL immediately without creating an account, with copy-to-clipboard and a 7-day TTL notice.
  - Anonymous links expire automatically after 7 days and are subject to stricter IP-based rate limiting.
- **User Authentication (Session & Token Caching)**
  - As a user, I can register, log in, refresh my session, and log out.
  - Access tokens are short-lived JWTs (15m); refresh tokens are opaque tokens stored in Redis (7d TTL) so logout/refresh revocation takes effect immediately for that device session without DB hits on every check (and `BroadcastChannel('auth')` logs out all same-browser tabs immediately, while existing stateless JWTs expire naturally within ≤15m).
- **Authenticated Link Management**
  - As an authenticated user, I can shorten a URL with an auto-generated Base62 code or an optional custom alias (`3–32` chars, alphanumeric + `-`/`_`), plus an optional custom expiration timestamp.
  - Link creation (`POST /api/v1/links`) supports an optional `Idempotency-Key` header (sent automatically by the frontend) so retries replay the original `201` response without creating duplicate links.
  - I can list my links (paginated), view each link's total click count, and delete a link (which immediately invalidates its Redis cache entry).
- **Fast Redirect (`GET /{code}`)**
  - As any visitor, hitting `GET /{code}` redirects (`302 Found`) via Redis cache-aside without hitting PostgreSQL on cache hits.
  - Expired links return `410 Gone`; unknown or deleted links return `404 Not Found` (with short-lived negative caching in Redis to prevent cache penetration).
  - Each valid redirect increments click count in Redis via a bounded async worker pool and flushes to PostgreSQL on a best-effort 15s cadence.
- **Observability & Operations**
  - Every HTTP request carries a `request_id` propagated through context and emitted in structured JSON logs (`log/slog`) collected by Grafana Alloy into Loki.
  - OpenTelemetry metrics are exposed at `/metrics` for Prometheus (with explicit Go runtime + process collectors) and visualized in pre-provisioned Grafana dashboards (RPS, p50/p95/p99 latency, redirect cache hit ratio, rate-limit `429` rejections, `idempotency_replay_total`, `click_events_dropped_total`, click-flush lag, `pgxpool` stats, and `k6_vus` via Prometheus remote-write).

## Assumptions

1. **Primary Database**: PostgreSQL 16 with SQL migrations managed by `golang-migrate` (`migrate/migrate:v4.18.1`) and executed automatically on `docker compose up` via a one-shot `migrate` init-container (`service_completed_successfully`) before `backend` starts (`DATABASE_URL` includes `?sslmode=disable` for non-TLS Compose Postgres so `lib/pq` connects cleanly).
2. **Go HTTP & DB Stack**: `go-chi/chi/v5` for HTTP routing/middleware and `jackc/pgx/v5` for PostgreSQL pooling.
3. **Auth Strategy & Token Transport**: Email (normalized with `strings.ToLower(strings.TrimSpace(email))`) + password (**Argon2id** via `golang.org/x/crypto/argon2` with VPS-safe OWASP params: `memory=19456 KiB`, `iterations=2`, `parallelism=1`, `saltLength=16`, `keyLength=32`, password length `8–128` bytes, capped by an in-process concurrency semaphore of `8` per replica ≈ `152 MiB` max with a `2s` acquire timeout returning `503` + `Retry-After: 1`) issuing 15-minute JWT access tokens (held in memory by the frontend and sent via `Authorization: Bearer`) + 7-day opaque refresh tokens stored in Redis (`session:{token_hash}`) and transported in an `HttpOnly; SameSite=Lax; Path=/api/v1/auth` cookie (`COOKIE_SECURE` env var). Refresh rotation in Redis is atomic (`GETDEL`/Lua; returns `503` on transient Redis errors so users are not logged out). On app mount, `AuthProvider` runs a silent `POST /api/v1/auth/refresh` **only** when a `has_session` hint exists in `localStorage` (clearing `has_session` on `401`; gated by `isInitializing` in `ProtectedRoute`) so anonymous visitors never trigger `/refresh` on page load while logged-in `F5` reloads preserve sessions; `api.ts` coordinates refresh and `LOGOUT` across concurrent requests and same-browser tabs via `navigator.locks` + `BroadcastChannel('auth')` (with an in-memory `refreshPromise` fallback).
4. **Anonymous Demo Access**: Anonymous visitors can shorten URLs (IP rate-limited, fixed 7-day TTL) so recruiters can try the live site without signing up; anonymous `POST /api/v1/links` requests that include `custom_alias` or `expires_at` are rejected with `401 Unauthorized` (`AUTH_REQUIRED`), never silently ignored. Authenticated users unlock custom aliases, custom expirations, higher rate limits, and link management.
5. **Write-Behind Click Counting (Option A)**: Redirects enqueue click IDs onto a bounded buffered channel (`10,000` capacity, `4` workers using a long-lived worker context, never request `ctx`, dropping non-blockingly on saturation and incrementing `click_events_dropped_total`) that batch-drains up to `100` `link_id`s per Redis pipeline (`INCRBY clicks:{link_id}` + `ZADD clicks:dirty NX <unix_ts> {link_id}`, keyed by immutable `link_id`). Every 15s, a background worker runs an atomic single Lua script (`ZPOPMIN clicks:dirty 500` + `GETDEL clicks:{link_id}`), loops batches within a `10s` tick budget to drain backlogs to PostgreSQL (`WHERE id = $2`, re-enqueueing with `INCRBY` + `ZADD LT <orig_ts>` on DB failure), and drains remaining dirty keys during graceful shutdown (`15s` HTTP drain → close click channel & `wg.Wait()` `3s` → `DrainClicks` `7s` inside `stop_grace_period: 30s`). Redis enables AOF (`--appendonly yes --appendfsync everysec`), and `click_flush_lag_seconds` is computed statelessly from `ZRANGE clicks:dirty 0 0 WITHSCORES`. Delivery is best-effort write-behind, chosen over a per-click message queue for O(1) memory per unique link and higher stress-test throughput.
6. **Frontend Language**: TypeScript with Vite 6, React 19, React Router v7, and Tailwind CSS v4 (supporting `VITE_API_BASE_URL` for local dev).
7. **Observability Stack**: Go `log/slog` (JSON) + OpenTelemetry Go SDK metrics (explicit second-scale buckets `[0.001..5.0]`) + explicit `collectors.NewGoCollector()` / `NewProcessCollector()` exported in Prometheus format (`/metrics`), Docker logs shipped via **Grafana Alloy** (`user: "root"` so `/var/run/docker.sock:ro` is readable on Linux VPS) to Loki (`168h` retention with TSDB `24h` `schema_config`, `compactor.working_directory`, and `compactor.delete_request_store: filesystem`), Prometheus `--web.enable-remote-write-receiver` for `k6` live `k6_vus`, and pre-provisioned Grafana dashboards (base `docker-compose.yml` provides local dev defaults `${GF_SECURITY_ADMIN_USER:-admin}` / `${GF_SECURITY_ADMIN_PASSWORD:-localdev}` and `${JWT_SECRET:-dev-insecure-jwt-secret-change-in-prod}` so fresh-clone `docker compose up --build` works without a `.env` file, while `docker-compose.prod.yml` enforces `${GF_SECURITY_ADMIN_USER:?}`, `${GF_SECURITY_ADMIN_PASSWORD:?}`, `${JWT_SECRET:?}`, `${POSTGRES_PASSWORD:?}`, and `${DATABASE_URL:?}` passed to both `migrate` and `backend`, URL-encoded if password has reserved chars; `GF_AUTH_ANONYMOUS_ENABLED=false` by default, toggleable to `true` for public demo).
8. **Production Reverse Proxy & Horizontal Scaling**: An internal Docker Compose `nginx` edge container (multi-stage `node:22-alpine` → `nginx:1.29-alpine`, built with repo-root context `context: .` + `dockerfile: frontend/Dockerfile` + `.dockerignore` baking `frontend/dist` and `/etc/nginx/templates/default.conf.template`) serves the SPA and load-balances `/api/*` and `/{code}` across `backend:8080` replicas using `resolver 127.0.0.11 valid=10s ipv6=off;` + `upstream backend_pool { zone backend_pool 64k; server backend:8080 resolve; keepalive 64; }` with `proxy_http_version 1.1; proxy_set_header Connection "";` (`expose: ["8080"]` initially, adding `"9091"` in Task 15) on an explicit Compose bridge network (`url-shortener-net`). Edge Nginx sets `proxy_set_header X-Forwarded-For $NGINX_XFF_HEADER;` (escaped in Compose YAML as `$$remote_addr` in local `docker-compose.yml` so local spoof protection works out of the box, and `$$proxy_add_x_forwarded_for` in `docker-compose.prod.yml` behind Host VPS Nginx's `X-Forwarded-For $remote_addr`). Local dev ports in `docker-compose.yml` bind strictly to `127.0.0.1`, and `docker-compose.prod.yml` (requiring Docker Compose `v2.24+`) clears internal `postgres`/`redis`/`prometheus` host ports via `ports: !reset []`, enforces required prod secrets (`:?`), sets `GOMEMLIMIT=300MiB` on `backend` inside its `384M` cgroup limit (preventing OOM under 8 concurrent Argon2id hashes), and sets explicit container memory limits. On the Linux VPS, the user's existing host Nginx terminates TLS and proxies app traffic to `127.0.0.1:8088` (and optional Grafana traffic to `127.0.0.1:3000`; reference configs in `infra/nginx/`). Additionally, `backend` refuses startup if `APP_ENV=production` with a missing, dev-default, or `<32`-byte `JWT_SECRET`.
9. **Idempotency**: `POST /api/v1/links` supports an optional `Idempotency-Key` header (generated and held by the React form component across retries of the same submission, rotating on `201` or input change) backed by Redis (`idem:{scope}:{key}`, 24h TTL) with atomic `SET NX` in-flight locking (`30s` TTL, cleared on non-`201`/panic) and payload-hash validation.

## Tech Stack

| Layer | Technology | Version Target | Role |
|---|---|---|---|
| Backend API | Go, `chi/v5`, `pgx/v5`, `go-redis/v9` | Go 1.25+ | Stateless REST API, redirector, background click flusher |
| Logging & Metrics | `log/slog`, OTel Go SDK, `prometheus/client_golang` | OTel Go v1.30+ | Structured JSON logs, custom OTel + Go runtime/process `/metrics` |
| Frontend | Vite, React, TypeScript, React Router, Tailwind CSS | Node 22 LTS, React 19, Vite 6 | SPA for shortening, auth, and link dashboard |
| Primary DB | PostgreSQL | 16 (Alpine) | Durable storage for users, links, and flushed click counts |
| Cache & Rate Limit | Redis | 7 (Alpine) | URL cache-aside, negative cache, refresh sessions, rate limits, click buffer |
| Observability | Prometheus, Loki, Grafana Alloy, Grafana | Latest stable | Metrics scraping + remote-write, log aggregation, provisioned dashboards |
| Infra & Load Test | Docker Compose, Nginx, k6 | Compose v2.24+ | Local orchestration, VPS TLS/reverse proxy, load testing |

## Architecture & System Design

```text
                    +-----------------------------------+
                    |         Client / Browser          |
                    +-----------------+-----------------+
                                      | HTTPS
                                      v
                    +-----------------------------------+
                    |  Host VPS Nginx (TLS Termination) |
                    |  app -> 127.0.0.1:8088 (Edge)     |
                    |  grafana (opt) -> 127.0.0.1:3000  |
                    +-----------------+-----------------+
                                      |
                                      v
                    +-----------------------------------+
                    |  Compose Nginx Edge (LB+Keepalive)|
                    |  /assets -> frontend/dist         |
                    |  /, /login, /register, /dashboard |
                    |    -> SPA index.html              |
                    |  /api/* & ^/[A-Za-z0-9_-]{3,32}$  |
                    |    -> upstream backend_pool       |
                    |       (resolve + keepalive 64)    |
                    +-----------------+-----------------+
                                      |
              +-----------------------+-----------------------+
              v                                               v
+---------------------------+                   +---------------------------+
|   backend (expose 8080)   |                   |   backend (Scaled N=2)    |
|  - chi/v5 + rate limiter  |                   |  - Identical stateless    |
|  - slog JSON + OTel /metrics                  |    instance behind Nginx  |
+-------------+-------------+                   +-------------+-------------+
              |                                               |
              +-----------------------+-----------------------+
                                      |
                      +---------------+---------------+
                      v                               v
        +---------------------------+   +---------------------------+
        |         Redis 7           |   |      PostgreSQL 16        |
        | - link:{code} cache-aside |   |  (migrate init-container) |
        | - session:{hash} auth     |   | - users                   |
        | - rl:{tier}:{id} limits   |   | - links                   |
        | - idem:{scope}:{key}      |   | - flushed click_count     |
        | - clicks:{link_id} buffer |   +---------------------------+
        +---------------------------+

Observability Pipeline:
  backend:9091 (/metrics, dns_sd_configs) ──► Prometheus ◄── k6 (--out experimental-prometheus-rw)
                                                 │
                                                 ├──► Grafana (Pre-provisioned Dashboards)
  Docker logs (/var/run/docker.sock:ro) ──► Grafana Alloy (root) ──► Loki ──┘
```

### Key System-Design Patterns

1. **URL Caching (Cache-Aside + Negative Caching + `singleflight` + Permanent Alias Non-Reuse)**
   - `original_url` is capped at **2,048 bytes on the ASCII-escaped URL** (`len(parsed.String()) <= 2048`, matching `net/http.Redirect`'s `hexEscapeNonASCII` `Location` header, preventing Nginx `proxy_buffer_size` `502`s).
   - Self-referential URL rejection normalizes the URL host (lowercase, strip trailing dot & default `:80`/`:443` port) against `BASE_URL`; when `APP_ENV=production`, also rejects `localhost` and literal loopback/private IPs (`net.ParseIP`).
   - Key: `link:{code}` stores JSON `{"id":"...","original_url":"...","expires_at":"..."}` with TTL `min(24h, remaining_ttl)`. If `expires_at` is set and `remaining_ttl <= 0`, treat it as expired (`SetExpiredNX`) and never call `SetLink`/`SetLinkNX` with `ttl <= 0` (in `go-redis/v9`, `0` means no expiration, `-1` means `KEEPTTL`, and other negatives return a Redis error).
   - On cache miss, `golang.org/x/sync/singleflight` coalesces concurrent lookups for the same `code` **per backend replica** into a single PostgreSQL query per replica using `context.WithoutCancel(ctx)` + `2s` DB timeout so one caller disconnecting cannot cancel coalesced callers.
   - **Permanent alias non-reuse & race guard:** `links.code` has `UNIQUE NOT NULL` so soft-deleted aliases can never be hijacked for phishing. `Resolve` writes cache entries only conditionally (`SetLinkNX`, `SetNotFoundNX`, `SetExpiredNX`); `Delete` soft-deletes in PostgreSQL, calls `sf.Forget(code)` on that replica, and writes an unconditional `60s` `NOT_FOUND` tombstone (immediately overwriting any `EXPIRED` sentinel so deleted links return `404` immediately); `Create` inserts in PostgreSQL, calls `sf.Forget(code)`, and writes `SetLink` (if `ttl > 0`; on Redis error, logs a warning and executes best-effort `DEL link:{code}`).
   - `POST /api/v1/links` rejects past `expires_at` (`<= now`) with `400 Bad Request`, and rejects anonymous requests that include `custom_alias` or `expires_at` with `401 Unauthorized` (`AUTH_REQUIRED`).
   - Auto-generated short codes use **7-character `crypto/rand` Base62** strings with up to **5 collision retries** on `ErrAliasTaken`.
   - If not found, deleted, or expired, write sentinel (`NOT_FOUND` or `EXPIRED`) to `link:{code}` with a `60s` TTL (`X-Cache: NEGATIVE`) to mitigate cache penetration on missing and expired links. `GET /{code}` emits `X-Cache: HIT | MISS | NEGATIVE`.
2. **Auth Session Caching & Token Transport**
   - Emails are normalized (`strings.ToLower(strings.TrimSpace(email))`) on register and login; Argon2id hashing is bounded by an in-process concurrency semaphore (`8` per replica, `2s` acquire timeout returning `503 Service Unavailable` + `Retry-After: 1`).
   - `POST /api/v1/auth/login` and `/register` return a 15m JWT access token in JSON (held in memory by the frontend) and set a 7d opaque refresh token in an `HttpOnly; SameSite=Lax; Path=/api/v1/auth` cookie (`COOKIE_SECURE` env-controlled), backed by Redis `session:{sha256(token)}` -> `{user_id, email}`.
   - `POST /api/v1/auth/refresh` reads the cookie, atomically validates/rotates in Redis (`GETDEL` or Lua script so concurrent requests cannot double-rotate; returns `503` on transient Redis errors), and sets the new cookie. `POST /api/v1/auth/logout` deletes the Redis key (failing open on transient Redis errors by logging a warning, clearing the cookie, and returning `204 No Content`), clears the cookie, and the frontend broadcasts `LOGOUT` via `BroadcastChannel('auth')` (refresh revocation is immediate for that device session; existing stateless JWTs expire within ≤15m).
3. **Write-Behind Click Counting (Option A + Deadlock-Free Batching + 3-Stage Graceful Shutdown)**
   - On `GET /{code}` cache/DB hit, `recordClickAsync(linkID)` pushes onto a bounded channel (`10,000` capacity, `4` background workers using a long-lived worker context — never request `ctx`, dropping non-blockingly on saturation and incrementing `click_events_dropped_total`). Workers batch-drain up to `100` `link_id`s per Redis pipeline (`INCRBY clicks:{link_id}` + `ZADD clicks:dirty NX <unix_ts> {link_id}`).
   - Every `15s`, a background goroutine runs a single atomic Lua script (`ZPOPMIN clicks:dirty 500` + `GETDEL clicks:{link_id}`, targeting standalone Redis 7 for V1), loops batches within a `10s` per-tick budget to drain backlogs, sorts the IDs alphabetically (preventing PostgreSQL `40P01` deadlocks under `--scale backend=2`), and executes a batched `UPDATE links SET click_count = click_count + $1 WHERE id = $2`. On DB failure, deltas are re-enqueued (`INCRBY` + `ZADD clicks:dirty LT <orig_ts> {link_id}`).
   - `click_flush_lag_seconds` is computed statelessly in Redis via `ZRANGE clicks:dirty 0 0 WITHSCORES` (`max(0, now - oldest_score)`, or `0` when empty), aggregated with `max()` in Grafana.
   - Redis runs with AOF (`--appendonly yes --appendfsync everysec`). `backend` uses `stop_grace_period: 30s` in Docker Compose; on `SIGTERM`/`SIGINT`, it runs a 3-stage drain: (1) drain in-flight HTTP requests on both `:8080` and `:9091` (`15s` budget matching `WriteTimeout: 15s`), (2) close click channel & `wg.Wait()` (`3s` budget) so all queued channel clicks land in Redis before canceling `workerCtx`, (3) run `DrainClicks` (`7s` budget) looping until `clicks:dirty` is empty or the deadline expires before closing Redis and PostgreSQL pools (`25s` total < `30s` grace). Delivery is best-effort write-behind.
4. **Idempotency (`POST /api/v1/links`)**
   - Optional `Idempotency-Key` header (validated as `1..128` chars matching `^[A-Za-z0-9._-]+$`, returning `400 Bad Request` if invalid; generated and held in React form state per submission, rotated only after `201` success or input change so retries/double-clicks reuse the same key).
   - `scope` in `idem:{scope}:{key}` is `user:{user_id}` for authenticated callers and `ip:{real_ip}` (from `RealIP`) for anonymous callers so keys never collide across users/IPs.
   - Middleware order on `POST /api/v1/links`: `RequestID → RealIP → Logger (RequestMeta) → Security/CORS → BodySizeLimit (64 KB) → AuthParse (Optional) → RateLimiter → AuthRejectInvalid → Idempotency → Handler`. `BodySizeLimit` wraps `r.Body` with `http.MaxBytesReader(w, r.Body, 64<<10)` at the middleware layer, and `idempotency.go` explicitly catches `*http.MaxBytesError` to return `413 Payload Too Large` before hashing.
   - `AuthParse (Optional)` parses any `Authorization` header without short-circuiting: valid JWT sets `UserID` (`RateLimiter` uses `auth_shorten` per user); missing or invalid/expired JWT leaves `UserID` empty (`RateLimiter` uses `anon_shorten` per `RealIP`); then `AuthRejectInvalid` returns `401 Unauthorized` if an invalid/expired `Authorization` header was present (so invalid-JWT spam is rate-limited before `401`).
   - Acquires an atomic `SET NX` lock on `idem:{scope}:{key}` storing `IN_PROGRESS:{req_hash}` (`30s` TTL): concurrent duplicates with the same payload return `409 Conflict`, while concurrent duplicates with a different payload return `422 Unprocessable Entity`. The lock is deleted via `defer` if the handler fails (`4xx`/`5xx`) or panics.
   - Stores a SHA-256 hash of the request payload alongside the `201` response JSON in Redis (`24h` TTL, best-effort if Redis fails after DB commit).
   - Replaying the same key with the same payload returns the cached `201` response and increments `idempotency_replay_total` in Prometheus; reusing the key with a different payload returns `422 Unprocessable Entity`.
5. **Distributed Rate Limiting & Two-Hop Trusted-Proxy IP Extraction**
   - Atomic Redis Lua **fixed-window** counter (`INCR` + `EXPIRE 60` on first hit) keyed by `rl:{tier}:{identifier}`, **fail-open** on Redis error (logs warning and allows request so DB fallback stays available), with `.env`-configurable RPM thresholds:
     - `anon_shorten` (`RL_ANON_SHORTEN_RPM`, default `10` req/min per IP)
     - `auth_shorten` (`RL_AUTH_SHORTEN_RPM`, default `60` req/min per user ID)
     - `redirect` (`RL_REDIRECT_RPM`, default `120` req/min per IP)
     - `auth` (`RL_AUTH_RPM`, default `10` req/min per IP for `/login`, `/register`)
     - `auth_refresh` (`RL_AUTH_REFRESH_RPM`, default `60` req/min per IP for `/refresh`, `/logout`)
     - `auth_manage` (`RL_AUTH_MANAGE_RPM`, default `120` req/min per user ID for `GET /api/v1/links`, `GET /api/v1/links/{id}`, `DELETE /api/v1/links/{id}`)
   - For `MODE=throughput` stress tests (`1M` requests), `docker-compose.loadtest.yml` raises both `RL_REDIRECT_RPM` (e.g., `10000000`) and `RL_ANON_SHORTEN_RPM` (e.g., `10000`) while keeping the Redis Lua rate-limiter middleware 100% active (never bypassed).
   - **Two-hop `RealIP` contract:** Uses `X-Forwarded-For` only (ignores `X-Real-IP`). Host VPS Nginx sets `proxy_set_header X-Forwarded-For $remote_addr;`. Compose Edge Nginx uses `/etc/nginx/templates/default.conf.template` with `proxy_set_header X-Forwarded-For $NGINX_XFF_HEADER;` (escaped in Compose YAML as `$$remote_addr` in local `docker-compose.yml` so local spoofed `X-Forwarded-For` headers are discarded out of the box, and `$$proxy_add_x_forwarded_for` in `docker-compose.prod.yml`). Default `TRUSTED_PROXY_CIDRS=127.0.0.1/32,::1/128,172.16.0.0/12,10.0.0.0/8,192.168.0.0/16`. When `r.RemoteAddr` is inside `TRUSTED_PROXY_CIDRS`, `RealIP` walks `X-Forwarded-For` right-to-left and picks the first untrusted IP (falling back to the leftmost entry if all hops are trusted, e.g., local dev/`k6`); otherwise `r.RemoteAddr` is used.
   - Emits `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `X-RateLimit-Reset`, and `Retry-After` on HTTP `429`.
6. **Nginx Routing Precedence & Reserved Alias Blocklist**
   - Nginx edge routing uses explicit exact (`=`) and priority-prefix (`^~`) modifiers so regex `~ ^/[A-Za-z0-9_-]{3,32}$` never overrides them: `location = /metrics { return 404; }` (served only on internal `:9091`); `location = /healthz`, `location = /readyz`, `location ^~ /api/` → `proxy_pass http://backend_pool`; `location ^~ /assets/`, `location = /favicon.ico`, `location = /robots.txt` → static frontend; `location = /login/ { return 301 /login; }`, `location = /register/ { return 301 /register; }`, `location = /dashboard/ { return 301 /dashboard; }`; `location = /`, `location = /login`, `location = /register`, `location = /dashboard` → SPA `index.html`; `location ~ ^/[A-Za-z0-9_-]{3,32}$` → `proxy_pass http://backend_pool`.
   - Canonical reserved alias blocklist (case-insensitive, no leading slashes): `api`, `login`, `register`, `dashboard`, `assets`, `healthz`, `readyz`, `metrics`, `favicon.ico`, `robots.txt`, `static`, `app`.
7. **Structured Logging & Correlation**
   - Outer logging middleware injects a mutable `*RequestMeta` (`UserID`, `CacheStatus`) and `X-Request-ID` into `context.Context`; downstream `auth` middleware and `LinkService.Resolve` populate it so the outer logger emits complete JSON lines (`request_id`, `method`, `path`, `status`, `latency_ms`, `cache_status`, `user_id`, `ip`).
   - Base `docker-compose.yml` uses `${GF_SECURITY_ADMIN_USER:-admin}` / `${GF_SECURITY_ADMIN_PASSWORD:-localdev}` so fresh-clone local startup succeeds without `.env`, while `docker-compose.prod.yml` enforces `${GF_SECURITY_ADMIN_USER:?}` and `${GF_SECURITY_ADMIN_PASSWORD:?}`; `GF_AUTH_ANONYMOUS_ENABLED=false` by default (`true` for optional public read-only demo). Host VPS Nginx can optionally route `grafana.<domain>` (or `/grafana/` with `GF_SERVER_ROOT_URL`) to `127.0.0.1:3000`. Loki configures `168h` retention with TSDB `24h` `schema_config`, `compactor.working_directory`, and `compactor.delete_request_store: filesystem`; Grafana aggregates `click_flush_lag_seconds` with `max()` and includes a `click_events_dropped_total` panel.
8. **Horizontal Scalability**
   - Zero in-memory session, cache, or rate-limit state in Go; `backend` uses `expose: ["8080", "9091"]` (never a fixed host port), so `docker compose up --scale backend=2` scales cleanly behind the Compose Nginx edge container.
   - The `migrate` init-container runs SQL migrations once before `backend` replicas start, preventing migration races.
   - Prometheus uses `dns_sd_configs` (`names: ['backend']`, `type: 'A'`, `port: 9091`) so every scaled replica is scraped individually on its internal metrics port.
9. **Production HTTP & DB Hardening**
   - Explicit `http.Server` timeouts (`ReadHeaderTimeout: 5s`, `ReadTimeout: 10s`, `WriteTimeout: 15s`, `IdleTimeout: 60s`), middleware-level `BodySizeLimit` (`64 KB` via `http.MaxBytesReader`, returning `413` on `*http.MaxBytesError`), and centralized `DecodeJSON`.
   - Explicit `pgxpool` tuning (`MaxConns`, `MinConns`, `MaxConnLifetime`) and per-query `context.WithTimeout` deadlines (`2s` DB, `500ms` Redis).
   - Security headers (`X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`) and `.env`-driven CORS allowlist echoing the single matched request `Origin` with `Vary: Origin` (never `*` or comma-separated lists with `Access-Control-Allow-Credentials: true`), `Access-Control-Allow-Headers: Authorization, Content-Type, Idempotency-Key, X-Request-ID`, `Access-Control-Allow-Methods: GET, POST, DELETE, OPTIONS`, `204` preflight.

## API Contract & Data Model

### PostgreSQL Schema

```sql
CREATE TABLE users (
    id            UUID PRIMARY KEY,
    email         TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE links (
    id           UUID PRIMARY KEY,
    user_id      UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    code         VARCHAR(32) UNIQUE NOT NULL,
    original_url TEXT NOT NULL,
    click_count  BIGINT NOT NULL DEFAULT 0,
    expires_at   TIMESTAMPTZ NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at   TIMESTAMPTZ NULL
);

CREATE INDEX idx_links_user_created ON links(user_id, created_at DESC) WHERE deleted_at IS NULL;
```

### Redis Keyspace

| Key Pattern | Value | TTL | Purpose |
|---|---|---|---|
| `link:{code}` | JSON payload, `NOT_FOUND`, or `EXPIRED` | `min(24h, remaining)` / `60s` | Redirect cache-aside & negative/expired cache |
| `session:{token_hash}` | JSON `{user_id, email}` | `7d` | Refresh token store & instant revocation |
| `rl:{tier}:{identifier}` | Integer counter | Window (`60s`) | Atomic per-IP / per-user rate limiting |
| `idem:{scope}:{key}` | `IN_PROGRESS:{req_hash}` (`30s`) or JSON `{status, body, req_hash}` | `24h` | Idempotency lock & replay cache |
| `clicks:{link_id}` | Integer delta | None (cleared on flush) | Unflushed click buffer |
| `clicks:dirty` | Redis ZSET (`link_id` -> `unix_ts`) | None | Tracks dirty links & oldest unflushed timestamp |

### REST Endpoints

| Method & Path | Auth | Responses | Notes |
|---|---|---|---|
| `POST /api/v1/auth/register` | Public | `201`, `400`, `409`, `413`, `429`, `503` | Creates user, returns access JWT + sets `HttpOnly` refresh cookie (`503` + `Retry-After: 1` on Argon2id busy) |
| `POST /api/v1/auth/login` | Public | `200`, `400`, `401`, `413`, `429`, `503` | Verifies password, returns access JWT + sets `HttpOnly` refresh cookie (`503` + `Retry-After: 1` on Argon2id busy) |
| `POST /api/v1/auth/refresh` | Cookie | `200`, `401`, `413`, `429`, `503` | Reads refresh cookie, atomically rotates in Redis (`503` on Redis error), sets new cookie (`auth_refresh` RL tier) |
| `POST /api/v1/auth/logout` | Cookie | `204`, `413`, `429` | Deletes refresh session from Redis (fails open on Redis error) & clears cookie (`auth_refresh` RL tier) |
| `POST /api/v1/links` | Optional | `201`, `400`, `401`, `409`, `413`, `422`, `429` | Optional `Idempotency-Key`; `401` if invalid/expired JWT or anon sends `custom_alias`/`expires_at`; Anon: 7d TTL, auto code; Auth: custom alias & TTL |
| `GET /api/v1/links` | Required | `200`, `400`, `401`, `429` | Paginated (`limit` `1..100` default `20`, `offset >= 0` default `0`) user links (`auth_manage` RL tier) |
| `GET /api/v1/links/{id}` | Required | `200`, `400`, `401`, `404`, `429` | Single link details + click count (owner only; `400` on malformed UUID; `auth_manage` RL tier) |
| `DELETE /api/v1/links/{id}` | Required | `204`, `400`, `401`, `404`, `429` | Soft-delete in DB + `sf.Forget` + unconditional `SetNotFound(code, 60s)` (`400` on malformed UUID; `auth_manage` RL tier) |
| `GET /{code}` | Public | `302`, `404`, `410`, `429` | Cache-aside redirect + `X-Cache: HIT|MISS|NEGATIVE` + async click increment |
| `GET /healthz` | Public | `200` | Liveness probe |
| `GET /readyz` | Public | `200`, `503` | Verifies PostgreSQL + Redis connectivity |
| `GET :9091/metrics` | Internal | `200` | Dedicated internal metrics listener (blocked on public Nginx edge) |

**JSON Request & Response Schemas (snake_case across API & Frontend):**
- `POST /api/v1/links` request: `{"original_url":"https://...","custom_alias":"optional","expires_at":"optional RFC3339"}` → `201`: `{"id":"uuid","code":"...","short_url":"<BASE_URL>/{code}","original_url":"...","click_count":0,"expires_at":"RFC3339|null","created_at":"RFC3339"}`
- `GET /api/v1/links` → `200`: `{"items":[...],"total":42,"limit":20,"offset":0}`
- `POST /api/v1/auth/register` & `/login` request: `{"email":"...","password":"..."}` → `201`/`200`: `{"access_token":"jwt","user":{"id":"uuid","email":"..."}}`
- `POST /api/v1/auth/refresh` → `200`: `{"access_token":"jwt","user":{"id":"uuid","email":"..."}}`

**Standard Error Envelope:**

```json
{
  "error": {
    "code": "RATE_LIMIT_EXCEEDED",
    "message": "Too many requests. Please retry after 42 seconds.",
    "request_id": "req_01JEV8X9K2M..."
  }
}
```

## Commands

### Full Stack (Docker Compose)

```bash
# Local development / demo (API, Frontend, Postgres, Redis, Prometheus, Loki, Grafana Alloy, Grafana)
docker compose up --build

# Stop and remove volumes
docker compose down -v

# Production VPS deployment (adds production overrides & Nginx config)
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --build
```

### Backend (`backend/`)

```powershell
# Windows PowerShell 5.1 / Docker equivalents (no `&&`, no POSIX `VAR=val` prefix)
Set-Location backend
# Run build, -race (glibc), and linter (v2.5.0 for Go 1.25) via Linux containers attached to url-shortener-net:
docker run --rm -v "${PWD}:/app" -w /app golang:1.25-bookworm go build -o /dev/null ./cmd/api
docker run --rm --network url-shortener-net -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" -e REDIS_ADDR="redis:6379" -v "${PWD}:/app" -w /app golang:1.25-bookworm go test -race -tags=integration -cover ./...
docker run --rm -v "${PWD}:/app" -w /app golangci/golangci-lint:v2.5.0 golangci-lint run ./...
docker compose run --rm migrate -path /migrations -database "postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" up
docker compose run --rm migrate -path /migrations -database "postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" down 1
```

### Frontend (`frontend/`)

```bash
cd frontend
npm ci
npm run dev
npm run build
npm run lint
npm test -- --run
```

### Load Testing (`infra/loadtest/`)

```powershell
# Stepped stress test via grafana/k6 on url-shortener-net (supports TARGET_REQUESTS=1..1000000; streams k6_vus to Prometheus)
docker compose -f docker-compose.yml -f docker-compose.loadtest.yml up -d
docker run --rm --network url-shortener-net -e BASE_URL="http://nginx:80" -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" -e TARGET_REQUESTS=1000 -v "${PWD}\infra\loadtest:/scripts" grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js

# Rate-limit verification mode (against default stack with RL_REDIRECT_RPM=120; triggers 429 spikes in Grafana)
docker compose up -d
docker run --rm --network url-shortener-net -e BASE_URL="http://nginx:80" -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" -e MODE=ratelimit -v "${PWD}\infra\loadtest:/scripts" grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js

# Max-throughput mode (raises RL_REDIRECT_RPM & RL_ANON_SHORTEN_RPM via loadtest override with rate limiter still active)
docker compose -f docker-compose.yml -f docker-compose.loadtest.yml up -d
docker run --rm --network url-shortener-net -e BASE_URL="http://nginx:80" -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" -e MODE=throughput -e TARGET_REQUESTS=1000000 -v "${PWD}\infra\loadtest:/scripts" grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js
```

## Project Structure

```text
url-shortener/
├── backend/
│   ├── cmd/api/                 # Entrypoint, DI wiring, graceful shutdown
│   ├── internal/
│   │   ├── config/              # Typed env config loading & validation
│   │   ├── domain/              # Shared models, sentinel errors, RequestMeta, Metrics iface
│   │   ├── handler/             # HTTP handlers & JSON error responses
│   │   ├── middleware/          # RequestID, slog logger, auth, Redis rate limiter
│   │   ├── observability/       # OTel meter setup & Prometheus exporter
│   │   ├── repository/          # PostgreSQL (pgx) & Redis repositories
│   │   └── service/             # Core business logic & background click flusher
│   ├── migrations/              # SQL up/down migrations (golang-migrate)
│   ├── .golangci.yml            # Linter rules
│   └── Dockerfile
├── frontend/
│   ├── src/
│   │   ├── components/          # Reusable UI components
│   │   ├── lib/                 # Typed API client, auth token refresh logic
│   │   ├── pages/               # Home (quick shorten), Login/Register, Dashboard
│   │   └── routes/              # React Router v7 route definitions
│   ├── package.json
│   └── Dockerfile
├── infra/
│   ├── alloy/                   # Grafana Alloy Docker log shipping config
│   ├── nginx/                   # Compose edge.conf.template (LB+SPA) & vps-host.conf.example
│   ├── grafana/provisioning/    # Datasources (Prometheus, Loki) & JSON dashboards
│   ├── loadtest/                # k6 scripts for cache & rate-limit demos
│   ├── loki/                    # Loki config
│   └── prometheus/              # Prometheus scrape config (dns_sd_configs + remote-write)
├── docs/
│   └── SPEC.md                  # This specification
├── docker-compose.yml
├── docker-compose.loadtest.yml
├── docker-compose.prod.yml
├── .dockerignore
└── .env.example
```

## Code Style

### Backend (Go)

- Explicit dependency injection in `cmd/api/main.go` — no global mutable state or package-level singletons.
- Always propagate `context.Context`, wrap errors with `%w`, and log structured JSON via `log/slog` (never `fmt.Println`).
- Validate URLs strictly (allow only `http` and `https` schemes; reject self-referential shortener domains).

```go
func (s *LinkService) Resolve(ctx context.Context, code string) (string, string, error) {
	entry, cacheStatus, err := s.cache.GetLink(ctx, code)
	if err != nil {
		s.logger.WarnContext(ctx, "redis lookup failed, falling back to db",
			slog.String("code", code), slog.Any("err", err))
	}
	if entry != nil {
		if entry.NotFound {
			s.metrics.RecordRedirectCache(ctx, cacheStatus)
			domain.SetCacheStatusMeta(ctx, cacheStatus)
			return "", cacheStatus, domain.ErrLinkNotFound
		}
		if entry.Expired || entry.IsExpired(s.now()) {
			cacheStatus = "negative"
			s.metrics.RecordRedirectCache(ctx, cacheStatus)
			domain.SetCacheStatusMeta(ctx, cacheStatus)
			return "", cacheStatus, domain.ErrLinkExpired
		}
		s.metrics.RecordRedirectCache(ctx, cacheStatus)
		domain.SetCacheStatusMeta(ctx, cacheStatus)
		s.recordClickAsync(entry.ID)
		return entry.OriginalURL, cacheStatus, nil
	}

	v, err, _ := s.sf.Do(code, func() (any, error) {
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()

		link, err := s.repo.FindByCode(dbCtx, code)
		if errors.Is(err, domain.ErrLinkNotFound) {
			_ = s.cache.SetNotFoundNX(dbCtx, code, 60*time.Second)
			return nil, domain.ErrLinkNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("resolve link %q: %w", code, err)
		}
		if link.IsExpired(s.now()) {
			_ = s.cache.SetExpiredNX(dbCtx, code, 60*time.Second)
			return nil, domain.ErrLinkExpired
		}
		ttl := 24 * time.Hour
		if link.ExpiresAt != nil {
			rem := link.ExpiresAt.Sub(s.now())
			if rem <= 0 {
				_ = s.cache.SetExpiredNX(dbCtx, code, 60*time.Second)
				return nil, domain.ErrLinkExpired
			}
			ttl = min(ttl, rem)
		}
		_ = s.cache.SetLinkNX(dbCtx, link, ttl) // never overwrite a concurrent DELETE tombstone
		return resolvedLink{ID: link.ID, OriginalURL: link.OriginalURL}, nil
	})
	s.metrics.RecordRedirectCache(ctx, "miss")
	domain.SetCacheStatusMeta(ctx, "miss")
	if err != nil {
		return "", "miss", err
	}
	res := v.(resolvedLink)
	s.recordClickAsync(res.ID)
	return res.OriginalURL, "miss", nil
}
```

### Frontend (TypeScript + React + Tailwind)

- Strict TypeScript (`"strict": true`), functional components, and centralized API client handling `401` token refresh transparently.
- Keep state local or in lightweight auth context; avoid unnecessary state-management libraries.

```tsx
export function ShortenForm({ onCreated }: { onCreated: (link: ShortLink) => void }) {
  const [url, setUrl] = useState("");
  const [idempotencyKey, setIdempotencyKey] = useState(() => generateUUID());
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (isSubmitting) return;
    setError(null);
    setIsSubmitting(true);
    try {
      const res = await apiClient.shorten({ original_url: url.trim() }, idempotencyKey);
      if (!res.ok) {
        setError(res.error.message);
        return;
      }
      onCreated(res.data);
      setUrl("");
      setIdempotencyKey(generateUUID());
    } catch {
      setError("Network error. Please try again.");
    } finally {
      setIsSubmitting(false);
    }
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-3 sm:flex-row">
      <input
        type="url"
        required
        value={url}
        onChange={(e) => {
          setUrl(e.target.value);
          setIdempotencyKey(generateUUID());
        }}
        placeholder="https://example.com/very/long/url"
        className="flex-1 rounded-lg border border-slate-300 px-4 py-2.5 text-sm"
      />
      <button
        type="submit"
        disabled={isSubmitting}
        className="rounded-lg bg-slate-900 px-5 py-2.5 text-sm font-medium text-white hover:bg-slate-800 disabled:opacity-50"
      >
        {isSubmitting ? "Shortening..." : "Shorten"}
      </button>
      {error && <p className="text-sm text-red-600">{error}</p>}
    </form>
  );
}
```

## Testing Strategy

- **Backend Unit Tests**: Standard Go `testing` package (table-driven tests) covering URL validation, Base62 code generation, cache-aside + negative cache logic, expiration checks, and rate-limiter behavior. Target: **≥80% coverage** on `internal/service` and `internal/middleware`.
- **Backend Integration Tests**: Tests against real PostgreSQL and Redis instances (via Docker/Testcontainers or compose test profile) verifying end-to-end cache hit/miss, `410 Gone` expiration, `429` rate limits, `DELETE` cache invalidation, idempotency replay / `422` payload mismatch / `409` concurrent duplicate, click-flusher DB persistence, and auth refresh/logout.
- **Frontend Tests**: Vitest + React Testing Library covering form validation, error display, auth flow, and link dashboard rendering.
- **Load & Observability Verification**: Stepped `k6` stress-test suite (`infra/loadtest/stress-ramp.js`) supporting `1` → `1,000,000` requests in both max-throughput (`100` seeded codes) and rate-limit (`2` seeded codes) modes (`setup()` generates a fresh per-run `Idempotency-Key` and sends one duplicate `POST /api/v1/links` asserting `201` replay with identical `id` so back-to-back runs never collide with the 24h cache, exercising `idempotency_replay_total`, and tags redirect requests with `tags: { name: 'GET /{code}' }` to prevent Prometheus cardinality explosion), verifying sub-20ms p95 cached redirect latency on warmed Redis on the target 2 vCPU / 8 GB host, >90% cache hit ratio, and visible `429` + RPS + latency panels in Grafana.

## Boundaries

- **Always:**
  - Run `go test -race ./...` and `npm test -- --run` before committing.
  - Validate and sanitize all input URLs and custom aliases.
  - Propagate `context.Context` and `request_id` through handlers, services, and structured logs.
  - Update `docs/SPEC.md` before changing API contracts or database schemas.
- **Ask first:**
  - Modifying the PostgreSQL schema after initial migration.
  - Adding new infrastructure containers or external third-party services.
  - Changing the authentication token strategy or public Grafana access rules.
- **Never:**
  - Commit `.env` files, private keys, or real credentials.
  - Log passwords, JWTs, or refresh tokens in structured logs.
  - Bypass rate limiting or delete/skip failing tests to force a green build.
  - Allow `javascript:`, `data:`, or `file:` URLs in redirect targets.

## Success Criteria

- [ ] `docker compose up --build` starts all services cleanly from a fresh clone, automatically runs SQL migrations via the `migrate` init-container, and `/readyz` returns `200 OK`.
- [ ] `docker compose up --scale backend=2` runs without port conflicts; Compose Nginx edge load-balances across replicas and reloading `/login`, `/register`, or `/dashboard` serves SPA `index.html` rather than hitting `/{code}`.
- [ ] Anonymous users can shorten URLs and be redirected via `GET /{code}`; authenticated users can register, log in, refresh, log out, create custom-alias/expiring links, view click counts, and delete links.
- [ ] `POST /api/v1/links` with the same `Idempotency-Key` + payload replays the original `201` response without creating duplicate links (best-effort under normal Redis availability), returns `422` on payload mismatch (both completed and concurrent in-flight), `409` on concurrent in-flight same-payload duplicate, and increments `idempotency_replay_total` in Prometheus/Grafana.
- [ ] Under the stepped `k6` stress-test suite (`1` → `1,000,000` requests in `infra/loadtest/stress-ramp.js` via `grafana/k6` on `--network url-shortener-net`, capped at `≤50 VUs`, `redirects: 0`, `tags: { name: 'GET /{code}' }`, `X-Cache` header checks, `100` seeded codes in `MODE=throughput` / `2` in `MODE=ratelimit`, a `setup()` fresh per-run `Idempotency-Key` replay assertion, and `--out experimental-prometheus-rw` via `docker-compose.loadtest.yml`), Redis cache hit ratio exceeds `90%`, p95 redirect latency is `< 20ms` on warmed Redis, and Grafana shows live RPS, `k6_vus`, latency percentiles, cache hit ratio, `idempotency_replay_total`, `click_events_dropped_total`, `max(click_flush_lag_seconds)`, `pgxpool` stats, and `429` counts.
- [ ] Exceeding the configured rate limit returns HTTP `429` with `X-RateLimit-*` and `Retry-After` headers; spoofed `X-Forwarded-For` headers from untrusted clients (and on the local Compose stack) cannot bypass IP rate limits (`TRUSTED_PROXY_CIDRS` + `NGINX_XFF_HEADER`).
- [ ] Expired links return HTTP `410 Gone`; deleted links immediately return `404 Not Found` (Redis key invalidated).
- [ ] Background click flusher persists Redis click increments to PostgreSQL on the 15s flush cadence (best-effort write-behind without deadlocks), and 3-stage graceful shutdown (`15s` HTTP drain of `:8080` + `:9091` → `3s` channel/worker drain → `7s` `DrainClicks` inside `stop_grace_period: 30s`) drains remaining buffered clicks before exit.
- [ ] `singleflight` (with `context.WithoutCancel`) coalesces concurrent cache misses for the same `code` per backend replica into a single DB query; `http.Server` timeouts, `64 KB` POST body limit (`413`), security headers, and `.env`-driven CORS allowlist are enforced.
- [ ] Grafana displays live pre-provisioned panels (RPS, `k6_vus`, latency percentiles, cache hit ratio, `idempotency_replay_total`, `click_events_dropped_total`, `max(click_flush_lag_seconds)`, `pgxpool` stats, `429` count) alongside Loki structured logs shipped by Grafana Alloy and filterable by `request_id`, and supports toggling between login-protected mode (`GF_AUTH_ANONYMOUS_ENABLED=false` default) and public read-only view.
- [ ] Full Docker Compose stack idles comfortably under `2 GB` RAM (`docker stats`) and ships VPS-ready production overrides (`docker-compose.prod.yml`) + Nginx HTTPS config (`infra/nginx/vps-host.conf.example` with Certbot/TLS steps).

## Out of Scope (Deferred)

- **Per-Click Event Queue (Redis Streams / Kafka / RabbitMQ)** — Deferred to V2; V1 uses Option A write-behind `INCR` + flusher worker for maximum throughput and minimal memory; a per-click event queue only becomes necessary when adding per-event analytics (geo/device/referrer).
- **Microservices / Kubernetes** — Deferred to V2; stateless single-service Go API + Docker Compose already scales horizontally (`--scale backend=N`) while staying maintainable by one developer.
- **QR Code Generation** — Deferred to V2; adds non-essential UI/asset complexity unrelated to core system-design surfaces.
- **Team / Organization Workspaces & RBAC** — Deferred to V2; V1 targets individual user accounts.
- **Custom User Domains (CNAMEs)** — Deferred to V2; requires per-tenant TLS/DNS verification flows.
- **Geo / Device / Referrer Analytics** — Deferred to V2; V1 focuses on fast write-behind total click counts.
- **OAuth / Social Login** — Deferred to V2; email + password demonstrates Redis session/refresh caching cleanly without external provider setup.
- **Distributed Tracing Backends (Jaeger / Tempo / Elasticsearch)** — Deferred to V2; Prometheus + Loki + Grafana covers metrics and correlated logs within VPS memory budgets.

## Open Questions

None — all V1 open questions have been resolved and folded into the spec above.
