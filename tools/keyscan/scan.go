package main

import (
	"bytes"
	"context"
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
	"slices"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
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
var openFile = func(path string) (io.ReadCloser, error) { return os.Open(verbatim(path)) }

// listStreams lists a file's or a folder's alternate data streams (a variable
// for tests).
var listStreams = streams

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

// utf16le encodes s the way Windows writes text in UTF-16. It takes her key as
// bytes, so that no string holds it, and makes no copy but the one it returns.
func utf16le[T string | []byte](s T) []byte {
	b := make([]byte, 0, 2*len(s)) // UTF-16 never needs more than that
	var unit [2]uint16
	for rest := []byte(s); len(rest) > 0; {
		r, n := utf8.DecodeRune(rest)
		rest = rest[n:]
		for _, c := range utf16.AppendRune(unit[:0], r) {
			b = append(b, byte(c), byte(c>>8))
		}
	}
	return b
}

// herKey names the patterns that are her key's value.
const herKey = "her key"

func patterns(key []byte) []pattern {
	ps := []pattern{{"prefix " + Prefix, "utf-8", []byte(Prefix)}, {"prefix " + Prefix, "utf-16le", utf16le(Prefix)}}
	if len(key) > 0 {
		ps = append(ps, pattern{herKey, "utf-8", key}, pattern{herKey, "utf-16le", utf16le(key)})
	}
	return ps
}

// inName stands where a hit's encoding does when a name holds the pattern.
const inName = "in its name"

// Hit is one file, stream or name with one pattern in it.
type Hit struct {
	Path    string // of a stream: the file's or folder's path, ":" and its name
	Pattern string
	Enc     string // or inName
	Count   int
	Offsets []int64 // none for a name
}

// Result is a scan's findings.
type Result struct {
	Roots     []string // the folders scanned
	Missing   []string // named folders that are not there: the scan could not check them
	Absent    []string // default folders that are not there on this PC, not scanned
	Files     int
	Streams   int // alternate data streams read
	Bytes     int64
	Hits      []Hit    // outside the controls and the exclusions
	Controls  []Hit    // in the planted control files
	Excluded  []string // the program's own files, skipped by path and hash
	Unmatched []string // exclusions whose path held no file with that hash
	Unread    []string // files, folders and streams that could not be read, with why
	Skipped   int      // links and devices
	Stopped   bool     // the pass was stopped before its end
}

// Scanner searches roots for her key and the key prefix.
type Scanner struct {
	Roots    []string // folders named by the caller: each must be there, or the verdict is could-not-check
	Optional []string // the default folders, scanned when this PC has them
	Exclude  []Exclusion
	Key      []byte // her key's value; nil: the prefix only
	controls map[string]bool
	noStream bool // no stream was planted: the control folder's file system has none
}

const sep = string(filepath.Separator)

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
	r := strings.TrimSuffix(root, sep) + sep
	return len(p) > len(r) && samePath(p[:len(r)], r)
}

// absPath is p from the top of its volume, as a person writes it.
func absPath(p string) (string, error) {
	a, err := filepath.Abs(p)
	return plain(a), err
}

