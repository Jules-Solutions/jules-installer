//go:build windows

package gate

import (
	"fmt"
	"io"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// Dir is the gate's own folder in %ProgramData%: config.json (written by
// setup), state.json (the record) and gate.log. Setup gives it the ACL
// SYSTEM plus Administrators.
func Dir() (string, error) {
	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(pd, "Jules Solutions", "gate"), nil
}

// runService runs `jules-installer gate run` under the service manager:
// config, record, the Windows System, the engine, the pipe, and her
// presence if she is already signed in and unlocked.
func runService(stderr io.Writer) int {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		fmt.Fprintln(stderr, "gate run: runs only as the service JulesSupportGate, started by the service manager")
		return ExitUsage
	}
	dir, err := Dir()
	if err != nil {
		return ExitUnavailable
	}
	// Setup creates the folders (the elevated phase refuses a planted one);
	// the service only checks them, and refuses to run on what fails the
	// check: it closes the machine and writes nothing into the folder.
	if err := checkGateTree(dir); err != nil {
		bare, serr := newWinSystem(Identity{}, "")
		if serr == nil {
			GuardClose(bare, CloseHeadStart, EffectTimeout)
		}
		fmt.Fprintln(stderr, "gate run: refusing to start:", err)
		return ExitUnavailable
	}
	sys, err := newWinSystem(Identity{}, filepath.Join(dir, "gate.log"))
	if err != nil {
		return ExitUnavailable
	}
	cfg, err := LoadConfig(filepath.Join(dir, "config.json"))
	if err != nil {
		// No valid config, no gate: the service stops, and sshd, which
		// depends on it, cannot start.
		sys.Log("refusing to start: " + err.Error())
		return ExitUnavailable
	}
	sys.id = cfg.Identity
	e, err := NewEngine(cfg, sys, Store{Path: filepath.Join(dir, "state.json")}, nil)
	if err != nil {
		sys.Log("boot: " + err.Error())
	}
	if session, sid, ok := presentConsoleUser(); ok {
		e.SessionChange(session, sid, true)
	}
	p, err := NewPipeServer(e, cfg.Identity)
	if err != nil {
		sys.Log("pipe: " + err.Error())
		e.Shutdown()
		return ExitUnavailable
	}
	if err := RunService(e, p); err != nil {
		sys.Log("service: " + err.Error())
		return ExitUnavailable
	}
	return ExitOK
}

// runGuard is the guard task's run, every minute as SYSTEM: GuardRun with
// the machine's sshd, a status call to the gate, and the bounded effects.
func runGuard(stderr io.Writer) int {
	dir, err := Dir()
	if err != nil {
		fmt.Fprintln(stderr, "gate guard:", err)
		return ExitUnavailable
	}
	sys, err := newWinSystem(Identity{}, filepath.Join(dir, "gate.log"))
	if err != nil {
		fmt.Fprintln(stderr, "gate guard:", err)
		return ExitUnavailable
	}
	r := GuardRun(winGuard{sys}, CloseHeadStart, EffectTimeout)
	switch {
	case !r.Closed:
		return ExitOK
	case len(r.Errs) > 0:
		return ExitUnavailable
	default:
		return ExitRefused
	}
}

// winGuard is the guard's view of the machine.
type winGuard struct{ *winSystem }

func (g winGuard) SshdRunning() (bool, error) { return serviceRunning(SshdService) }

func (g winGuard) GateAnswers(timeout time.Duration) bool {
	_, err := callGate(Request{Cmd: CmdStatus}, timeout)
	return err == nil
}

// presentConsoleUser reports the user of the active console session when
// that session is signed in and unlocked. When the lock state cannot be
// read, she counts as away: her visits are then shown at her next sign-in
// or unlock, which the session notifications deliver.
func presentConsoleUser() (session uint32, sid string, ok bool) {
	session = windows.WTSGetActiveConsoleSessionId()
	if session == 0xFFFFFFFF {
		return 0, "", false
	}
	sid, err := sessionUserSID(session)
	if err != nil {
		return 0, "", false
	}
	unlocked, err := sessionUnlocked(session)
	if err != nil || !unlocked {
		return 0, "", false
	}
	return session, sid, true
}

var (
	modwtsapi32                     = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInformationW = modwtsapi32.NewProc("WTSQuerySessionInformationW")
)

const (
	wtsSessionInfoEx     = 25 // WTS_INFO_CLASS WTSSessionInfoEx
	wtsSessionStateUnlck = 1  // WTS_SESSIONSTATE_UNLOCK
)

// wtsInfoEx is WTSINFOEXW with its level-1 head (the fields the gate reads).
// The union after Level holds LARGE_INTEGERs, so it is 8-byte aligned:
// SessionId sits at offset 8, not 4.
type wtsInfoEx struct {
	Level        uint32
	_            uint32
	SessionID    uint32
	SessionState int32
	SessionFlags int32
}

// sessionUnlocked reads the session's lock state (WTSSessionInfoEx).
func sessionUnlocked(session uint32) (bool, error) {
	var info *wtsInfoEx
	var n uint32
	r, _, err := procWTSQuerySessionInformationW.Call(0, uintptr(session), wtsSessionInfoEx,
		uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return false, fmt.Errorf("WTSQuerySessionInformation: %w", err)
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))
	if info == nil || info.Level != 1 {
		return false, fmt.Errorf("WTSQuerySessionInformation: unexpected answer")
	}
	return info.SessionFlags == wtsSessionStateUnlck, nil
}
