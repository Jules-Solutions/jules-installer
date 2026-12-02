//go:build windows

package gate

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// OpenSSHChannel is the event channel the session watch reads.
const OpenSSHChannel = "OpenSSH/Operational"

// wevtapi is not wrapped by golang.org/x/sys; it is loaded from System32 only.
var (
	modwevtapi    = windows.NewLazySystemDLL("wevtapi.dll")
	procEvtQuery  = modwevtapi.NewProc("EvtQuery")
	procEvtNext   = modwevtapi.NewProc("EvtNext")
	procEvtRender = modwevtapi.NewProc("EvtRender")
	procEvtClose  = modwevtapi.NewProc("EvtClose")

	procEvtOpenChannelConfig        = modwevtapi.NewProc("EvtOpenChannelConfig")
	procEvtGetChannelConfigProperty = modwevtapi.NewProc("EvtGetChannelConfigProperty")
)

const (
	evtQueryChannelPath      = 0x1
	evtQueryForwardDirection = 0x100
	evtQueryReverseDirection = 0x200
	evtRenderEventXML        = 1
	evtNextTimeoutMillis     = 1000
	evtBatch                 = 16
)

// eventCursor remembers the last record read, so each read returns only new
// events. The first read returns the accept lines since sshd's process
// started (r2 review finding 2): a connection authenticated before the gate
// started is then confirmed at once. Accept lines of connections no longer
// established confirm nothing (Sessions needs the live connection).
type eventCursor struct {
	started bool
	last    uint64
}

// Accepts reads the accept lines written to OpenSSH/Operational since the
// last call. An error means the channel cannot be read, which the watch
// counts toward DeafAfter.
func (w *winSystem) Accepts() ([]Accepted, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	// A disabled channel reads without error and delivers nothing: it counts
	// as unreadable, so the watch goes deaf and the gate closes.
	if on, err := channelEnabled(); err != nil {
		return nil, err
	} else if !on {
		return nil, fmt.Errorf("%s is disabled: no accept line can arrive", OpenSSHChannel)
	}
	if !w.events.started {
		last, err := latestRecordID()
		if err != nil {
			return nil, err
		}
		var back []Accepted
		xpath := fmt.Sprintf("*[System[EventRecordID<=%d and TimeCreated[@SystemTime>='%s']]]", last, readBackSince().UTC().Format("2006-01-02T15:04:05.000Z"))
		err = queryEvents(xpath, evtQueryForwardDirection, 0, func(xmlText string) {
			if _, data, err := ParseEventXML(xmlText); err == nil {
				for _, d := range data {
					if a, ok := ParseAccepted(d); ok {
						back = append(back, a)
					}
				}
			}
		})
		if err != nil {
			return nil, err
		}
		w.events = eventCursor{started: true, last: last}
		return back, nil
	}
	var out []Accepted
	err := queryEvents(fmt.Sprintf("*[System[EventRecordID>%d]]", w.events.last), evtQueryForwardDirection, 0, func(xmlText string) {
		id, data, err := ParseEventXML(xmlText)
		if err != nil {
			return
		}
		if id > w.events.last {
			w.events.last = id
		}
		for _, d := range data {
			if a, ok := ParseAccepted(d); ok {
				out = append(out, a)
			}
		}
	})
	return out, err
}

// latestRecordID reads the newest record id of the channel (0 when empty).
func latestRecordID() (uint64, error) {
	var last uint64
	err := queryEvents("*", evtQueryReverseDirection, 1, func(xmlText string) {
		if id, _, err := ParseEventXML(xmlText); err == nil {
			last = id
		}
	})
	return last, err
}

