package setup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// newFiles puts into a folder what it does not have yet, and keeps a list of it. A file that is there already may be the
// user's: it is never opened. undo takes out what is on the list, and nothing else.
type newFiles struct {
	root string
	made []string // files and folders, in the order they were created
}

// createFile fails with fs.ErrExist when there is a file. A variable for the tests.
var createFile = func(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
}

// dir creates root/name and every folder above it that is missing.
func (n *newFiles) dir(name string) error { return n.mkdir(filepath.Join(n.root, name)) }

func (n *newFiles) mkdir(path string) error {
	err := os.Mkdir(path, 0o755)
	if parent := filepath.Dir(path); errors.Is(err, fs.ErrNotExist) && parent != path {
		if err = n.mkdir(parent); err != nil {
			return err
		}
		err = os.Mkdir(path, 0o755)
	}
	if err == nil {
		n.made = append(n.made, path)
		return nil
	}
	if fi, serr := os.Stat(path); serr == nil && fi.IsDir() {
		return nil
	}
	return err
}

// file creates root/name with content, unless there is such a file.
func (n *newFiles) file(name, content string) error {
	path := filepath.Join(n.root, name)
	f, err := createFile(path)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	n.made = append(n.made, path) // before the first byte: half a file goes too
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// has reports whether root/name was created here.
func (n *newFiles) has(name string) bool { return slices.Contains(n.made, filepath.Join(n.root, name)) }

// undo removes what was created, the last first. A folder somebody else has put something into stays.
func (n *newFiles) undo() {
	for _, path := range slices.Backward(n.made) {
		_ = os.Remove(path)
	}
}
