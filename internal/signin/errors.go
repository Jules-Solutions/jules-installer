package signin

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// The answers of contracts section 4, as sentinels for errors.Is. The page
// maps them to its texts (anmelden.nicht_freigegeben, abgelaufen, zu_viele,
// schluessel_fehler); this package holds no text she sees.
var (
	// ErrInvalidRequest: a malformed body, code or verifier (the code is not burned).
	ErrInvalidRequest = errors.New("invalid_request")
	// ErrInvalidGrant: an unknown, used or expired code, or a wrong verifier (the code is burned).
	ErrInvalidGrant = errors.New("invalid_grant")
	// ErrAccessDenied: her account is not approved, or banned; also her "no" in the browser.
	ErrAccessDenied = errors.New("access_denied")
	// ErrUnavailable: key creation is switched off (DEFCON).
	ErrUnavailable = errors.New("temporarily_unavailable")
	// ErrSlowDown: rate limited; Error.RetryAfter says how long to wait.
	ErrSlowDown = errors.New("slow_down")
	// ErrNotInstallerKey: revoke refused a key the installer's exchange did not mint.
	ErrNotInstallerKey = errors.New("not an installer key")
)

var byCode = map[string]error{
	"invalid_request":         ErrInvalidRequest,
	"invalid_grant":           ErrInvalidGrant,
	"access_denied":           ErrAccessDenied,
	"temporarily_unavailable": ErrUnavailable,
	"slow_down":               ErrSlowDown,
}

// Error is one refused call: the HTTP status, jules-auth's error code and
// description (for the log, never for her), and Retry-After on 429.
type Error struct {
	Op          string // "token" or "revoke"
	Status      int
	Code        string
	Description string
	RetryAfter  time.Duration
	sentinel    error
}

func (e *Error) Error() string {
	s := fmt.Sprintf("signin: %s: HTTP %d", e.Op, e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Description != "" {
		s += ": " + e.Description
	}
	if e.RetryAfter > 0 {
		s += fmt.Sprintf(" (retry after %s)", e.RetryAfter)
	}
	return s
}

// Unwrap gives the sentinel of the error code, so errors.Is works.
func (e *Error) Unwrap() error { return e.sentinel }

// RetryAfter returns how long a slow_down asks to wait (0 when err is not one).
func RetryAfter(err error) time.Duration {
	var e *Error
	if errors.As(err, &e) {
		return e.RetryAfter
	}
	return 0
}

func newError(op string, resp *http.Response, code, desc string) *Error {
	e := &Error{Op: op, Status: resp.StatusCode, Code: code, Description: desc, sentinel: byCode[code]}
	if e.sentinel == nil {
		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			e.sentinel = ErrSlowDown
		case http.StatusServiceUnavailable:
			e.sentinel = ErrUnavailable
		}
	}
	if s := resp.Header.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			e.RetryAfter = time.Duration(n) * time.Second
		}
	}
	return e
}
