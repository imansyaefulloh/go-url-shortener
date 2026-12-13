# Implementation Plan: URL Shortener — V1

Source spec: [docs/SPEC.md](../SPEC.md)

## Overview

Build a decoupled, solo-maintainable, horizontally scalable full-stack URL shortener (`backend/` in Go + `frontend/` in Vite, React, TypeScript, React Router, and Tailwind CSS) backed by PostgreSQL 16 and Redis 7, with structured JSON logging (`log/slog`), OpenTelemetry + Prometheus (remote-write + `dns_sd_configs`) + Loki + Grafana Alloy + Grafana observability, a stepped `1` → `1,000,000` `k6` stress-test suite, and a Compose Nginx edge + host VPS Nginx reverse-proxy setup.

## Architecture Decisions

- **Write-Behind Click Counting (Option A) + Deadlock-Free Batching + 3-Stage Graceful Shutdown**: Redirects enqueue `link_id` onto a bounded buffered channel (`10,000` cap, `4` workers using worker context — never request `ctx`, dropping non-blockingly on saturation and incrementing `click_events_dropped_total`) that batch-drains up to `100` IDs per Redis pipeline (`INCRBY clicks:{link_id}` + `ZADD clicks:dirty NX <unix_ts> {link_id}`); a 15s background worker runs a single atomic Lua script (`ZPOPMIN clicks:dirty 500` + `GETDEL clicks:{link_id}`), loops batches within a `10s` per-tick budget, sorts `link_id`s alphabetically to prevent `40P01` deadlocks under `--scale backend=2`, batch-updates PostgreSQL (`WHERE id = $2`), and re-enqueues failed deltas (`INCRBY` + `ZADD LT <orig_ts>`). `click_flush_lag_seconds` is computed statelessly via `ZRANGE clicks:dirty 0 0 WITHSCORES` (`max()` in Grafana). Redis uses AOF (`--appendonly yes --appendfsync everysec`), and `backend` (`depends_on: redis` + `migrate`, exec-form `ENTRYPOINT`) uses `stop_grace_period: 30s` (`15s` HTTP drain of `:8080` + `:9091` → `3s` channel/worker `wg.Wait()` → `7s` `DrainClicks`). Delivery is best-effort write-behind.
- **Cache-Aside + Negative/Expired Caching + `singleflight` + Permanent Alias Non-Reuse**: `original_url` is capped at `2,048` bytes on the ASCII-escaped URL (`len(parsed.String()) <= 2048`, preventing Nginx `proxy_buffer_size` `502`s); self-referential URL check normalizes host against `BASE_URL` and rejects `localhost`/literal loopback/private IPs when `APP_ENV=production`. Redirect lookups cache `link:{code}` (emitting `X-Cache: HIT|MISS|NEGATIVE`), coalesce concurrent misses per replica via `singleflight` with `context.WithoutCancel(ctx)` + `2s` DB timeout, guard against `ttl <= 0`, cache `NOT_FOUND` and `EXPIRED` sentinels (`60s`), and populate cache conditionally (`SetLinkNX`, `SetNotFoundNX`, `SetExpiredNX`). `links.code` is `UNIQUE NOT NULL` (deleted aliases cannot be hijacked); `Delete` runs `sf.Forget(code)` + unconditional `SetNotFound(code, 60s)`; `Create` runs `sf.Forget(code)` + `SetLink` (or `DEL` on Redis error).
- **Auth Token Transport, Rate Limiting & Idempotency (No Bypass)**:
  - Argon2id password hashing (`19 MiB`, `t=2`, `p=1`, concurrency semaphore `8` per replica with `2s` timeout → `503`), normalized emails (`TrimSpace` + `ToLower`), 15m JWT access token in memory (`Authorization: Bearer`) + 7d opaque refresh token in `HttpOnly; SameSite=Lax; Path=/api/v1/auth` cookie (`session:{hash}` in Redis with atomic `GETDEL`/Lua rotation; `503` on Redis error). Frontend `AuthProvider` silently refreshes on mount only if `localStorage` `has_session` is set (clearing on `401`; `isInitializing` gate), and `api.ts` coordinates refresh & `LOGOUT` across same-browser tabs via `navigator.locks` + `BroadcastChannel('auth')` (with `refreshPromise` fallback).
  - Atomic Lua **fixed-window** rate limiter (fail-open on Redis error) across 6 `.env`-configurable tiers (`RL_ANON_SHORTEN_RPM`, `RL_AUTH_SHORTEN_RPM`, `RL_REDIRECT_RPM`, `RL_AUTH_RPM`, `RL_AUTH_REFRESH_RPM`, `RL_AUTH_MANAGE_RPM`) with two-hop `X-Forwarded-For`-only `RealIP` extraction (`TRUSTED_PROXY_CIDRS=127.0.0.1/32,::1/128,172.16.0.0/12,10.0.0.0/8,192.168.0.0/16`). Middleware order splits auth parsing from rejection (`AuthParse → RateLimiter → AuthRejectInvalid`) so invalid-JWT `401`s are rate-limited before rejection. `MODE=throughput` uses `docker-compose.loadtest.yml` to raise `RL_REDIRECT_RPM` and `RL_ANON_SHORTEN_RPM` while keeping the rate limiter 100% active.
  - `Idempotency-Key` (`1..128` chars matching `^[A-Za-z0-9._-]+$`, `400` if invalid) on `POST /api/v1/links` (form-held `generateUUID()`, `isSubmitting` lock, `try/catch`) scoped by `user:{id}` or `ip:{real_ip}`, with `SET NX` lock storing `IN_PROGRESS:{req_hash}` (`30s` TTL, `409` same payload / `422` different payload, deleted on non-`201`/panic), and `24h` replay cache.
