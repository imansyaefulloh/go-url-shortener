package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

const devDefaultJWTSecret = "dev-insecure-jwt-secret-change-in-prod"

// Config holds typed application settings loaded from environment variables.
type Config struct {
	AppEnv             string
	BaseURL            string
	Port               string
	MetricsPort        string
	DatabaseURL        string
	RedisAddr          string
	CookieSecure       bool
	JWTSecret          string
	CORSAllowedOrigins []string
	TrustedProxyCIDRs  []netip.Prefix
	RLAnonShortenRPM   int
	RLAuthShortenRPM   int
	RLRedirectRPM      int
	RLAuthRPM          int
	RLAuthRefreshRPM   int
	RLAuthManageRPM    int
	DBMaxConns         int32
	DBMinConns         int32
	DBMaxConnLifetime  time.Duration
	SMTPHost           string
	SMTPPort           int
	SMTPUsername       string
	SMTPPassword       string
	SMTPFrom             string
	PasswordResetTTL     time.Duration
	EmailVerificationTTL time.Duration
	OTelTracesEnabled    bool
	OTelOTLPEndpoint     string
	OTelTraceSampleRatio float64
}

// Load parses and validates environment configuration.
func Load() (Config, error) {
	cfg := Config{
		AppEnv:            getEnvOrDefault("APP_ENV", "development"),
		BaseURL:           strings.TrimRight(getEnvOrDefault("BASE_URL", "http://localhost:8088"), "/"),
		Port:              getEnvOrDefault("PORT", "8080"),
		MetricsPort:       getEnvOrDefault("METRICS_PORT", "9091"),
		DatabaseURL:       strings.TrimSpace(os.Getenv("DATABASE_URL")),
		RedisAddr:         getEnvOrDefault("REDIS_ADDR", "redis:6379"),
		JWTSecret:         os.Getenv("JWT_SECRET"),
		DBMaxConns:        20,
		DBMinConns:        4,
		DBMaxConnLifetime: 30 * time.Minute,
		SMTPHost:          getEnvOrDefault("SMTP_HOST", "mailpit"),
		SMTPUsername:      strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword:      os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:          getEnvOrDefault("SMTP_FROM", "no-reply@urlshortener.local"),
		OTelOTLPEndpoint:  getEnvOrDefault("OTEL_EXPORTER_OTLP_ENDPOINT", "http://tempo:4318"),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}

	if cfg.JWTSecret == "" {
		return Config{}, errors.New("JWT_SECRET is required")
	}
	if cfg.AppEnv == "production" {
		if cfg.JWTSecret == devDefaultJWTSecret || len(cfg.JWTSecret) < 32 {
			return Config{}, errors.New("JWT_SECRET must be at least 32 bytes and not the dev default in production")
		}
	}

	cookieSecure, err := parseBoolEnv("COOKIE_SECURE", false)
	if err != nil {
		return Config{}, err
	}
	cfg.CookieSecure = cookieSecure

	cfg.CORSAllowedOrigins = splitCSV(getEnvOrDefault("CORS_ALLOWED_ORIGINS", "http://localhost:5173,http://localhost:8088"))

	cidrsRaw := getEnvOrDefault("TRUSTED_PROXY_CIDRS", "127.0.0.1/32,::1/128,172.16.0.0/12,10.0.0.0/8,192.168.0.0/16")
	cidrs, err := parseCIDRs(cidrsRaw)
	if err != nil {
		return Config{}, err
	}
	cfg.TrustedProxyCIDRs = cidrs

	if cfg.RLAnonShortenRPM, err = parsePositiveIntEnv("RL_ANON_SHORTEN_RPM", 10); err != nil {
		return Config{}, err
	}
	if cfg.RLAuthShortenRPM, err = parsePositiveIntEnv("RL_AUTH_SHORTEN_RPM", 60); err != nil {
		return Config{}, err
	}
	if cfg.RLRedirectRPM, err = parsePositiveIntEnv("RL_REDIRECT_RPM", 120); err != nil {
		return Config{}, err
	}
	if cfg.RLAuthRPM, err = parsePositiveIntEnv("RL_AUTH_RPM", 10); err != nil {
		return Config{}, err
	}
	if cfg.RLAuthRefreshRPM, err = parsePositiveIntEnv("RL_AUTH_REFRESH_RPM", 60); err != nil {
		return Config{}, err
	}
	if cfg.RLAuthManageRPM, err = parsePositiveIntEnv("RL_AUTH_MANAGE_RPM", 120); err != nil {
		return Config{}, err
	}

	if maxConns, err := parsePositiveIntEnv("DB_MAX_CONNS", 20); err != nil {
		return Config{}, err
	} else {
		cfg.DBMaxConns = int32(maxConns)
	}
	if minConns, err := parsePositiveIntEnv("DB_MIN_CONNS", 4); err != nil {
		return Config{}, err
	} else {
		cfg.DBMinConns = int32(minConns)
	}

	if cfg.SMTPPort, err = parsePositiveIntEnv("SMTP_PORT", 1025); err != nil {
		return Config{}, err
	}
	if resetTTLMinutes, err := parsePositiveIntEnv("PASSWORD_RESET_TTL_MINUTES", 15); err != nil {
		return Config{}, err
	} else {
		cfg.PasswordResetTTL = time.Duration(resetTTLMinutes) * time.Minute
	}
	if verifyTTLMinutes, err := parsePositiveIntEnv("EMAIL_VERIFICATION_TTL_MINUTES", 60); err != nil {
		return Config{}, err
	} else {
		cfg.EmailVerificationTTL = time.Duration(verifyTTLMinutes) * time.Minute
	}

	if cfg.OTelTracesEnabled, err = parseBoolEnv("OTEL_TRACES_ENABLED", true); err != nil {
		return Config{}, err
	}
	if cfg.OTelTraceSampleRatio, err = parseSampleRatioEnv("OTEL_TRACES_SAMPLER_RATIO", 1.0); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func getEnvOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseBoolEnv(key string, fallback bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s: %w", key, err)
	}
	return b, nil
}

func parsePositiveIntEnv(key string, fallback int) (int, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return n, nil
}

func parseSampleRatioEnv(key string, fallback float64) (float64, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0.0 || f > 1.0 {
		return 0, fmt.Errorf("%s must be a float between 0.0 and 1.0", key)
	}
	return f, nil
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseCIDRs(raw string) ([]netip.Prefix, error) {
	items := splitCSV(raw)
	prefixes := make([]netip.Prefix, 0, len(items))
	for _, item := range items {
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q: %w", item, err)
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}
