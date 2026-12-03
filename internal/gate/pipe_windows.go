//go:build windows

package gate

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PipeName is the gate's pipe.
const PipeName = `\\.\pipe\JulesSupportGate`

// ImpersonateNamedPipeClient is not wrapped by golang.org/x/sys; it is
// loaded from System32 only.
var procImpersonateNamedPipeClient = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

// PipeServer serves the gate's pipe: one request per connection, answered
// by the engine with the caller's identity read from its token.
type PipeServer struct {
	engine *Engine
	id     Identity
	sa     *windows.SecurityAttributes
	name   *uint16

	mu      sync.Mutex
	stopped bool
}

// NewPipeServer builds the pipe's security descriptor from the two SIDs.
func NewPipeServer(e *Engine, id Identity) (*PipeServer, error) {
	sddl, err := PipeSDDL(id)
	if err != nil {
		return nil, err
	}
	return newPipeServerAt(e, id, PipeName, sddl)
}

// newPipeServerAt serves a given pipe name with a given DACL (tests use
// their own name, and a server that is not SYSTEM needs the right to add
// pipe instances, which PipeSDDL gives SYSTEM alone).
func newPipeServerAt(e *Engine, id Identity, pipeName, sddl string) (*PipeServer, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("pipe security descriptor: %w", err)
	}
	name, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return &PipeServer{engine: e, id: id, sa: sa, name: name}, nil
}

// Serve accepts connections until Stop. The first instance is created with
// FILE_FLAG_FIRST_PIPE_INSTANCE: if another process already holds the name
// (a squatter waiting for her helper or Jules's "fertig"), Serve fails
// instead of sharing it, and the service stops, which keeps sshd from
// starting (it depends on the gate).
func (p *PipeServer) Serve() error {
	first := true
	for {
		if p.isStopped() {
			return nil
		}
		flags := uint32(windows.PIPE_ACCESS_DUPLEX)
		if first {
			flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
		}
		mode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | windows.PIPE_REJECT_REMOTE_CLIENTS)
		h, err := windows.CreateNamedPipe(p.name, flags, mode, windows.PIPE_UNLIMITED_INSTANCES, 4096, 4096, 0, p.sa)
		if err != nil {
			if first {
				return fmt.Errorf("pipe %s is held by another process or cannot be created: %w", PipeName, err)
			}
			return fmt.Errorf("pipe %s: %w", PipeName, err)
		}
		first = false
		err = windows.ConnectNamedPipe(h, nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			windows.CloseHandle(h)
			continue
		}
		if p.isStopped() {
			windows.CloseHandle(h)
			return nil
		}
		go p.serveConn(h)
	}
}

// Stop ends Serve: it marks the server stopped and connects once to
// release the blocking ConnectNamedPipe.
func (p *PipeServer) Stop() {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	if h, err := windows.CreateFile(p.name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0); err == nil {
		windows.CloseHandle(h)
	}
}

func (p *PipeServer) isStopped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

// pipeReadDeadline bounds how long a connected caller may take to send its
// line; a caller that connects and sends nothing is cut off.
const pipeReadDeadline = 10 * time.Second

// errImpersonating: RevertToSelf failed; the thread must do no more I/O.
var errImpersonating = errors.New("the thread could not stop impersonating")

func (p *PipeServer) serveConn(h windows.Handle) {
	f := os.NewFile(uintptr(h), PipeName)
	defer func() {
		windows.FlushFileBuffers(h)
		windows.DisconnectNamedPipe(h)
		f.Close()
	}()
	cut := time.AfterFunc(pipeReadDeadline, func() {
		windows.CancelIoEx(h, nil)
		windows.DisconnectNamedPipe(h) // ends a synchronous read for certain
	})
	line, err := ReadLine(bufio.NewReader(f))
	cut.Stop()
	if err != nil {
		return
	}
	// ImpersonateNamedPipeClient needs a read from the pipe first: done.
	caller, err := p.caller(h)
	if errors.Is(err, errImpersonating) {
		// No I/O on a thread that still impersonates the caller: return, and
		// the goroutine's locked thread is discarded.
		return
	}
	if err != nil {
		p.engine.sys.Log("pipe caller unreadable: " + err.Error())
		p.write(f, h, Response{ErrKey: ErrKeyNotAllowed})
		return
	}
	req, errKey := ParseRequest(line)
	if errKey != "" {
		p.write(f, h, Response{ErrKey: errKey})
		return
	}
	resp, follow := p.engine.Command(caller, req)
	p.write(f, h, resp)
	if follow != nil {
		follow()
	}
}

