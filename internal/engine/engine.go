// Package engine writes the embedded Windows engine (the root package engine) to disk and checks it there.
//
// A Manifest is the sha256 of every engine file. Extract writes the files into a directory and verifies each one
// after writing; Verify checks a directory against a Manifest before anything runs from it. The user-scope copy lives
// in %LOCALAPPDATA%\JulesSolutions\installer\engine\<version>\ (guided-installer contracts.md, section 1).
package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	files "github.com/Jules-Solutions/jules-installer/engine"
)

// Manifest maps each engine file's slash-separated path relative to the engine root (for example
// "steps/00-Preflight.ps1") to the hex sha256 of its bytes.
type Manifest map[string]string

// Embedded returns the engine compiled into this binary and its Manifest.
func Embedded() (fs.FS, Manifest, error) {
	sub, err := fs.Sub(files.FS, files.Root)
	if err != nil {
		return nil, nil, fmt.Errorf("engine: open embedded root %q: %w", files.Root, err)
	}
	m, err := Load(sub)
	if err != nil {
		return nil, nil, err
	}
	return sub, m, nil
}

// Load hashes every regular file of fsys.
func Load(fsys fs.FS) (Manifest, error) {
	m := Manifest{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		m[p] = hashOf(b)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engine: hash files: %w", err)
	}
	if len(m) == 0 {
		return nil, errors.New("engine: no files")
	}
	return m, nil
}

// Paths returns the manifest's paths, sorted.
func (m Manifest) Paths() []string {
	ps := make([]string, 0, len(m))
	for p := range m {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return ps
}

// Digest is one sha256 over every path and its hash, in path order: two manifests have the same Digest exactly
// when they list the same files with the same bytes.
func (m Manifest) Digest() string {
	var buf bytes.Buffer
	for _, p := range m.Paths() {
		fmt.Fprintf(&buf, "%s %s\n", m[p], p)
	}
	return hashOf(buf.Bytes())
}

// VersionDir is the name of the engine's directory for a build: the release version, or for a development build
// ("dev", the default of pkg/version) "dev-" plus the first 12 hex digits of the Digest, so a changed development
// build never reuses another build's files.
func VersionDir(version string, m Manifest) (string, error) {
	v := strings.TrimSpace(version)
	if v == "" || v == "dev" {
		return "dev-" + m.Digest()[:12], nil
	}
	if !filepath.IsLocal(v) || strings.ContainsAny(v, `/\:`) {
		return "", fmt.Errorf("engine: version %q is not a plain directory name", version)
	}
	return v, nil
}

// UserDir is the user-scope engine directory: %LOCALAPPDATA%\JulesSolutions\installer\engine\<VersionDir>.
func UserDir(version string, m Manifest) (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("engine: LOCALAPPDATA is not set")
	}
	v, err := VersionDir(version, m)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "JulesSolutions", "installer", "engine", v), nil
}

// Result says what Extract did.
type Result struct {
	Dir     string // where the engine is
	Written int    // files written now
	Kept    int    // files already there with the right bytes
}

// writeFile writes one file; a variable so a test can make a write go wrong.
var writeFile = os.WriteFile

// Extract writes every file of m from fsys into dir. A file already there with the manifest's hash is kept; any
// other is written, then read back and checked against the manifest. It returns an error, and leaves the files
// written so far, when a file cannot be written or does not read back as the manifest says.
func Extract(fsys fs.FS, m Manifest, dir string) (Result, error) {
	res := Result{Dir: dir}
	for _, p := range m.Paths() {
		target, err := targetPath(dir, p)
		if err != nil {
			return res, err
		}
		if sum, err := hashFile(target); err == nil && sum == m[p] {
			res.Kept++
			continue
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return res, fmt.Errorf("engine: read embedded %s: %w", p, err)
		}
		if hashOf(b) != m[p] {
			return res, fmt.Errorf("engine: embedded %s does not match the manifest", p)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return res, fmt.Errorf("engine: create directory for %s: %w", p, err)
		}
		if err := writeFile(target, b, 0o644); err != nil {
			return res, fmt.Errorf("engine: write %s: %w", target, err)
		}
		sum, err := hashFile(target)
		if err != nil {
			return res, fmt.Errorf("engine: read back %s: %w", target, err)
		}
		if sum != m[p] {
			return res, fmt.Errorf("engine: %s reads back as sha256 %s, the manifest says %s", target, sum, m[p])
		}
		res.Written++
	}
	return res, nil
}

// Verify checks that dir holds every file of m with the manifest's bytes. The error names each file that is missing
// or differs.
func Verify(m Manifest, dir string) error {
	var bad []string
	for _, p := range m.Paths() {
		target, err := targetPath(dir, p)
		if err != nil {
			return err
		}
		sum, err := hashFile(target)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			bad = append(bad, p+" (missing)")
		case err != nil:
			bad = append(bad, p+" (unreadable: "+err.Error()+")")
		case sum != m[p]:
			bad = append(bad, p+" (differs)")
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("engine: %s does not match the manifest: %s", dir, strings.Join(bad, ", "))
	}
	return nil
}

// targetPath joins a manifest path onto dir and refuses one that would leave dir.
func targetPath(dir, p string) (string, error) {
	if !fs.ValidPath(p) || path.IsAbs(p) || !filepath.IsLocal(filepath.FromSlash(p)) {
		return "", fmt.Errorf("engine: manifest path %q leaves the engine directory", p)
	}
	return filepath.Join(dir, filepath.FromSlash(p)), nil
}

func hashFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return hashOf(b), nil
}

func hashOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
