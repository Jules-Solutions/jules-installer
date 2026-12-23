package support

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
)

// PublicKeyED25519 is Jules's dedicated support key (t33): the base64 blob of an ssh-ed25519 public key, as it stands
// in an authorized_keys line between the type and the comment. The release build sets it, from .goreleaser.yaml:
//
//	go build -ldflags "-X github.com/Jules-Solutions/jules-installer/internal/support.PublicKeyED25519=<blob>"
//
// It is never a plan argument, a download or a profile value (support-gate.md, Machine setup 3), so a forged plan
// cannot plant another key. A build without it carries no key and sets up no support (ErrNoSupportKey).
var PublicKeyED25519 = ""

// KeyComment ends the key line in jules_support_authorized_keys.
const KeyComment = "jules-fernwartung"

// ErrNoSupportKey: this build was made without Jules's support key (t33), so support is not set up.
var ErrNoSupportKey = errors.New("this build of the installer carries no support key (t33): support is not set up, nothing was changed")

// Available reports whether this build can set up support: it carries a valid support key. The user phase asks it
// before offering support on page 4.
func Available() error {
	_, err := KeyLine(PublicKeyED25519)
	return err
}

// KeyLine is the authorized_keys line for blob: "ssh-ed25519 <blob> jules-fernwartung". The blob must decode to an
// ssh-ed25519 public key in the SSH wire format (RFC 8709 section 4): the string "ssh-ed25519", then the 32-byte key,
// nothing else.
func KeyLine(blob string) (string, error) {
	if blob == "" {
		return "", ErrNoSupportKey
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(blob)
	if err != nil {
		return "", fmt.Errorf("the support key is not base64: %w", err)
	}
	r := bytes.NewReader(raw)
	typ, err := wireString(r)
	if err != nil || string(typ) != "ssh-ed25519" {
		return "", fmt.Errorf("the support key is not an ssh-ed25519 key")
	}
	key, err := wireString(r)
	if err != nil || len(key) != 32 {
		return "", fmt.Errorf("the support key's ed25519 part is not 32 bytes")
	}
	if r.Len() != 0 {
		return "", fmt.Errorf("the support key has %d bytes after the key", r.Len())
	}
	return "ssh-ed25519 " + blob + " " + KeyComment, nil
}

// wireString reads one SSH wire string: a big-endian uint32 length, then that many bytes.
func wireString(r *bytes.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, err
	}
	if int64(n) > int64(r.Len()) {
		return nil, errors.New("short")
	}
	b := make([]byte, n)
	_, err := r.Read(b)
	return b, err
}
