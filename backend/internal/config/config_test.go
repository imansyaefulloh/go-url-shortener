package config_test

import (
	"testing"

	"github.com/imansyaefulloh/url-shortener/backend/internal/config"
)

func setBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APP_ENV", "development")
	t.Setenv("BASE_URL", "http://localhost:8088")
	t.Setenv("PORT", "8080")
	t.Setenv("METRICS_PORT", "9091")
	t.Setenv("DATABASE_URL", "postgres://postgres:postgres@postgres:5432/urlshortener?sslmode=disable")
	t.Setenv("REDIS_ADDR", "redis:6379")
	t.Setenv("COOKIE_SECURE", "false")
	t.Setenv("JWT_SECRET", "dev-insecure-jwt-secret-change-in-prod")
	t.Setenv("CORS_ALLOWED_ORIGINS", "http://localhost:5173,http://localhost:8088")
	t.Setenv("TRUSTED_PROXY_CIDRS", "127.0.0.1/32,::1/128,172.16.0.0/12")
	t.Setenv("RL_ANON_SHORTEN_RPM", "10")
	t.Setenv("RL_AUTH_SHORTEN_RPM", "60")
	t.Setenv("RL_REDIRECT_RPM", "120")
	t.Setenv("RL_AUTH_RPM", "10")
	t.Setenv("RL_AUTH_REFRESH_RPM", "60")
	t.Setenv("RL_AUTH_MANAGE_RPM", "120")
}

func TestLoad_DevelopmentDefaultsAndValidation(t *testing.T) {
	t.Run("loads valid development configuration", func(t *testing.T) {
		setBaseEnv(t)

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
		if cfg.AppEnv != "development" {
			t.Fatalf("expected AppEnv=development, got %q", cfg.AppEnv)
		}
		if cfg.RLAuthManageRPM != 120 {
			t.Fatalf("expected RLAuthManageRPM=120, got %d", cfg.RLAuthManageRPM)
		}
		if len(cfg.TrustedProxyCIDRs) != 3 {
			t.Fatalf("expected 3 trusted CIDRs, got %d", len(cfg.TrustedProxyCIDRs))
		}
	})

	t.Run("fails when DATABASE_URL is missing", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("DATABASE_URL", "")

		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for missing DATABASE_URL")
		}
	})

	t.Run("fails when JWT_SECRET is missing", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("JWT_SECRET", "")

		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for missing JWT_SECRET")
		}
	})

	t.Run("production rejects dev-default JWT_SECRET", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "dev-insecure-jwt-secret-change-in-prod")

		if _, err := config.Load(); err == nil {
			t.Fatal("expected error when production uses dev-default JWT_SECRET")
		}
	})

	t.Run("production rejects short JWT_SECRET under 32 bytes", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "too-short-secret-12345")

		if _, err := config.Load(); err == nil {
			t.Fatal("expected error when production JWT_SECRET is <32 bytes")
		}
	})

	t.Run("production accepts strong >=32-byte JWT_SECRET", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "super-strong-production-secret-key-0123456789")

		if _, err := config.Load(); err != nil {
			t.Fatalf("expected valid production config, got %v", err)
		}
	})

	t.Run("rejects invalid TRUSTED_PROXY_CIDRS", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("TRUSTED_PROXY_CIDRS", "not-a-cidr")

		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for invalid TRUSTED_PROXY_CIDRS")
		}
	})

	t.Run("rejects non-positive RL_*_RPM", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("RL_REDIRECT_RPM", "0")

		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for RL_REDIRECT_RPM=0")
		}
	})

	t.Run("loads SMTP defaults and validates SMTP_PORT and PASSWORD_RESET_TTL_MINUTES", func(t *testing.T) {
		setBaseEnv(t)
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
		if cfg.SMTPHost != "mailpit" || cfg.SMTPPort != 1025 || cfg.SMTPFrom != "no-reply@urlshortener.local" {
			t.Fatalf("unexpected SMTP defaults: %+v", cfg)
		}
		if cfg.PasswordResetTTL.Minutes() != 15 {
			t.Fatalf("expected 15m PasswordResetTTL, got %v", cfg.PasswordResetTTL)
		}
		if cfg.EmailVerificationTTL.Minutes() != 60 {
			t.Fatalf("expected 60m EmailVerificationTTL, got %v", cfg.EmailVerificationTTL)
		}

		t.Setenv("SMTP_PORT", "0")
		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for SMTP_PORT=0")
		}

		t.Setenv("SMTP_PORT", "1025")
		t.Setenv("PASSWORD_RESET_TTL_MINUTES", "0")
		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for PASSWORD_RESET_TTL_MINUTES=0")
		}

		t.Setenv("PASSWORD_RESET_TTL_MINUTES", "15")
		t.Setenv("EMAIL_VERIFICATION_TTL_MINUTES", "0")
		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for EMAIL_VERIFICATION_TTL_MINUTES=0")
		}
	})

	t.Run("loads OTel tracing defaults and validates sampler ratio", func(t *testing.T) {
		setBaseEnv(t)
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
		if !cfg.OTelTracesEnabled || cfg.OTelOTLPEndpoint != "http://tempo:4318" || cfg.OTelTraceSampleRatio != 1.0 {
			t.Fatalf("unexpected OTel tracing defaults: %+v", cfg)
		}

		t.Setenv("OTEL_TRACES_SAMPLER_RATIO", "-0.1")
		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for negative OTEL_TRACES_SAMPLER_RATIO")
		}

		t.Setenv("OTEL_TRACES_SAMPLER_RATIO", "1.5")
		if _, err := config.Load(); err == nil {
			t.Fatal("expected error for OTEL_TRACES_SAMPLER_RATIO > 1.0")
		}
	})
}
