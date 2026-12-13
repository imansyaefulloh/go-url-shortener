package mailer_test

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imansyaefulloh/url-shortener/backend/internal/mailer"
)

type capturedSMTP struct {
	mu       sync.Mutex
	mailFrom string
	rcptTo   []string
	data     string
}

func startMockSMTPServer(t *testing.T) (string, int, *capturedSMTP) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock smtp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	capData := &capturedSMTP{}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSMTPConn(conn, capData)
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return host, port, capData
}

func handleSMTPConn(conn net.Conn, capData *capturedSMTP) {
	defer func() { _ = conn.Close() }()
	_, _ = conn.Write([]byte("220 mock.smtp ESMTP\r\n"))

	reader := bufio.NewReader(conn)
	inData := false
	var body strings.Builder

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		if inData {
			if line == ".\r\n" {
				capData.mu.Lock()
				capData.data = body.String()
				capData.mu.Unlock()
				inData = false
				_, _ = conn.Write([]byte("250 OK\r\n"))
				continue
			}
			body.WriteString(line)
			continue
		}

		upper := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			_, _ = conn.Write([]byte("250-mock.smtp\r\n250 OK\r\n"))
		case strings.HasPrefix(upper, "MAIL FROM:"):
			capData.mu.Lock()
			capData.mailFrom = strings.TrimSpace(line[len("MAIL FROM:"):])
			capData.mu.Unlock()
			_, _ = conn.Write([]byte("250 OK\r\n"))
		case strings.HasPrefix(upper, "RCPT TO:"):
			capData.mu.Lock()
			capData.rcptTo = append(capData.rcptTo, strings.TrimSpace(line[len("RCPT TO:"):]))
			capData.mu.Unlock()
			_, _ = conn.Write([]byte("250 OK\r\n"))
		case upper == "DATA":
			inData = true
			_, _ = conn.Write([]byte("354 End data with <CR><LF>.<CR><LF>\r\n"))
		case upper == "QUIT":
			_, _ = conn.Write([]byte("221 Bye\r\n"))
			return
		default:
			_, _ = conn.Write([]byte("250 OK\r\n"))
		}
	}
}

func TestSMTPMailer_SendPasswordReset(t *testing.T) {
	host, port, capData := startMockSMTPServer(t)
	m := mailer.NewSMTPMailer(mailer.SMTPConfig{
		Host: host,
		Port: port,
		From: "no-reply@urlshortener.local",
	})

	resetURL := "http://localhost:8088/reset-password?token=abc-123"
	if err := m.SendPasswordReset(context.Background(), "alice@example.com", resetURL, 15*time.Minute); err != nil {
		t.Fatalf("SendPasswordReset failed: %v", err)
	}

	capData.mu.Lock()
	defer capData.mu.Unlock()
	if !strings.Contains(capData.mailFrom, "no-reply@urlshortener.local") {
		t.Fatalf("unexpected MAIL FROM: %q", capData.mailFrom)
	}
	if len(capData.rcptTo) != 1 || !strings.Contains(capData.rcptTo[0], "alice@example.com") {
		t.Fatalf("unexpected RCPT TO: %v", capData.rcptTo)
	}
	if !strings.Contains(capData.data, resetURL) {
		t.Fatalf("expected email body to contain resetURL %q", resetURL)
	}
	if !strings.Contains(capData.data, "15 minutes") {
		t.Fatalf("expected email body to mention 15 minutes expiry")
	}
}

func TestSMTPMailer_RejectsCRLFInjection(t *testing.T) {
	m := mailer.NewSMTPMailer(mailer.SMTPConfig{
		Host: "127.0.0.1",
		Port: 1025,
		From: "no-reply@urlshortener.local",
	})

	if err := m.SendPasswordReset(context.Background(), "alice@example.com\r\nBcc: evil@example.com", "http://localhost:8088/reset-password?token=x", 15*time.Minute); err == nil {
		t.Fatal("expected CRLF in recipient email to be rejected")
	}
	if err := m.SendEmailVerification(context.Background(), "alice@example.com\r\nBcc: evil@example.com", "http://localhost:8088/verify-email?token=x", 60*time.Minute); err == nil {
		t.Fatal("expected CRLF in recipient email to be rejected for verification")
	}
}

func TestSMTPMailer_SendEmailVerification(t *testing.T) {
	host, port, capData := startMockSMTPServer(t)
	m := mailer.NewSMTPMailer(mailer.SMTPConfig{
		Host: host,
		Port: port,
		From: "no-reply@urlshortener.local",
	})

	verifyURL := "http://localhost:8088/verify-email?token=verify-123"
	if err := m.SendEmailVerification(context.Background(), "bob@example.com", verifyURL, 60*time.Minute); err != nil {
		t.Fatalf("SendEmailVerification failed: %v", err)
	}

	capData.mu.Lock()
	defer capData.mu.Unlock()
	if len(capData.rcptTo) != 1 || !strings.Contains(capData.rcptTo[0], "bob@example.com") {
		t.Fatalf("unexpected RCPT TO: %v", capData.rcptTo)
	}
	if !strings.Contains(capData.data, verifyURL) {
		t.Fatalf("expected email body to contain verifyURL %q", verifyURL)
	}
	if !strings.Contains(capData.data, "60 minutes") {
		t.Fatalf("expected email body to mention 60 minutes expiry")
	}
}