- **Automatic Migrations, Port-Free Scaling & Active Observability**:
  - One-shot `migrate` init-container (`migrate/migrate:v4.18.1`, `DATABASE_URL` with `?sslmode=disable`) runs SQL migrations before `backend` starts; `backend/internal/domain` holds shared models, errors, `RequestMeta`, and `Metrics` interface (`NopMetrics`) to avoid Go import cycles.
  - `backend` (`alpine:3.22`, exec-form `ENTRYPOINT`) uses `expose: ["8080"]` (adding `"9091"` in T15) and `stop_grace_period: 30s` on `url-shortener-net`. `frontend/Dockerfile` (`node:22-alpine` → `nginx:1.29-alpine`, built in Task 17 with `context: .`, `dockerfile: frontend/Dockerfile`, `.dockerignore`) bakes `frontend/dist` + `/etc/nginx/templates/default.conf.template` (`NGINX_XFF_HEADER=$$remote_addr` locally in Compose YAML, `$$proxy_add_x_forwarded_for` in prod, `upstream backend_pool { zone backend_pool 64k; server backend:8080 resolve; keepalive 64; }`). Local dev ports bind to `127.0.0.1`, base `docker-compose.yml` provides local dev defaults (`${GF_SECURITY_ADMIN_USER:-admin}`, `${GF_SECURITY_ADMIN_PASSWORD:-localdev}`, `${JWT_SECRET:-dev-insecure-jwt-secret-change-in-prod}`) so fresh-clone `docker compose up --build` works without `.env`, while `docker-compose.prod.yml` (Compose `v2.24+`) uses `ports: !reset []` on internal services, enforces required prod secrets (`:?`), sets `GOMEMLIMIT=300MiB` on `backend`, and sets explicit memory limits. Prometheus uses `dns_sd_configs` (`port: 9091`) + `--web.enable-remote-write-receiver`; Loki uses `168h` retention + TSDB `24h` `schema_config` + `compactor.working_directory` + `delete_request_store: filesystem`; Grafana Alloy (`user: "root"`, `/var/run/docker.sock:ro`) ships logs; Grafana defaults `GF_AUTH_ANONYMOUS_ENABLED=false`.
  - Explicit second-scale OTel histogram buckets (`[0.001..5.0]`), `collectors.NewGoCollector()` + `NewProcessCollector()` on custom Prometheus registry, and `click_events_dropped_total` counter.

## Dependency Graph

