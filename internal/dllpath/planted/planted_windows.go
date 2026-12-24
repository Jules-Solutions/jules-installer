// Package planted puts files beside a program, for the tests that show it takes none of them. Every DLL is Windows' own
// copy, so nothing but the folder tells which one a program took.
package planted

import (
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/windows"
)

// Files puts beside exe the files that Windows itself may read there when it starts a program, and the DLLs they name.
// TestPlantedFiles in internal/dllpath is their control.
func Files(exe string) error {
	const (
		head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
		name = `type="win32" name="Microsoft.Windows.Common-Controls" publicKeyToken="6595b64144ccf1df" processorArchitecture="` + runtime.GOARCH + `"`
	)
	dir := filepath.Dir(exe)
	for file, text := range map[string]string{
		exe + ".config": head + `<configuration><windows><assemblyBinding xmlns="urn:schemas-microsoft-com:asm.v1"><dependentAssembly><assemblyIdentity ` + name +
			`/><bindingRedirect oldVersion="6.0.0.0-6.65535.65535.65535" newVersion="7.0.0.0"/></dependentAssembly></assemblyBinding></windows></configuration>`,
		filepath.Join(dir, "Microsoft.Windows.Common-Controls.manifest"): head + `<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0"><assemblyIdentity ` +
			name + ` version="7.0.0.0"/><file name="comctl32.dll"/></assembly>`,
	} {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			return err
		}
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	local := exe + ".local"
	if err := os.Mkdir(local, 0o755); err != nil {
		return err
	}
	for _, to := range []string{filepath.Join(dir, "comctl32.dll"), filepath.Join(local, "comctl32.dll"), filepath.Join(local, "uxtheme.dll"), filepath.Join(local, "dwmapi.dll")} {
		b, err := os.ReadFile(filepath.Join(sys, filepath.Base(to)))
		if err != nil {
			return err
		}
		if err := os.WriteFile(to, b, 0o755); err != nil {
			return err
		}
	}
	return nil
}
