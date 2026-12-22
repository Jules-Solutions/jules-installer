//go:build windows

package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Names on the machine (support-gate.md, Parts and Machine setup).
const (
	SshdService     = "sshd"
	EventLogService = "EventLog"
	// BlockRuleName is the block rule's Name, which never changes with the
	// language; its DisplayName is "Jules Fernwartung (SSH) sperren" (setup
	// item 6, support-gate.md r5). Enabled means closed.
	BlockRuleName = "JulesFernwartungSSHSperren"
	// BlockRuleDisplayName is what she sees in the firewall's list.
	BlockRuleDisplayName = "Jules Fernwartung (SSH) sperren"
	// BlockRuleStandInName is a second block rule that stands only while
	// Repair puts a new block rule in the place of one it cannot mend.
	BlockRuleStandInName = "JulesFernwartungSSHSperrenErsatz"
	// sshdStopWait bounds the wait for sshd to stop.
	sshdStopWait = 10 * time.Second
)

// winSystem is the System on Windows. It runs as LocalSystem inside the
// service JulesSupportGate.
type winSystem struct {
	id         Identity
	exe        string // the gate's own binary, in %ProgramFiles%\Jules Solutions
	powershell string // Windows PowerShell 5.1 in System32, never a per-user path
	logPath    string
	// shell stands in for PowerShell in tests, so they see the very texts
	// the gate runs; nil runs PowerShell (ps).
	shell func(timeout time.Duration, command string) (string, error)

	mu      sync.Mutex
	helpers map[uint32]windows.Handle // her session -> the helper process we started
	events  eventCursor
}

func newWinSystem(id Identity, logPath string) (*winSystem, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	sys32, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	return &winSystem{
		id:         id,
		exe:        exe,
		powershell: filepath.Join(sys32, `WindowsPowerShell\v1.0\powershell.exe`),
		logPath:    logPath,
		helpers:    map[uint32]windows.Handle{},
	}, nil
}

// --- sshd ---------------------------------------------------------------

func withService(name string, f func(s *mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("service %s: %w", name, err)
	}
	defer s.Close()
	return f(s)
}

func (w *winSystem) SshdStart() error {
	return withService(SshdService, func(s *mgr.Service) error {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Running || st.State == svc.StartPending {
			return nil
		}
		return s.Start()
	})
}

func (w *winSystem) SshdStop() error {
	return withService(SshdService, func(s *mgr.Service) error {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Stopped {
			return nil
		}
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return err
		}
		deadline := time.Now().Add(sshdStopWait)
		for time.Now().Before(deadline) {
			if st, err = s.Query(); err == nil && st.State == svc.Stopped {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return fmt.Errorf("sshd still in state %d after %s", st.State, sshdStopWait)
	})
}

// serviceRunning reads a service's state with the least rights (a standard
// user may do this too).
func serviceRunning(name string) (bool, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false, err
	}
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, err
	}
	defer windows.CloseServiceHandle(m)
	s, err := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return false, err
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(s, &st); err != nil {
		return false, err
	}
	return st.CurrentState == windows.SERVICE_RUNNING, nil
}

func (w *winSystem) EventLogRunning() bool {
	ok, err := serviceRunning(EventLogService)
	return err == nil && ok
}

// --- the block rule --------------------------------------------------------

// Block switches the block rule through the NetSecurity cmdlets, addressed
// by its Name, so the German display name and the system's language never
// matter: on closes port 22 to the tailnet. The gate never touches
// Tailscale-In.
func (w *winSystem) Block(on bool) error {
	state := "False"
	if on {
		state = "True"
	}
	_, err := w.ps(psEffectTimeout, fmt.Sprintf("Set-NetFirewallRule -Name '%s' -Enabled %s -ErrorAction Stop", BlockRuleName, state))
	return err
}

// Deadlines of the PowerShell calls. The process is killed at its deadline,
// inside the engine's own bound for the step, so a hung CIM call never
// outlives the step that waited for it.
const (
	psEffectTimeout  = 15 * time.Second // the rule on or off
	psObserveTimeout = 75 * time.Second // the firewall reads and the repair
	psWaitDelay      = 4 * time.Second  // for the output to close once the program has ended
)

// psModule stands before every command. Without it, the first firewall command
// after the machine starts makes PowerShell search all its module folders:
// 25 s on GitHub's Windows 11 (ARM), beyond Block's deadline; under 3 s with it.
const psModule = "Import-Module NetSecurity\n"

// ps runs a command about firewall rules in Windows PowerShell 5.1 within
// timeout and returns its output; a timeout is an error.
func (w *winSystem) ps(timeout time.Duration, command string) (string, error) {
	if w.shell != nil {
		return w.shell(timeout, psModule+command)
	}
	return w.runPS(timeout, psModule+command)
}

// runPS runs one command with the Windows PowerShell of System32.
func (w *winSystem) runPS(timeout time.Duration, command string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, w.powershell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", command)
	cmd.WaitDelay = psWaitDelay
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() != nil {
		return s, fmt.Errorf("powershell: %w after %s", ErrTimeout, timeout)
	}
	if err != nil {
		if len(s) > 400 {
			s = s[:400]
		}
		return s, fmt.Errorf("powershell: %w: %s", err, s)
	}
	return s, nil
}

// --- processes ------------------------------------------------------------