```text
Phase 1: Foundation (Tasks 1-3)
  [T1: .env.example, Postgres+Redis(AOF)+Migrate (v4.18.1, sslmode=disable) Compose, SQL Migrations]
     └──► [T2: Go Module, internal/domain, .golangci.yml, Config, pgxpool, Redis, slog, /healthz & /readyz, Dockerfile]
             ├──► [T3: Middleware (RequestID, XFF RealIP, RequestMeta Logger, Security, CORS, BodySizeLimit, DecodeJSON 64KB)]
             │
             ▼
Phase 2: Core Shorten & Cached Redirect (Tasks 4-7)
  [T4: Link PG Repo (T2)] ──► [T5: Redis Cache (SET NX, ttl>0) + singleflight + Alias/2048B URL Val (T4)]
                                  └──► [T6: Write-Behind Clicks (Chan+4 Workers, ZSET Lua, DrainClicks)]
                                          └──► [T7: Anon POST /links & GET /{code} (X-Cache, snake_case) (T3, T6)]
                            │                       │
  (T8 can run after T2)                             │
  [T8: User Repo, Argon2id Cap 8, JWT, Redis Session]┴──► [T9: Auth Endpoints, Middleware & Link CRUD (T7, T8)]
                                                             └──► [T10: Redis Lua Fixed-Window Rate Limiter (6 tiers)]
                                                                     └──► [T11: Redis Idempotency Store (IN_PROGRESS:{hash})]
                                                                             │
                                                                             ▼
                                                                 Phase 5: Observability (Tasks 15-16)
                                                                   [T15: OTel (sec buckets)+Go/Process+Lag+pgxpool :9091]
                                                                      └──► [T16: Prom (dns_sd+RW)+Loki+Alloy+Grafana (dev defaults)]
                                                                               │
Phase 4: Frontend SPA (Tasks 12-14, independent root)                          │
  [T12: Vite+React+TS+Proxy+API (has_session, multi-tab 401/logout)]           │
     └──► [T13: Home & Auth Pages + AuthPages.test.tsx]                        │
             └──► [T14: Dashboard + Logout UI]                                 │
                     │                                                         │
                     └─────────────────────────────┬───────────────────────────┘
                                                   ▼
                     [T17: Compose Nginx Edge (frontend/Dockerfile + upstream resolve/keepalive), VPS Nginx (+Certbot), Prod (:? + GOMEMLIMIT), Loadtest & k6]
```

## Task List

### Phase 1: Foundation & Local Infra
- [ ] Task 1: Bootstrap `.env.example` (including `GF_SECURITY_ADMIN_*`, `RL_AUTH_REFRESH_RPM`, `RL_AUTH_MANAGE_RPM`, `?sslmode=disable`), Postgres + Redis (AOF) + `migrate` (`v4.18.1`) init-container in `docker-compose.yml`, and SQL migrations (`UNIQUE` `code` + reverse FK drop)
- [ ] Task 2: Scaffold Go `backend/` module, `internal/domain` (models, errors incl. `ErrServiceBusy`/`ErrSessionStoreUnavailable`, `RequestMeta`, `Metrics` iface), `.golangci.yml` (v2), config (`APP_ENV`, prod `JWT_SECRET` guard), tuned `pgxpool`, Redis client, `slog`, timeouts, `backend/Dockerfile` (`golang:1.25-bookworm` → `alpine:3.22`, exec `ENTRYPOINT`), `depends_on: redis` + `migrate`, & `/healthz`/`/readyz` + tests
- [ ] Task 3: Implement core HTTP middleware (`RequestID`, `X-Forwarded-For`-only 2-hop `RealIP`, `RequestMeta` logger, security headers, single-origin CORS + `Vary: Origin`, `BodySizeLimit`) & `DecodeJSON` (`64 KB` → `413`) + tests

### Checkpoint: Foundation (After Tasks 1–3)
- [ ] `docker compose up -d postgres redis migrate` healthy and migrations apply cleanly, `golangci-lint:v2.5.0` and `golang:1.25-bookworm` `go test -race ./...` pass, `/healthz` and `/readyz` return `200 OK` with `X-Request-ID` and security headers

### Phase 2: Core Shorten & Cached Redirect
- [ ] Task 4: Implement PostgreSQL Link repository (`Create`, `FindByCode`, `ListByUser`, `FindByID`, `SoftDelete`, `IncrementClicksBatch` `WHERE id = $2`) + integration tests
- [ ] Task 5: Implement Redis Link cache-aside (`SetLinkNX`/`SetNotFoundNX`/`SetExpiredNX`, `ttl > 0` guard) + `singleflight` (`WithoutCancel`) + Base62 & `2048B` ASCII-escaped URL/`APP_ENV` host/reserved-alias validation service + unit & Redis integration tests
- [ ] Task 6: Implement Write-Behind Click Counting (bounded channel + 4 batching workers with worker `ctx`, `click_events_dropped_total`, Redis `INCRBY`/`ZADD NX` + 15s atomic Lua `ZPOPMIN 500`+`GETDEL` loop + `ZADD LT` re-enqueue + `15s` HTTP / `3s` worker / `7s` `DrainClicks` shutdown + `main_test.go`)
- [ ] Task 7: Wire anonymous `POST /api/v1/links` (rejecting `custom_alias`/`expires_at` with `401`) and `GET /{code}` (`302`/`404`/`410`, `X-Cache: HIT|MISS|NEGATIVE`, snake_case JSON) handlers + tests

