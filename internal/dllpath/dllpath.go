// Package dllpath keeps Windows from loading a DLL out of the folder the program lies in, and from starting a program out
// of it for a bare name.
//
// Windows looks for a DLL that is named without a path in the program's own folder first. The installer runs from
// Downloads, and its administrator phase is the same file, started again. Whoever can put a file there could have it
// run as her, or as an administrator. Our own code names system DLLs with NewLazySystemDLL; Wails and other libraries do
// not, and some load theirs in their start code, before main and for every verb.
//
// Importing this package (import _) is all it takes: its own start code allows System32 alone, for the whole process. It
// must run before the libraries' start code, and it does, because of two things a change could lose:
//
//   - It imports nothing but syscall, so it is ready to start among the first.
//   - Of the packages that are ready, Go starts the one whose import path sorts first (cmd/link, inittask.go), and
//     "github.com/Jules-Solutions" sorts before every library that loads a DLL by its bare name.
//
// The program's manifest (build/windows/jules-installer.exe.manifest) belongs to it: it stays strict and names no other
// assembly.
//
// The tests hold all of it: program_windows_test.go reads the order from the built program, and watches it load its DLLs,
// verb by verb and with a real window, beside copies of them and other files.
package dllpath
