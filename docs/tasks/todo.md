# Task List: URL Shortener — V1

Source plan: [docs/tasks/plan.md](./plan.md) | Source spec: [docs/SPEC.md](../SPEC.md)

---

## Phase 1: Foundation & Local Infra

### Task 1: Bootstrap `.env.example`, Postgres + Redis + `migrate` Compose & SQL migrations
**Description:** Set up root `.env.example` (shared V1 config template: `APP_ENV=development`, `BASE_URL`, `POSTGRES_USER=postgres`, `POSTGRES_PASSWORD=postgres`, `POSTGRES_DB=urlshortener`, `DATABASE_URL` with `?sslmode=disable`, `COOKIE_SECURE`, `JWT_SECRET`, `RL_*_RPM` including `RL_AUTH_REFRESH_RPM=60` and `RL_AUTH_MANAGE_RPM=120`, `TRUSTED_PROXY_CIDRS=127.0.0.1/32,::1/128,172.16.0.0/12,10.0.0.0/8,192.168.0.0/16`, `GF_SECURITY_ADMIN_USER`, `GF_SECURITY_ADMIN_PASSWORD`, `GF_AUTH_ANONYMOUS_ENABLED=false`), base `docker-compose.yml` with explicit bridge network `url-shortener-net` and local dev defaults (`${POSTGRES_USER:-postgres}`, `${POSTGRES_PASSWORD:-postgres}`, `${POSTGRES_DB:-urlshortener}`, and `${DATABASE_URL:-postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable}` on `postgres`/`migrate` so fresh-clone `docker compose up --build` works without `.env`), PostgreSQL 16 and Redis 7 (`--appendonly yes --appendfsync everysec`) bound to `127.0.0.1` (`127.0.0.1:5432:5432`, `127.0.0.1:6379:6379`, with healthchecks) and a one-shot `migrate` init-container (`migrate/migrate:v4.18.1`), plus initial SQL up/down migrations for `users` and `links` (`code VARCHAR(32) UNIQUE NOT NULL`, `idx_links_user_created`, and reverse FK drop order).
**Acceptance criteria:**
- [x] `.env.example` documents all required backend, `APP_ENV`, `BASE_URL`, `POSTGRES_*`, `DATABASE_URL` (`?sslmode=disable`), `COOKIE_SECURE`, Redis, JWT, CORS, `RL_*_RPM`, `TRUSTED_PROXY_CIDRS`, `GF_SECURITY_ADMIN_*`, and `GF_AUTH_ANONYMOUS_ENABLED=false` variables.
- [x] `docker-compose.yml` defines `networks: { app: { name: url-shortener-net } }`, binds `postgres` and `redis` (with AOF enabled) only to `127.0.0.1`, and `migrate` (`migrate/migrate:v4.18.1`) runs `up` automatically after `postgres` is healthy.
- [x] `000001_init.up.sql` creates `users`, `links` (`code VARCHAR(32) UNIQUE NOT NULL`, no unused `idx_links_expires_at`), and `idx_links_user_created`; `000001_init.down.sql` drops `links` before `users`.
**Verification (PowerShell 5.1 / Docker):**
- [x] Manual check: `docker compose up -d postgres redis migrate` leaves `postgres` and `redis` healthy and `migrate` exited `0`.
- [x] Manual check: `docker compose run --rm migrate -path /migrations -database "postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" down 1; docker compose exec postgres psql -U postgres -d urlshortener -c "\dt"` shows **only `schema_migrations`** (neither `users` nor `links`), and `up` recreates `users` and `links`.
**Dependencies:** None
**Files likely touched:**
- `.env.example`
- `docker-compose.yml`
- `backend/migrations/000001_init.up.sql`
- `backend/migrations/000001_init.down.sql`
**Estimated scope:** Medium (4 files)

