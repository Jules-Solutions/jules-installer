package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// releaseKeyFingerprint is the fingerprint of Jules's support key (t33), as ssh-keygen -l prints it. He created the
// key on 22 December 2026, and whoever holds its private half can sign in on every PC that has support set up. So a
// change here is a change of who gets in: compare the fingerprint with his 1Password, not with the release config.
const releaseKeyFingerprint = "SHA256:aGkZmDMMP0ev415OJ4EJhsQMseo8/KKh/W1IrwHI9wM"

// The Windows release compiles Jules's support key in, and no other build names a key. The linker ignores -X for a
// name that does not exist, without a word, so the test does not stop at the config's text: it builds the support
// package with the linker flags of the Windows release and asks that build for its key (TestReleaseKeyInThisBuild).
func TestReleaseCarriesTheSupportKey(t *testing.T) {
	const name = "PublicKeyED25519"
	config, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(config), name); n != 1 {
		t.Errorf(".goreleaser.yaml names %s %d times, want once, in the Windows build", name, n)
	}
	args := releaseBuildArgs(t)
	ld := args[len(args)-1]
	if !strings.Contains(ld, name+"=") {
		t.Fatalf("the Windows release sets no support key: %s", ld)
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go tool is needed here: %v", err)
	}
	cmd := exec.Command(gobin, "test", "-count=1", "-v", "-run", "^TestReleaseKeyInThisBuild$", ld, "../../internal/support")
	cmd.Env = append(os.Environ(), "JULES_TEST_RELEASE_KEY="+releaseKeyFingerprint)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestReleaseKeyInThisBuild") {
		t.Fatalf("a build with the Windows release's flags does not carry Jules's support key: %v\n%s", err, out)
	}
}
