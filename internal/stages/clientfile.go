package stages

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
)

// clientID is a client id the engine accepts: letters, digits, - and _ (contracts.md section 1, "-Client").
var clientID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// maxClientFile bounds her client's .psd1; a real one is a few kilobytes.
const maxClientFile = 256 << 10

// ErrNoBundle: page 3 or 4 was reached without her profile in memory (page 2 not done).
var ErrNoBundle = errors.New("stages: no profile in memory")

// clientFile writes her client profile's .psd1 from the bundle in memory to dir and returns its path: the engine's
// steps read it with -Client <path> (contracts section 1). Only that one member is taken, by its exact name
// clients/<client>.psd1; the rest of the bundle stays in memory until t26 unpacks it after her consent. It holds
// her profile's settings, never a key.
func clientFile(dir string, b *downloads.Bundle) (string, error) {
	if b == nil || b.Profile == nil {
		return "", ErrNoBundle
	}
	id := b.Profile.Client
	if !clientID.MatchString(id) {
		return "", fmt.Errorf("stages: client id %q is not letters, digits, - and _", id)
	}
	zr, err := zip.NewReader(bytes.NewReader(b.Zip), int64(len(b.Zip)))
	if err != nil {
		return "", fmt.Errorf("stages: profile bundle: %w", err)
	}
	name := "clients/" + id + ".psd1"
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", fmt.Errorf("stages: profile bundle %s: %w", name, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxClientFile+1))
		rc.Close()
		if err != nil {
			return "", fmt.Errorf("stages: profile bundle %s: %w", name, err)
		}
		if len(data) > maxClientFile {
			return "", fmt.Errorf("stages: profile bundle %s is over %d bytes", name, maxClientFile)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		p := filepath.Join(dir, id+".psd1")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return "", err
		}
		return p, nil
	}
	return "", fmt.Errorf("stages: the profile bundle has no %s", name)
}

// profileDir is where her client file goes: %LOCALAPPDATA%\JulesSolutions\installer\profile.
func profileDir(dir func() (string, error)) (string, error) {
	if dir != nil {
		return dir()
	}
	base, err := InstallerDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "profile"), nil
}