### Checkpoint: Core Shorten & Redirect (After Tasks 4–7)
- [ ] Anonymous shorten + cached redirect (`302` + `X-Cache`), expired (`410`), deleted/missing (`404` + negative cache), `singleflight` miss coalescing, and 15s/shutdown click flush verified

### Phase 3: Auth, Rate Limiting & Idempotency
- [ ] Task 8: Implement User repository (email normalization), Argon2id hashing (semaphore cap `8`, `2s` timeout → `503`), JWT access tokens, and atomic Redis refresh session cache (`GETDEL`/Lua, `503` on Redis error)
- [ ] Task 9: Wire Auth endpoints (`/register`, `/login`, `/refresh`, `/logout` fail-open on Redis error, with `HttpOnly` refresh cookie & `503` mapping), auth middleware (`RequestMeta` `UserID`), and authenticated link CRUD (`400` bad UUID, `expires_at > now`) + `sf.Forget` + unconditional `SetNotFound(60s)` + tests
- [ ] Task 10: Implement Redis atomic Lua fixed-window Rate Limiter middleware (6 `.env`-configurable tiers incl. `RL_AUTH_MANAGE_RPM`, fail-open, `AuthParse → RateLimiter → AuthRejectInvalid`, `X-RateLimit-*`/`Retry-After`, `429`) + Redis integration tests
- [ ] Task 11: Implement Redis-backed Idempotency middleware/store for `POST /api/v1/links` (`Idempotency-Key` `1..128` charset validation → `400`, `30s` `IN_PROGRESS:{req_hash}` lock + cleanup on non-`201`/panic, `*http.MaxBytesError` → `413`, `409`/`422`, 24h replay)

### Checkpoint: Production Backend Complete (After Tasks 8–11)
- [ ] `golangci-lint:v2.5.0` and `golang:1.25-bookworm` `go test -race -tags=integration` pass with enforced `≥80%` weighted statement coverage gate on `internal/service` and `internal/middleware`

### Phase 4: Frontend SPA (`frontend/`)
- [ ] Task 12: Scaffold Vite + React + TypeScript + Tailwind CSS in `frontend/`, Vite `/api` dev proxy, typed snake_case API client (`has_session` hint cleared on `401`, caller `Idempotency-Key`, multi-tab `401` refresh + `LOGOUT` broadcast) + `api.test.ts`
- [ ] Task 13: Build Home (quick-shorten with `idempotencyKey`, `isSubmitting`, `try/catch`) + Login/Register pages + `HomePage.test.tsx` & `AuthPages.test.tsx`
- [ ] Task 14: Build authenticated Dashboard page (custom alias, expiration, form-held `Idempotency-Key`, paginated links, click counts, delete, Logout button) + Vitest/RTL tests

### Checkpoint: Full-Stack App (After Tasks 12–14)
- [ ] `npm run build`, `npm run lint`, and `npm test -- --run` pass; full browser flow (including Logout) works end-to-end

### Phase 5: Observability, Stress Testing & VPS Deployment
- [ ] Task 15: Instrument Go backend with OTel (second-scale buckets `[0.001..5.0]`) + explicit `GoCollector`/`ProcessCollector` + `click_events_dropped_total` + `click_flush_lag_seconds` + `pgxpool` gauges at `:9091/metrics` (`expose: ["8080", "9091"]`, Stage 1 shutdown drains `:9091` alongside `:8080`)
- [ ] Task 16: Wire Prometheus (`dns_sd_configs` + `--web.enable-remote-write-receiver`), Loki (`168h` retention + TSDB `24h` schema + `compactor.working_directory` + `filesystem` compactor), Grafana Alloy (`user: "root"`, `/var/run/docker.sock:ro`), and Grafana (dev defaults `:-admin`/`:-localdev` in base Compose, `GF_AUTH_ANONYMOUS_ENABLED=false` default + `datasources.yml`/`dashboards.yml` + `click_events_dropped_total` panel) in `docker-compose.yml` + `infra/`
- [ ] Task 17: Wire Compose Nginx edge (`nginx:1.29-alpine`, `frontend/Dockerfile` with repo-root context + `.dockerignore`, `/etc/nginx/templates/default.conf.template` with `$$`-escaped `NGINX_XFF_HEADER`, `upstream ... resolve; keepalive 64;`, exact/prefix precedence + trailing-slash `301`), VPS host Nginx (+Certbot + Grafana route), `docker-compose.prod.yml` (Compose `v2.24+`, `:?` secrets, `GOMEMLIMIT=300MiB`, explicit memory limits), `docker-compose.loadtest.yml`, and stepped `k6` stress suite (`grafana/k6` on `url-shortener-net`, `redirects: 0`, `tags`, `X-Cache` ratio, `setup()` per-run `Idempotency-Key` replay, `--out experimental-prometheus-rw`)

