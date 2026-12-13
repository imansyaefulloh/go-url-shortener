package domain

import "errors"

var (
	ErrAliasTaken             = errors.New("alias already taken")
	ErrLinkNotFound           = errors.New("link not found")
	ErrLinkExpired            = errors.New("link expired")
	ErrEmailTaken             = errors.New("email already registered")
	ErrServiceBusy            = errors.New("service busy")
	ErrSessionStoreUnavailable = errors.New("session store unavailable")
)