// write sends one response. A response that cannot be written is logged,
// and the caller gets a short error answer instead of a silent hang-up.
func (p *PipeServer) write(f *os.File, h windows.Handle, r Response) {
	err := WriteResponse(f, r)
	if err != nil {
		p.engine.sys.Log(fmt.Sprintf("pipe: response not written: %v", err))
		if err = WriteResponse(f, Response{ErrKey: ErrKeyInternal, State: r.State, Mode: r.Mode}); err != nil {
			p.engine.sys.Log(fmt.Sprintf("pipe: error answer not written: %v", err))
		}
	}
	if err == nil {
		windows.FlushFileBuffers(h)
	}
}

// caller reads the client's token: its user SID, and whether the
// Administrators group is enabled in it (an elevated administrator).
func (p *PipeServer) caller(h windows.Handle) (c Caller, err error) {
	runtime.LockOSThread()
	reverted := true
	defer func() {
		// A thread that could not stop impersonating is never reused: the
		// goroutine ends with the thread locked, and the runtime ends the thread.
		if reverted {
			runtime.UnlockOSThread()
		}
	}()
	if r, _, e := procImpersonateNamedPipeClient.Call(uintptr(h)); r == 0 {
		return Caller{}, fmt.Errorf("ImpersonateNamedPipeClient: %w", e)
	}
	var tok windows.Token
	oerr := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &tok)
	if rerr := windows.RevertToSelf(); rerr != nil {
		reverted = false
		if oerr == nil {
			tok.Close()
		}
		return Caller{}, fmt.Errorf("%w: RevertToSelf: %w", errImpersonating, rerr)
	}
	if oerr != nil {
		return Caller{}, fmt.Errorf("OpenThreadToken: %w", oerr)
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return Caller{}, err
	}
	sid := user.User.Sid.String()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return Caller{}, err
	}
	elevated, err := tok.IsMember(admins)
	if err != nil {
		return Caller{}, err
	}
	return Caller{SID: sid, Class: Classify(p.id, sid, elevated)}, nil
}

// callGate sends one request to the gate and reads its answer within
// timeout. It checks that the pipe's server is the gate service before it
// writes, so a squatting process gets nothing. The client allows only
// identification, never impersonation.
func callGate(req Request, timeout time.Duration) (Response, error) {
	return callPipe(PipeName, func() (uint32, error) { return servicePID(ServiceName) }, req, timeout)
}

// callPipe is callGate on a given pipe name, with the server process id
// it must find (tests use their own pipe and process).
func callPipe(pipeName string, serverPID func() (uint32, error), req Request, timeout time.Duration) (Response, error) {
	name, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return Response{}, err
	}
	deadline := time.Now().Add(timeout)
	var h windows.Handle
	for {
		h, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(deadline) {
			return Response{}, fmt.Errorf("gate pipe: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	f := os.NewFile(uintptr(h), PipeName)
	defer f.Close()
	if err := serverIs(h, serverPID); err != nil {
		return Response{}, err
	}

	type result struct {
		r   Response
		err error
	}
	done := make(chan result, 1)
	go func() {
		if err := WriteRequest(f, req); err != nil {
			done <- result{err: err}
			return
		}
		line, err := ReadLine(bufio.NewReader(f))
		if err != nil {
			done <- result{err: err}
			return
		}
		r, err := ParseResponse(line)
		done <- result{r: r, err: err}
	}()
	select {
	case res := <-done:
		return res.r, res.err
	case <-time.After(time.Until(deadline)):
		windows.CancelIoEx(h, nil)
		return Response{}, fmt.Errorf("gate did not answer within %s", timeout)
	}
}

// serverIs checks that the process serving the pipe is the running
// service JulesSupportGate, by comparing the pipe server's process id with
// the one the service manager reports. A standard user may query a service's
// status, but not a SYSTEM process's token, so this works for her helper and
// for an unelevated jules-support alike.
func serverIs(h windows.Handle, serverPID func() (uint32, error)) error {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(h, &pid); err != nil {
		return fmt.Errorf("pipe server process: %w", err)
	}
	want, err := serverPID()
	if err != nil {
		return fmt.Errorf("service %s: %w", ServiceName, err)
	}
	if pid == 0 || pid != want {
		return fmt.Errorf("pipe served by process %d, not by the service %s (process %d): refusing to talk to it", pid, ServiceName, want)
	}
	return nil
}

// servicePID returns the process id of a running service.
func servicePID(name string) (uint32, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(m)
	s, err := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS_PROCESS
	var needed uint32
	if err := windows.QueryServiceStatusEx(s, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&st)), uint32(unsafe.Sizeof(st)), &needed); err != nil {
		return 0, err
	}
	if st.CurrentState != windows.SERVICE_RUNNING {
		return 0, fmt.Errorf("not running (state %d)", st.CurrentState)
	}
	return st.ProcessId, nil
}
