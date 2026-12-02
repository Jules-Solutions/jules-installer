//go:build windows

package gate

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// readSecurity reads a folder's or file's reparse flag, owner, DACL and,
// for a file, its hard-link count, without following a reparse point.
func readSecurity(path string) (Security, error) {
	s := Security{Path: path}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return s, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	s.IsDir = attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	s.Reparse = attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	if s.Reparse {
		return s, nil // nothing behind it is read
	}

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return s, fmt.Errorf("%s: security: %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return s, fmt.Errorf("%s: owner: %w", path, err)
	}
	s.Owner = owner.String()
	ctl, _, err := sd.Control()
	if err != nil {
		return s, fmt.Errorf("%s: control: %w", path, err)
	}
	s.Protected = ctl&windows.SE_DACL_PROTECTED != 0
	dacl, _, err := sd.DACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return s, fmt.Errorf("%s: DACL: %w", path, err)
	}
	if dacl == nil {
		// A NULL DACL grants everyone everything.
		s.Grantees = []string{"S-1-1-0"}
	} else {
		for i := uint32(0); i < uint32(dacl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(dacl, i, &ace); err != nil {
				return s, fmt.Errorf("%s: ACE %d: %w", path, i, err)
			}
			switch ace.Header.AceType {
			case windows.ACCESS_ALLOWED_ACE_TYPE:
			case aceAllowedCompound, aceAllowedObject, aceAllowedCallback, aceAllowedCallbackObject:
				s.OtherAllows++
				continue
			default:
				continue // deny and audit entries
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			s.Grantees = append(s.Grantees, sid.String())
		}
	}

	if !s.IsDir {
		h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return s, fmt.Errorf("%s: open: %w", path, err)
		}
		defer windows.CloseHandle(h)
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			return s, fmt.Errorf("%s: file information: %w", path, err)
		}
		s.Links = info.NumberOfLinks
	}
	return s, nil
}

// checkGateTree checks, at service start, the machine root, the gate
// folder and the files in it that exist. A folder that is missing means
// setup has not run; the service never creates it.
func checkGateTree(dir string) error {
	root, err := readSecurity(filepath.Dir(dir))
	if err != nil {
		return err
	}
	if err := CheckRoot(root); err != nil {
		return err
	}
	gd, err := readSecurity(dir)
	if err != nil {
		return err
	}
	if err := CheckGateDir(gd); err != nil {
		return err
	}
	for _, name := range []string{"config.json", "state.json"} {
		f, err := readSecurity(filepath.Join(dir, name))
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := CheckGateFile(f); err != nil {
			return err
		}
	}
	return nil
}

// The allow ACE types besides ACCESS_ALLOWED_ACE_TYPE (winnt.h).
const (
	aceAllowedCompound       = 4  // ACCESS_ALLOWED_COMPOUND_ACE_TYPE
	aceAllowedObject         = 5  // ACCESS_ALLOWED_OBJECT_ACE_TYPE
	aceAllowedCallback       = 9  // ACCESS_ALLOWED_CALLBACK_ACE_TYPE
	aceAllowedCallbackObject = 11 // ACCESS_ALLOWED_CALLBACK_OBJECT_ACE_TYPE
)
