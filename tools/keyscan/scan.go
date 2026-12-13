package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf16"
)

// The verdicts and their exit codes: clean, found, clean except files that
// could not be read, could not check.
const (
	ExitClean        = 0
	ExitFound        = 1
	ExitUnread       = 2
	ExitCouldNotScan = 3
)

// Prefix starts every platform key.
const Prefix = "dck_"

// chunkSize is how much of a file is searched at a time (a variable for tests).
var chunkSize = 1 << 20

// openFile opens a file to read (a variable for tests).
var openFile = func(path string) (io.ReadCloser, error) { return os.Open(path) }

// maxOffsets bounds the offsets listed per file and pattern.
const maxOffsets = 5

// Exclusion is one of the program's own files: skipped only when the file at
// Path has exactly the SHA-256 Sum, so a file that only has its name (or its
// place, with other bytes) is scanned.
type Exclusion struct {
	Path string
	Sum  string // lowercase hex
}

// pattern is one byte string searched for; its name and encoding go in the
// report, never its bytes.
type pattern struct {
	name, enc string
	b         []byte
}

// utf16le encodes s the way Windows writes text in UTF-16.
func utf16le(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return b
}

func patterns(key []byte) []pattern {
	ps := []pattern{{"prefix " + Prefix, "utf-8", []byte(Prefix)}, {"prefix " + Prefix, "utf-16le", utf16le(Prefix)}}
	if len(key) > 0 {
		ps = append(ps, pattern{"her key", "utf-8", key}, pattern{"her key", "utf-16le", utf16le(string(key))})
	}
	return ps
}

// Hit is one file with one pattern in it.
type Hit struct {
	Path    string
	Pattern string
	Enc     string
	Count   int
	Offsets []int64
}

// Result is a scan's findings.
type Result struct {
	Roots     []string // the folders scanned
	Missing   []string // named folders that are not there: the scan could not check them
	Absent    []string // default folders that are not there on this PC, not scanned
	Files     int
	Bytes     int64
	Hits      []Hit    // outside the controls and the exclusions
	Controls  []Hit    // in the planted control files
	Excluded  []string // the program's own files, skipped by path and hash
	Unmatched []string // exclusions whose path held no file with that hash
	Unread    []string // files and folders that could not be read, with why
	Skipped   int      // links and other files that are not regular
}

// Scanner searches roots for her key and the key prefix.
type Scanner struct {
	Roots    []string // folders named by the caller: each must be there, or the verdict is could-not-check
	Optional []string // the default folders, scanned when this PC has them
	Exclude  []Exclusion
	Key      []byte // her key's value; nil: the prefix only
	controls map[string]bool
}

// samePath compares two cleaned absolute paths as the file system does.
func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// within reports whether p is root or inside it.
func within(p, root string) bool {
	if samePath(p, root) {
		return true
	}
	sep := string(filepath.Separator)
	r := strings.TrimSuffix(root, sep) + sep
	return len(p) > len(r) && samePath(p[:len(r)], r)
}

// dedupe keeps each root once, and no root inside another: a file is scanned once.
func dedupe(roots []string) ([]string, error) {
	var abs []string
	for _, r := range roots {
		if r == "" {
			continue
		}
		a, err := filepath.Abs(r)
		if err != nil {
			return nil, err
		}
		abs = append(abs, filepath.Clean(a))
	}
	sort.Slice(abs, func(i, j int) bool { return len(abs[i]) < len(abs[j]) })
	var out []string
	for _, a := range abs {
		inside := false
		for _, o := range out {
			inside = inside || within(a, o)
		}
		if !inside {
			out = append(out, a)
		}
	}
	return out, nil
}

