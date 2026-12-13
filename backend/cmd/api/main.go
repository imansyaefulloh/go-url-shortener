package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/imansyaefulloh/url-shortener/backend/internal/config"
	"github.com/imansyaefulloh/url-shortener/backend/internal/handler"
	"github.com/imansyaefulloh/url-shortener/backend/internal/mailer"
	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
	"github.com/imansyaefulloh/url-shortener/backend/internal/observability"
	"github.com/imansyaefulloh/url-shortener/backend/internal/repository"
	"github.com/imansyaefulloh/url-shortener/backend/internal/service"
)

const (
	httpDrainTimeout   = 15 * time.Second
	workerDrainTimeout = 3 * time.Second
	clickDrainTimeout  = 7 * time.Second
)

type shutdownHooks struct {
	shutdownHTTP func(context.Context) error
	stopWorkers  func(context.Context) error
	drainClicks  func(context.Context) error
	closeRedis   func() error
	closeDB      func()
}

func runShutdown(logger *slog.Logger, hooks shutdownHooks) {
	if hooks.shutdownHTTP != nil {
		httpCtx, cancel := context.WithTimeout(context.Background(), httpDrainTimeout)
		if err := hooks.shutdownHTTP(httpCtx); err != nil {
			logger.Error("http server shutdown error", "error", err)
		}
		cancel()
	}

	if hooks.stopWorkers != nil {
		workerCtx, cancel := context.WithTimeout(context.Background(), workerDrainTimeout)
		if err := hooks.stopWorkers(workerCtx); err != nil {
			logger.Warn("click worker drain incomplete", "error", err)
		}
		cancel()
	}

	if hooks.drainClicks != nil {
		clickCtx, cancel := context.WithTimeout(context.Background(), clickDrainTimeout)
		if err := hooks.drainClicks(clickCtx); err != nil {
			logger.Warn("click flusher drain incomplete", "error", err)
		}
		cancel()
	}

	if hooks.closeRedis != nil {
		if err := hooks.closeRedis(); err != nil {
			logger.Warn("failed to close redis client", "error", err)
		}
	}

	if hooks.closeDB != nil {
		hooks.closeDB()
	}
}

type redisPinger struct {
	client *redis.Client
}

