package support

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

func gateDirThere() (bool, error) { return winMachine{}.GateDirExists() }

func entryThere() (bool, error) {
	p, err := shortcutPath()
	if err != nil {
		return false, err
	}
	if _, err = os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// serviceThere asks with the rights every user has; mgr.Connect would ask for all of them.
func serviceThere() (bool, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, err
	}
	defer windows.CloseServiceHandle(m)
	name, err := windows.UTF16PtrFromString(gate.ServiceName)
	if err != nil {
		return false, err
	}
	s, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	switch {
	case err == nil:
		windows.CloseServiceHandle(s)
		return true, nil
	case errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return false, nil
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return true, nil // it is there, and answers only an administrator
	}
	return false, err
}