### Task 2: Scaffold Go `backend/` module, `domain`, `.golangci.yml`, config, pools, `slog`, timeouts & `/healthz`/`/readyz`
**Description:** Initialize `backend/go.mod` (`go 1.25`), `backend/internal/domain/` (shared `Link`/`User` models, sentinel errors `ErrAliasTaken`/`ErrLinkNotFound`/`ErrLinkExpired`/`ErrEmailTaken`/`ErrServiceBusy`/`ErrSessionStoreUnavailable`, `RequestMeta` context carrier, and `Metrics` interface + `NopMetrics` to prevent import cycles), `.golangci.yml` (`version: "2"`), typed environment config (`APP_ENV`, `BASE_URL`, `COOKIE_SECURE`, `RL_*_RPM` incl. `RL_AUTH_MANAGE_RPM`, `TRUSTED_PROXY_CIDRS`, refusing startup when `APP_ENV=production` and `JWT_SECRET` is empty/dev-default/`<32` bytes), tuned `pgxpool` (`MaxConns`, `MinConns`, `MaxConnLifetime`), Redis client (`go-redis/v9`), JSON `log/slog` logger, `http.Server` with explicit timeouts, `/healthz` + `/readyz` handlers + unit tests, `backend/Dockerfile` (`golang:1.25-bookworm` builder with `CGO_ENABLED=0` → `alpine:3.22` final stage with `wget` and exec-form `ENTRYPOINT ["/app/api"]`), and add the `backend` service (`expose: ["8080"]`, local dev defaults `${DATABASE_URL:-postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable}` and `${JWT_SECRET:-dev-insecure-jwt-secret-change-in-prod}`, `depends_on: { migrate: { condition: service_completed_successfully }, redis: { condition: service_healthy } }`, `stop_grace_period: 30s`) to `docker-compose.yml`.
**Acceptance criteria:**
- [x] `cmd/api/main.go` wires dependencies explicitly (no globals) and enforces `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, and `IdleTimeout`; `config.go` rejects weak/dev-default `JWT_SECRET` in `APP_ENV=production`; `backend/Dockerfile` uses `alpine:3.22` and exec-form `ENTRYPOINT ["/app/api"]`.
- [x] `GET /healthz` returns `200 OK`; `GET /readyz` pings Postgres and Redis with short timeouts and returns `200` or `503` (tested in `health_test.go`).
- [x] `docker-compose.yml` defines `backend` with `expose: ["8080"]`, `${DATABASE_URL:-...}` & `${JWT_SECRET:-...}` dev defaults, `depends_on` both `migrate` and `redis`, and `stop_grace_period: 30s`.
**Verification (PowerShell 5.1 / Docker):**
- [x] Build & lint succeed: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go build -o /dev/null ./cmd/api; docker run --rm -v "${PWD}\backend:/app" -w /app golangci/golangci-lint:v2.5.0 golangci-lint run ./...`
- [x] Compose & image build succeed: `docker compose config --quiet; docker compose build backend`
- [x] Tests pass: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v ./internal/handler/...`
**Dependencies:** Task 1
**Files likely touched:**
- `backend/go.mod`
- `backend/.golangci.yml`
- `backend/internal/domain/models.go`
- `backend/internal/domain/errors.go`
- `backend/internal/domain/meta.go`
- `backend/internal/domain/metrics.go`
- `backend/cmd/api/main.go`
- `backend/internal/config/config.go`
- `backend/internal/handler/health.go`
- `backend/internal/handler/health_test.go`
- `backend/Dockerfile`
- `docker-compose.yml`
**Estimated scope:** Medium (scaffold + config/domain files)

### Task 3: Implement core HTTP middleware (`RequestID`, 2-hop `RealIP`, `RequestMeta`, `BodySizeLimit`, CORS) & `DecodeJSON`
**Description:** Implement `X-Request-ID` propagation, `TRUSTED_PROXY_CIDRS`-validated `RealIP` extraction using `X-Forwarded-For` only (ignoring `X-Real-IP`; walking right-to-left for the first untrusted IP, falling back to the leftmost entry when all hops are trusted), outer structured `slog` request logger reading `domain.RequestMeta` (`UserID`, `CacheStatus`) injected into `context.Context`, security headers, `.env`-driven CORS allowlist (echoing the single matched request `Origin` with `Vary: Origin`, `Access-Control-Allow-Credentials: true`, `Access-Control-Allow-Headers: Authorization, Content-Type, Idempotency-Key, X-Request-ID`, `Access-Control-Allow-Methods: GET, POST, DELETE, OPTIONS`, `204` preflight), middleware-level `BodySizeLimit(64 KB)` wrapping `r.Body = http.MaxBytesReader(w, r.Body, 64<<10)`, and centralized `DecodeJSON` + error envelope returning `413` on `*http.MaxBytesError`.
**Acceptance criteria:**
- [x] Every response includes `X-Request-ID`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and valid single-origin CORS preflight/credential headers.
- [x] `middleware_test.go` tests untrusted spoofed `X-Forwarded-For` (ignored), 2-hop trusted chain (`"spoofed, 203.0.113.5, 172.18.0.1"` → `"203.0.113.5"`), and all-trusted local chain (`"127.0.0.1, 172.18.0.1"` → `"127.0.0.1"`).
- [x] `BodySizeLimit` caps `r.Body` at `64 KB` in middleware (before `Idempotency` or handlers read it), returning `413` on `*http.MaxBytesError`.
**Verification (PowerShell 5.1 / Docker):**
- [x] Tests pass: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v ./internal/middleware/... ./internal/handler/...`
- [x] Build succeeds: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go build -o /dev/null ./cmd/api`
**Dependencies:** Task 2
**Files likely touched:**
- `backend/internal/middleware/request_id.go`
- `backend/internal/middleware/real_ip.go`
- `backend/internal/middleware/logger.go`
- `backend/internal/middleware/middleware_test.go`
- `backend/internal/handler/response.go`
**Estimated scope:** Medium (5 files)

## Checkpoint: After Tasks 1–3 (Foundation)
- [x] `docker compose up -d postgres redis migrate` healthy and migrations apply cleanly
- [x] `docker run --rm -v "${PWD}\backend:/app" -w /app golangci/golangci-lint:v2.5.0 golangci-lint run ./...` and `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race ./...` pass
- [x] Running `docker compose up -d backend; docker compose exec backend wget -S -O- http://localhost:8080/healthz` and `/readyz` print `200 OK` status with `X-Request-ID` and security headers

---

## Phase 2: Core Shorten & Cached Redirect

### Task 4: Implement PostgreSQL Link repository
**Description:** Implement `LinkRepository` using `pgxpool` with per-query `2s` context timeouts for `Create`, `FindByCode`, `FindByID`, `ListByUser` (paginated), `SoftDelete`, and `IncrementClicksBatch` (`WHERE id = $2`, keyed by immutable `link_id`), plus integration tests (`//go:build integration`, `t.Fatal` if `DATABASE_URL` is unset) against live Compose Postgres.
**Acceptance criteria:**
- [x] Queries filter `deleted_at IS NULL` and map unique constraint violations on `links_code_key` (`code UNIQUE NOT NULL`) to `domain.ErrAliasTaken` (permanent non-reuse of deleted aliases).
- [x] `IncrementClicksBatch` atomically adds deltas to link rows by immutable `id` (`WHERE id = $2`) in a single batch/transaction.
**Verification (PowerShell 5.1 / Docker):**
- [x] Tests pass against live DB: `docker run --rm --network url-shortener-net -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -tags=integration ./internal/repository/...`
**Dependencies:** Task 2
**Files likely touched:**
- `backend/internal/repository/link_pg.go`
- `backend/internal/repository/link_pg_test.go`
**Estimated scope:** Small (2 files)

