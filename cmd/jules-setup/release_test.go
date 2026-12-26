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
	"text/template"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
)

// releaseConfig is .goreleaser.yaml and its one build of cmd/jules-setup
// for Windows.
func releaseConfig(t *testing.T) (root, windows map[string]any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parseYAML(string(data))
	if err != nil {
		t.Fatal(err)
	}
	root = doc.(map[string]any)
	var builds []map[string]any
	for _, b := range list(root["builds"]) {
		b := b.(map[string]any)
		if b["main"] == "./cmd/jules-setup" && slices.Contains(strs(b["goos"]), "windows") {
			builds = append(builds, b)
		}
	}
	if len(builds) != 1 {
		t.Fatalf("%d builds of ./cmd/jules-setup for Windows; want exactly one", len(builds))
	}
	return root, builds[0]
}

// releaseBuildArgs are the go build arguments of the Windows release: its
// tags and its linker flags, the version stamps (templates) left out.
func releaseBuildArgs(t *testing.T) []string {
	_, w := releaseConfig(t)
	var ld []string
	for _, f := range strs(w["ldflags"]) {
		if !strings.Contains(f, "{{") {
			ld = append(ld, f)
		}
	}
	return []string{"-tags", strings.Join(strs(w["tags"]), ","), "-ldflags=" + strings.Join(ld, " ")}
}

