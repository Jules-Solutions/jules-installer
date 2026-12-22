package stages

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/downloads"
	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
)

// OnDisk is her profile bundle unpacked into %LOCALAPPDATA%\JulesSolutions\installer\profile: the profile's steps
// run from it (contracts.md section 2), and a resumed run reads her profile from it, because the bundle in memory
// is gone once the program ends.
type OnDisk struct {
	Root    string // the unpacked bundle: profile.json and setup\... at its root
	Client  string // her client file, the -Client of every step (pages 3 and 4 wrote it)
	Sha256  string // the bundle's sha256, as the download checked it
	Profile *profile.Profile
	files   engine.Manifest
}

// ProfileJSON is the unpacked profile.json, the -ProfileJson of the profile's steps.
func (d *OnDisk) ProfileJSON() string { return filepath.Join(d.Root, "profile.json") }

// keyRefSetting is the profile's setting step 70 builds her launcher with: where in her 1Password her key is.
const keyRefSetting = "PlatformKeyRef"

// RunProfile is the -ProfileJson of a run after page 5a: profile.json with her key's reference filled in. The bundle
// cannot know it, because the item is made on her PC; without it her launcher starts Claude with no key. A reference
// the profile has already stays. The file sits beside the unpacked bundle, whose own files are never changed.
func (d *OnDisk) RunProfile(ref keystore.Ref) (string, error) {
	if d.setting(keyRefSetting, "") != "" {
		return d.ProfileJSON(), nil
	}
	data, err := os.ReadFile(d.ProfileJSON())
	if err != nil {
		return "", err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("stages: profile.json: %w", err)
	}
	settings := map[string]json.RawMessage{}
	if raw, ok := doc["settings"]; ok {
		if err := json.Unmarshal(raw, &settings); err != nil {
			return "", fmt.Errorf("stages: profile.json settings: %w", err)
		}
	}
	if settings[keyRefSetting], err = json.Marshal(string(ref)); err != nil {
		return "", err
	}
	if doc["settings"], err = json.Marshal(settings); err != nil {
		return "", err
	}
	if data, err = json.MarshalIndent(doc, "", "  "); err != nil {
		return "", err
	}
	p := filepath.Join(filepath.Dir(d.Root), "profile-run.json")
	return p, writeIfChanged(p, append(data, '\n'))
}