// dedupe keeps each root once, and no root inside another: a file is scanned once.
func dedupe(roots []string) ([]string, error) {
	var abs []string
	for _, r := range roots {
		if r == "" {
			continue
		}
		a, err := absPath(r)
		if err != nil {
			return nil, err
		}
		abs = append(abs, a)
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

// PlantControls writes the scan's control in dir, which the same pass must
// find: a text file with the prefix in UTF-8, a binary file with it in UTF-16,
// an empty file with it in its name and, where the file system has them, a
// stream with it. It returns a function that removes them.
func (s *Scanner) PlantControls(dir string) (func() error, error) {
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return nil, err
	}
	token := Prefix + "keyscan_control_" + hex.EncodeToString(r[:])
	abs, err := absPath(dir)
	if err != nil {
		return nil, err
	}
	sub := filepath.Join(abs, "keyscan-control-"+hex.EncodeToString(r[:4]))
	if err := os.MkdirAll(verbatim(sub), 0o700); err != nil {
		return nil, err
	}
	remove := func() error { return os.RemoveAll(verbatim(sub)) }
	if err := s.plant(sub, token); err != nil {
		_ = remove()
		return nil, err
	}
	return remove, nil
}

func (s *Scanner) plant(sub, token string) error {
	text := filepath.Join(sub, "control.txt")
	bin := filepath.Join(sub, "control.bin")
	name := filepath.Join(sub, token+".txt")
	noise := make([]byte, 4096)
	if _, err := rand.Read(noise); err != nil {
		return err
	}
	for i := range noise {
		if noise[i] == Prefix[0] || noise[i] == 0 {
			noise[i] = 0xff // no stray part of the prefix in the noise
		}
	}
	line := []byte("control: " + token + "\n")
	s.controls = map[string]bool{}
	for p, data := range map[string][]byte{
		text: line,
		bin:  slices.Concat(noise[:2048], utf16le(token), noise[2048:]),
		name: nil,
	} {
		if err := os.WriteFile(verbatim(p), data, 0o600); err != nil {
			return err
		}
		s.controls[p] = false
	}
	planted, err := plantStream(text, "keyscan", line)
	if err != nil {
		return err
	}
	if s.noStream = !planted; planted {
		s.controls[text+":keyscan"] = false
	}
	return nil
}

// Scan searches the roots. A named root that is not a folder is listed as
// missing and makes the verdict could-not-check; a default one that is not
// there is listed and left. When ctx ends the pass stops where it is.
func (s *Scanner) Scan(ctx context.Context) (*Result, error) {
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
	w := &pass{Scanner: s, ctx: ctx, ps: patterns(s.Key), res: res, matched: make([]bool, len(s.Exclude))}
	defer w.wipe()
	for _, root := range roots {
		if fi, err := os.Stat(verbatim(root)); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("root %s is not a folder this scan can read: %v", root, err)
		}
		w.rootNames(root)
		// The separator at its end makes the walk follow a root that is a link,
		// which it would only count. Verbatim, Windows opens each name as the disk
		// has it: "a." would be "a" otherwise, and "nul" the device.
		top := strings.TrimSuffix(verbatim(root), sep) + sep
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p = plain(filepath.Clean(p))
			if err != nil {
				w.unread(p, err)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if p != root {
				w.name(d.Name(), p)
			}
			return w.visit(p, d)
		})
		if ctx.Err() != nil {
			res.Stopped = true
			return res, nil
		}
		if err != nil {
			return nil, err
		}
	}
	for i, ok := range w.matched {
		if !ok {
			res.Unmatched = append(res.Unmatched, s.Exclude[i].Path)
		}
	}
	return res, nil
}

// pass is one scan under way.
type pass struct {
	*Scanner
	ctx     context.Context
	ps      []pattern
	res     *Result
	matched []bool // the exclusions that matched a file
}

// visit reads what a path holds: a folder's streams, a file's content and
// streams. It returns an error only when the pass is stopped.
func (w *pass) visit(p string, d fs.DirEntry) error {
	switch {
	case d.IsDir():
		w.streams(p)
		return w.ctx.Err()
	case d.Type()&fs.ModeIrregular != 0:
		// Go reports a junction and a OneDrive file alike. The file can hold
		// content that this scan has not seen: it is never just skipped.
		if link, why := irregular(p); !link {
			w.unread(p, errors.New(why))
			return nil
		}
		w.res.Skipped++
		return nil
	case !d.Type().IsRegular():
		w.res.Skipped++ // a link or a device: never followed
		return nil
	}
	w.streams(p) // of an excluded file too: its hash covers only its content
	if i := w.excluded(p); i >= 0 {
		sum, err := fileSum(p)
		if err == nil && sum == strings.ToLower(w.Exclude[i].Sum) {
			w.matched[i] = true
			w.res.Excluded = append(w.res.Excluded, p)
			return w.ctx.Err()
		}
		// its place, not its bytes: it is scanned like any other file
	}
	if w.content(p, p) {
		w.res.Files++
	}
	return w.ctx.Err()
}

// content searches the file or stream that path opens; at is how the report
// names it. It reports whether all of it was read.
func (w *pass) content(path, at string) bool {
	hits, n, err := searchFile(w.ctx, path, w.ps)
	w.add(hits, at)
	if err != nil {
		w.unread(at, err)
		return false
	}
	w.res.Bytes += n
	return true
}

// streams searches the alternate data streams of p, and their names.
func (w *pass) streams(p string) {
	names, err := listStreams(p)
	if err != nil {
		w.unread(p, fmt.Errorf("its alternate data streams: %w", err))
	}
	for _, n := range names {
		short := strings.TrimSuffix(n, ":$DATA")
		w.name(short, p+short)
		if w.content(p+n, p+short) {
			w.res.Streams++
		}
	}
}

