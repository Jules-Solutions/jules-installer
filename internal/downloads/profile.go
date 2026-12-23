// Package downloads fetches what the platform serves to a signed-in client
// (contracts section 3): her profile bundle. Before her consent nothing of it
// is written to disk; the bundle is held in memory and checked there.
package downloads

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// The answers of GET /api/vault/profile the page waits on (his MVZSA2: she
// registers during the call, he approves her, then links her profile).
var (
	// ErrNotApproved: 403 not_approved, her account is not approved yet.
	ErrNotApproved = errors.New("downloads: the account is not approved yet")
	// ErrNoProfileLinked: 404 no_profile_linked, no profile is linked to her account yet.
	ErrNoProfileLinked = errors.New("downloads: no profile is linked to the account yet")
	// ErrKeyRejected: 401, the key is not accepted.
	ErrKeyRejected = errors.New("downloads: the key was not accepted")
)

// MaxBundle bounds a profile bundle read into memory.
const MaxBundle = 64 << 20

// maxProfileJSON bounds profile.json inside the bundle.
const maxProfileJSON = 1 << 20

// Client reads from jules-api.
type Client struct {
	APIURL string // https://api.jules.solutions
	// HTTP nil: a client with a 60 s timeout. Either way the request, which
	// carries her key, goes through a copy that never follows a redirect
	// (internal/nofollow).
	HTTP      *http.Client
	UserAgent string
}

// Bundle is her profile bundle, in memory.
type Bundle struct {
	Zip      []byte // the bytes served, checked against Sha256
	Sha256   string // hex, from X-Sha256 and recomputed
	Version  string // X-Jules-Version
	FileName string // from Content-Disposition
	Profile  *profile.Profile
}

func (c *Client) httpClient() *http.Client { return nofollow.Client(c.HTTP, 60*time.Second) }

