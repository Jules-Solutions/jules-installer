// Package engine carries the Windows engine's files: jules-setup's PowerShell steps 00, 10, 20, 45 and 50, their
// library and step 50's pinned Microsoft 365 server manifest, moved into jules-installer (ruling 5HKVET). It holds
// the files only; reading, hashing and writing them out is internal/engine's.
//
// The files sit under windows/ in the layout jules-setup gave them (steps/, lib/, mcp/), so the relative paths the
// scripts use ($PSScriptRoot\..\lib, SetupRoot\mcp) resolve unchanged once written to disk. windows/tools (the
// tests) and windows/.gitattributes are not part of the binary.
package engine

import "embed"

// Root is the directory inside FS that holds the Windows engine.
const Root = "windows"

// FS holds the Windows engine as the working tree has it at build time. windows/.gitattributes pins the scripts to
// CRLF in every checkout, so the bytes do not depend on the build host.
//
//go:embed windows/steps windows/lib windows/mcp
var FS embed.FS