// name searches a name as the file system gives it. The letter case does not
// count: Windows takes a name in any case, and a program can have changed it.
func (w *pass) name(name, at string) {
	var hits []Hit
	for _, pt := range w.ps {
		if pt.enc != "utf-8" {
			continue // Go gives every name in UTF-8
		}
		if n := countFold([]byte(name), pt.b); n > 0 {
			hits = append(hits, Hit{Pattern: pt.name, Enc: inName, Count: n})
		}
	}
	w.add(hits, at)
}

// rootNames searches the names in a root's own path, which the walk does not
// give: as the disk has them, not as the command line spells them.
func (w *pass) rootNames(root string) {
	p, err := longName(root)
	if err != nil {
		w.unread(root, fmt.Errorf("its name on the disk: %w", err))
		p = root
	}
	for ; filepath.Dir(p) != p; p = filepath.Dir(p) {
		w.name(filepath.Base(p), p)
	}
}

// add files hits under at: in a planted control, or found.
func (w *pass) add(hits []Hit, at string) {
	for _, h := range hits {
		h.Path = at
		if c := w.controlKey(at); c != "" {
			w.controls[c] = true
			w.res.Controls = append(w.res.Controls, h)
		} else {
			w.res.Hits = append(w.res.Hits, h)
		}
	}
}

func (w *pass) unread(at string, err error) {
	if w.ctx.Err() != nil {
		return // stopped, and the verdict says so
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err // the path is on the line already
	}
	w.res.Unread = append(w.res.Unread, fmt.Sprintf("%s: %v", at, err))
}

// wipe overwrites the pass's own copy of her key, the one in UTF-16. The other
// pattern is the Scanner's Key itself, which the report still needs.
func (w *pass) wipe() {
	for _, pt := range w.ps {
		if pt.name == herKey && pt.enc == "utf-16le" {
			wipe(pt.b)
		}
	}
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return p != "" && err == nil && fi.IsDir()
}

func (s *Scanner) excluded(p string) int {
	for i, e := range s.Exclude {
		if a, err := absPath(e.Path); err == nil && samePath(a, p) {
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

// searchFile reads p in chunks, until ctx ends. Each chunk is searched after
// the last longest-1 bytes of the one before (the carry), so a match across two
// chunks is found; a match that lies wholly in the carry was counted before.
// With an error it returns what it found until then.
func searchFile(ctx context.Context, p string, ps []pattern) ([]Hit, int64, error) {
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
		if err = ctx.Err(); err != nil {
			break
		}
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
				err = rerr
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
			h.Pattern, h.Enc = ps[i].name, ps[i].enc
			out = append(out, h)
		}
	}
	return out, total, err
}

// Verdict is the exit code of a result: could not check when the pass was
// stopped; found on any hit (a key found outranks a broken control, which the
// report names); could not check when a named folder is missing or the
// controls were not all found; clean except unread files; clean.
func (s *Scanner) Verdict(r *Result) int {
	switch {
	case r.Stopped:
		return ExitCouldNotScan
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
// it could not read, and the verdict. A path can hold her key: w hides it
// (hider).
func (s *Scanner) Report(w io.Writer, r *Result) int {
	code := s.Verdict(r)
	fmt.Fprintf(w, "keyscan: roots %s\n", strings.Join(r.Roots, ", "))
	fmt.Fprintf(w, "keyscan: %d files, %d bytes read; %d links and devices not followed; %d alternate data streams read\n", r.Files, r.Bytes, r.Skipped, r.Streams)
	for _, p := range r.Missing {
		fmt.Fprintf(w, "MISSING: %s: named, not a folder here; not scanned\n", p)
	}
	for _, p := range r.Absent {
		fmt.Fprintf(w, "not there, not scanned (a default folder): %s\n", p)
	}
	for _, h := range r.Controls {
		fmt.Fprintf(w, "control: %s: %s (%s) x%d\n", h.Path, h.Pattern, h.Enc, h.Count)
	}
	if s.noStream {
		fmt.Fprintln(w, "no control in an alternate data stream: the control folder's file system has none")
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
		at := ""
		if h.Enc != inName {
			at = fmt.Sprintf(" at %v", h.Offsets)
		}
		fmt.Fprintf(w, "FOUND: %s: %s (%s) x%d%s\n", h.Path, h.Pattern, h.Enc, h.Count, at)
	}
	for _, u := range r.Unread {
		fmt.Fprintf(w, "not read: %s\n", u)
	}
	verdict := map[int]string{ExitClean: "CLEAN", ExitFound: "FOUND", ExitUnread: "CLEAN EXCEPT FILES NOT READ", ExitCouldNotScan: "COULD NOT CHECK"}[code]
	var why []string
	if r.Stopped {
		why = append(why, "stopped before its end")
	}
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
