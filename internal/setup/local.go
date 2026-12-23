// Package setup — local.go installs jules-local, the platform's local runtime.
//
// jules-local gives the `jules` command and the MCP stdio server jules-local-mcp. It comes from jules-api, the same
// logged-in download the guided installer uses (engine/windows/steps/45-Install-JulesLocal.ps1): one zip with the
// wheel, constraints.txt (every dependency pinned) and manifest.json. The zip's sha256 is checked against the
// response header and each file against the manifest before anything is installed; then
//
//	uv tool install <wheel> --constraints constraints.txt --python <the manifest's>
//
// installs it for the current user. uv fetches the Python it needs, and is itself installed when it is missing.
package setup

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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/audit"
	"github.com/Jules-Solutions/jules-installer/internal/config"
	"github.com/Jules-Solutions/jules-installer/internal/nofollow"
	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/pkg/version"
)

// julesLocalURL is the one address the API key is sent to for the download. It is a constant on purpose: the api_url
// in config.toml does not move it, and the client follows no redirect (internal/nofollow).
const julesLocalURL = config.APIURL + "/api/vault/jules-local"

const (
	downloadTimeout = 10 * time.Minute
	installTimeout  = 20 * time.Minute
	checkTimeout    = 60 * time.Second

	maxWheelSet  = 64 << 20  // the zip; 0.2.0 is 1.1 MB
	maxWheelFile = 128 << 20 // one unpacked file
)

// LocalInstall is an installed jules-local.
type LocalInstall struct {
	Version    string // as `jules --version` reports it, e.g. "0.2.0"
	MCPCommand string // jules-local-mcp with its full path
	// Note is something the user should know although the install worked (the PATH was not extended).
	Note string
}

// InstallJulesLocal downloads, checks and installs jules-local with the user's API key. When the served version is
// installed already it changes nothing.
func InstallJulesLocal(apiKey string) (LocalInstall, error) {
	return newLocalInstaller().install(context.Background(), apiKey)
}

// JulesLocalMCPCommand is the program of jules-local's MCP server: its full path when it is installed (true), else
// its bare name.
func JulesLocalMCPCommand() (string, bool) {
	in := newLocalInstaller()
	uv, err := in.findUV()
	if err == nil {
		if bin, err := in.toolBin(context.Background(), uv); err == nil {
			if p := filepath.Join(bin, exeName(mcpProgram)); isFile(p) {
				return p, true
			}
		}
	}
	if p, err := proc.LookPath(mcpProgram); err == nil {
		return p, true
	}
	return mcpProgram, false
}

const mcpProgram = "jules-local-mcp"

const closeAndRetry = "Close Claude Code and run the installer again"

// localInstaller holds what a test replaces: the address, the runner of uv and jules, and how uv is found.
type localInstaller struct {
	url       string
	http      *http.Client
	run       proc.Runner
	findUV    func() (string, error)
	installUV func() error
	running   func(dirs ...string) []string
}

func newLocalInstaller() *localInstaller {
	return &localInstaller{url: julesLocalURL, run: proc.Exec{}, findUV: findUV, installUV: audit.InstallUV, running: programsRunningIn}
}