### Task 5: Implement Redis Link cache-aside (`SET NX`), negative/expired cache, `singleflight` & URL/alias validation
**Description:** Build the Redis `link:{code}` cache-aside (`SetLinkNX`, `SetNotFoundNX`, `SetExpiredNX`, `SetNotFound`, `SetLink`, `DelLink`, `500ms` Redis timeout) + `LinkService` (using `domain.Metrics`, defaulting to `domain.NopMetrics`) with strict URL validation (`http`/`https` only, max `2,048` bytes on ASCII-escaped `parsed.String()`, normalized host check against `BASE_URL` rejecting self-referential URLs, plus rejecting `localhost` & literal loopback/private IPs when `APP_ENV=production`), rejecting past `expires_at` (`<= now`), canonical case-insensitive reserved alias blocklist (`api`, `login`, `register`, `dashboard`, `assets`, `healthz`, `readyz`, `metrics`, `favicon.ico`, `robots.txt`, `static`, `app`), 7-char `crypto/rand` Base62 generator (up to 5 collision retries), `ttl > 0` guard (never passing `<= 0` TTL to `go-redis`), setting `cacheStatus = "negative"` on expired cached entry boundaries before recording metrics/meta, `domain.SetCacheStatusMeta` population, `Create` (`sf.Forget(code)` + `SetLink` or `DelLink` on Redis error), and `singleflight` miss coalescing (`context.WithoutCancel(ctx)` + `2s` timeout).
**Acceptance criteria:**
- [x] Cache hits skip PostgreSQL; `Resolve` populates `link:{code}` only conditionally (`SetLinkNX`, `SetNotFoundNX`, `SetExpiredNX`, never calling `SetNX` with `ttl <= 0`) and emits `"negative"` (not `"hit"`) when a cached entry is found expired; `Create` runs `sf.Forget(code)` + `SetLink` (or `DelLink` if `SetLink` fails).
- [x] Concurrent cache misses for the same `code` trigger only 1 DB query per replica via `singleflight`, and caller cancellation does not abort coalesced callers.
- [x] ASCII-escaped URLs `> 2,048` bytes, `javascript:`/`data:`/`file:`, normalized `BASE_URL` self-referential URLs, `localhost`/private IPs in `APP_ENV=production`, past `expires_at <= now`, and all canonical reserved aliases (case-insensitive) are rejected.
**Verification (PowerShell 5.1 / Docker):**
- [x] Unit & integration tests pass: `docker run --rm --network url-shortener-net -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" -e REDIS_ADDR="redis:6379" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -tags=integration -cover ./internal/repository/... ./internal/service/...`
**Dependencies:** Task 4
**Files likely touched:**
- `backend/internal/repository/link_redis.go`
- `backend/internal/repository/link_redis_integration_test.go`
- `backend/internal/service/link.go`
- `backend/internal/service/validate.go`
- `backend/internal/service/link_test.go`
**Estimated scope:** Medium (5 files)

### Task 6: Implement Write-Behind Click Counting & 3-stage graceful shutdown drain
**Description:** Implement non-blocking `recordClickAsync(linkID)` pushing onto a bounded channel (`10,000` capacity, `4` workers using a long-lived worker context — never request `ctx`, dropping non-blockingly on saturation and incrementing `click_events_dropped_total`) that batch-drains up to `100` `link_id`s per Redis pipeline (`INCRBY clicks:{link_id}` + `ZADD clicks:dirty NX <unix_ts> {link_id}`), and a 15s background `ClickFlusher` worker running a single atomic Lua script (`ZPOPMIN clicks:dirty 500` + `GETDEL clicks:{link_id}`), looping batches within a `10s` per-tick budget, sorting `link_id`s alphabetically before DB batch update (`WHERE id = $2`), re-enqueueing deltas (`INCRBY` + `ZADD LT <orig_ts>`) on DB failure, and running 3-stage shutdown (`15s` HTTP drain → close channel & `wg.Wait()` `3s` → `DrainClicks` `7s`, canceling `workerCtx` only after `wg.Wait()`) on `SIGTERM`/`SIGINT`, plus `main_test.go` and integration test against Redis+PG.
**Acceptance criteria:**
- [x] `recordClickAsync` never uses request `ctx` and bounds memory/goroutines with a `10,000`-cap channel + `4` batching workers (`100`/pipeline); flusher uses a single atomic Lua script (`ZPOPMIN 500` + `GETDEL`), loops within `10s` tick budget, sorts IDs to prevent `40P01` deadlocks under `backend=2`, and re-enqueues with `ZADD LT <orig_ts>` on DB failure.
- [x] On `SIGTERM`/`SIGINT`, `main.go` drains HTTP (`15s`), closes click channel & waits for workers (`3s`), then runs `DrainClicks` (`7s`) before closing pools; `click_flusher_test.go` verifies draining `> 500` dirty IDs and `main_test.go` verifies 3-stage shutdown ordering.
**Verification (PowerShell 5.1 / Docker):**
- [x] Unit & integration tests pass: `docker run --rm --network url-shortener-net -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" -e REDIS_ADDR="redis:6379" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -tags=integration ./internal/service/... ./cmd/api/...`
- [x] Build succeeds: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go build -o /dev/null ./cmd/api`
**Dependencies:** Task 5
**Files likely touched:**
- `backend/internal/service/click_flusher.go`
- `backend/internal/service/click_flusher_test.go`
- `backend/cmd/api/main.go`
- `backend/cmd/api/main_test.go`
**Estimated scope:** Medium (4 files)

### Task 7: Wire anonymous `POST /api/v1/links` and `GET /{code}` (`X-Cache`) handlers + tests
**Description:** Implement and register `POST /api/v1/links` (snake_case JSON `{"original_url":"..."}` → `201` `{"id","code","short_url","original_url","click_count","expires_at","created_at"}` using `DecodeJSON` 64KB cap, anonymous 7-day TTL, auto Base62 code, rejecting anonymous `custom_alias` or `expires_at` with `401 Unauthorized` `AUTH_REQUIRED`) and `GET /{code}` (`302 Found`, `404 Not Found`, `410 Gone`, emitting `X-Cache: HIT | MISS | NEGATIVE`), plus unit tests in `link_test.go`.
**Acceptance criteria:**
- [x] `POST /api/v1/links` accepts snake_case `original_url`, rejects anonymous `custom_alias` or `expires_at` with `401 Unauthorized` (`AUTH_REQUIRED`), and returns `201 Created` with `short_url` (from `BASE_URL`), `code`, and `expires_at` (`+7d` for anonymous).
- [x] `GET /{code}` returns `302` with `Location` and `X-Cache: HIT|MISS`, `410` for expired links, and `404` for missing/deleted links, emitting `X-Cache: NEGATIVE` on cached `404`/`410` responses.
**Verification (PowerShell 5.1 / Docker):**
- [x] Tests pass: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -run TestLinkHandler ./internal/handler/...`
**Dependencies:** Task 3, Task 6
**Files likely touched:**
- `backend/internal/handler/link.go`
- `backend/internal/handler/link_test.go`
- `backend/cmd/api/main.go`
**Estimated scope:** Medium (3 files)