// queryEvents runs an XPath query on the channel and hands each event's XML
// to f, up to max events (0: all).
func queryEvents(xpath string, direction uint32, max int, f func(string)) error {
	path, err := windows.UTF16PtrFromString(OpenSSHChannel)
	if err != nil {
		return err
	}
	query, err := windows.UTF16PtrFromString(xpath)
	if err != nil {
		return err
	}
	h, _, callErr := procEvtQuery.Call(0, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(query)), uintptr(evtQueryChannelPath|direction))
	if h == 0 {
		return fmt.Errorf("EvtQuery %s: %w", OpenSSHChannel, callErr)
	}
	defer procEvtClose.Call(h)

	seen := 0
	events := make([]uintptr, evtBatch)
	for {
		var returned uint32
		r, _, callErr := procEvtNext.Call(h, uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])),
			evtNextTimeoutMillis, 0, uintptr(unsafe.Pointer(&returned)))
		if r == 0 {
			if errors.Is(callErr, windows.ERROR_NO_MORE_ITEMS) {
				return nil
			}
			return fmt.Errorf("EvtNext %s: %w", OpenSSHChannel, callErr)
		}
		for i := 0; i < int(returned); i++ {
			text, rerr := renderEventXML(events[i])
			procEvtClose.Call(events[i])
			if rerr != nil {
				// Close the rest of this batch before giving up.
				for j := i + 1; j < int(returned); j++ {
					procEvtClose.Call(events[j])
				}
				return fmt.Errorf("EvtRender: %w", rerr)
			}
			f(text)
			seen++
			if max > 0 && seen >= max {
				for j := i + 1; j < int(returned); j++ {
					procEvtClose.Call(events[j])
				}
				return nil
			}
		}
	}
}

// renderEventXML renders one event as XML.
func renderEventXML(ev uintptr) (string, error) {
	var used, props uint32
	r, _, callErr := procEvtRender.Call(0, ev, evtRenderEventXML, 0, 0, uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if r == 0 && !errors.Is(callErr, windows.ERROR_INSUFFICIENT_BUFFER) {
		return "", callErr
	}
	if used == 0 {
		return "", errors.New("empty event")
	}
	buf := make([]uint16, used/2+1)
	r, _, callErr = procEvtRender.Call(0, ev, evtRenderEventXML, uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if r == 0 {
		return "", callErr
	}
	return windows.UTF16ToString(buf), nil
}

// readBackSince is where the first read starts: sshd's process start (with a
// minute's margin), since every live session came through that sshd. When
// sshd does not run, no session is live and nothing older counts. When its
// start cannot be read, the last day.
func readBackSince() time.Time {
	start, running, err := sshdStarted()
	switch {
	case err != nil:
		return time.Now().Add(-24 * time.Hour)
	case !running:
		return time.Now()
	default:
		return start.Add(-time.Minute)
	}
}

// sshdStarted reads when the running sshd's process started.
func sshdStarted() (time.Time, bool, error) {
	n, err := windows.UTF16PtrFromString(SshdService)
	if err != nil {
		return time.Time{}, false, err
	}
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return time.Time{}, false, err
	}
	defer windows.CloseServiceHandle(m)
	s, err := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return time.Time{}, false, err
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS_PROCESS
	var needed uint32
	if err := windows.QueryServiceStatusEx(s, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&st)), uint32(unsafe.Sizeof(st)), &needed); err != nil {
		return time.Time{}, false, err
	}
	if st.CurrentState != windows.SERVICE_RUNNING || st.ProcessId == 0 {
		return time.Time{}, false, nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, st.ProcessId)
	if err != nil {
		return time.Time{}, false, err
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(0, created.Nanoseconds()), true, nil
}

// evtVariant is EVT_VARIANT: an 8-byte value, a count and a type.
type evtVariant struct {
	Value uint64
	Count uint32
	Type  uint32
}

const (
	evtChannelConfigEnabled = 0  // EVT_CHANNEL_CONFIG_PROPERTY_ID EvtChannelConfigEnabled
	evtVarTypeBoolean       = 13 // EVT_VARIANT_TYPE EvtVarTypeBoolean
)

// channelEnabled reads whether OpenSSH/Operational is enabled.
func channelEnabled() (bool, error) {
	path, err := windows.UTF16PtrFromString(OpenSSHChannel)
	if err != nil {
		return false, err
	}
	h, _, callErr := procEvtOpenChannelConfig.Call(0, uintptr(unsafe.Pointer(path)), 0)
	if h == 0 {
		return false, fmt.Errorf("EvtOpenChannelConfig %s: %w", OpenSSHChannel, callErr)
	}
	defer procEvtClose.Call(h)
	var v evtVariant
	var used uint32
	r, _, callErr := procEvtGetChannelConfigProperty.Call(h, evtChannelConfigEnabled, 0,
		unsafe.Sizeof(v), uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&used)))
	if r == 0 {
		return false, fmt.Errorf("EvtGetChannelConfigProperty %s: %w", OpenSSHChannel, callErr)
	}
	if v.Type != evtVarTypeBoolean {
		return false, fmt.Errorf("%s: enabled property of type %d", OpenSSHChannel, v.Type)
	}
	return uint32(v.Value) != 0, nil
}