// PlantControls writes the scan's control in dir, a text file with the prefix
// in UTF-8 and a binary file with it in UTF-16, which the same pass must
// find, and returns a function that removes them.
func (s *Scanner) PlantControls(dir string) (func(), error) {
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return nil, err
	}
	token := Prefix + "keyscan_control_" + hex.EncodeToString(r[:])
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	sub := filepath.Join(abs, "keyscan-control-"+hex.EncodeToString(r[:4]))
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return nil, err
	}
	remove := func() { _ = os.RemoveAll(sub) }
	text := filepath.Join(sub, "control.txt")
	bin := filepath.Join(sub, "control.bin")
	noise := make([]byte, 4096)
	if _, err := rand.Read(noise); err != nil {
		remove()
		return nil, err
	}
	for i := range noise {
		if noise[i] == Prefix[0] || noise[i] == 0 {
			noise[i] = 0xff // no stray part of the prefix in the noise
		}
	}
	binData := append(append(append([]byte{}, noise[:2048]...), utf16le(token)...), noise[2048:]...)
	if err := os.WriteFile(text, []byte("control: "+token+"\n"), 0o600); err != nil {
		remove()
		return nil, err
	}
	if err := os.WriteFile(bin, binData, 0o600); err != nil {
		remove()
		return nil, err
	}
	s.controls = map[string]bool{text: false, bin: false}
	return remove, nil
}