func (p redisPinger) Ping(ctx context.Context) error {
	return p.client.Ping(ctx).Err()
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()
	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to parse database URL", "error", err)
		os.Exit(1)
	}
	poolCfg.MaxConns = cfg.DBMaxConns
	poolCfg.MinConns = cfg.DBMinConns
	poolCfg.MaxConnLifetime = cfg.DBMaxConnLifetime

	dbPool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		logger.Error("failed to create pgxpool", "error", err)
		os.Exit(1)
	}
	var closeDBOnce sync.Once
	closeDB := func() {
		closeDBOnce.Do(dbPool.Close)
	}
	defer closeDB()

	redisClient := redis.NewClient(&redis.Options{
		Addr:         cfg.RedisAddr,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  500 * time.Millisecond,
		WriteTimeout: 500 * time.Millisecond,
	})
	var closeRedisOnce sync.Once
	var closeRedisErr error
	closeRedis := func() error {
		closeRedisOnce.Do(func() {
			closeRedisErr = redisClient.Close()
		})
		return closeRedisErr
	}
	defer func() {
		if err := closeRedis(); err != nil {
			logger.Warn("failed to close redis client", "error", err)
		}
	}()

	metrics, err := observability.NewMetrics(
		observability.NewRedisDirtySetReader(redisClient),
		observability.NewPgxPoolStatsProvider(dbPool),
	)
	if err != nil {
		logger.Error("failed to initialize metrics", "error", err)
		os.Exit(1)
	}

	tracer, err := observability.NewTracer(ctx, observability.TracingConfig{
		Enabled:      cfg.OTelTracesEnabled,
		ServiceName:  "url-shortener",
		AppEnv:       cfg.AppEnv,
		OTLPEndpoint: cfg.OTelOTLPEndpoint,
		SampleRatio:  cfg.OTelTraceSampleRatio,
	})
	if err != nil {
		logger.Warn("failed to initialize tracer; continuing with noop tracer", "error", err)
		tracer = observability.NewNoopTracer()
	}

	linkRepo := repository.NewLinkRepository(dbPool)
	linkCache := repository.NewLinkCache(redisClient)
	clickFlusher := service.NewClickFlusher(redisClient, linkRepo, metrics, logger)
	clickFlusher.Start()

	userRepo := repository.NewUserRepository(dbPool)
	sessionStore := repository.NewSessionStore(redisClient)
	resetTokenStore := repository.NewResetTokenStore(redisClient)
	verifyTokenStore := repository.NewVerificationTokenStore(redisClient)
	smtpMailer := mailer.NewSMTPMailer(mailer.SMTPConfig{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		Username: cfg.SMTPUsername,
		Password: cfg.SMTPPassword,
		From:     cfg.SMTPFrom,
	})
	authSvc := service.NewAuthService(userRepo, sessionStore, cfg.JWTSecret, logger)
	authSvc.ConfigurePasswordReset(resetTokenStore, smtpMailer, cfg.BaseURL, cfg.PasswordResetTTL)
	authSvc.ConfigureEmailVerification(verifyTokenStore, smtpMailer, cfg.BaseURL, cfg.EmailVerificationTTL)
	authHandler := handler.NewAuthHandler(authSvc, cfg.CookieSecure, logger)

	linkSvc := service.NewLinkService(linkRepo, linkCache, clickFlusher, metrics, logger, cfg.BaseURL, cfg.AppEnv)
	linkHandler := handler.NewLinkHandler(linkSvc, cfg.BaseURL, logger)
	healthHandler := handler.NewHealthHandler(dbPool, redisPinger{client: redisClient})

	rateLimiter := middleware.NewRateLimiter(redisClient, middleware.RateLimitConfig{
		AnonShortenRPM: cfg.RLAnonShortenRPM,
		AuthShortenRPM: cfg.RLAuthShortenRPM,
		RedirectRPM:    cfg.RLRedirectRPM,
		AuthRPM:        cfg.RLAuthRPM,
		AuthRefreshRPM: cfg.RLAuthRefreshRPM,
		AuthManageRPM:  cfg.RLAuthManageRPM,
	}, metrics, logger)
	idempotency := middleware.NewIdempotency(redisClient, metrics, logger)

	r := handler.NewPublicRouter(handler.PublicRouterDeps{
		Logger:            logger,
		TrustedProxyCIDRs: cfg.TrustedProxyCIDRs,
		CORSAllowed:       cfg.CORSAllowedOrigins,
		HealthHandler:     healthHandler,
		AuthHandler:       authHandler,
		LinkHandler:       linkHandler,
		AuthVerifier:      authSvc,
		LimitAuth:         rateLimiter.LimitByIP("auth", cfg.RLAuthRPM),
		LimitRefresh:      rateLimiter.LimitByIP("auth_refresh", cfg.RLAuthRefreshRPM),
		LimitShorten:      rateLimiter.LimitShorten(),
		LimitManage:       rateLimiter.LimitByUser("auth_manage", cfg.RLAuthManageRPM),
		LimitRedirect:     rateLimiter.LimitByIP("redirect", cfg.RLRedirectRPM),
		Idempotency:       idempotency.Middleware,
		TracingMiddleware: tracer.HTTPMiddleware,
		MetricsMiddleware: metrics.HTTPMiddleware,
	})

	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", metrics.Handler())
	metricsSrv := &http.Server{
		Addr:              ":" + cfg.MetricsPort,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	errCh := make(chan error, 2)
	go func() {
		logger.Info("api server starting", "port", cfg.Port, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		logger.Info("metrics server starting", "port", cfg.MetricsPort)
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("http server error", "error", err)
			os.Exit(1)
		}
	case <-sigCtx.Done():
		logger.Info("shutdown signal received")
		runShutdown(logger, shutdownHooks{
			shutdownHTTP: func(ctx context.Context) error {
				err1 := srv.Shutdown(ctx)
				err2 := metricsSrv.Shutdown(ctx)
				err3 := metrics.Shutdown(ctx)
				err4 := tracer.Shutdown(ctx)
				return errors.Join(err1, err2, err3, err4)
			},
			stopWorkers: clickFlusher.StopWorkers,
			drainClicks: clickFlusher.DrainClicks,
			closeRedis:  closeRedis,
			closeDB:     closeDB,
		})
	}
}