## Checkpoint: After Tasks 4–7 (Core Shorten & Redirect)
- [x] All unit and integration tests pass: `docker run --rm --network url-shortener-net -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" -e REDIS_ADDR="redis:6379" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -tags=integration ./...`
- [x] Running `docker compose up -d --build backend; docker compose exec backend wget`: anonymous shorten → `302` redirect (`X-Cache`) → Redis cache hit → 15s/shutdown click drain verified

---

## Phase 3: Auth, Rate Limiting & Idempotency

### Task 8: Implement User repository, Argon2id hashing (semaphore cap + timeout), JWT & Redis session cache
**Description:** Build `UserRepository` (`Create`, `FindByEmail`, `FindByID` normalizing emails via `strings.ToLower(strings.TrimSpace(email))`) + `user_pg_test.go`, Argon2id password hashing (`19 MiB`, `t=2`, `p=1`, password `8–128` bytes, bounded by an in-process concurrency semaphore of `8` per replica with `2s` acquire timeout returning `domain.ErrServiceBusy`), 15m JWT access token signing/verification, and 7d opaque refresh token storage, atomic rotation (`GETDEL`/Lua; returning `domain.ErrSessionStoreUnavailable` on transient Redis errors), and revocation in Redis (`session:{sha256}`, failing open on `/logout` Redis errors with a warning log) + `session_redis_test.go`.
**Acceptance criteria:**
- [x] Emails are normalized (`TrimSpace` + `ToLower`); passwords are never logged or returned; Argon2id concurrency is capped at `8` per replica (`2s` timeout → `domain.ErrServiceBusy`); duplicate emails return `domain.ErrEmailTaken`.
- [x] Refresh tokens are stored in Redis with 7d TTL, rotated atomically (`GETDEL`/Lua) on refresh (returning `domain.ErrSessionStoreUnavailable` on Redis error), and deleted on logout (failing open on transient Redis error).
**Verification (PowerShell 5.1 / Docker):**
- [x] Tests pass: `docker run --rm --network url-shortener-net -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" -e REDIS_ADDR="redis:6379" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -tags=integration ./internal/service/... ./internal/repository/...`
**Dependencies:** Task 2
**Files likely touched:**
- `backend/internal/repository/user_pg.go`
- `backend/internal/repository/user_pg_test.go`
- `backend/internal/repository/session_redis.go`
- `backend/internal/repository/session_redis_test.go`
- `backend/internal/service/auth.go`
- `backend/internal/service/auth_test.go`
**Estimated scope:** Medium (6 files)

