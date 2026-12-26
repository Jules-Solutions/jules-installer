//go:build !windows

package elevate

import (
	"context"
	"errors"
	"io"
	"os"
)

var errNotWindows = errors.New("the elevated phase runs on Windows only")

type otherEnv struct{}

// NewSystemEnv is the real machine; the elevated phase exists on Windows only.
func NewSystemEnv() Env { return otherEnv{} }

func (otherEnv) CheckElevated() error                     { return errNotWindows }
func (otherEnv) Console() (Context, error)                { return Context{}, errNotWindows }
func (otherEnv) InstallDir() (string, error)              { return "", errNotWindows }
func (otherEnv) DataDir(string) (string, error)           { return "", errNotWindows }
func (otherEnv) Lock(string, string) (io.Closer, error)   { return nil, errNotWindows }
func (otherEnv) HoldSelf() (Self, error)                  { return nil, errNotWindows }
func (otherEnv) PowerShell() (string, error)              { return "", errNotWindows }
func (otherEnv) StepEnv(string, string) ([]string, error) { return nil, errNotWindows }
func (otherEnv) Exec(context.Context, string, []string, []string) ([]byte, int, error) {
	return nil, -1, errNotWindows
}

// Relaunch starts this program elevated with --elevated <plan> and waits for it (Windows only).
func Relaunch(context.Context, string) (int, error) { return -1, errNotWindows }

// Working reports whether an elevated run is at work (Windows only).
func Working() bool { return false }

// DefaultDataDir is %ProgramData%\Jules Solutions (Windows only).
func DefaultDataDir() (string, error) { return "", errNotWindows }

type otherAliasFS struct{}

func systemAliasFS() AliasFS { return otherAliasFS{} }

func (otherAliasFS) Stat(string) (bool, bool, bool, error) { return false, false, false, errNotWindows }
func (otherAliasFS) JunctionTarget(string) (string, error) { return "", errNotWindows }
func (otherAliasFS) Mkdir(string) error                    { return errNotWindows }
func (otherAliasFS) MakeJunction(string, string) error     { return errNotWindows }
func (otherAliasFS) RemoveDir(string) error                { return errNotWindows }
func (otherAliasFS) Hold(string) (func(), error)           { return nil, errNotWindows }

// openPlan opens the plan file. The elevated phase runs on Windows only; elsewhere the runner's tests read their
// plan files from their own temp folders.
func openPlan(p string) (*os.File, error) { return os.Open(p) }

// SecureDir prepares a folder of the elevated phase (Windows only).
func SecureDir(string, string) error { return errNotWindows }

// CheckTree refuses anything planted below a folder (Windows only).
func CheckTree(string, int) error { return errNotWindows }
