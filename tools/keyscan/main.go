// Command keyscan is REQ-GI-006's scan: after a run of the installer, no
// file on her PC holds her platform key or the key prefix dck_.
//
//	keyscan [-root dir]... [-vault dir]... [-exclude path=sha256]... [-key-stdin] [-control dir]
//
// Without -root it scans what the requirement names: her profile
// (%USERPROFILE%), %LOCALAPPDATA%, %PROGRAMDATA%, %ProgramFiles%\Jules
// Solutions and the vault (-vault). A folder named on the command line
// (-root, -vault) must be there, or the verdict is could-not-check; one that is
// itself a link is followed. A default folder this PC does not have is listed
// and left. Text and binary files
// alike, for the prefix and, with -key-stdin, her key's value (one line on
// stdin, never on the command line), each in UTF-8 and in UTF-16, as Windows
// writes text.
//
// The names of files and folders are searched too, in any letter case. So are
// the alternate data streams of files and folders on Windows, and the streams'
// names; a stream is reported as path:stream. A file system without streams
// (FAT, exFAT) has none to read.
//
// Links, junctions and Windows' empty app aliases are not followed, only
// counted. Any other reparse point, a OneDrive file for one, is listed as not
// read: it can hold content that this scan has not seen.
//
// The control: before the scan it plants the prefix under -control (default:
// the first root) in a text file, in a binary file, in a file's name and,
// where the file system has them, in a stream. The same pass must find all of
// them, or the verdict is could-not-check. They are removed after, on Ctrl+C
// too.
//
// The program's own files carry the prefix as a literal (the installer
// binary): -exclude names each by path and SHA-256, and a file is skipped
// only when both match, so a file that only has its name is scanned. Its name
// and its streams are searched all the same.
//
// keyscan's own binary carries the prefix as well, so keyscan finds itself.
// Run it from a folder outside the roots, or exclude it like the others, with
// -exclude path=sha256.
//
// Exit codes: 0 clean, 1 found (the report lists path, pattern, encoding
// and offsets, never the bytes; a found key outranks a failed control, which
// the report names), 2 clean except files that could not be read (listed),
// 3 could not check (a named folder missing, a control not found, stopped with
// Ctrl+C). No line it prints holds her key or another platform key: a path
// with one in it is printed with [redacted] in its place.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const usage = `usage: keyscan [-root dir]... [-vault dir]... [-exclude path=sha256]... [-key-stdin] [-control dir]

Looks for the key prefix dck_ and her platform key in the files under the
roots, in their names and in their alternate data streams.

keyscan's own binary holds the prefix, so keyscan finds itself: run it from a
folder outside the roots, or exclude it with -exclude path=sha256.

Exit codes: 0 clean, 1 found, 2 clean except files not read, 3 could not check.