### Task 9: Wire Auth endpoints (`HttpOnly` cookie), auth middleware (`RequestMeta`) & authenticated link CRUD
**Description:** Add `/api/v1/auth/{register,login,refresh,logout}` handlers (snake_case JSON `{"access_token","user":{"id","email"}}`, setting/rotating/clearing `HttpOnly; SameSite=Lax; Path=/api/v1/auth` refresh cookie, mapping `domain.ErrServiceBusy` → `503` + `Retry-After: 1` on `/register` & `/login`, `domain.ErrSessionStoreUnavailable` → `503` on `/refresh`, and failing open on `/logout` Redis error by clearing the cookie and returning `204`), JWT auth middleware (strict for protected routes; optional for `POST /api/v1/links` returning `401` if an `Authorization` header is present and invalid/expired, populating `domain.RequestMeta.UserID`), and `GET /api/v1/links` (`{"items","total","limit","offset"}`, validating `1 <= limit <= 100` default `20`, `offset >= 0` default `0`, returning `400` otherwise), `GET /api/v1/links/{id}`, `DELETE /api/v1/links/{id}` (returning `400` on malformed UUID; soft-delete + `sf.Forget(code)` + unconditional `SetNotFound(code, 60s)` immediately replacing any `EXPIRED` sentinel), rejecting past `expires_at <= now` with `400`, plus auth/CRUD handler unit tests.
**Acceptance criteria:**
- [x] Authenticated `POST /api/v1/links` supports custom aliases (`3–32` chars, non-reserved) and future `expires_at` (rejecting `expires_at <= now` with `400`), and returns `401` when an expired/invalid JWT is sent.
- [x] `GET/DELETE /api/v1/links/{id}` return `400` on malformed UUID; `DELETE` soft-deletes in DB, calls `sf.Forget(code)`, and writes unconditional `SetNotFound(code, 60s)` so even cached-expired links immediately return `404`.
- [x] `auth_test.go` verifies register, login, cookie refresh rotation, logout revocation, `503` + `Retry-After: 1` mapping (`ErrServiceBusy`/`ErrSessionStoreUnavailable`), `/logout` fail-open `204`, and owner-only CRUD.
**Verification (PowerShell 5.1 / Docker):**
- [x] Tests pass: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -run "TestAuth|TestLink" ./internal/handler/... ./internal/middleware/...`
**Dependencies:** Task 7, Task 8
**Files likely touched:**
- `backend/internal/handler/auth.go`
- `backend/internal/handler/auth_test.go`
- `backend/internal/middleware/auth.go`
- `backend/internal/handler/link.go`
- `backend/cmd/api/main.go`
**Estimated scope:** Medium (5 files)

### Task 10: Implement Redis atomic Lua fixed-window Rate Limiter middleware
**Description:** Implement an atomic Redis Lua **fixed-window** (`INCR` + `EXPIRE 60` on first hit) rate limiter middleware (fail-open on Redis error, logging warning) supporting 6 `.env`-configurable tiers (`RL_ANON_SHORTEN_RPM`, `RL_AUTH_SHORTEN_RPM`, `RL_REDIRECT_RPM`, `RL_AUTH_RPM` for `/login` & `/register`, `RL_AUTH_REFRESH_RPM` for `/refresh` & `/logout`, `RL_AUTH_MANAGE_RPM` per user ID for `GET /api/v1/links`, `GET /api/v1/links/{id}`, & `DELETE /api/v1/links/{id}`), keying IP tiers off `RealIP` (`X-Forwarded-For` + `TRUSTED_PROXY_CIDRS`), splitting `auth.go` into `AuthParse (Optional)` → `RateLimiter` → `AuthRejectInvalid` so invalid-JWT `401` attempts on `POST /api/v1/links` are rate-limited under `anon_shorten` before returning `401`, and emitting `X-RateLimit-*` + `Retry-After` headers and `429` JSON errors (always active, never bypassed; integration test `t.Fatal` if `REDIS_ADDR` unset).
**Acceptance criteria:**
- [x] Exceeding any of the 6 tier limits returns `429 Too Many Requests` with `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `X-RateLimit-Reset`, and `Retry-After`; Redis failures fail-open without breaking redirects.
- [x] Rate limiter is always active (configured via `.env` RPM values, including `RL_AUTH_REFRESH_RPM` and `RL_AUTH_MANAGE_RPM`), rate-limits invalid-JWT `401`s on `POST /api/v1/links`, and works atomically across multiple backend replicas.
**Verification (PowerShell 5.1 / Docker):**
- [x] Unit & Redis integration tests pass: `docker run --rm --network url-shortener-net -e REDIS_ADDR="redis:6379" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -tags=integration -cover ./internal/middleware/...`
**Dependencies:** Task 9
**Files likely touched:**
- `backend/internal/middleware/auth.go`
- `backend/internal/middleware/ratelimit.go`
- `backend/internal/middleware/ratelimit_test.go`
- `backend/cmd/api/main.go`
**Estimated scope:** Medium (4 files)

### Task 11: Implement Redis-backed Idempotency for `POST /api/v1/links`
**Description:** Implement `Idempotency-Key` middleware/store (validating `Idempotency-Key` length `1..128` chars matching `^[A-Za-z0-9._-]+$`, returning `400 Bad Request` if invalid) using Redis `SET NX` in-flight locking (`idem:{scope}:{key}` storing `IN_PROGRESS:{req_hash}`, `30s` lock TTL, where `scope` is `user:{user_id}` for authenticated callers and `ip:{real_ip}` for anonymous callers; integration test `t.Fatal` if `REDIS_ADDR` unset), ordered after `BodySizeLimit (64 KB) → AuthParse → RateLimiter → AuthRejectInvalid`, catching `*http.MaxBytesError` inside `idempotency.go` to return `413 Payload Too Large`, deleting the `IN_PROGRESS` lock via `defer` on non-`201` responses or panics, validating SHA-256 request payload (`422` on mismatch — both on `201` replay and concurrent `IN_PROGRESS:{req_hash}`), returning `409` on concurrent in-flight same-payload duplicates, and caching `201` responses for `24h`.
**Acceptance criteria:**
- [x] Same `Idempotency-Key` + same payload replays the original `201` response without creating a second link.
- [x] Invalid `Idempotency-Key` headers (`>128` chars or non-`[A-Za-z0-9._-]`) return `400`; oversized bodies (`> 64 KB`) return `413`; same key + different payload (both completed and concurrent in-flight) returns `422`; concurrent in-flight same-payload duplicate returns `409`; failed (`4xx`/`5xx`/panic) requests delete the lock so retries succeed immediately.
**Verification (PowerShell 5.1 / Docker):**
- [x] Tests pass: `docker run --rm --network url-shortener-net -e REDIS_ADDR="redis:6379" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -tags=integration ./internal/middleware/... ./internal/handler/...`
**Dependencies:** Task 10
**Files likely touched:**
- `backend/internal/middleware/idempotency.go`
- `backend/internal/middleware/idempotency_test.go`
- `backend/cmd/api/main.go`
**Estimated scope:** Medium (3 files)

## Checkpoint: After Tasks 8–11 (Production Backend Complete)
- [x] Linter & tests pass with enforced `≥80%` weighted statement coverage gate on `internal/service` and `internal/middleware`: `docker run --rm -v "${PWD}\backend:/app" -w /app golangci/golangci-lint:v2.5.0 golangci-lint run ./...; docker run --rm --network url-shortener-net -e DATABASE_URL="postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable" -e REDIS_ADDR="redis:6379" -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm sh -c 'set -e; go test -race -tags=integration ./...; for pkg in ./internal/service ./internal/middleware; do go test -tags=integration -coverprofile=/tmp/cover.out $pkg; cov=$(go tool cover -func=/tmp/cover.out | awk "/^total:/ {gsub(/%/,\"\",\$3); print \$3}"); awk -v c="$cov" "BEGIN {if (c+0 < 80) {printf \"FAIL %s coverage %.1f%% < 80%%\n\", \"$pkg\", c; exit 1}}"; done'`
- [x] Auth cookie flow, optional-auth `401`, custom aliases, delete tombstone, `429` rate limits, and `Idempotency-Key` replays all verified

---

## Phase 4: Frontend SPA (`frontend/`)

