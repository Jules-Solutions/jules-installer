// Package auth — apikey.go implements the manual API key paste flow.
package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
)

// apiKeyVerifyResponse is returned by /api/auth/api-key/verify.
type apiKeyVerifyResponse struct {
	Valid bool            `json:"valid"`
	Error json.RawMessage `json:"error"` // {"message": "...", "code": "..."}, or null
}

// reason is the service's own word for a refused key, "" when it gives none this program can read.
func (r apiKeyVerifyResponse) reason() string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(r.Error, &e) != nil {
		return ""
	}
	return e.Message
}

// apiKeyFlow validates a user-provided API key against the auth service.
//
// key must be provided by the caller (typically read from a TUI text input).
// Returns an error if the key is structurally invalid or fails server validation.
func apiKeyFlow(authURL, key string) (string, error) {
	key = strings.TrimSpace(key)

	if !strings.HasPrefix(key, "dck_") {
		return "", fmt.Errorf("API keys start with dck_, and this text does not") // never show it: it may be a password
	}

	if err := verifyAPIKey(authURL, key); err != nil {
		return "", err
	}

	return key, nil
}

// errKeyRefused: the service knows no such key, or it is disabled or expired.
var errKeyRefused = errors.New("Jules.Solutions refused this key. Copy the whole key and try again")

// verifyAPIKey sends the key to the auth service for server-side validation.
// The auth service endpoint is POST /api/auth/api-key/verify with JSON body { "key": "dck_..." }.
func verifyAPIKey(authURL, key string) error {
	url := strings.TrimRight(authURL, "/") + "/api/auth/api-key/verify"

	body := fmt.Sprintf(`{"key":%q}`, key)
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "jules-installer")

	// The body carries the key: never follow a redirect (net/http sends a body
	// again on 307 and 308, and the headers on every redirect).
	resp, err := nofollow.Client(nil, 10*time.Second).Do(req)
	if err != nil {
		return fmt.Errorf("Jules.Solutions cannot be reached. Check your internet connection (%w)", nofollow.WithoutURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return errKeyRefused
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Jules.Solutions could not check the key (HTTP %d). Try again in a minute", resp.StatusCode)
	}

	var vr apiKeyVerifyResponse
	if err := json.NewDecoder(resp.Body).Decode(&vr); err != nil {
		return fmt.Errorf("Jules.Solutions gave an answer this installer cannot read. Try again in a minute (%w)", err)
	}

	if !vr.Valid {
		if why := vr.reason(); why != "" {
			return fmt.Errorf("%w: %s", errKeyRefused, why)
		}
		return errKeyRefused
	}

	return nil
}
