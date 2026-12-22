// Package runlog is the guided installer's log file: %LOCALAPPDATA%\JulesSolutions\installer\log-<time>.txt (the
// hub's section 4.6). Every line the window, the stages and the engine's steps print goes there, with anything that
// looks like a secret masked before it reaches the disk: her platform key (dck_...), a GitHub token, an
// Authorization or X-API-Key header value. The program never hands a secret to the log; the mask is the second
// line of defence for a step that prints one by mistake (REQ-GI-006).
package runlog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Dir is the folder of the log: %LOCALAPPDATA%\JulesSolutions\installer.
func Dir() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("runlog: LOCALAPPDATA is not set")
	}
	return filepath.Join(base, "JulesSolutions", "installer"), nil
}

// Name is the log's file name for a run started at t: log-<UTC time>.txt.
func Name(t time.Time) string { return "log-" + t.UTC().Format("20060102T150405Z") + ".txt" }

// Masked replaces what a secret looks like.
const Masked = "***"

// secrets are the shapes masked, each with the part kept in front of the mask.
var secrets = []*regexp.Regexp{
	regexp.MustCompile(`(dck_)[A-Za-z0-9_\-]+`),                                              // her platform key
	regexp.MustCompile(`(gh[pousr]_)[A-Za-z0-9]{8,}`),                                        // a GitHub token
	regexp.MustCompile(`(github_pat_)[A-Za-z0-9_]{8,}`),                                      // a fine-grained GitHub token
	regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?(?:bearer|basic)\s+)[^\s"']+`), // an Authorization value
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/\-]{16,}=*`),                           // a bearer token in a message
	regexp.MustCompile(`(?i)(x-api-key["']?\s*[:=]\s*["']?)[^\s"'$][^\s"']*`),                // an X-API-Key value ("${VAR}" stays)
}

// Mask returns line with every secret shape replaced by Masked. A line in UTF-16, as some Windows programs write, has a
// zero byte beside each letter, which would hide a secret's shape: they go first.
func Mask(line string) string {
	line = strings.ReplaceAll(line, "\x00", "")
	for _, re := range secrets {
		line = re.ReplaceAllString(line, "${1}"+Masked)
	}
	return line
}

// Writer masks what goes through it, line by line: a part line waits for its end, so a secret split over two
// writes is still masked whole.
type Writer struct {
	mu   sync.Mutex
	w    io.Writer
	part []byte
}

// NewWriter masks every line written to w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// maxPart bounds a line without an end: past it, the part is written as a line of its own.
const maxPart = 1 << 20

// Write implements io.Writer.
func (m *Writer) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.part = append(m.part, p...)
	for {
		i := bytes.IndexByte(m.part, '\n')
		if i < 0 {
			break
		}
		if err := m.line(m.part[:i]); err != nil {
			return 0, err
		}
		m.part = m.part[i+1:]
	}
	if len(m.part) > maxPart {
		if err := m.line(m.part); err != nil {
			return 0, err
		}
		m.part = nil
	}
	if len(m.part) == 0 {
		m.part = nil
	}
	return len(p), nil
}

func (m *Writer) line(b []byte) error {
	_, err := io.WriteString(m.w, Mask(string(bytes.TrimRight(b, "\r")))+"\n")
	return err
}

// Flush writes a part line that is left.
func (m *Writer) Flush() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.part) == 0 {
		return nil
	}
	err := m.line(m.part)
	m.part = nil
	return err
}

// File is an open log.
type File struct {
	*Writer
	f    *os.File
	path string
}

// keep is how many logs stay in the folder, this run's among them.
const keep = 10

// logName is the shape of Name: only such files are ever removed.
var logName = regexp.MustCompile(`^log-[0-9]{8}T[0-9]{6}Z\.txt$`)

// prune removes the oldest logs beyond keep. A log that cannot be removed stays.
func prune(dir string) {
	entries, err := os.ReadDir(dir) // sorted by name, so by time
	if err != nil {
		return
	}
	logs := slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !e.Type().IsRegular() || !logName.MatchString(e.Name()) })
	for _, e := range logs[:max(0, len(logs)-keep)] {
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}

// Open creates the log for a run started at now in dir, and keeps the last ten.
func Open(dir string, now time.Time) (*File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("runlog: %w", err)
	}
	p := filepath.Join(dir, Name(now))
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("runlog: %w", err)
	}
	prune(dir)
	return &File{Writer: NewWriter(f), f: f, path: p}, nil
}

// Path is where the log is.
func (l *File) Path() string { return l.path }

// Close writes a part line that is left and closes the file.
func (l *File) Close() error {
	err := l.Flush()
	if cerr := l.f.Close(); err == nil {
		err = cerr
	}
	return err
}