func (in *localInstaller) install(ctx context.Context, apiKey string) (LocalInstall, error) {
	dir, err := os.MkdirTemp("", "jules-local-")
	if err != nil {
		return LocalInstall{}, fmt.Errorf("temporary folder: %w", err)
	}
	defer os.RemoveAll(dir)
	set, err := in.fetch(ctx, apiKey, dir)
	if err != nil {
		return LocalInstall{}, err
	}

	uv, err := in.findUV()
	if err != nil {
		if err := in.installUV(); err != nil {
			return LocalInstall{}, fmt.Errorf("uv is missing and its installer failed: %w", err)
		}
		if uv, err = in.findUV(); err != nil {
			return LocalInstall{}, fmt.Errorf("uv was installed but is not found: %w", err)
		}
	}
	bin, err := in.toolBin(ctx, uv)
	if err != nil {
		return LocalInstall{}, err
	}
	tools, err := in.uvDir(ctx, uv)
	if err != nil {
		return LocalInstall{}, err
	}
	got := LocalInstall{Version: set.Version, MCPCommand: filepath.Join(bin, exeName(mcpProgram))}
	if in.version(ctx, bin) == set.Version && isFile(got.MCPCommand) {
		return got, nil
	}

	// Windows does not replace a running program, and uv finds out only after it has emptied the old install: `jules`
	// is then gone (measured with uv 0.11.24). Every open Claude Code session with the local tools runs one.
	old := []string{filepath.Join(tools, "jules-local")}
	for _, p := range []string{"jules", "js", "jules-local", mcpProgram} {
		old = append(old, filepath.Join(bin, exeName(p)))
	}
	if names := in.running(old...); len(names) > 0 {
		slices.Sort(names)
		return LocalInstall{}, fmt.Errorf("the installed jules-local is running (%s), so it was not updated and still works. %s",
			strings.Join(slices.Compact(names), ", "), closeAndRetry)
	}

	// No --force: a `jules` in uv's folder that uv did not put there is someone's own program, and uv says so.
	ictx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	// --quiet: what stays on stderr is the reason, not the list of the packages it unpacked before.
	if _, err := in.run.Run(ictx, uv, []string{"tool", "install", "--quiet", set.wheel, "--constraints", set.constraints, "--python", set.Python}, nil); err != nil {
		if in.version(ctx, bin) == "" && isDir(old[0]) {
			// It was started after the look above.
			return LocalInstall{}, fmt.Errorf("uv tool install: %w. %s", err, closeAndRetry)
		}
		return LocalInstall{}, fmt.Errorf("uv tool install: %w", err)
	}
	if v := in.version(ctx, bin); v != set.Version {
		return LocalInstall{}, fmt.Errorf("uv installed jules-local %s, but `jules --version` in %s answers %q", set.Version, bin, v)
	}
	if !isFile(got.MCPCommand) {
		return LocalInstall{}, fmt.Errorf("uv installed jules-local, but %s is missing", got.MCPCommand)
	}
	// The `jules` command in new terminals. The MCP entry has the full path and does not need it.
	pctx, cancel2 := context.WithTimeout(ctx, checkTimeout)
	defer cancel2()
	if _, err := in.run.Run(pctx, uv, []string{"tool", "update-shell"}, nil); err != nil {
		got.Note = fmt.Sprintf("%s could not be added to the PATH: %v", bin, err)
	}
	return got, nil
}

// wheelSet is the unpacked, checked download.
type wheelSet struct {
	manifest
	wheel, constraints string // full paths
}

// manifest is manifest.json, written by jules-local's release.
type manifest struct {
	Package           string `json:"package"`
	Version           string `json:"version"`
	Wheel             string `json:"wheel"`
	WheelSha256       string `json:"wheelSha256"`
	Constraints       string `json:"constraints"`
	ConstraintsSha256 string `json:"constraintsSha256"`
	Python            string `json:"python"`
}

var (
	sha256Hex     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	pythonVersion = regexp.MustCompile(`^3\.\d{1,2}(\.\d{1,2})?$`)
	plainVersion  = regexp.MustCompile(`^\d+(\.\d+)*([a-z.+-][0-9A-Za-z.+-]*)?$`)
)

// fetch downloads the wheel set into dir. Nothing is unpacked before the zip matches the header's sha256, and nothing
// is returned before the wheel and the constraints match the manifest.
func (in *localInstaller) fetch(ctx context.Context, apiKey, dir string) (*wheelSet, error) {
	data, err := in.download(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("jules-local download is not a zip: %w", err)
	}
	sums := map[string]string{}
	for _, f := range zr.File {
		if !plainName(f.Name) || !f.Mode().IsRegular() || sums[f.Name] != "" {
			return nil, fmt.Errorf("jules-local download holds an unexpected entry %q; nothing installed", f.Name)
		}
		if sums[f.Name], err = unpack(f, filepath.Join(dir, f.Name)); err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", f.Name, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, errors.New("jules-local download holds no manifest.json; nothing installed")
	}
	var m manifest
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &m); err != nil {
		return nil, fmt.Errorf("jules-local manifest.json: %w", err)
	}
	// These values become arguments of uv: each has the one shape it may have.
	if m.Package != "jules-local" || !plainVersion.MatchString(m.Version) || !pythonVersion.MatchString(m.Python) ||
		!plainName(m.Wheel) || !strings.HasSuffix(m.Wheel, ".whl") || !plainName(m.Constraints) {
		return nil, errors.New("jules-local manifest.json is not one of a wheel set; nothing installed")
	}
	for _, f := range []struct{ name, want string }{{m.Wheel, m.WheelSha256}, {m.Constraints, m.ConstraintsSha256}} {
		if want := strings.ToLower(f.want); !sha256Hex.MatchString(want) || sums[f.name] != want {
			return nil, fmt.Errorf("%s does not match the manifest's sha256; nothing installed", f.name)
		}
	}
	return &wheelSet{manifest: m, wheel: filepath.Join(dir, m.Wheel), constraints: filepath.Join(dir, m.Constraints)}, nil
}

