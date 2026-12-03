//go:build windows

package gate

import (
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// TickEvery is how often the service reads the machine.
const TickEvery = time.Second

// service is the svc.Handler of JulesSupportGate.
type service struct {
	engine *Engine
	pipe   *PipeServer
}

// RunService runs the engine and the pipe under the service control manager.
func RunService(e *Engine, p *PipeServer) error {
	return svc.Run(ServiceName, &service{engine: e, pipe: p})
}

// Execute is the service's main loop: a tick every second, the pipe, and
// the session notifications that tell the gate whether she is present.
func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}

	stop := make(chan struct{})
	ticked := make(chan struct{})
	go func() {
		defer close(ticked)
		t := time.NewTicker(TickEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.engine.Tick()
			}
		}
	}()
	pipeErr := make(chan error, 1)
	go func() { pipeErr <- s.pipe.Serve() }()

	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange}

	shutdown := func(code uint32) (bool, uint32) {
		status <- svc.Status{State: svc.StopPending}
		close(stop)
		s.pipe.Stop()
		<-ticked
		s.engine.Shutdown()
		return code != 0, code
	}
	for {
		select {
		case err := <-pipeErr:
			if err != nil {
				// No pipe, no gate: stop, so sshd cannot run (it depends on the
				// gate); the service manager's failure action restarts us.
				s.engine.sys.Log("pipe: " + err.Error())
				return shutdown(1)
			}
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.SessionChange:
				s.sessionChange(c.EventType, c.EventData)
			case svc.Stop, svc.Shutdown:
				return shutdown(0)
			}
		}
	}
}

// presenceOf maps a WTS session event to her presence: signed in and
// unlocked is present; locked, signed out or switched away is away. A
// console or remote connect is followed by an unlock when it matters.
func presenceOf(eventType uint32) (present, known bool) {
	switch eventType {
	case windows.WTS_SESSION_LOGON, windows.WTS_SESSION_UNLOCK:
		return true, true
	case windows.WTS_SESSION_LOGOFF, windows.WTS_SESSION_LOCK,
		windows.WTS_CONSOLE_DISCONNECT, windows.WTS_REMOTE_DISCONNECT:
		return false, true
	}
	return false, false
}

func (s *service) sessionChange(eventType uint32, data uintptr) {
	present, known := presenceOf(eventType)
	if !known || data == 0 {
		return
	}
	// EventData is a WTSSESSION_NOTIFICATION the service manager owns for
	// the duration of the call.
	n := (*windows.WTSSESSION_NOTIFICATION)(unsafe.Add(unsafe.Pointer(nil), data))
	sid, err := sessionUserSID(n.SessionID)
	if err != nil {
		// At sign-out the session usually has no user token left. An away
		// event for the session she was present in still makes her away.
		if !present {
			s.engine.SessionLeft(n.SessionID)
		}
		s.engine.sys.Log(fmt.Sprintf("session %d: user unreadable: %v", n.SessionID, err))
		return
	}
	s.engine.SessionChange(n.SessionID, sid, present)
}

// sessionUserSID reads the user SID of a session from its token (the
// service runs as LocalSystem, which may query it).
func sessionUserSID(session uint32) (string, error) {
	var tok windows.Token
	if err := windows.WTSQueryUserToken(session, &tok); err != nil {
		return "", err
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}
