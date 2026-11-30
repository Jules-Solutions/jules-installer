//go:build windows

package gate

import (
	"errors"
	"fmt"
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
// events. The first read starts at the channel's end: old accept lines from
// before the service started are not new connections.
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
	if !w.events.started {
		last, err := latestRecordID()
		if err != nil {
			return nil, err
		}
		w.events = eventCursor{started: true, last: last}
		return nil, nil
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