### Task 12: Scaffold Vite + React + TypeScript + Tailwind, Vite dev proxy & API client (`multi-tab` `401`/`logout` + `has_session` mount refresh) + tests
**Description:** Initialize `frontend/` with Vite 6, React 19, TypeScript (`strict: true`), React Router v7, Tailwind CSS v4, Vitest/RTL setup, `frontend/vite.config.ts` (proxying `/api` to `http://127.0.0.1:8080` + `VITE_API_BASE_URL` for local dev), a centralized typed snake_case API client (`credentials: 'include'`, forwarding caller-provided `Idempotency-Key` on `POST /api/v1/links`, and coalescing concurrent/multi-tab `401`s + `LOGOUT` broadcasts via `navigator.locks` + `BroadcastChannel('auth')` with an in-memory `refreshPromise` fallback and max 1 retry), `AuthProvider` running a silent `POST /api/v1/auth/refresh` on mount **only** when `localStorage` `has_session` is set (clearing `has_session` on `401`, keeping it on `503`; `isInitializing` flag), `generateUUID()` helper (non-HTTPS fallback), and `api.test.ts`.
**Acceptance criteria:**
- [ ] `npm run build` and `npm run lint` succeed with zero TypeScript/ESLint errors.
- [ ] `api.test.ts` proves caller-supplied `Idempotency-Key` is forwarded, anonymous mount (`has_session` unset) makes **zero** `/refresh` calls, `/refresh` `401` clears `has_session`, and tests both `navigator.locks` + `BroadcastChannel` (`REFRESH` & `LOGOUT` mocked in Vitest/jsdom) and the in-memory `refreshPromise` fallback.
**Verification (PowerShell 5.1):**
- [ ] Tests & build pass: `Set-Location frontend; npm test -- --run; npm run build; npm run lint; Set-Location ..`
**Dependencies:** None
**Files likely touched:**
- `frontend/package.json`
- `frontend/vite.config.ts`
- `frontend/src/lib/api.ts`
- `frontend/src/lib/api.test.ts`
- `frontend/src/lib/auth.tsx`
**Estimated scope:** Medium (5 files)

### Task 13: Build Home (quick-shorten) & Login/Register pages + tests
**Description:** Implement the router layout, public Home page (anonymous quick-shorten form generating/holding `idempotencyKey` via `generateUUID()`, disabling submit with `isSubmitting` while in flight, `try/catch` displaying network errors, and rotating on `201` or input edit, copy-to-clipboard, 7-day TTL notice), Login & Register pages, and Vitest + React Testing Library tests (`HomePage.test.tsx` & `AuthPages.test.tsx`).
**Acceptance criteria:**
- [ ] Visitors can shorten a URL on `/` without logging in and copy the resulting short URL.
- [ ] Users can register or log in and are redirected to `/dashboard` (tested in `AuthPages.test.tsx`).
**Verification (PowerShell 5.1):**
- [ ] Tests pass: `Set-Location frontend; npm test -- --run; Set-Location ..`
**Dependencies:** Task 12
**Files likely touched:**
- `frontend/src/routes/AppRouter.tsx`
- `frontend/src/pages/HomePage.tsx`
- `frontend/src/pages/LoginPage.tsx`
- `frontend/src/pages/RegisterPage.tsx`
- `frontend/src/__tests__/HomePage.test.tsx`
- `frontend/src/__tests__/AuthPages.test.tsx`
**Estimated scope:** Medium (6 files)