`

// maxKey is more than any platform key has.
const maxKey = 4096

// stopWait bounds how long Ctrl+C waits for the pass to stop. It stops between
// two chunks, but a read can hang (a variable for tests).
var stopWait = 2 * time.Second

// multi is a flag given more than once.
type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	s := &Scanner{}
	stdout, stderr = hider{stdout, &s.Key}, hider{stderr, &s.Key}
	fs := flag.NewFlagSet("keyscan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	var roots, vaults, excludes multi
	fs.Var(&roots, "root", "a folder to scan (repeatable); default: the folders REQ-GI-006 names")
	fs.Var(&vaults, "vault", "her vault, scanned with the default folders (repeatable)")
	fs.Var(&excludes, "exclude", "one of the program's own files, path=sha256 (repeatable)")
	keyStdin := fs.Bool("key-stdin", false, "read her key's value from the first line of stdin")
	control := fs.String("control", "", "where the control files are planted; default: the first root")
	if err := fs.Parse(args); err != nil {
		return ExitCouldNotScan
	}
	if fs.NArg() > 0 {
		// The flags after it would be dropped, a -vault among them.
		fmt.Fprintf(stderr, "keyscan: %q belongs to no flag: a path with a space in it needs quotes\n", fs.Arg(0))
		return ExitCouldNotScan
	}
	s.Roots = append(roots, vaults...) // an empty one too: it is no folder, so it is missing
	if len(roots) == 0 {
		s.Optional = defaultRoots()
	}
	for _, e := range excludes {
		p, sum, ok := strings.Cut(e, "=")
		if !ok || p == "" || len(sum) != 64 {
			fmt.Fprintf(stderr, "keyscan: -exclude %q: want path=<sha256 in hex>\n", e)
			return ExitCouldNotScan
		}
		s.Exclude = append(s.Exclude, Exclusion{Path: p, Sum: strings.ToLower(sum)})
	}
	if *keyStdin {
		key, err := readKey(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "keyscan: reading the key: %v\n", err)
			return ExitCouldNotScan
		}
		if len(key) == 0 {
			fmt.Fprintln(stderr, "keyscan: -key-stdin: no key on stdin")
			return ExitCouldNotScan
		}
		s.Key = key
		defer wipe(key)
	}
	dir := *control
	if dir == "" {
		existing := firstExisting(append(append([]string{}, s.Roots...), s.Optional...))
		if existing == "" {
			fmt.Fprintln(stderr, "keyscan: no root exists")
			return ExitCouldNotScan
		}
		dir = existing
	}
	// From here on Ctrl+C, or a console window that closes, ends the pass and
	// not the program: the controls go before it does.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	remove, err := s.PlantControls(dir)
	if err != nil {
		fmt.Fprintf(stderr, "keyscan: planting the control in %s: %v\n", dir, err)
		return ExitCouldNotScan
	}
	defer func() {
		if err := remove(); err != nil {
			fmt.Fprintf(stderr, "keyscan: the control files are still there: %v\n", err)
		}
	}()
	res, err := s.scanUntil(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "keyscan: %v\n", err)
		if res != nil {
			for _, p := range res.Missing {
				fmt.Fprintf(stderr, "MISSING: %s: named, not a folder here; not scanned\n", p)
			}
		}
		return ExitCouldNotScan
	}
	return s.Report(stdout, res)
}

// scanUntil is Scan, but it returns soon after ctx ends even when a read hangs.
func (s *Scanner) scanUntil(ctx context.Context) (*Result, error) {
	type outcome struct {
		res *Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := s.Scan(ctx)
		done <- outcome{res, err}
	}()
	select {
	case o := <-done:
		return o.res, o.err
	case <-ctx.Done():
	}
	select {
	case o := <-done:
		return o.res, o.err
	case <-time.After(stopWait):
		return nil, errors.New("stopped before its end, in a read that hangs: COULD NOT CHECK")
	}
}

// readKey reads the first line of r into one buffer that the caller wipes. It
// reads byte by byte: a buffered reader would keep a copy that nobody wipes.
func readKey(r io.Reader) ([]byte, error) {
	buf := make([]byte, 0, maxKey)
	for {
		if len(buf) == cap(buf) {
			wipe(buf)
			return nil, errors.New("the line is longer than a key")
		}
		n, err := r.Read(buf[len(buf) : len(buf)+1])
		buf = buf[:len(buf)+n]
		if err == io.EOF || n > 0 && buf[len(buf)-1] == '\n' {
			return bytes.TrimSpace(buf), nil
		}
		if err != nil {
			wipe(buf)
			return nil, err
		}
	}
}

// defaultRoots are the folders REQ-GI-006 names, but her vault.
func defaultRoots() []string {
	roots := []string{os.Getenv("USERPROFILE"), os.Getenv("LOCALAPPDATA"), os.Getenv("PROGRAMDATA")}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		roots = append(roots, filepath.Join(pf, "Jules Solutions"))
	}
	var out []string
	for _, r := range roots {
		if r != "" {
			out = append(out, r)
		}
	}
	return out
}

func firstExisting(roots []string) string {
	for _, r := range roots {
		if isDir(r) {
			return r
		}
	}
	return ""
}
