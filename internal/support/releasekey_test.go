package support

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"testing"
)

// The other half of TestReleaseCarriesTheSupportKey (cmd/jules-setup), which reads the release config: it runs in a
// build made with the release's flags, and JULES_TEST_RELEASE_KEY is the fingerprint that build has to carry.
func TestReleaseKeyInThisBuild(t *testing.T) {
	want := os.Getenv("JULES_TEST_RELEASE_KEY")
	if want == "" {
		t.Skip("runs in the build that TestReleaseCarriesTheSupportKey makes")
	}
	if err := Available(); err != nil {
		t.Fatalf("this build cannot set up support: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(PublicKeyED25519)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]); got != want {
		t.Fatalf("this build carries the key %s, want %s", got, want)
	}
}

// A build without the flag, a developer's or CI's, carries no key and says so. What the setup then does is
// TestSetupWithoutAKeyChangesNothing, which has nothing to say in a build with one: a key written into key.go would
// reach every build, so this test fails there.
func TestBuildWithoutTheFlagHasNoKey(t *testing.T) {
	if PublicKeyED25519 != "" {
		t.Fatal("this build carries a support key: only the release build sets one, from .goreleaser.yaml")
	}
	if err := Available(); err != ErrNoSupportKey {
		t.Fatalf("Available() = %v, want ErrNoSupportKey", err)
	}
}
