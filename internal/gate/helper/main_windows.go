//go:build windows

package helper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// callTimeout bounds one call to the gate; shorter than gate.CallTimeout,
// because the helper asks every PollEvery.
const callTimeout = 3 * time.Second

// instanceMutex keeps one helper per session (Local\ is per session).
const instanceMutex = `Local\JulesSupportGateHelper`

type pipeFunc func(gate.Request) (gate.Response, error)

func (f pipeFunc) Call(r gate.Request) (gate.Response, error) { return f(r) }

// Main runs her helper until its windows end (her sign-out ends the
// process). It returns the gate's exit codes.
func Main(stderr io.Writer) int {
	errlog := log.New(stderr, "gate helper: ", 0)
	name, err := windows.UTF16PtrFromString(instanceMutex)
	if err != nil {
		return gate.ExitUnavailable
	}
	m, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return gate.ExitOK // her helper already runs in this session
	}
	if err != nil {
		errlog.Println(err)
		return gate.ExitUnavailable
	}
	defer windows.CloseHandle(m)

	cat, err := i18n.Default()
	if err != nil {
		errlog.Println(err)
		return gate.ExitUnavailable
	}
	hlog := newDedupLog(helperLogPath())
	actions := make(chan Action, 8)
	d, err := newWinDisplay(actions)
	if err != nil {
		hlog.Line(err.Error())
		errlog.Println(err)
		return gate.ExitUnavailable
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-d.done; cancel() }() // the windows ended: stop
	t := time.NewTicker(PollEvery)
	defer t.Stop()
	l := &Loop{
		Pipe:    pipeFunc(func(r gate.Request) (gate.Response, error) { return gate.Call(r, callTimeout) }),
		Display: d,
		Catalog: cat,
		Actions: actions,
		Tick:    t.C,
		Now:     time.Now,
		Loc:     time.Local,
		Log:     hlog.Line,
	}
	l.Run(ctx)
	return gate.ExitOK
}

// helperLogPath is her own log, %LOCALAPPDATA%\JulesSolutions\gate\helper.log:
// her side's root (contracts.md section 1), beside the window's WebView2 folder.
func helperLogPath() string {
	dir, err := os.UserCacheDir() // %LOCALAPPDATA% on Windows
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "JulesSolutions", "gate", "helper.log")
}

// dedupLog writes a line only when it differs from the one before, so a
// gate that stays unreachable writes one line, not one a second. It stops
// at logMax bytes.
type dedupLog struct {
	mu   sync.Mutex
	path string
	last string
}

const logMax = 256 << 10

func newDedupLog(path string) *dedupLog { return &dedupLog{path: path} }

func (l *dedupLog) Line(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s == l.last || l.path == "" {
		return
	}
	l.last = s
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return
	}
	if fi, err := os.Stat(l.path); err == nil && fi.Size() > logMax {
		return
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), s)
}
