// Package signin is page 2's platform sign-in: the code-plus-verifier handoff
// of jules-auth (contracts section 4, PKCE as in RFC 7636), and the revoke for
// a stop before her consent.
//
// The key never travels in a URL: the browser brings back a one-time code to
// a loopback listener, and the key comes in the answer to a POST of that code
// with the verifier. The key is a *secret.Secret from the first byte on.
package signin

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"regexp"
)

// verifierRE is RFC 7636's code_verifier: 43 to 128 unreserved characters
// (jules-auth answers anything else with 400 invalid_request).
var verifierRE = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// NewVerifier makes a verifier from 32 random bytes: 43 characters of
// base64url without padding.
func NewVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("signin: no randomness for the verifier: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Challenge is the S256 code_challenge of a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// newState makes the state parameter that ties the callback to this run.
func newState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("signin: no randomness for the state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