// Scan searches the roots. A named root that is not a folder is listed as
// missing and makes the verdict could-not-check; a default one that is not
// there is listed and left.
func (s *Scanner) Scan() (*Result, error) {
	res := &Result{}
	var there []string
	for _, r := range s.Roots {
		if isDir(r) {
			there = append(there, r)
		} else {
			res.Missing = append(res.Missing, r)
		}
	}
	for _, r := range s.Optional {
		if isDir(r) {
			there = append(there, r)
		} else {
			res.Absent = append(res.Absent, r)
		}
	}
	roots, err := dedupe(there)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return res, errors.New("no root to scan")
	}
	res.Roots = roots
	ps := patterns(s.Key)
	matched := make([]bool, len(s.Exclude))
	for _, root := range roots {
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("root %s is not a folder this scan can read: %v", root, err)
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				res.Unread = append(res.Unread, fmt.Sprintf("%s: %v", p, err))
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				res.Skipped++ // a link or a device: never followed
				return nil
			}
			if i := s.excluded(p); i >= 0 {
				sum, err := fileSum(p)
				if err == nil && sum == strings.ToLower(s.Exclude[i].Sum) {
					matched[i] = true
					res.Excluded = append(res.Excluded, p)
					return nil
				}
				// its place, not its bytes: it is scanned like any other file
			}
			hits, n, err := searchFile(p, ps)
			if err != nil {
				res.Unread = append(res.Unread, fmt.Sprintf("%s: %v", p, err))
				return nil
			}
			res.Files++
			res.Bytes += n
			for _, h := range hits {
				if s.isControl(p) {
					s.controls[s.controlKey(p)] = true
					res.Controls = append(res.Controls, h)
				} else {
					res.Hits = append(res.Hits, h)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for i, ok := range matched {
		if !ok {
			res.Unmatched = append(res.Unmatched, s.Exclude[i].Path)
		}
	}
	return res, nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return p != "" && err == nil && fi.IsDir()
}

func (s *Scanner) excluded(p string) int {
	for i, e := range s.Exclude {
		if a, err := filepath.Abs(e.Path); err == nil && samePath(filepath.Clean(a), p) {
			return i
		}
	}
	return -1
}

func (s *Scanner) controlKey(p string) string {
	for c := range s.controls {
		if samePath(c, p) {
			return c
		}
	}
	return ""
}

func (s *Scanner) isControl(p string) bool { return s.controlKey(p) != "" }

// ControlsFound reports whether the pass found every planted control.
func (s *Scanner) ControlsFound() bool {
	if len(s.controls) == 0 {
		return false
	}
	for _, found := range s.controls {
		if !found {
			return false
		}
	}
	return true
}

// unfound lists the planted controls this pass did not find, in order.
func (s *Scanner) unfound() []string {
	var out []string
	for c, found := range s.controls {
		if !found {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

func fileSum(p string) (string, error) {
	f, err := openFile(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// searchFile reads p in chunks. Each chunk is searched after the last
// longest-1 bytes of the one before (the carry), so a match across two
// chunks is found; a match that lies wholly in the carry was counted before.
func searchFile(p string, ps []pattern) ([]Hit, int64, error) {
	f, err := openFile(p)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	longest := 0
	for _, pt := range ps {
		longest = max(longest, len(pt.b))
	}
	hits := make([]Hit, len(ps))
	chunk := make([]byte, chunkSize)
	var buf []byte
	carry := 0     // bytes at the start of buf that are the end of the chunk before
	var base int64 // the file offset of buf[0]
	var total int64
	for {
		n, rerr := io.ReadFull(f, chunk)
		total += int64(n)
		buf = append(buf, chunk[:n]...)
		for i, pt := range ps {
			for from := 0; ; {
				j := bytes.Index(buf[from:], pt.b)
				if j < 0 {
					break
				}
				at := from + j
				if at+len(pt.b) > carry {
					hits[i].Count++
					if len(hits[i].Offsets) < maxOffsets {
						hits[i].Offsets = append(hits[i].Offsets, base+int64(at))
					}
				}
				from = at + 1
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
				return nil, total, rerr
			}
			break
		}
		carry = min(longest-1, len(buf))
		base += int64(len(buf) - carry)
		buf = append(buf[:0], buf[len(buf)-carry:]...)
	}
	var out []Hit
	for i, h := range hits {
		if h.Count > 0 {
			h.Path, h.Pattern, h.Enc = p, ps[i].name, ps[i].enc
			out = append(out, h)
		}
	}
	return out, total, nil
}

// Verdict is the exit code of a result: found on any hit (a key found
// outranks a broken control, which the report names); could not check when a
// named folder is missing or the controls were not all found; clean except
// unread files; clean.
func (s *Scanner) Verdict(r *Result) int {
	switch {
	case len(r.Hits) > 0:
		return ExitFound
	case len(r.Missing) > 0 || !s.ControlsFound():
		return ExitCouldNotScan
	case len(r.Unread) > 0:
		return ExitUnread
	}
	return ExitClean
}

// Report writes the result: every hit with its path, pattern, encoding and
// offsets (never the bytes it matched), the program's files it skipped, what
// it could not read, and the verdict.
func (s *Scanner) Report(w io.Writer, r *Result) int {
	code := s.Verdict(r)
	fmt.Fprintf(w, "keyscan: roots %s\n", strings.Join(r.Roots, ", "))
	fmt.Fprintf(w, "keyscan: %d files, %d bytes read; %d links and devices not followed\n", r.Files, r.Bytes, r.Skipped)
	for _, p := range r.Missing {
		fmt.Fprintf(w, "MISSING: %s: named, not a folder here; not scanned\n", p)
	}
	for _, p := range r.Absent {
		fmt.Fprintf(w, "not there, not scanned (a default folder): %s\n", p)
	}
	for _, h := range r.Controls {
		fmt.Fprintf(w, "control: %s: %s (%s) x%d\n", h.Path, h.Pattern, h.Enc, h.Count)
	}
	for _, c := range s.unfound() {
		fmt.Fprintf(w, "CONTROL FAILED: %s was planted and not found in this pass\n", c)
	}
	for _, p := range r.Excluded {
		fmt.Fprintf(w, "excluded (path and sha256 match): %s\n", p)
	}
	for _, p := range r.Unmatched {
		fmt.Fprintf(w, "exclusion not matched (no file there with that sha256; such a file is scanned): %s\n", p)
	}
	for _, h := range r.Hits {
		fmt.Fprintf(w, "FOUND: %s: %s (%s) x%d at %v\n", h.Path, h.Pattern, h.Enc, h.Count, h.Offsets)
	}
	for _, u := range r.Unread {
		fmt.Fprintf(w, "not read: %s\n", u)
	}
	verdict := map[int]string{ExitClean: "CLEAN", ExitFound: "FOUND", ExitUnread: "CLEAN EXCEPT FILES NOT READ", ExitCouldNotScan: "COULD NOT CHECK"}[code]
	var why []string
	if len(r.Missing) > 0 {
		why = append(why, "a named folder is missing")
	}
	if !s.ControlsFound() {
		why = append(why, "a planted control was not found")
	}
	if len(why) > 0 {
		verdict += " (" + strings.Join(why, "; ") + ")"
	}
	fmt.Fprintf(w, "keyscan: %s (exit %d)\n", verdict, code)
	return code
}
