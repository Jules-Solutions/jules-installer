// Command keyscan is REQ-GI-006's scan: after a run of the installer, no
// file on her PC holds her platform key or the key prefix dck_.
//
//	keyscan [-root dir]... [-vault dir] [-exclude path=sha256]... [-key-stdin] [-control dir]
//
// Without -root it scans what the requirement names: her profile
// (%USERPROFILE%), %LOCALAPPDATA%, %PROGRAMDATA%, %ProgramFiles%\Jules
// Solutions and the vault (-vault). A folder named on the command line
// (-root, -vault) must be there, or the verdict is could-not-check; a default
// folder this PC does not have is listed and left. Text and binary files
// alike, for the prefix and, with -key-stdin, her key's value (one line on
// stdin, never on the command line), each in UTF-8 and in UTF-16, as Windows
// writes text.
//
// The control: before the scan it plants the prefix in a text file and in a
// binary file under -control (default: the first root) and the same pass
// must find both, or the verdict is could-not-check. They are removed after.
//
// The program's own files carry the prefix as a literal (the installer
// binary): -exclude names each by path and SHA-256, and a file is skipped
// only when both match, so a file that only has its name is scanned.
//
// Exit codes: 0 clean, 1 found (the report lists path, pattern, encoding
// and offsets, never the bytes; a found key outranks a failed control, which
// the report names), 2 clean except files that could not be read (listed),
// 3 could not check (a named folder missing, a control not found).
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// multi is a flag given more than once.
type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("keyscan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var roots, excludes multi
	fs.Var(&roots, "root", "a folder to scan (repeatable); default: the folders REQ-GI-006 names")
	vault := fs.String("vault", "", "her vault, scanned with the default folders")
	fs.Var(&excludes, "exclude", "one of the program's own files, path=sha256 (repeatable)")
	keyStdin := fs.Bool("key-stdin", false, "read her key's value from the first line of stdin")
	control := fs.String("control", "", "where the control files are planted; default: the first root")
	if err := fs.Parse(args); err != nil {
		return ExitCouldNotScan
	}
	s := &Scanner{Roots: roots}
	if len(roots) == 0 {
		s.Optional = defaultRoots()
	}
	if *vault != "" {
		s.Roots = append(s.Roots, *vault)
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
		line, err := bufio.NewReader(stdin).ReadBytes('\n')
		if err != nil && err != io.EOF {
			fmt.Fprintf(stderr, "keyscan: reading the key: %v\n", err)
			return ExitCouldNotScan
		}
		s.Key = []byte(strings.TrimSpace(string(line)))
		for i := range line {
			line[i] = 0
		}
		if len(s.Key) == 0 {
			fmt.Fprintln(stderr, "keyscan: -key-stdin: no key on stdin")
			return ExitCouldNotScan
		}
		defer func() {
			for i := range s.Key {
				s.Key[i] = 0
			}
		}()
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
	remove, err := s.PlantControls(dir)
	if err != nil {
		fmt.Fprintf(stderr, "keyscan: planting the control in %s: %v\n", dir, err)
		return ExitCouldNotScan
	}
	defer remove()
	res, err := s.Scan()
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
