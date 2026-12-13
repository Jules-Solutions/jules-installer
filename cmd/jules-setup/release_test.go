package main

import (
	"fmt"
	"go/build"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// releaseWindowTags are the tags of the Windows release. They are
// gui.WindowBuildTags of the window's WebView2 work (#15); until that merges
// they are spelled here, and the test below checks them against what the
// window's files need.
const releaseWindowTags = "desktop,production,wv2runtime.error"

// The Windows release binary is the guided installer's window in a
// GUI-subsystem program (#12 review, finding 9): .goreleaser.yaml builds
// cmd/jules-setup for Windows once, with the window's tags and -H windowsgui,
// embeds the manifest, and ships it in the archive. No console-subsystem
// Windows binary of it is built.
func TestReleaseConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parseYAML(string(data))
	if err != nil {
		t.Fatal(err)
	}
	root := doc.(map[string]any)
	var windows []map[string]any
	for _, b := range list(root["builds"]) {
		b := b.(map[string]any)
		if b["main"] == "./cmd/jules-setup" && slices.Contains(strs(b["goos"]), "windows") {
			windows = append(windows, b)
		}
	}
	if len(windows) != 1 {
		t.Fatalf("%d builds of ./cmd/jules-setup for Windows; want exactly one", len(windows))
	}
	w := windows[0]
	if goos := strs(w["goos"]); !slices.Equal(goos, []string{"windows"}) {
		t.Errorf("the Windows build also builds %v: -H windowsgui is for Windows alone", goos)
	}
	tags := strs(w["tags"])
	if want := strings.Split(releaseWindowTags, ","); !sameSet(tags, want) {
		t.Errorf("tags %v; want %v", tags, want)
	}
	if ld := strings.Join(strs(w["ldflags"]), " "); !strings.Contains(" "+ld+" ", " -H windowsgui ") {
		t.Errorf("ldflags %q: no -H windowsgui", ld)
	}
	if !slices.Contains(strs(w["env"]), "CGO_ENABLED=0") {
		t.Errorf("env %v: CGO_ENABLED=0 missing (Wails' Windows backend is pure Go)", strs(w["env"]))
	}
	id, _ := w["id"].(string)
	shipped := false
	for _, a := range list(root["archives"]) {
		shipped = shipped || slices.Contains(strs(a.(map[string]any)["builds"]), id)
	}
	if id == "" || !shipped {
		t.Errorf("the Windows build %q is in no archive", id)
	}
	// The manifest, embedded by the before-hook, exists and keeps the program
	// as her (asInvoker).
	hook := regexp.MustCompile(`^go run \./tools/winres -manifest (\S+) cmd/jules-setup$`)
	var manifest string
	for _, h := range strs(root["before"].(map[string]any)["hooks"]) {
		if m := hook.FindStringSubmatch(h); m != nil {
			manifest = m[1]
		}
	}
	if manifest == "" {
		t.Fatal("no before-hook embeds the Windows manifest into cmd/jules-setup")
	}
	if m, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(manifest))); err != nil || !strings.Contains(string(m), `level="asInvoker"`) {
		t.Errorf("manifest %s: %v, or no asInvoker", manifest, err)
	}
	// The tags compile the window (internal/gui's Windows files), and no
	// guard file that stops a window build without a needed tag.
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = "windows", "amd64", false
	ctx.BuildTags = tags
	pkg, err := ctx.ImportDir(filepath.Join("..", "..", "internal", "gui"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pkg.GoFiles, "app_windows.go") {
		t.Errorf("with tags %v internal/gui compiles %v: not the window (app_windows.go)", tags, pkg.GoFiles)
	}
	for _, f := range pkg.GoFiles {
		if strings.Contains(f, "guard") {
			t.Errorf("with tags %v internal/gui compiles %s, which stops the build", tags, f)
		}
	}
}

func list(v any) []any { l, _ := v.([]any); return l }

