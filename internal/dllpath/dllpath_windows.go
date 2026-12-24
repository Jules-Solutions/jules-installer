package dllpath

import "syscall"

// searchSystem32 is LOAD_LIBRARY_SEARCH_SYSTEM32: %windir%\System32 and no other folder.
const searchSystem32 = 0x00000800

// NoCurrentDirectory is the variable by which Windows, its cmd.exe and Go look for a program in the PATH alone.
const NoCurrentDirectory = "NoDefaultCurrentDirectoryInExePath"

func init() {
	// Every program this one starts inherits it.
	if err := syscall.Setenv(NoCurrentDirectory, "1"); err != nil {
		panic("dllpath: " + err.Error())
	}
	// kernel32.dll is in every process already, so its bare name cannot reach another file.
	set := syscall.NewLazyDLL("kernel32.dll").NewProc("SetDefaultDllDirectories")
	if ok, _, err := set.Call(searchSystem32); ok == 0 {
		// Never on a Windows this program runs on. Going on would be running with the hole open.
		panic("dllpath: Windows refused to look for DLLs in System32 alone: " + err.Error())
	}
}
