package dllpath

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// toolEnv makes this test binary start the tool it names and print what that says (TestToolHelper): "own" as a program
// with this package does it, "open" with Windows' own rule set back.
const toolEnv = "JULES_DLLPATH_TOOL"

func TestToolHelper(t *testing.T) {
	how, tool, _ := strings.Cut(os.Getenv(toolEnv), " ")
	if how == "" {
		t.Skip("a helper process for TestNoProgramFromTheCurrentFolder")
	}
	if how == "open" {
		if err := os.Unsetenv(NoCurrentDirectory); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command(tool).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	_, _ = os.Stdout.Write(out)
}

// A tool that npm installed is a .cmd file that calls "node", and cmd.exe looks for that in the current folder first. This
// program is started in Downloads; a node.exe there is not the one that runs. The control in the same run: by Windows'
// own rule it is.
func TestNoProgramFromTheCurrentFolder(t *testing.T) {
	downloads, tools, bin := t.TempDir(), t.TempDir(), t.TempDir()
	// Two programs of Windows' own that say different things stand in for node: hostname.exe for hers, whoami.exe, which
	// prints a backslash, for the one in Downloads.
	copyFile(t, filepath.Join(system32(t), "hostname.exe"), filepath.Join(bin, "node.exe"))
	copyFile(t, filepath.Join(system32(t), "whoami.exe"), filepath.Join(downloads, "node.exe"))
	tool := filepath.Join(tools, "tool.cmd")
	if err := os.WriteFile(tool, []byte("@node\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Whoever started this test may have set the variable already; then the package's own part would not be seen.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, NoCurrentDirectory) || strings.EqualFold(name, "PATH")
	})
	for how, planted := range map[string]bool{"own": false, "open": true} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestToolHelper$")
		cmd.Dir = downloads
		cmd.Env = append(slices.Clip(env), toolEnv+"="+how+" "+tool, "PATH="+bin+";"+system32(t))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", how, err, out)
		}
		if strings.Contains(string(out), `\`) != planted {
			t.Errorf("%s: the node.exe from the current folder ran: %v, want %v: %s", how, !planted, planted, out)
		}
	}
}
