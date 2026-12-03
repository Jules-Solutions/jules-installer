// Package pemanifest reads the RT_MANIFEST resource of a Windows program or of the
// COFF object (.syso) that tools/winres writes for it, so a test can assert what
// Windows reads from the built file: that it runs asInvoker and is never elevated
// by its name (hub section 4.3).
package pemanifest

import (
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
)

const rtManifest = 24 // RT_MANIFEST

// ErrNoManifest: the file has resources but no RT_MANIFEST.
var ErrNoManifest = errors.New("no RT_MANIFEST resource")

// Read returns the first RT_MANIFEST resource of the PE image or COFF object at path.
func Read(path string) ([]byte, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sec := f.Section(".rsrc")
	if sec == nil {
		return nil, fmt.Errorf("%s: no .rsrc section: %w", path, ErrNoManifest)
	}
	data, err := sec.Data()
	if err != nil {
		return nil, err
	}
	// In an image a data entry holds an RVA; in an object it holds the offset into
	// the section, which the linker relocates (IMAGE_REL_*_ADDR32NB).
	base := uint32(0)
	if f.OptionalHeader != nil {
		base = sec.VirtualAddress
	}
	m, err := manifest(data, base)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// manifest walks the three levels of the resource directory (type, name, language)
// to the first RT_MANIFEST data entry.
func manifest(rsrc []byte, base uint32) ([]byte, error) {
	off := uint32(0)
	for level := 0; level < 3; level++ {
		entries, err := directory(rsrc, off)
		if err != nil {
			return nil, err
		}
		var next uint32
		found := false
		for _, e := range entries {
			if level == 0 && (e.name&0x80000000 != 0 || e.name != rtManifest) {
				continue
			}
			next, found = e.offset, true
			break
		}
		if !found {
			return nil, ErrNoManifest
		}
		if level < 2 {
			if next&0x80000000 == 0 {
				return nil, errors.New("resource directory: a leaf where a subdirectory belongs")
			}
			off = next &^ 0x80000000
			continue
		}
		if next&0x80000000 != 0 {
			return nil, errors.New("resource directory: a subdirectory where a data entry belongs")
		}
		if int(next)+16 > len(rsrc) {
			return nil, errors.New("resource data entry outside the section")
		}
		rva := binary.LittleEndian.Uint32(rsrc[next:])
		size := binary.LittleEndian.Uint32(rsrc[next+4:])
		if rva < base || uint64(rva-base)+uint64(size) > uint64(len(rsrc)) {
			return nil, errors.New("resource data outside the section")
		}
		return rsrc[rva-base : rva-base+size], nil
	}
	return nil, ErrNoManifest
}

type entry struct{ name, offset uint32 }

func directory(rsrc []byte, off uint32) ([]entry, error) {
	if uint64(off)+16 > uint64(len(rsrc)) {
		return nil, errors.New("resource directory outside the section")
	}
	n := int(binary.LittleEndian.Uint16(rsrc[off+12:])) + int(binary.LittleEndian.Uint16(rsrc[off+14:]))
	if uint64(off)+16+uint64(n)*8 > uint64(len(rsrc)) {
		return nil, errors.New("resource directory entries outside the section")
	}
	es := make([]entry, n)
	for i := range es {
		p := off + 16 + uint32(i)*8
		es[i] = entry{binary.LittleEndian.Uint32(rsrc[p:]), binary.LittleEndian.Uint32(rsrc[p+4:])}
	}
	return es, nil
}
