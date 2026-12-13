package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

const smtpDialTimeout = 5 * time.Second

// SMTPConfig configures outbound SMTP email delivery.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

// SMTPMailer sends transactional emails over SMTP (Mailpit in dev, SMTP relay in prod).
type SMTPMailer struct {
	cfg SMTPConfig
}

// NewSMTPMailer constructs an SMTPMailer.
func NewSMTPMailer(cfg SMTPConfig) *SMTPMailer {
	return &SMTPMailer{cfg: cfg}
}

// SendPasswordReset delivers a multipart plain-text + HTML password reset email.
func (m *SMTPMailer) SendPasswordReset(ctx context.Context, toEmail, resetURL string, ttl time.Duration) error {
	boundary, err := randomBoundary()
	if err != nil {
		return err
	}

	minutes := int(ttl.Minutes())
	if minutes <= 0 {
		minutes = 15
	}

	msg := buildPasswordResetMessage(m.cfg.From, toEmail, resetURL, minutes, boundary)
	return m.sendMessage(ctx, toEmail, msg)
}

// SendEmailVerification delivers a multipart plain-text + HTML account verification email.
func (m *SMTPMailer) SendEmailVerification(ctx context.Context, toEmail, verifyURL string, ttl time.Duration) error {
	boundary, err := randomBoundary()
	if err != nil {
		return err
	}

	minutes := int(ttl.Minutes())
	if minutes <= 0 {
		minutes = 60
	}

	msg := buildEmailVerificationMessage(m.cfg.From, toEmail, verifyURL, minutes, boundary)
	return m.sendMessage(ctx, toEmail, msg)
}

func (m *SMTPMailer) sendMessage(ctx context.Context, toEmail string, msg []byte) error {
	if containsCRLF(toEmail) || containsCRLF(m.cfg.From) {
		return errors.New("invalid email header value")
	}
	if strings.TrimSpace(m.cfg.Host) == "" || m.cfg.Port <= 0 {
		return errors.New("smtp host and port are required")
	}

	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.cfg.Port))

	dialer := net.Dialer{Timeout: smtpDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial smtp %s: %w", addr, err)
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("create smtp client: %w", err)
	}
	defer func() {
		_ = client.Close()
	}()

	if m.cfg.Username != "" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			tlsCfg := &tls.Config{
				ServerName: m.cfg.Host,
				MinVersion: tls.VersionTLS12,
			}
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		}
		auth := smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := client.Mail(m.cfg.From); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := client.Rcpt(toEmail); err != nil {
		return fmt.Errorf("smtp RCPT TO: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close body: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("smtp QUIT: %w", err)
	}

	return nil
}

func containsCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n")
}

func randomBoundary() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate mime boundary: %w", err)
	}
	return "boundary_" + hex.EncodeToString(b), nil
}

func buildPasswordResetMessage(from, to, resetURL string, ttlMinutes int, boundary string) []byte {
	escapedURL := html.EscapeString(resetURL)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: URL Shortener <%s>\r\n", from)
	fmt.Fprintf(&buf, "To: %s\r\n", to)
	buf.WriteString("Subject: Reset your password\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	fmt.Fprintf(&buf, "Reset your URL Shortener password\n\n"+
		"We received a request to reset your password. Open the link below within %d minutes:\n\n"+
		"%s\n\n"+
		"If you did not request a password reset, you can safely ignore this email.\r\n\r\n", ttlMinutes, resetURL)

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	buf.WriteString("Content-Type: text/html; charset=UTF-8\r\n\r\n")
	fmt.Fprintf(&buf, `<!DOCTYPE html>
<html lang="en">
<body style="margin:0;padding:24px;background-color:#fafafa;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#09090b;">
  <div style="max-width:480px;margin:0 auto;background:#ffffff;border:1px solid #e4e4e7;border-radius:12px;padding:32px;">
    <h1 style="margin:0 0 12px;font-size:20px;font-weight:700;color:#09090b;">Reset your password</h1>
    <p style="margin:0 0 20px;font-size:14px;line-height:1.6;color:#52525b;">
      We received a request to reset your password. Click the button below to choose a new password. This link expires in %d minutes.
    </p>
    <p style="margin:0 0 24px;">
      <a href="%s" style="display:inline-block;background:#09090b;color:#ffffff;text-decoration:none;font-size:14px;font-weight:600;padding:10px 18px;border-radius:8px;">Reset password</a>
    </p>
    <p style="margin:0 0 8px;font-size:12px;color:#71717a;">Or copy and paste this URL into your browser:</p>
    <p style="margin:0 0 20px;font-size:12px;word-break:break-all;color:#3f3f46;">%s</p>
    <p style="margin:0;font-size:12px;color:#71717a;">If you didn't request this, you can safely ignore this email.</p>
  </div>
</body>
</html>`, ttlMinutes, escapedURL, escapedURL)
	fmt.Fprintf(&buf, "\r\n--%s--\r\n", boundary)

	return buf.Bytes()
}

func buildEmailVerificationMessage(from, to, verifyURL string, ttlMinutes int, boundary string) []byte {
	escapedURL := html.EscapeString(verifyURL)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: URL Shortener <%s>\r\n", from)
	fmt.Fprintf(&buf, "To: %s\r\n", to)
	buf.WriteString("Subject: Verify your email address\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	fmt.Fprintf(&buf, "Verify your URL Shortener account\n\n"+
		"Thanks for signing up! Open the link below within %d minutes to verify your email and activate your account:\n\n"+
		"%s\n\n"+
		"If you did not create an account, you can safely ignore this email.\r\n\r\n", ttlMinutes, verifyURL)

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	buf.WriteString("Content-Type: text/html; charset=UTF-8\r\n\r\n")
	fmt.Fprintf(&buf, `<!DOCTYPE html>
<html lang="en">
<body style="margin:0;padding:24px;background-color:#fafafa;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#09090b;">
  <div style="max-width:480px;margin:0 auto;background:#ffffff;border:1px solid #e4e4e7;border-radius:12px;padding:32px;">
    <h1 style="margin:0 0 12px;font-size:20px;font-weight:700;color:#09090b;">Verify your email address</h1>
    <p style="margin:0 0 20px;font-size:14px;line-height:1.6;color:#52525b;">
      Thanks for creating a URL Shortener account. Click the button below to verify your email and open your dashboard. This link expires in %d minutes.
    </p>
    <p style="margin:0 0 24px;">
      <a href="%s" style="display:inline-block;background:#09090b;color:#ffffff;text-decoration:none;font-size:14px;font-weight:600;padding:10px 18px;border-radius:8px;">Verify email</a>
    </p>
    <p style="margin:0 0 8px;font-size:12px;color:#71717a;">Or copy and paste this URL into your browser:</p>
    <p style="margin:0 0 20px;font-size:12px;word-break:break-all;color:#3f3f46;">%s</p>
    <p style="margin:0;font-size:12px;color:#71717a;">If you didn't create this account, you can safely ignore this email.</p>
  </div>
</body>
</html>`, ttlMinutes, escapedURL, escapedURL)
	fmt.Fprintf(&buf, "\r\n--%s--\r\n", boundary)

	return buf.Bytes()
}