// download fetches the zip with the API key and checks it against the X-Sha256 header.
func (in *localInstaller) download(ctx context.Context, apiKey string) ([]byte, error) {
	if apiKey == "" {
		return nil, errors.New("no API key for the jules-local download")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", apiKey)
	req.Header.Set("Accept", "application/zip")
	req.Header.Set("User-Agent", "jules-installer/"+version.Version)
	resp, err := nofollow.Client(in.http, downloadTimeout).Do(req)
	if err != nil {
		return nil, fmt.Errorf("jules-local download: %w", nofollow.WithoutURL(err))
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("jules-local download: the platform refused the API key (HTTP %d). Sign in again to get a new one", resp.StatusCode)
	default:
		return nil, fmt.Errorf("jules-local download: HTTP %d", resp.StatusCode)
	}
	want := strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Sha256")))
	if !sha256Hex.MatchString(want) {
		return nil, errors.New("jules-local download: the answer carries no sha256; nothing installed")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxWheelSet+1))
	if err != nil {
		return nil, fmt.Errorf("jules-local download: %w", err)
	}
	if len(data) > maxWheelSet {
		return nil, fmt.Errorf("jules-local download is larger than %d MB; nothing installed", maxWheelSet>>20)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		return nil, errors.New("jules-local download does not match its sha256; nothing installed")
	}
	return data, nil
}

// unpack writes one zip entry to path and returns its sha256.
func unpack(f *zip.File, path string) (string, error) {
	r, err := f.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	w, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, maxWheelFile+1))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxWheelFile {
		err = errors.New("too large")
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// plainName: a file name and nothing else, on every OS, whichever OS this runs on. A leading dash would be a flag.
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, `/\:`)
}

// toolBin is the folder uv puts the programs of its tools in.
func (in *localInstaller) toolBin(ctx context.Context, uv string) (string, error) {
	return in.uvDir(ctx, uv, "--bin")
}

// uvDir is what `uv tool dir` answers: the folder of the tools' environments, or with --bin that of their programs.
func (in *localInstaller) uvDir(ctx context.Context, uv string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	out, err := in.run.Run(cctx, uv, append([]string{"tool", "dir"}, args...), nil)
	if err != nil {
		return "", fmt.Errorf("uv tool dir: %w", err)
	}
	dir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("uv tool dir answers %q, not a folder", dir)
	}
	return dir, nil
}

// version is what `jules --version` in bin answers ("jules-local 0.2.0"), or "" when it is not installed there or
// does not answer. The program jules-local itself has no --version.
func (in *localInstaller) version(ctx context.Context, bin string) string {
	jules := filepath.Join(bin, exeName("jules"))
	if !isFile(jules) {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	out, err := in.run.Run(cctx, jules, []string{"--version"}, nil)
	if err != nil {
		return ""
	}
	name, v, ok := strings.Cut(strings.TrimSpace(string(out)), " ")
	if !ok || name != "jules-local" {
		return ""
	}
	return strings.TrimSpace(v)
}

// findUV looks for uv in the PATH as it is now, then where uv's own installer puts it: the PATH of this process, and
// of the terminal that started it, is older than a uv installed a minute ago.
func findUV() (string, error) {
	if p, err := proc.LookPath("uv"); err == nil {
		return p, nil
	}
	dirs := []string{os.Getenv("UV_INSTALL_DIR"), os.Getenv("XDG_BIN_HOME")}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	for _, d := range dirs {
		if p := filepath.Join(d, exeName("uv")); filepath.IsAbs(d) && isFile(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("uv: %w", exec.ErrNotFound)
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}
