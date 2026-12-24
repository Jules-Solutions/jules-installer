// Package auth — browser.go implements the browser sign-in: a one-time code with PKCE (internal/signin). The browser
// brings back only the code; this program fetches the key itself, so the key is never in an address.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/signin"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

// browserTimeout is how long the installer waits for the sign-in in the browser. A new PC shows Edge's own welcome
// pages first, and a new user makes an account.
const browserTimeout = 10 * time.Minute

// ErrNotApproved: the account is not approved yet, or the sign-in was declined in the browser. The screen offers to try
// again later.
var ErrNotApproved = errors.New("Your account is not approved yet. Try again once Jules.Solutions has approved it")

// browserFlow opens the sign-in page, waits on 127.0.0.1 for the browser to bring back the one-time code, and
// exchanges the code and its verifier for the key.
//
// authURL is the base URL of the auth service (e.g. https://auth.jules.solutions).
func browserFlow(authURL string) (string, error) {
	c := &signin.Client{AuthURL: authURL, UserAgent: "jules-installer/" + version.Version, Page: browserPage}
	f, err := c.Begin()
	if err != nil {
		return "", fmt.Errorf("The sign-in could not start on this PC (%w)", err)
	}
	defer f.Close()

	if err := OpenURL(f.URL); err != nil {
		return "", fmt.Errorf("The browser could not be opened (%w)", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), browserTimeout)
	defer cancel()
	code, err := f.Wait(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("The sign-in in the browser was not finished within %d minutes. If your account waits for approval, try again later", int(browserTimeout.Minutes()))
	}
	if err != nil {
		return "", plain(err)
	}

	key, _, err := c.Exchange(context.Background(), f, code)
	if err != nil {
		return "", plain(err)
	}
	defer key.Wipe()
	return string(key.Bytes()), nil
}

// plain turns a refused sign-in into one sentence for the screen. It never holds the code, the verifier or the key:
// none of them is in an address, and the service's own description is left out.
func plain(err error) error {
	var netErr net.Error // not *url.Error: signin takes the address off its errors
	switch {
	case errors.Is(err, signin.ErrAccessDenied):
		return ErrNotApproved
	case errors.Is(err, signin.ErrSlowDown):
		secs := int(signin.RetryAfter(err) / time.Second)
		if secs <= 0 {
			secs = 60
		}
		return fmt.Errorf("Too many sign-in tries. Wait %d seconds and try again", secs)
	case errors.Is(err, signin.ErrUnavailable):
		return errors.New("Signing in is switched off at the moment. Try again later")
	case errors.Is(err, signin.ErrInvalidGrant), errors.Is(err, signin.ErrInvalidRequest):
		return errors.New("This sign-in has expired. Open the browser again to start a new one")
	case errors.As(err, &netErr):
		return errors.New("Jules.Solutions cannot be reached. Check your internet connection and try again")
	}
	var e *signin.Error
	if errors.As(err, &e) {
		return fmt.Errorf("Jules.Solutions could not finish the sign-in (HTTP %d). Try again in a minute", e.Status)
	}
	return errors.New("The sign-in did not work. Try again in a minute")
}

// browserPage is what the browser shows when it comes back to the installer.
func browserPage(ok bool) string {
	if ok {
		return "Done. You can close this page and go back to the installer."
	}
	return "This sign-in did not work. You can close this page and go back to the installer."
}

// OpenURL opens the sign-in page. It is a variable for the tests, which stand in for the browser.
var OpenURL = openBrowser

// openBrowser opens url in the system default browser using the appropriate
// platform-specific command.
func openBrowser(url string) error {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
		args = []string{url}
	case "windows":
		cmd = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	default: // linux and others
		cmd = "xdg-open"
		args = []string{url}
	}

	return exec.Command(cmd, args...).Start()
}
