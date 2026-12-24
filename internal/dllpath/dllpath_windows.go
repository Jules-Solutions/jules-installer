package dllpath

import "syscall"

// searchSystem32 is LOAD_LIBRARY_SEARCH_SYSTEM32: %windir%\System32 and no other folder.
const searchSystem32 = 0x00000800

// NoCurrentDirectory is the variable by which Windows, its cmd.exe and Go leave out the folder a program was started in
// when they look for a program by its bare name. After a double-click that folder is Downloads.
const NoCurrentDirectory = "NoDefaultCurrentDirectoryInExePath"

func init() {
	// Every program this one starts inherits it, and so do the ones that those start: the tools that npm installs are
	// .cmd files that call "node".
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