// processes snapshots the process list and reads the token user and start
// time of the processes withUser selects.
func processes(withUser func(image string) bool) ([]Proc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	if err := windows.Process32First(snap, &e); err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	var out []Proc
	for {
		p := Proc{PID: e.ProcessID, PPID: e.ParentProcessID, Image: windows.UTF16ToString(e.ExeFile[:])}
		if withUser(p.Image) {
			p.UserSID, p.Started = processUser(p.PID)
		}
		out = append(out, p)
		if err := windows.Process32Next(snap, &e); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				return out, nil
			}
			return nil, fmt.Errorf("process snapshot: %w", err)
		}
	}
}

// processUser reads a process's token user SID and its start time. Either
// is empty when the process cannot be opened (it ended, or it is protected).
func processUser(pid uint32) (string, time.Time) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", time.Time{}
	}
	defer windows.CloseHandle(h)
	var started time.Time
	var c, x, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &x, &k, &u) == nil {
		started = time.Unix(0, c.Nanoseconds())
	}
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return "", started
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return "", started
	}
	return user.User.Sid.String(), started
}

// EndSupportProcesses ends every process running as jules-support: his
// sessions' sshd, conhost and shells, and anything he started.
func (w *winSystem) EndSupportProcesses() error {
	if !ValidAccountSID(w.id.SupportSID) {
		return ErrNoSupportSID // before the snapshot: nothing is ended
	}
	procs, err := processes(func(string) bool { return true })
	if err != nil {
		return err
	}
	mine, err := SupportPIDs(procs, w.id.SupportSID)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range mine {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, p.PID)
		if err != nil {
			errs = append(errs, fmt.Errorf("open %s (%d): %w", p.Image, p.PID, err))
			continue
		}
		if err := windows.TerminateProcess(h, 1); err != nil {
			errs = append(errs, fmt.Errorf("end %s (%d): %w", p.Image, p.PID, err))
		}
		windows.CloseHandle(h)
	}
	return errors.Join(errs...)
}

// --- her helper -------------------------------------------------------------

// EnsureHelper starts `jules-installer.exe gate helper` in her session with
// her own token, unless the one started before still runs. The helper is
// started by the service, never from a Run key (support-gate.md, Parts).
func (w *winSystem) EnsureHelper(session uint32) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if h, ok := w.helpers[session]; ok {
		var code uint32
		if windows.GetExitCodeProcess(h, &code) == nil && code == stillActive {
			return nil
		}
		windows.CloseHandle(h)
		delete(w.helpers, session)
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(session, &tok); err != nil {
		return fmt.Errorf("her token (session %d): %w", session, err)
	}
	defer tok.Close()
	// The session's user was read moments before; read it again from the
	// token the helper will run with, so a session that changed hands in
	// between never gets her helper.
	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("her token's user (session %d): %w", session, err)
	}
	if sid := u.User.Sid.String(); sid != w.id.OwnerSID {
		return fmt.Errorf("session %d belongs to %s, not to her: no helper", session, sid)
	}
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, tok, false); err != nil {
		return fmt.Errorf("her environment: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env)
	pi, err := spawnHelper(windows.CreateProcessAsUser, tok, env, w.exe)
	if err != nil {
		return fmt.Errorf("start the helper in session %d: %w", session, err)
	}
	windows.CloseHandle(pi.Thread)
	w.helpers[session] = pi.Process
	return nil
}

// helperFlags are the helper's creation flags: her environment block, and no
// console. The program is a console program, so without CREATE_NO_WINDOW her
// session would get a console window for the helper's whole life, where
// nothing may show while no connection is active (support-gate.md, What she
// sees).
const helperFlags = windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW

// createAsUser is windows.CreateProcessAsUser, a parameter so the spawn is
// tested without her token.
type createAsUser func(token windows.Token, appName, commandLine *uint16,
	procSecurity, threadSecurity *windows.SecurityAttributes, inheritHandles bool,
	creationFlags uint32, env, currentDir *uint16,
	startupInfo *windows.StartupInfo, outProcInfo *windows.ProcessInformation) error

// spawnHelper starts `"<exe>" gate helper` with her token and environment on
// her desktop, with helperFlags. Its STARTUPINFO leaves wShowWindow alone:
// STARTF_USESHOWWINDOW with SW_HIDE would also apply to the first window the
// helper shows, which is her banner.
func spawnHelper(create createAsUser, tok windows.Token, env *uint16, exePath string) (windows.ProcessInformation, error) {
	var pi windows.ProcessInformation
	exe, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return pi, err
	}
	cmdline, err := windows.UTF16PtrFromString(`"` + exePath + `" gate helper`)
	if err != nil {
		return pi, err
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return pi, err
	}
	si := windows.StartupInfo{Desktop: desktop}
	si.Cb = uint32(unsafe.Sizeof(si))
	err = create(tok, exe, cmdline, nil, nil, false, helperFlags, env, nil, &si, &pi)
	return pi, err
}

// stillActive is STILL_ACTIVE, the exit code of a running process.
const stillActive = 259

// Banner needs no push: her helper asks the gate every HeartbeatEvery, and
// each answer carries the banner (Response.Banner).
func (w *winSystem) Banner(*Banner) error { return nil }

// --- log --------------------------------------------------------------------

// Log appends one line to the gate's log beside its record
// (%ProgramData%\Jules Solutions\gate\gate.log).
func (w *winSystem) Log(msg string) {
	if w.logPath == "" {
		return // no log: the gate folder failed its check
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	f, err := os.OpenFile(w.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), msg)
}
