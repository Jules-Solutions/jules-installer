// Command winres embeds the Windows manifest into a main package: it writes
// rsrc_windows_amd64.syso and rsrc_windows_arm64.syso, which go build links
// into the Windows binary of that package.
//
//	go run ./tools/winres -manifest build/windows/jules-installer.exe.manifest cmd/gi-preview
//
// It uses tc-hib/winres, the library the Wails CLI uses for the same job.
package main

import (
	"bytes"
	"encoding/xml"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tc-hib/winres"
)

func main() {
	manifest := flag.String("manifest", "build/windows/jules-installer.exe.manifest", "the manifest to embed")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: winres [-manifest file] <main package dir>...")
		os.Exit(2)
	}
	data, err := os.ReadFile(*manifest)
	if err != nil {
		fail(err)
	}
	if err := xml.Unmarshal(data, new(struct{})); err != nil {
		fail(fmt.Errorf("%s is not well-formed XML: %w", *manifest, err))
	}
	if !bytes.Contains(data, []byte(`level="asInvoker"`)) {
		fail(fmt.Errorf("%s has no asInvoker execution level", *manifest))
	}
	rs := winres.ResourceSet{}
	if err := rs.Set(winres.RT_MANIFEST, winres.ID(1), winres.LCIDDefault, data); err != nil {
		fail(err)
	}
	for _, dir := range flag.Args() {
		for _, arch := range []winres.Arch{winres.ArchAMD64, winres.ArchARM64} {
			out := filepath.Join(dir, "rsrc_windows_"+string(arch)+".syso")
			f, err := os.Create(out)
			if err != nil {
				fail(err)
			}
			if err := rs.WriteObject(f, arch); err != nil {
				fail(err)
			}
			if err := f.Close(); err != nil {
				fail(err)
			}
			fmt.Println(out)
		}
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "winres:", err)
	os.Exit(1)
}
