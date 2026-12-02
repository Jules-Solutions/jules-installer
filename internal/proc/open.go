package proc

import (
	"errors"
	"net/url"
)

// ErrNotHTTPS: only an https address is opened in her browser. Anything
// else (a file path, file:, javascript:) could start a program instead.
var ErrNotHTTPS = errors.New("proc: only an https address is opened in the browser")

// OpenURL opens an https address in her default browser.
func OpenURL(raw string) error { return openWith(raw, systemOpen) }

func openWith(raw string, open func(string) error) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ErrNotHTTPS
	}
	return open(raw)
}