// The Windows release binary is the guided installer's window in a
// console-subsystem program (#12 review, finding 9, and the #20 review's
// measurement): .goreleaser.yaml builds cmd/jules-setup for Windows once,
// with the window's tags and no -H windowsgui, so a terminal waits for it and
// gets its exit code (TestReleaseBinaryIsWaitedFor builds it with these
// flags), and ships it in the archive and by itself. Its manifest (asInvoker, per-monitor
// DPI) is linked from the objects committed in
// cmd/jules-setup with the elevation work (#13), whose manifest_test pins
// them to build/windows.
func TestReleaseConfig(t *testing.T) {
	root, w := releaseConfig(t)
	if goos := strs(w["goos"]); !slices.Equal(goos, []string{"windows"}) {
		t.Errorf("the Windows build also builds %v: the window's tags are for Windows alone", goos)
	}
	tags := strs(w["tags"])
	if want := strings.Split(gui.WindowBuildTags, ","); !sameSet(tags, want) {
		t.Errorf("tags %v; want %v", tags, want)
	}
	for _, f := range strings.Fields(strings.Join(strs(w["ldflags"]), " ")) {
		if f == "-H" || strings.HasPrefix(f, "-H=") || strings.Contains(f, "windowsgui") {
			t.Errorf("ldflags %q: %s sets the subsystem; the release is a console program", strs(w["ldflags"]), f)
		}
	}
	if !slices.Contains(strs(w["env"]), "CGO_ENABLED=0") {
		t.Errorf("env %v: CGO_ENABLED=0 missing (Wails' Windows backend is pure Go)", strs(w["env"]))
	}
	id, _ := w["id"].(string)
	shipped := false
	for _, a := range list(root["archives"]) {
		shipped = shipped || slices.Contains(strs(a.(map[string]any)["ids"]), id)
	}
	if id == "" || !shipped {
		t.Errorf("the Windows build %q is in no archive", id)
	}
	// Every build takes go.mod and go.sum as committed.
	for _, b := range list(root["builds"]) {
		b := b.(map[string]any)
		if !slices.Contains(strs(b["flags"]), "-mod=readonly") {
			t.Errorf("build %v has the flags %v: -mod=readonly is missing", b["id"], strs(b["flags"]))
		}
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
	// go build links the manifest's object without a word, and is as quiet
	// when it is not there: each architecture the release builds needs its own.
	archs := strs(w["goarch"])
	if len(archs) == 0 {
		t.Error("the Windows build names no architecture")
	}
	for _, arch := range archs {
		ctx.GOARCH = arch
		main, err := ctx.ImportDir(".", 0)
		if err != nil {
			t.Fatal(err)
		}
		if want := "rsrc_windows_" + arch + ".syso"; !slices.Contains(main.SysoFiles, want) {
			t.Errorf("the %s release links %v: %s, its manifest, is missing", arch, main.SysoFiles, want)
		}
	}
	// CI builds this form for every pull request, not only a tag does.
	ci, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if line := `TAGS="` + gui.WindowBuildTags + `"`; !strings.Contains(string(ci), line) {
		t.Errorf("ci.yml's cross-compile job does not build the Windows release's form (%s)", line)
	}
}

// releaseNames are the files a release of version holds, as .goreleaser.yaml names them. ci.yml compares them with the
// ones GoReleaser really makes.
func releaseNames(t *testing.T, version string) []string {
	t.Helper()
	root, windows := releaseConfig(t)
	builds := map[string]map[string]any{}
	for _, b := range list(root["builds"]) {
		b := b.(map[string]any)
		builds[fmt.Sprint(b["id"])] = b
	}
	names := []string{fmt.Sprint(root["checksum"].(map[string]any)["name_template"])}
	for _, a := range list(root["archives"]) {
		a := a.(map[string]any)
		tmpl, err := template.New("").Parse(fmt.Sprint(a["name_template"]))
		if err != nil {
			t.Fatal(err)
		}
		bare := slices.Equal(strs(a["formats"]), []string{"binary"})
		for _, id := range strs(a["ids"]) {
			if bare && id != windows["id"] {
				t.Errorf("the programs without an archive come from the build %s; want the Windows one alone", id)
			}
			for _, system := range strs(builds[id]["goos"]) {
				ext := ".tar.gz" // GoReleaser's default
				for _, o := range list(a["format_overrides"]) {
					if o := o.(map[string]any); o["goos"] == system {
						ext = "." + strings.Join(strs(o["formats"]), "+")
					}
				}
				if bare {
					ext = map[string]string{"windows": ".exe"}[system]
				}
				for _, arch := range strs(builds[id]["goarch"]) {
					var name strings.Builder
					if err := tmpl.Execute(&name, map[string]string{"ProjectName": fmt.Sprint(root["project_name"]), "Version": version, "Os": system, "Arch": arch}); err != nil {
						t.Fatal(err)
					}
					names = append(names, name.String()+ext)
				}
			}
		}
	}
	slices.Sort(names)
	return names
}

// A release holds exactly the files that are asked for: by the two install scripts for each kind of PC, by the download
// page, and by whoever checks a download. jules-ops' check of the public install path reads the scripts, so it asks for
// the same names.
func TestReleaseHoldsWhatIsAskedFor(t *testing.T) {
	names := releaseNames(t, "9.9.9")
	want := []string{
		"Jules-Solutions-Installer-arm64.exe", // the page's program for Windows on ARM; no page asks for it yet
		"Jules-Solutions-Installer.exe",       // the download page: releases/latest/download/Jules-Solutions-Installer.exe
		"checksums.txt",                       // the scripts, once they check what they download
		"jules-setup_9.9.9_darwin_amd64.tar.gz",
		"jules-setup_9.9.9_darwin_arm64.tar.gz",
		"jules-setup_9.9.9_linux_amd64.tar.gz",
		"jules-setup_9.9.9_linux_arm64.tar.gz",
		"jules-setup_9.9.9_windows_amd64.zip",
		"jules-setup_9.9.9_windows_arm64.zip",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("a release holds\n%s\nwant\n%s", strings.Join(names, "\n"), strings.Join(want, "\n"))
	}
	for script, c := range map[string]struct {
		texts   []string // how it names its file: today, and once it reads checksums.txt
		pattern string   // what both take
		systems []string
	}{
		"install.ps1": {[]string{`"jules-setup_*_windows_${arch}.zip"`, `"jules-setup_[0-9A-Za-z.-]+_windows_$arch\.zip"`}, `^jules-setup_[0-9A-Za-z.-]+_%s_%s\.zip$`, []string{"windows"}},
		"install.sh":  {[]string{`PATTERN="${OS}_${ARCH}"`, `jules-setup_[0-9A-Za-z.-]+_${os}_${arch}\.tar\.gz`}, `^jules-setup_[0-9A-Za-z.-]+_%s_%s\.tar\.gz$`, []string{"linux", "darwin"}},
	} {
		text, err := os.ReadFile(filepath.Join("..", "..", "scripts", script))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(c.texts, func(s string) bool { return strings.Contains(string(text), s) }) {
			t.Errorf("%s names its file in a way this test does not know: does a release hold it?", script)
		}
		for _, system := range c.systems {
			for _, arch := range []string{"amd64", "arm64"} {
				asked := regexp.MustCompile(fmt.Sprintf(c.pattern, system, arch))
				var found []string
				for _, n := range names {
					if asked.MatchString(n) {
						found = append(found, n)
					}
				}
				if len(found) != 1 {
					t.Errorf("%s finds %v for %s/%s; want one file", script, found, system, arch)
				}
			}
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