// Profile fetches her own linked profile bundle with her key.
func (c *Client) Profile(ctx context.Context, key *secret.Secret) (*Bundle, error) {
	if key.Empty() {
		return nil, ErrKeyRejected
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.APIURL, "/")+"/api/vault/profile", nil)
	if err != nil {
		return nil, err
	}
	// net/http takes header values as strings: one copy of the key, for this request.
	req.Header.Set("X-API-Key", string(key.Bytes()))
	req.Header.Set("Accept", "application/zip, application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("downloads: profile: %w", nofollow.WithoutURL(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBundle+1))
	if err != nil {
		return nil, fmt.Errorf("downloads: profile: reading the answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, refused(resp.StatusCode, body)
	}
	if len(body) > MaxBundle {
		return nil, fmt.Errorf("downloads: profile: the bundle is larger than %d bytes", MaxBundle)
	}
	sum := sha256.Sum256(body)
	got := hex.EncodeToString(sum[:])
	want := strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Sha256")))
	if want == "" {
		return nil, errors.New("downloads: profile: the answer has no X-Sha256")
	}
	if want != got {
		return nil, fmt.Errorf("downloads: profile: sha256 %s, X-Sha256 says %s", got, want)
	}
	p, err := readProfile(body)
	if err != nil {
		return nil, err
	}
	return &Bundle{
		Zip:      body,
		Sha256:   got,
		Version:  resp.Header.Get("X-Jules-Version"),
		FileName: fileName(resp.Header.Get("Content-Disposition")),
		Profile:  p,
	}, nil
}

// refused maps an error answer. jules-api answers {"error": code} or FastAPI's
// {"detail": code} or {"detail": {"error": code}}; a 404 without the code is
// not "no profile linked" (a missing route must not look like a wait).
func refused(status int, body []byte) error {
	code := errorCode(body)
	switch {
	case status == http.StatusUnauthorized:
		return ErrKeyRejected
	case status == http.StatusForbidden && code == "not_approved":
		return ErrNotApproved
	case status == http.StatusNotFound && code == "no_profile_linked":
		return ErrNoProfileLinked
	}
	if code != "" {
		return fmt.Errorf("downloads: profile: HTTP %d %s", status, code)
	}
	return fmt.Errorf("downloads: profile: HTTP %d", status)
}

func errorCode(body []byte) string {
	var e struct {
		Error  string          `json:"error"`
		Detail json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	if e.Error != "" {
		return e.Error
	}
	var s string
	if json.Unmarshal(e.Detail, &s) == nil {
		return s
	}
	var d struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(e.Detail, &d) == nil {
		return d.Error
	}
	return ""
}

// readProfile checks the zip to contracts section 3 (files only, forward
// slashes, no parent or absolute paths, no two names equal but for case) and
// parses profile.json at its root.
func readProfile(b []byte) (*profile.Profile, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, fmt.Errorf("downloads: profile: not a zip: %w", err)
	}
	seen := map[string]bool{}
	var pj *zip.File
	for _, f := range zr.File {
		n := f.Name
		if strings.HasSuffix(n, "/") || f.FileInfo().IsDir() {
			return nil, fmt.Errorf("downloads: profile: directory entry %q", n)
		}
		if err := CheckMemberName(n); err != nil {
			return nil, fmt.Errorf("downloads: profile: %w", err)
		}
		switch {
		case f.Mode()&^0o777 != 0:
			return nil, fmt.Errorf("downloads: profile: %q is not a plain file", n)
		case f.Method != zip.Store && f.Method != zip.Deflate:
			return nil, fmt.Errorf("downloads: profile: %q uses compression method %d", n, f.Method)
		}
		low := strings.ToLower(n)
		if seen[low] {
			return nil, fmt.Errorf("downloads: profile: two entries named %q", n)
		}
		seen[low] = true
		if n == "profile.json" {
			pj = f
		}
	}
	if pj == nil {
		return nil, errors.New("downloads: profile: no profile.json at the root")
	}
	rc, err := pj.Open()
	if err != nil {
		return nil, fmt.Errorf("downloads: profile: %w", err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxProfileJSON+1))
	if err != nil {
		return nil, fmt.Errorf("downloads: profile: %w", err)
	}
	if len(data) > maxProfileJSON {
		return nil, errors.New("downloads: profile: profile.json is too large")
	}
	return profile.Parse(data)
}

// CheckMemberName refuses a bundle member's name that could leave the folder
// it is unpacked into, or that Windows would write somewhere other than it
// reads: the rule for reading the bundle here and for unpacking it after her
// consent (t26), so both refuse the same names (#12 review, finding 15).
//
// A name is relative, with forward slashes only, already clean, and every
// segment is a plain Windows file name:
//   - valid UTF-8: Windows would write another name for any other byte;
//   - no backslash, no leading slash, no "." or ".." segment (path.Clean);
//   - no colon: a drive letter ("C:/x", "C:x") or an alternate data stream
//     ("a:b" writes the stream b of the file a);
//   - none of <>"|?* and no control character, which Windows refuses or
//     treats as wildcards;
//   - no segment ending in a dot or a space, which Windows strips, so the
//     file written is not the file named;
//   - no reserved device name (CON, NUL, COM1 and so on, with or without an
//     extension), which opens the device instead of a file.
func CheckMemberName(n string) error {
	switch {
	case n == "":
		return errors.New("an empty member name")
	case !utf8.ValidString(n):
		return fmt.Errorf("%q is not UTF-8", n)
	case strings.Contains(n, `\`):
		return fmt.Errorf("backslash in %q", n)
	case strings.HasPrefix(n, "/") || path.Clean(n) != n || n == ".." || strings.HasPrefix(n, "../"):
		return fmt.Errorf("unsafe path %q", n)
	case strings.ContainsRune(n, ':'):
		return fmt.Errorf("colon in %q (a drive or an alternate data stream)", n)
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>"|?*`, r) {
			return fmt.Errorf("character %q is not allowed in a Windows file name (%q)", r, n)
		}
	}
	for _, seg := range strings.Split(n, "/") {
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return fmt.Errorf("segment %q of %q ends in a dot or a space", seg, n)
		}
		if reservedName(seg) {
			return fmt.Errorf("segment %q of %q is a Windows device name", seg, n)
		}
	}
	return nil
}

// reservedName reports whether seg names a Windows device: CON, PRN, AUX,
// NUL, COM0 to COM9 and LPT0 to LPT9 (with the superscript digits), alone or
// before an extension, in any case.
func reservedName(seg string) bool {
	base, _, _ := strings.Cut(seg, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(base) >= 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		switch strings.TrimPrefix(strings.TrimPrefix(base, "COM"), "LPT") {
		case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
			return true
		}
	}
	return false
}

// fileName takes the filename from a Content-Disposition header, base name only.
func fileName(cd string) string {
	_, rest, ok := strings.Cut(cd, "filename=")
	if !ok {
		return ""
	}
	rest = strings.Trim(strings.TrimSpace(strings.SplitN(rest, ";", 2)[0]), `"`)
	return path.Base(strings.ReplaceAll(rest, `\`, "/"))
}
