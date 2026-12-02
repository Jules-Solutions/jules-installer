package motw

import (
	"errors"
	"io"
	"io/fs"
	"os"
)

// zoneStream is the NTFS alternate data stream Windows writes on a download.
const zoneStream = ":Zone.Identifier"

// maxZone bounds what is read from the stream.
const maxZone = 64 << 10

// Read returns the hint on the file at path (the running installer, from
// os.Executable). A file without a mark (copied, or not from a browser), or a
// system without alternate data streams, gives an empty hint and no error.
func Read(path string) (Hint, error) {
	f, err := os.Open(path + zoneStream)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
		return Hint{}, nil
	}
	if err != nil {
		return Hint{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxZone))
	if err != nil {
		return Hint{}, err
	}
	return Parse(b), nil
}