### Checkpoint: Complete & VPS-Ready (After Tasks 15–17)
- [ ] All `docs/SPEC.md` Success Criteria verified: fresh-clone `docker compose up --build --scale backend=2` healthy, `< 2 GB` idle RAM, SPA route reloads working, Grafana live (`k6_vus`, lag, `pgxpool`, Alloy logs), and VPS deployment ready

## Parallelization Opportunities

- **Task 8** (User/Auth service) depends only on `T1, T2` and can be built in parallel with **Tasks 4–7**.
- **Phase 4 (Frontend, Tasks 12–14)** has no backend dependency and can run in parallel with **Phases 1–3 & Tasks 15–16** (only the post-T14 full-stack manual checkpoint waits on `T11`).

## Risks and Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| Cache stampede / caller cancel on viral link | High | `singleflight` with `context.WithoutCancel(ctx)` + `2s` DB timeout (Task 5) |
| Stale `Resolve` or `Delete` vs `Create` race | High | `Resolve` uses `SetLinkNX`/`SetNotFoundNX`/`SetExpiredNX` (`ttl > 0`); `links.code` `UNIQUE` prevents alias hijack; `Delete` runs `sf.Forget` + unconditional `SetNotFound(60s)` (Tasks 5, 9) |
| Click loss, channel drop, or `40P01` deadlock on `backend=2` | High | Bounded channel (`10,000`) + `4` batching workers (`100`/pipeline, worker `ctx`), `click_events_dropped_total`, single Lua `ZPOPMIN 500`+`GETDEL` loop (`10s` tick budget), sorted IDs, `ZADD LT`, Redis AOF, `15s`+`3s`+`7s` 3-stage drain (Tasks 1, 6, 15) |
| Two-hop or local Nginx proxy collapsing/spoofing client IPs | High | `NGINX_XFF_HEADER=$$remote_addr` locally & `$$proxy_add_x_forwarded_for` in prod (behind VPS Nginx `$remote_addr`) + `TRUSTED_PROXY_CIDRS` right-to-left walk + 2-hop tests (Tasks 3, 17) |
| SPA `/login`, `/register`, `/dashboard` colliding with `/{code}` | High | Canonical reserved alias blocklist in Go (`Task 5`) + explicit Nginx `=`/`^~` precedence rules (`Task 17`) |
| Concurrent / multi-tab `401`s or logout across tabs | Med | `has_session` hint (cleared on `401`), `navigator.locks` + `BroadcastChannel('auth')` (`REFRESH` + `LOGOUT`) + `refreshPromise` fallback in `api.ts` (Task 12) |
| Argon2id OOM or `WriteTimeout` reset under login burst | Med | In-process concurrency semaphore (`8` per replica ≈ `152 MiB` max) with `2s` timeout → `503` + `Retry-After: 1` (Task 8) |
| EOL Promtail / Docker log socket permission denied / Loki compactor | Med | Grafana Alloy (`user: "root"`, `/var/run/docker.sock:ro`), Loki `168h` retention + TSDB `24h` schema + `compactor.working_directory` + `delete_request_store: filesystem` (Task 16) |
| Ephemeral port exhaustion, Prometheus cardinality, or `429` in `setup()` during `1M` stress test | Med | `upstream ... resolve; keepalive 64;`, `redirects: 0`, `tags: { name: 'GET /{code}' }`, `100` (`throughput`) / `2` (`ratelimit`) seeded codes, `grafana/k6` on `url-shortener-net` (Task 17) |

## Open Questions

None — all V1 decisions are confirmed in [docs/SPEC.md](../SPEC.md).
