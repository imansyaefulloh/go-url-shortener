package service

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	maxURLLength = 2048
	base62Chars  = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

var (
	aliasRegex      = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)
	reservedAliases = map[string]struct{}{
		"api":             {},
		"login":           {},
		"register":        {},
		"forgot-password": {},
		"reset-password":  {},
		"verify-email":    {},
		"dashboard":       {},
		"assets":          {},
		"healthz":         {},
		"readyz":          {},
		"metrics":         {},
		"favicon.ico":     {},
		"robots.txt":      {},
		"static":          {},
		"app":             {},
	}
)

// ValidationError represents a client-fixable input validation failure.
type ValidationError struct {
	Code    string
	Message string
}

func (e *ValidationError) Error() string {
	return e.Message
}

// ValidateURL validates scheme, ASCII-escaped length (<= 2048), non-self-referential host,
// and blocks localhost/private IPs when appEnv == "production".
func ValidateURL(rawURL, baseURL, appEnv string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", &ValidationError{Code: "INVALID_URL", Message: "original_url is required."}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return "", &ValidationError{Code: "INVALID_URL", Message: "original_url must be a valid absolute URL."}
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", &ValidationError{Code: "INVALID_URL", Message: "Only http and https URLs are allowed."}
	}

	escaped := parsed.String()
	if len(escaped) > maxURLLength {
		return "", &ValidationError{Code: "INVALID_URL", Message: "URL exceeds maximum length of 2048 bytes."}
	}

	targetHost := normalizeHostPort(parsed)
	if baseParsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && baseParsed.Host != "" {
		if targetHost == normalizeHostPort(baseParsed) {
			return "", &ValidationError{Code: "INVALID_URL", Message: "Self-referential shortener URLs are not allowed."}
		}
	}

	if appEnv == "production" {
		hostname := strings.ToLower(parsed.Hostname())
		if hostname == "localhost" || strings.HasSuffix(hostname, ".localhost") {
			return "", &ValidationError{Code: "INVALID_URL", Message: "Localhost URLs are not allowed in production."}
		}
		if addr, err := netip.ParseAddr(hostname); err == nil {
			addr = addr.Unmap()
			if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
				return "", &ValidationError{Code: "INVALID_URL", Message: "Private or loopback IP URLs are not allowed in production."}
			}
		}
	}

	return escaped, nil
}

// ValidateAlias checks format (3..32 alphanumeric/_/-) and canonical reserved aliases.
func ValidateAlias(alias string) error {
	if _, reserved := reservedAliases[strings.ToLower(alias)]; reserved {
		return &ValidationError{Code: "RESERVED_ALIAS", Message: "This custom alias is reserved."}
	}
	if !aliasRegex.MatchString(alias) {
		return &ValidationError{Code: "INVALID_ALIAS", Message: "Custom alias must be 3-32 characters of letters, numbers, '-' or '_'."}
	}
	return nil
}

// ValidateExpiresAt rejects timestamps at or before now.
func ValidateExpiresAt(expiresAt *time.Time, now time.Time) error {
	if expiresAt != nil && !expiresAt.After(now) {
		return &ValidationError{Code: "INVALID_EXPIRATION", Message: "expires_at must be in the future."}
	}
	return nil
}

// GenerateBase62Code generates a cryptographically random Base62 string of length n.
func GenerateBase62Code(n int) (string, error) {
	out := make([]byte, n)
	max := big.NewInt(int64(len(base62Chars)))
	for i := 0; i < n; i++ {
		num, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate base62 code: %w", err)
		}
		out[i] = base62Chars[num.Int64()]
	}
	return string(out), nil
}

func normalizeHostPort(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	return host
}
