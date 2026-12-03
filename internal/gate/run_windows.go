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
		closeWithoutEngine("")
		fmt.Fprintln(stderr, "gate run: refusing to start:", err)
		return ExitUnavailable
	}
	sys, err := newWinSystem(Identity{}, filepath.Join(dir, "gate.log"))
	if err != nil {
		return ExitUnavailable
	}
	cfg, err := LoadConfig(filepath.Join(dir, "config.json"))
	if err != nil {
		// No valid config, no gate: it closes the machine and stops; sshd,
		// which depends on it, cannot start again.
		sys.Log("refusing to start: " + err.Error())
		closeWithoutEngine(filepath.Join(dir, "gate.log"))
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

// supportIdentity resolves jules-support's SID by name, without the config:
// the local account (qualified with the computer's name, so a domain
// account of the same name never matches), of the user type, with an
// account SID. On any failure the identity is empty, and the process steps
// end nothing (SupportPIDs).
func supportIdentity() (Identity, error) {
	host, err := windows.ComputerName()
	if err != nil {
		return Identity{}, fmt.Errorf("computer name: %w", err)
	}
	sid, _, kind, err := windows.LookupSID("", host+`\`+SupportUser)
	if err != nil {
		return Identity{}, fmt.Errorf("lookup %s: %w", SupportUser, err)
	}
	s := sid.String()
	if kind != windows.SidTypeUser || !ValidAccountSID(s) {
		return Identity{}, fmt.Errorf("%s is not a local user account (%s, type %d)", SupportUser, s, kind)
	}
	return Identity{SupportSID: s}, nil
}

// guardSystem is the machine view of a close without the engine: jules-support's
// SID by name, and the log only in a gate folder that passed its check.
func guardSystem(logPath string) (*winSystem, error) {
	id, idErr := supportIdentity()
	sys, err := newWinSystem(id, logPath)
	if err != nil {
		return nil, err
	}
	if idErr != nil {
		sys.Log("guard: jules-support's processes cannot be ended: " + idErr.Error())
	}
	return sys, nil
}

// closeWithoutEngine closes in CloseOrder for a service that refuses to start.
func closeWithoutEngine(logPath string) {
	if sys, err := guardSystem(logPath); err == nil {
		for _, err := range GuardClose(sys, CloseHeadStart, EffectTimeout) {
			sys.Log("refusing service, close: " + err.Error())
		}
	}
}

// runGuard is the guard task's run, every minute as SYSTEM: GuardRun with
// the machine's sshd, a status call to the gate, and the bounded effects.
// It writes its log only into a gate folder that passes the start check.
func runGuard(stderr io.Writer) int {
	dir, err := Dir()
	if err != nil {
		fmt.Fprintln(stderr, "gate guard:", err)
		return ExitUnavailable
	}
	logPath := filepath.Join(dir, "gate.log")
	if err := checkGateTree(dir); err != nil {
		fmt.Fprintln(stderr, "gate guard: no log, the gate folder failed its check:", err)
		logPath = ""
	}
	sys, err := guardSystem(logPath)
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
