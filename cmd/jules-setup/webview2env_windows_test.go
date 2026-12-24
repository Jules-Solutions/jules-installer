package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
)

// The list is the library's: an update that sets another one turns this red.
func TestWebView2EnvIsWhatTheLibrarySets(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/wailsapp/go-webview2").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	src, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "webviewloader", "env_create.go"))
	if err != nil {
		t.Fatal(err)
	}
	var set []string
	for _, m := range regexp.MustCompile(`os\.Setenv\("([^"]+)"`).FindAllSubmatch(src, -1) {
		set = append(set, string(m[1]))
	}
	if !sameSet(set, proc.WebView2Env) || len(set) == 0 {
		t.Errorf("go-webview2 sets %v; proc.WebView2Env is %v", set, proc.WebView2Env)
	}
}
