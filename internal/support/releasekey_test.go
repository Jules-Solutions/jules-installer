package support

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// releaseKeyFingerprint is the fingerprint of Jules's support key (t33), as ssh-keygen -l prints it. He created the
// key on 22 December 2026, and whoever holds its private half can sign in on every PC that has support set up. So a
// change here is a change of who gets in: compare the fingerprint with his 1Password, not with the release config.
const releaseKeyFingerprint = "SHA256:aGkZmDMMP0ev415OJ4EJhsQMseo8/KKh/W1IrwHI9wM"

// releaseKeyEnv marks the test binary that TestReleaseCarriesTheSupportKey builds with the release's flag.
const releaseKeyEnv = "JULES_TEST_RELEASE_KEY"

func fingerprint(t *testing.T, blob string) string {
	t.Helper()
	if _, err := KeyLine(blob); err != nil {
		t.Fatalf("the release's support key: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// The release config compiles Jules's support key in, and no other key. The linker ignores -X for a name that does
// not exist, without a word, so the test does not stop at the config's text: it builds this package with the very
// flag and asks that build for its key.
func TestReleaseCarriesTheSupportKey(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	flags := regexp.MustCompile(`(?m)^\s*- (-X \S*PublicKeyED25519=(\S*))\s*$`).FindAllStringSubmatch(string(b), -1)
	if len(flags) != 1 || strings.Count(string(b), "PublicKeyED25519") != 1 {
		t.Fatalf("%d flags set the support key in .goreleaser.yaml, want exactly one: %q", len(flags), flags)
	}
	if got := fingerprint(t, flags[0][2]); got != releaseKeyFingerprint {
		t.Fatalf("the release config carries the key %s, not Jules's support key %s", got, releaseKeyFingerprint)
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go tool is needed here: %v", err)
	}
	cmd := exec.Command(gobin, "test", "-count=1", "-v", "-run", "^TestReleaseKeyInThisBuild$", "-ldflags", flags[0][1], ".")
	cmd.Env = append(os.Environ(), releaseKeyEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestReleaseKeyInThisBuild") {
		t.Fatalf("a build with the release's flag %q does not carry the key: %v\n%s", flags[0][1], err, out)
	}
}

// The other half of TestReleaseCarriesTheSupportKey: it runs in the build that has the release's flag.
func TestReleaseKeyInThisBuild(t *testing.T) {
	if os.Getenv(releaseKeyEnv) == "" {
		t.Skip("runs in the build that TestReleaseCarriesTheSupportKey makes")
	}
	if err := Available(); err != nil {
		t.Fatalf("this build cannot set up support: %v", err)
	}
	if got := fingerprint(t, PublicKeyED25519); got != releaseKeyFingerprint {
		t.Fatalf("this build carries the key %s, want %s", got, releaseKeyFingerprint)
	}
}

// A build without the flag, a developer's or CI's, carries no key and says so. What the setup then does is
// TestSetupWithoutAKeyChangesNothing.
func TestBuildWithoutTheFlagHasNoKey(t *testing.T) {
	if PublicKeyED25519 != "" {
		t.Skip("this build carries a support key")
	}
	if err := Available(); err != ErrNoSupportKey {
		t.Fatalf("Available() = %v, want ErrNoSupportKey", err)
	}
}
