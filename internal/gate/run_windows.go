//go:build windows

package gate

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	if err := os.MkdirAll(dir, 0o700); err != nil {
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

// runGuard is the guard task's run, every minute as SYSTEM: if sshd runs
// and the gate does not answer its pipe within GuardPipeTimeout, the rule
// goes off and sshd stops, in CloseOrder's order, and the event is logged.
// If sshd's state cannot be read, it closes too: a guard that cannot see
// does not leave the door as it is.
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
	running, err := serviceRunning(SshdService)
	answered := false
	if err == nil && running {
		_, cerr := callGate(Request{Cmd: CmdStatus}, GuardPipeTimeout)
		answered = cerr == nil
	}
	v := GuardDecide(running || err != nil, answered)
	if !v.Record {
		return ExitOK
	}
	why := "the gate did not answer within " + GuardPipeTimeout.String()
	if err != nil {
		why = "sshd's state unreadable: " + err.Error()
	}
	sys.Log("guard: closing, " + why)
	var failed bool
	for _, k := range CloseOrder {
		var aerr error
		switch {
		case k == ActRuleOff && v.RuleOff:
			aerr = sys.RuleEnable(false)
		case k == ActSshdStop && v.StopSshd:
			aerr = sys.SshdStop()
		}
		if aerr != nil {
			failed = true
			sys.Log(fmt.Sprintf("guard: %s failed: %v", k, aerr))
		}
	}
	if failed {
		return ExitUnavailable
	}
	return ExitRefused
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