### Task 14: Build authenticated Dashboard page (with `isInitializing` gate & Logout UI) + tests
**Description:** Implement `ProtectedRoute` (waiting on `isInitializing` from `AuthProvider`'s mount refresh before redirecting unauthenticated users to `/login`), the `/dashboard` page for creating links with optional custom alias and expiration (holding `idempotencyKey` via `generateUUID()`, disabling submit with `isSubmitting` while in flight, `try/catch`, and rotating on `201` or input edit), viewing paginated links and click counts, deleting links, and logging out (`POST /api/v1/auth/logout` + clearing `has_session` & broadcasting `LOGOUT`), plus Vitest/RTL tests covering `isInitializing`, CRUD, and logout.
**Acceptance criteria:**
- [ ] Reloading `/dashboard` waits for `isInitializing` silent refresh before redirecting to `/login` (preserving 7-day sessions).
- [ ] Authenticated users can create custom-alias/expiring links, paginate their link table, see click counts, delete links, and click **Log out** to clear session and return to `/login`.
**Verification (PowerShell 5.1):**
- [ ] Tests pass: `Set-Location frontend; npm test -- --run; npm run build; Set-Location ..`
**Dependencies:** Task 13
**Files likely touched:**
- `frontend/src/pages/DashboardPage.tsx`
- `frontend/src/components/LinkTable.tsx`
- `frontend/src/components/ProtectedRoute.tsx`
- `frontend/src/__tests__/DashboardPage.test.tsx`
**Estimated scope:** Medium (4 files)

## Checkpoint: After Tasks 12–14 (Full-Stack App)
- [ ] `Set-Location frontend; npm run build; npm run lint; npm test -- --run; Set-Location ..` passes
- [ ] Full browser flows (anonymous shorten, register/login, custom alias, click count, delete, logout) work end-to-end via `docker compose build backend; docker compose run --rm -p 127.0.0.1:8080:8080 -e BASE_URL="http://localhost:8080" backend` (`127.0.0.1:8080`) + `Set-Location frontend; npm run dev` (`http://localhost:5173` via Vite proxy)

---

## Phase 5: Observability, Stress Testing & VPS Deployment

### Task 15: Instrument Go backend with OTel + Go/Process collectors + lag & `pgxpool` on `:9091/metrics`
**Description:** Wire a dedicated `prometheus.NewRegistry()` combining OTel Go SDK Prometheus exporter with explicit second-scale histogram buckets (`[0.001, 0.0025, 0.005, 0.01, 0.02, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0]`), explicit `collectors.NewGoCollector()` & `collectors.NewProcessCollector()`, HTTP request count/duration histograms, `redirect_cache_total` (hit/miss/negative), `rate_limit_rejected_total`, `idempotency_replay_total`, `click_events_dropped_total`, `click_flush_lag_seconds` (stateless Redis ZSET age from `ZRANGE clicks:dirty 0 0 WITHSCORES`, `0` when empty), and `pgxpool` connection gauges, implementing `domain.Metrics` and wired into `LinkService`, `ClickFlusher`, `RateLimiter`, and `Idempotency`, served on a dedicated internal `:9091` listener (`METRICS_ADDR=:9091`) separate from `:8080` (shut down in Stage 1 alongside `:8080` before closing Redis/Postgres pools), and adding `"9091"` to `backend.expose` in `docker-compose.yml`.
**Acceptance criteria:**
- [ ] `GET :9091/metrics` exposes custom OTel metrics (second-scale buckets), `click_events_dropped_total`, `click_flush_lag_seconds`, `pgxpool` gauges, and Go runtime/process metrics internally; unit test proves the `:8080` public router does **not** mount `/metrics`.
- [ ] Unit tests (`TestMetrics*`, `TestPublicRouterNoMetrics`) verify all custom counters, histograms, and runtime collectors register and emit values cleanly.
**Verification (PowerShell 5.1 / Docker):**
- [ ] Tests pass: `docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -run TestMetrics ./internal/observability/...; docker run --rm -v "${PWD}\backend:/app" -w /app golang:1.25-bookworm go test -race -v -run TestPublicRouterNoMetrics ./internal/handler/...`
- [ ] Manual check: `docker compose up -d --build backend` then `docker compose exec backend wget -qO- http://localhost:9091/metrics` returns `200` with OTel, `go_*`, `click_events_dropped_total`, `click_flush_lag_seconds`, and `pgxpool_*` metrics, while `docker compose exec backend wget -S -O- http://localhost:8080/metrics` does **not** return Prometheus `# HELP` output.
**Dependencies:** Task 11
**Files likely touched:**
- `backend/internal/observability/metrics.go`
- `backend/internal/observability/metrics_test.go`
- `backend/internal/service/link.go`
- `backend/internal/service/click_flusher.go`
- `backend/internal/middleware/ratelimit.go`
- `backend/internal/middleware/idempotency.go`
- `backend/cmd/api/main.go`
- `docker-compose.yml`
**Estimated scope:** Medium (8 files)

### Task 16: Wire Prometheus (`dns_sd_configs` + remote-write), Loki, Grafana Alloy & Grafana in Compose & `infra/`
**Description:** Add `prometheus` (`127.0.0.1:9090:9090`, `dns_sd_configs` for `backend:9091` + `--web.enable-remote-write-receiver`), `loki` (`168h` retention with TSDB `24h` `schema_config`, `compactor.working_directory`, and `compactor.delete_request_store: filesystem`), `alloy` (`grafana/alloy`, `user: "root"` with `/var/run/docker.sock:ro` via `infra/alloy/config.alloy`), and `grafana` (`127.0.0.1:3000:3000`, using dev defaults `${GF_SECURITY_ADMIN_USER:-admin}` / `${GF_SECURITY_ADMIN_PASSWORD:-localdev}` in base `docker-compose.yml` for fresh-clone startup while `docker-compose.prod.yml` enforces `:?`, `GF_AUTH_ANONYMOUS_ENABLED` toggle defaulting `false` + pre-provisioned `datasources.yml`, `dashboards.yml`, and `url-shortener.json` with RPS, `k6_vus`, latency percentiles, cache hit ratio, `idempotency_replay_total`, `click_events_dropped_total`, `max(click_flush_lag_seconds)`, `pgxpool` stats, `429`s, and Loki logs) to `docker-compose.yml` + `infra/`.
**Acceptance criteria:**
- [ ] Prometheus scrapes all `backend` replicas via `dns_sd_configs` and accepts `k6` remote-write (`k6_vus`).
- [ ] Loki starts cleanly with `168h` retention (TSDB `24h` schema + `compactor.working_directory` + `delete_request_store: filesystem`), Grafana Alloy (`user: "root"`) ships Docker JSON logs to Loki, and Grafana starts cleanly on fresh clone and requires login when `GF_AUTH_ANONYMOUS_ENABLED=false`.
**Verification (PowerShell 5.1 / Docker):**
- [ ] Manual check: Prometheus `/targets` shows all `backend` replica(s) `UP`; `curl.exe -s -o NUL -w "%{http_code}" -X POST http://localhost:9090/api/v1/write` returns `400` (proving `--web.enable-remote-write-receiver` is active, not `404`/`405`); Loki receives `backend` logs; Grafana prompts for login when `GF_AUTH_ANONYMOUS_ENABLED=false`.
**Dependencies:** Task 15
**Files likely touched:**
- `docker-compose.yml`
- `infra/prometheus/prometheus.yml`
- `infra/loki/loki-config.yml`
- `infra/alloy/config.alloy`
- `infra/grafana/provisioning/datasources/datasources.yml`
- `infra/grafana/provisioning/dashboards/dashboards.yml`
- `infra/grafana/provisioning/dashboards/url-shortener.json`
**Estimated scope:** Medium (7 files)

### Task 17: Wire Compose Nginx Edge, VPS Host Nginx, Prod/Loadtest Overrides & stepped `k6` stress suite
**Description:** Create multi-stage `frontend/Dockerfile` (`node:22-alpine` → `nginx:1.29-alpine`, built with repo-root context `context: .`, `dockerfile: frontend/Dockerfile`, and root `.dockerignore`), add the `nginx` edge service (`127.0.0.1:8088:80`) to `docker-compose.yml`, write `infra/nginx/edge.conf.template` (`/etc/nginx/templates/default.conf.template` using `resolver 127.0.0.11 valid=10s ipv6=off;` + `upstream backend_pool { zone backend_pool 64k; server backend:8080 resolve; keepalive 64; }` + `proxy_http_version 1.1; proxy_set_header Connection "";`, `proxy_set_header X-Forwarded-For $NGINX_XFF_HEADER;` with Compose YAML `$$`-escaped `"$$remote_addr"` in `docker-compose.yml` and `"$$proxy_add_x_forwarded_for"` in `docker-compose.prod.yml` without `X-Real-IP`, explicit `=`/`^~` precedence blocking `= /metrics` with `404`, exact trailing-slash redirects `= /login/`, `= /register/`, `= /dashboard/` → `301`, and serving `dist/` with exact `/`, `/login`, `/register`, `/dashboard` SPA fallbacks), `infra/nginx/vps-host.conf.example` (setting `X-Forwarded-For $remote_addr`, app → `127.0.0.1:8088`, optional Grafana → `127.0.0.1:3000`, + Certbot TLS setup steps), `docker-compose.prod.yml` (Compose `v2.24+`, `ports: !reset []` on `postgres`/`redis`/`prometheus`, enforcing `${GF_SECURITY_ADMIN_USER:?}`, `${GF_SECURITY_ADMIN_PASSWORD:?}`, `${JWT_SECRET:?}`, `${POSTGRES_PASSWORD:?}`, and `${DATABASE_URL:?}` (passed to `migrate` and `backend`, URL-encoded if password has reserved chars), setting `GOMEMLIMIT=300MiB` on `backend` + explicit memory limits: `backend: 384M`, `postgres: 512M`, `redis: 256M`, `nginx: 64M`, `prometheus: 256M`, `loki: 256M`, `alloy: 128M`, `grafana: 256M`), `docker-compose.loadtest.yml` (raising both `RL_REDIRECT_RPM` and `RL_ANON_SHORTEN_RPM`), and `infra/loadtest/stress-ramp.js` (`1` → `1,000,000` requests, capped `≤50 VUs`, `redirects: 0`, `tags: { name: 'GET /{code}' }`, `100` seeded codes in `MODE=throughput` / `2` in `MODE=ratelimit`, `X-Cache` hit-ratio assertion, `setup()` generating a fresh per-run `Idempotency-Key` replay assertion, `--out experimental-prometheus-rw`).
**Acceptance criteria:**
- [ ] `docker compose build nginx` and `docker compose up --build --scale backend=2` succeed; Nginx distributes requests across both `backend-1` and `backend-2`; reloading `/dashboard` (and `/dashboard/` redirect) returns SPA `index.html`; `nginx -t` passes; `docker compose -f docker-compose.yml -f docker-compose.prod.yml config --quiet` passes with prod env vars and fails when `GF_SECURITY_ADMIN_PASSWORD` or `DATABASE_URL` is unset; prod clears internal host ports (`!reset []`) and sets `GOMEMLIMIT=300MiB`.
- [ ] Spoofed `X-Forwarded-For: 1.2.3.4` headers against local `http://localhost:8088` still trigger `429` (`NGINX_XFF_HEADER=$$remote_addr`).
- [ ] `k6` (`docker run --rm --network url-shortener-net ... grafana/k6`) in `MODE=throughput` (`docker-compose.loadtest.yml`) reports p95 `< 20ms` on warmed Redis, `X-Cache` hit `> 90%`, passes `setup()` per-run `Idempotency-Key` `201` replay, and streams `k6_vus` to Grafana; `MODE=ratelimit` (default stack) triggers `429` spikes.
- [ ] Idle stack memory via `docker stats --no-stream` is `< 2 GB`.
**Verification (PowerShell 5.1 / Docker):**
- [ ] Scale, Nginx & RAM check: `docker compose up -d --build --scale backend=2` healthy, `docker compose exec nginx nginx -t` passes, `curl.exe -sI http://localhost:8088/dashboard` returns `200 OK` HTML, `curl.exe -sI http://localhost:8088/metrics` returns `404` **without** an `X-Request-ID` header (proving Edge Nginx blocked it before `backend`), requests hit both `backend-1` and `backend-2` (verified via `docker compose logs backend`), and `docker stats --no-stream` total `< 2 GB`.
- [ ] Prod config validation: `docker compose -f docker-compose.yml -f docker-compose.prod.yml config --quiet` fails when `GF_SECURITY_ADMIN_PASSWORD` or `DATABASE_URL` is unset and passes when required prod env vars are supplied.
- [ ] Local spoof check: rotating `curl.exe -H "X-Forwarded-For: 1.2.3.4"` >10 times against `POST http://localhost:8088/api/v1/links` returns `429`.
- [ ] Stress check: `docker run --rm --network url-shortener-net -e BASE_URL="http://nginx:80" -e K6_PROMETHEUS_RW_SERVER_URL="http://prometheus:9090/api/v1/write" -e MODE=ratelimit -v "${PWD}\infra\loadtest:/scripts" grafana/k6 run --out experimental-prometheus-rw /scripts/stress-ramp.js` and `MODE=throughput` pass and populate Grafana (`k6_vus`, RPS, cache ratio, `idempotency_replay_total`, `click_events_dropped_total`, `429`s).
**Dependencies:** Task 14, Task 16
**Files likely touched:**
- `frontend/Dockerfile`
- `.dockerignore`
- `docker-compose.yml`
- `infra/nginx/edge.conf.template`
- `infra/nginx/vps-host.conf.example`
- `docker-compose.prod.yml`
- `docker-compose.loadtest.yml`
- `infra/loadtest/stress-ramp.js`
**Estimated scope:** Medium (8 files)

## Checkpoint: After Tasks 15–17 (Complete & VPS-Ready)
- [ ] All `docs/SPEC.md` Success Criteria checked off
- [ ] Fresh-clone `docker compose up --build --scale backend=2` works, `< 2 GB` idle RAM verified, `k6` stress tests + `k6_vus` verified in Grafana, and VPS Nginx config ready
