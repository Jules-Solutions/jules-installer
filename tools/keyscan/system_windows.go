//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procFindFirstStreamW = kernel32.NewProc("FindFirstStreamW")
	procFindNextStreamW  = kernel32.NewProc("FindNextStreamW")
)

// findStreamData is WIN32_FIND_STREAM_DATA. Name is ":name:$DATA".
type findStreamData struct {
	Size int64
	Name [windows.MAX_PATH + 36]uint16
}

// unnamed is a file's own content in the list of its streams.
const unnamed = "::$DATA"

// streams lists the alternate data streams of the file or folder p, each as
// ":name:$DATA": what follows p in the path that opens it. With an error the
// list may be short, and the caller counts p's streams as not read.
//
// Some errors of FindFirstStreamW are answers. ERROR_HANDLE_EOF: p has no
// stream, as most folders. ERROR_INVALID_PARAMETER: the file system has no
// streams (both from its page on learn.microsoft.com; exFAT answers so).
// ERROR_NOT_SUPPORTED: the same from a network path (WSL's answers so). The
// last two are taken for that only when the volume says so too.
func streams(p string) ([]string, error) {
	name, err := windows.UTF16PtrFromString(verbatim(p))
	if err != nil {
		return nil, err
	}
	var d findStreamData
	r, _, err := procFindFirstStreamW.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&d)), 0)
	h := windows.Handle(r)
	if h == windows.InvalidHandle {
		if errors.Is(err, windows.ERROR_HANDLE_EOF) || noStreams(p, err) {
			return nil, nil
		}
		return nil, err
	}
	defer windows.FindClose(h)
	var out []string
	for {
		if n := windows.UTF16ToString(d.Name[:]); n != unnamed {
			out = append(out, n)
		}
		d = findStreamData{}
		if r, _, err := procFindNextStreamW.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
			if errors.Is(err, windows.ERROR_HANDLE_EOF) {
				return out, nil
			}
			return out, err
		}
	}
}

// noStreams reports whether err says that p's file system has no streams, and
// its volume says the same.
func noStreams(p string, err error) bool {
	if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) && !errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		return false
	}
	named, verr := namedStreams(p)
	return verr == nil && !named
}

// namedStreams reports whether p's volume has named streams (a variable for
// tests).
var namedStreams = func(p string) (bool, error) {
	name, err := windows.UTF16FromString(verbatim(p))
	if err != nil {
		return false, err
	}
	volume := make([]uint16, len(name)+windows.MAX_PATH)
	if err := windows.GetVolumePathName(&name[0], &volume[0], uint32(len(volume))); err != nil {
		return false, err
	}
	var flags uint32
	if err := windows.GetVolumeInformation(&volume[0], nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return false, err
	}
	return flags&windows.FILE_NAMED_STREAMS != 0, nil
}

// plantStream writes data to the stream name of the file p; false where the
// file system has no streams.
func plantStream(p, name string, data []byte) (bool, error) {
	named, err := namedStreams(p)
	if err != nil || !named {
		return false, err
	}
	return true, os.WriteFile(verbatim(p)+":"+name, data, 0o600)
}

// tagAppAlias marks an app execution alias (IO_REPARSE_TAG_APPEXECLINK): the
// empty files in WindowsApps with which Windows starts a Store app by name.
// Every profile has dozens, and nothing but Windows writes them.
const tagAppAlias = 0x8000001b

// irregular says what an entry is that Go reports as irregular: a reparse
// point that is no symlink. A junction (a mount point) is a link too, and so
// is an app alias with no content of its own. Any other can hold content, a
// OneDrive file for one.
func irregular(p string) (link bool, why string) {
	name, err := windows.UTF16PtrFromString(verbatim(p))
	if err != nil {
		return false, err.Error()
	}
	var d windows.Win32finddata
	h, err := windows.FindFirstFile(name, &d)
	if err != nil {
		return false, "a reparse point of a kind that could not be read: " + err.Error()
	}
	defer windows.FindClose(h)
	if d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		empty := d.FileSizeHigh == 0 && d.FileSizeLow == 0
		if d.Reserved0 == windows.IO_REPARSE_TAG_MOUNT_POINT || d.Reserved0 == tagAppAlias && empty {
			return true, ""
		}
	}
	return false, fmt.Sprintf("a reparse point that is no link (tag 0x%08x), as OneDrive makes", d.Reserved0)
}

// longName is p with the names the disk has: a path can also be written with
// short ones (DCK_LI~1).
func longName(p string) (string, error) {
	name, err := windows.UTF16PtrFromString(verbatim(p))
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetLongPathName(name, &buf[0], uint32(len(buf)))
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return plain(windows.UTF16ToString(buf[:n])), nil
		}
		buf = make([]uint16, n+1)
	}
}

// verbatim is the absolute path p in the form that Windows takes as it is, at
// any length.
func verbatim(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\\.\`):
		return p
	case strings.HasPrefix(p, `\\`):
		return `\\?\UNC\` + p[2:]
	case len(p) > 2 && p[1] == ':':
		return `\\?\` + p
	}
	return p
}

// plain undoes verbatim: the path as a person writes it.
func plain(p string) string {
	if rest, ok := strings.CutPrefix(p, `\\?\UNC\`); ok {
		return `\\` + rest
	}
	if rest, ok := strings.CutPrefix(p, `\\?\`); ok && len(rest) > 2 && rest[1] == ':' {
		return rest
	}
	return p
}