// Script is the absolute path of a profile step's script, which must be a file of the bundle.
func (d *OnDisk) Script(rel string) (string, error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) || strings.Contains(rel, `\`) {
		return "", fmt.Errorf("stages: profile step script %q is not a path inside the bundle", rel)
	}
	if _, ok := d.files[path.Clean(rel)]; !ok {
		return "", fmt.Errorf("stages: profile step script %q is not in the bundle", rel)
	}
	return filepath.Join(d.Root, filepath.FromSlash(path.Clean(rel))), nil
}

// The bundle's place on disk: <profile folder>\bundle-<sha256[:12]>\ unpacked, <profile folder>\bundle-<..>.zip the
// bytes as downloaded, and <profile folder>\current.json naming the bundle of the last run.
const (
	bundleCurrent = "current.json"
	maxUnpacked   = 256 << 20 // the bundle unpacked; a real one is a few megabytes
)

// sha256Hex is a sha256 in lower-case hex.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

type current struct {
	Sha256 string `json:"sha256"`
	Client string `json:"client"`
}

// Unpack writes her bundle from memory to the profile folder base, checks every file back (engine.Extract: a file
// already there with the right bytes is kept, any other is written and read back), keeps the zip beside it for a
// resumed run, and names it in current.json. It never touches her client file when it is there: step 50 writes her
// key's reference into it (PlatformKeyRef).
func Unpack(base string, b *downloads.Bundle) (*OnDisk, error) {
	if b == nil || b.Profile == nil {
		return nil, ErrNoBundle
	}
	sum := strings.ToLower(b.Sha256)
	if got := hashBytes(b.Zip); got != sum || !sha256Hex.MatchString(sum) {
		return nil, fmt.Errorf("stages: the bundle in memory does not match its sha256 %q", b.Sha256)
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	if err := writeIfChanged(filepath.Join(base, "bundle-"+sum[:12]+".zip"), b.Zip); err != nil {
		return nil, err
	}
	d, err := unpackZip(base, b.Zip, sum, b.Profile)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(d.Client); err != nil {
		if _, err := clientFile(base, b); err != nil {
			return nil, err
		}
	}
	cur, err := json.Marshal(current{Sha256: sum, Client: filepath.Base(d.Client)})
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(filepath.Join(base, bundleCurrent), cur); err != nil {
		return nil, err
	}
	return d, nil
}

// ErrNoBundleOnDisk: a resumed run found no bundle of an earlier run.
var ErrNoBundleOnDisk = errors.New("stages: no profile bundle of an earlier run on disk")

// LoadOnDisk is a resumed run's bundle: the zip current.json names, checked against its sha256 and unpacked again
// (a changed or missing file is written back), and her profile read from it.
func LoadOnDisk(base string) (*OnDisk, error) {
	raw, err := os.ReadFile(filepath.Join(base, bundleCurrent))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoBundleOnDisk
	}
	if err != nil {
		return nil, err
	}
	var cur current
	if err := json.Unmarshal(raw, &cur); err != nil || !sha256Hex.MatchString(cur.Sha256) {
		return nil, fmt.Errorf("stages: %s does not name a bundle", bundleCurrent)
	}
	data, err := os.ReadFile(filepath.Join(base, "bundle-"+cur.Sha256[:12]+".zip"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoBundleOnDisk
	}
	if err != nil {
		return nil, err
	}
	if hashBytes(data) != cur.Sha256 {
		return nil, fmt.Errorf("stages: the bundle on disk does not match its sha256 %s", cur.Sha256)
	}
	p, err := profileOf(data)
	if err != nil {
		return nil, err
	}
	d, err := unpackZip(base, data, cur.Sha256, p)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(d.Client); err != nil {
		if _, err := clientFile(base, &downloads.Bundle{Zip: data, Sha256: cur.Sha256, Profile: p}); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// unpackZip extracts the zip into base\bundle-<sha[:12]>.
func unpackZip(base string, data []byte, sum string, p *profile.Profile) (*OnDisk, error) {
	if !clientID.MatchString(p.Client) {
		return nil, fmt.Errorf("stages: client id %q is not letters, digits, - and _", p.Client)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("stages: profile bundle: %w", err)
	}
	var total uint64
	for _, f := range zr.File {
		if !filepath.IsLocal(filepath.FromSlash(f.Name)) || strings.Contains(f.Name, `\`) {
			return nil, fmt.Errorf("stages: profile bundle member %q is not a path inside the bundle", f.Name)
		}
		total += f.UncompressedSize64
	}
	if total > maxUnpacked {
		return nil, fmt.Errorf("stages: the profile bundle unpacks to over %d bytes", maxUnpacked)
	}
	m, err := engine.Load(zr)
	if err != nil {
		return nil, err
	}
	if _, ok := m["profile.json"]; !ok {
		return nil, errors.New("stages: the profile bundle has no profile.json at its root")
	}
	dir := filepath.Join(base, "bundle-"+sum[:12])
	if _, err := engine.Extract(zr, m, dir); err != nil {
		return nil, err
	}
	return &OnDisk{Root: dir, Client: filepath.Join(base, p.Client+".psd1"), Sha256: sum, Profile: p, files: m}, nil
}

// profileOf reads profile.json from the zip.
func profileOf(data []byte) (*profile.Profile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("stages: profile bundle: %w", err)
	}
	f, err := zr.Open("profile.json")
	if err != nil {
		return nil, errors.New("stages: the profile bundle has no profile.json at its root")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxClientFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxClientFile {
		return nil, errors.New("stages: profile.json is too large")
	}
	return profile.Parse(b)
}

// ProfileSteps lists the profile's steps in their run order, by number, each with its script's path in the bundle
// and its arguments as -Name value pairs (names sorted). A step whose script is not a file of the bundle, or whose
// argument would set one of the protocol's own parameters, refuses the whole list.
func (d *OnDisk) ProfileSteps() ([]Step, error) {
	steps := make([]Step, 0, len(d.Profile.Steps))
	for _, ps := range d.Profile.Steps {
		if !stepID.MatchString(ps.ID) {
			return nil, fmt.Errorf("stages: profile step id %q is not a step number", ps.ID)
		}
		file, err := d.Script(ps.Script)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(ps.Args))
		for k := range ps.Args {
			if !argName.MatchString(k) || reserved(k) {
				return nil, fmt.Errorf("stages: profile step %s: argument %q is not allowed", ps.ID, k)
			}
			names = append(names, k)
		}
		sort.Strings(names)
		var args []string
		for _, k := range names {
			args = append(args, "-"+k, ps.Args[k])
		}
		steps = append(steps, Step{ID: ps.ID, File: file, Args: args})
	}
	sort.SliceStable(steps, func(i, j int) bool { return stepLess(steps[i].ID, steps[j].ID) })
	return steps, nil
}

var (
	stepID  = regexp.MustCompile(`^[0-9]{2}$`)
	argName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)
	// reservedArgs are the protocol's parameters, the switches the program sets itself, and PowerShell's common
	// parameters with their aliases: a profile never sets them.
	reservedArgs = []string{"report", "scope", "enginelib", "profilejson", "client", "uninstall", "force", "targetusersid",
		"targetprofile", "whatif", "wi", "confirm", "cf", "verbose", "vb", "debug", "db", "erroraction", "ea",
		"warningaction", "wa", "informationaction", "infa", "progressaction", "proga", "errorvariable", "ev",
		"warningvariable", "wv", "informationvariable", "iv", "outvariable", "ov", "outbuffer", "ob",
		"pipelinevariable", "pv"}
)

// reserved: PowerShell takes any beginning of a parameter's name for the parameter (-Forc is -Force), so a name that
// begins a reserved one is refused with it.
func reserved(name string) bool {
	return slices.ContainsFunc(reservedArgs, func(r string) bool { return strings.HasPrefix(r, strings.ToLower(name)) })
}

// stepLess orders step numbers.
func stepLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

func hashBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// writeIfChanged writes data to p unless p already holds exactly data.
func writeIfChanged(p string, data []byte) error {
	if have, err := os.ReadFile(p); err == nil && bytes.Equal(have, data) {
		return nil
	}
	return writeFileAtomic(p, data)
}

// writeFileAtomic writes data to a temp file beside p, then renames it over p.
func writeFileAtomic(p string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// ProfileDir is the profile folder: %LOCALAPPDATA%\JulesSolutions\installer\profile, where her client file and her
// bundle go.
func ProfileDir() (string, error) { return profileDir(nil) }
