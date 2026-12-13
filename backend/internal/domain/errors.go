package domain

import "errors"

var (
	ErrAliasTaken              = errors.New("alias already taken")
	ErrLinkNotFound            = errors.New("link not found")
	ErrLinkExpired             = errors.New("link expired")
	ErrEmailTaken              = errors.New("email already registered")
	ErrEmailNotVerified        = errors.New("email not verified")
	ErrUserNotFound            = errors.New("user not found")
	ErrInvalidCredentials      = errors.New("invalid credentials")
	ErrInvalidToken            = errors.New("invalid or expired token")
	ErrServiceBusy             = errors.New("service busy")
	ErrSessionStoreUnavailable = errors.New("session store unavailable")
	ErrEmailSendFailed         = errors.New("failed to send email")
)