func strs(v any) []string {
	var out []string
	for _, x := range list(v) {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// parseYAML reads the subset of YAML .goreleaser.yaml uses: maps, lists of
// scalars and lists of maps, by indentation, with comment lines. Anything
// else is an error, so the test never reads a config it misunderstood.
func parseYAML(src string) (any, error) {
	var ls []yline
	for i, raw := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		t := strings.TrimRight(raw, " \t")
		body := strings.TrimLeft(t, " ")
		if body == "" || strings.HasPrefix(body, "#") {
			continue
		}
		if strings.ContainsAny(body, "\t{}[]&*!|>") && !strings.Contains(body, "{{") {
			return nil, fmt.Errorf("line %d: outside the subset: %q", i+1, body)
		}
		ls = append(ls, yline{len(t) - len(body), body, i + 1})
	}
	if len(ls) == 0 {
		return map[string]any{}, nil
	}
	v, rest, err := yBlock(ls, ls[0].indent)
	if err == nil && len(rest) > 0 {
		err = fmt.Errorf("line %d: unexpected indentation", rest[0].n)
	}
	return v, err
}

type yline struct {
	indent int
	text   string
	n      int
}

var yKey = regexp.MustCompile(`^([A-Za-z0-9_.-]+):(?: (.*))?$`)

func yItem(s string) bool { return s == "-" || strings.HasPrefix(s, "- ") }

func yScalar(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

func yBlock(ls []yline, indent int) (any, []yline, error) {
	if yItem(ls[0].text) {
		return yList(ls, indent)
	}
	return yMap(ls, indent)
}

func yMap(ls []yline, indent int) (map[string]any, []yline, error) {
	m := map[string]any{}
	for len(ls) > 0 && ls[0].indent == indent && !yItem(ls[0].text) {
		k := yKey.FindStringSubmatch(ls[0].text)
		if k == nil {
			return nil, nil, fmt.Errorf("line %d: not a key: %q", ls[0].n, ls[0].text)
		}
		ls = ls[1:]
		if strings.TrimSpace(k[2]) != "" {
			m[k[1]] = yScalar(strings.TrimSpace(k[2]))
			continue
		}
		if len(ls) > 0 && (ls[0].indent > indent || ls[0].indent == indent && yItem(ls[0].text)) {
			v, rest, err := yBlock(ls, ls[0].indent)
			if err != nil {
				return nil, nil, err
			}
			m[k[1]], ls = v, rest
			continue
		}
		m[k[1]] = ""
	}
	if len(ls) > 0 && ls[0].indent > indent {
		return nil, nil, fmt.Errorf("line %d: unexpected indentation", ls[0].n)
	}
	return m, ls, nil
}

func yList(ls []yline, indent int) ([]any, []yline, error) {
	var out []any
	for len(ls) > 0 && ls[0].indent == indent && yItem(ls[0].text) {
		item := strings.TrimSpace(strings.TrimPrefix(ls[0].text, "-"))
		if yKey.MatchString(item) {
			ls = append([]yline{{indent + 2, item, ls[0].n}}, ls[1:]...)
			m, rest, err := yMap(ls, indent+2)
			if err != nil {
				return nil, nil, err
			}
			out, ls = append(out, m), rest
			continue
		}
		out, ls = append(out, yScalar(item)), ls[1:]
	}
	return out, ls, nil
}

// The parser reads what the config holds and refuses what it does not know.
func TestParseYAML(t *testing.T) {
	v, err := parseYAML("a: 1\nb:\n  - x\n  - \"y z\"\nc:\n  - id: one\n    goos:\n      - windows\n    tags:\n    - t1\n  - id: two\n# note\nd:\n  e: f\n")
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(v)
	want := "map[a:1 b:[x y z] c:[map[goos:[windows] id:one tags:[t1]] map[id:two]] d:map[e:f]]"
	if got != want {
		t.Errorf("parsed %s\nwant %s", got, want)
	}
	for _, bad := range []string{"a: [1, 2]\n", "a:\n  b: 1\n   c: 2\n", "just text\n", "a: &anchor x\n"} {
		if _, err := parseYAML(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}
