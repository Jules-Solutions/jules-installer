package gui

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// TestWailsMessagesFromCatalog (t23, #7 review finding 2): every text Wails
// defines in windows.Messages, enumerated by reflection, comes from the
// catalog in her form of address, and none is left at Wails' English default
// or empty. A field a new Wails adds fails here until it has its text.
func TestWailsMessagesFromCatalog(t *testing.T) {
	cat := catalog(t)
	def := reflect.ValueOf(windows.DefaultMessages()).Elem()
	typ := def.Type()
	// Control: reflection sees the two texts she can meet.
	for _, name := range []string{"ContactAdmin", "WebView2ProcessCrash"} {
		if _, ok := typ.FieldByName(name); !ok {
			t.Fatalf("windows.Messages has no field %s; fields: %d", name, typ.NumField())
		}
	}
	for _, a := range i18n.Addresses {
		v := cat.For(a)
		m, err := wailsMessages(v)
		if err != nil {
			t.Fatalf("%s: %v", a, err)
		}
		texts := map[string]i18n.Key{}
		for _, k := range cat.Keys() {
			if strings.HasPrefix(string(k), "fenster.webview2.") {
				s, err := v.T(k, nil)
				if err != nil {
					t.Fatal(err)
				}
				texts[s] = k
			}
		}
		got := reflect.ValueOf(m).Elem()
		used := map[i18n.Key]string{}
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if f.Type.Kind() != reflect.String {
				t.Errorf("Wails' Messages.%s is a %s: decide what it shows", f.Name, f.Type)
				continue
			}
			s := got.Field(i).String()
			switch {
			case s == "":
				t.Errorf("%s: Messages.%s is empty: Wails would show an empty box", a, f.Name)
				continue
			case s == def.Field(i).String():
				t.Errorf("%s: Messages.%s is Wails' English default %q", a, f.Name, s)
				continue
			}
			k, ok := texts[s]
			if !ok {
				t.Errorf("%s: Messages.%s = %q is no catalog text under fenster.webview2", a, f.Name, s)
				continue
			}
			if prev, dup := used[k]; dup {
				t.Errorf("%s: Messages.%s and Messages.%s both show %s", a, prev, f.Name, k)
			}
			used[k] = f.Name
		}
		if len(used) != len(texts) {
			t.Errorf("%s: %d catalog texts under fenster.webview2, %d of them set in Wails' Messages", a, len(texts), len(used))
		}
	}
}

// TestWailsMessagesSheCanMeet (#15 review, finding 4): the three texts this
// build can show her are the right ones. A swap of two would pass
// TestWailsMessagesFromCatalog, and she would read the crash text when
// WebView2 is missing. wv2runtime.error shows ContactAdmin under Error; a
// crash of WebView2 shows WebView2ProcessCrash.
func TestWailsMessagesSheCanMeet(t *testing.T) {
	cat := catalog(t)
	for _, a := range i18n.Addresses {
		m, err := wailsMessages(cat.For(a))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			field, got string
			key        i18n.Key
		}{
			{"ContactAdmin", m.ContactAdmin, "fenster.webview2.fehlt"},
			{"Error", m.Error, "fenster.webview2.fehler_titel"},
			{"WebView2ProcessCrash", m.WebView2ProcessCrash, "fenster.webview2.abgestuerzt"},
		} {
			want, err := cat.For(a).T(c.key, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.got != want {
				t.Errorf("%s: Messages.%s = %q, want %s = %q", a, c.field, c.got, c.key, want)
			}
		}
	}
}

// A window built without the catalog gets an error, not Wails' English
// defaults and not a panic.
func TestWailsMessagesWithoutCatalog(t *testing.T) {
	m, err := wailsMessages(i18n.View{})
	if err == nil || m != nil {
		t.Errorf("wailsMessages(no catalog) = %+v, %v; want an error", m, err)
	}
}

// ErrNoWebView2 is an ErrNoWindow, so the caller's fallback for a build
// without the window covers it; the reverse does not hold.
func TestNoWebView2IsNoWindow(t *testing.T) {
	err := fmt.Errorf("%w (found 90.0.818.66)", ErrNoWebView2)
	if !errors.Is(err, ErrNoWebView2) {
		t.Errorf("errors.Is(%v, ErrNoWebView2) = false", err)
	}
	if !errors.Is(err, ErrNoWindow) {
		t.Errorf("errors.Is(%v, ErrNoWindow) = false: the caller would not show her the box", err)
	}
	if errors.Is(ErrNoWindow, ErrNoWebView2) {
		t.Error("errors.Is(ErrNoWindow, ErrNoWebView2) = true")
	}
	if !strings.Contains(ErrNoWebView2.Error(), minWebView2) {
		t.Errorf("ErrNoWebView2 does not name the minimum: %v", ErrNoWebView2)
	}
}

const wv2installerPkg = "github.com/wailsapp/wails/v2/internal/wv2installer"

// goListWindows runs `go list` as for a Windows build with tags.
func goListWindows(t *testing.T, tags string, args ...string) string {
	t.Helper()
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go tool is needed here: %v", err)
	}
	a := []string{"list"}
	if tags != "" {
		a = append(a, "-tags", tags)
	}
	cmd := exec.Command(gobin, append(a, args...)...)
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("go %s: %v\n%s", strings.Join(a, " "), err, ee.Stderr)
		}
		t.Fatalf("go %s: %v", strings.Join(a, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// TestMinimumIsWails: our check refuses exactly what Wails' preflight
// refuses, so the minimum is the one of the Wails in go.mod.
func TestMinimumIsWails(t *testing.T) {
	dir := goListWindows(t, "", "-f", "{{.Dir}}", wv2installerPkg)
	src, err := os.ReadFile(filepath.Join(dir, "wv2installer.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`MinimumRuntimeVersion\s+string\s*=\s*"([^"]+)"`).FindSubmatch(src)
	if m == nil {
		t.Fatalf("no MinimumRuntimeVersion in %s", dir)
	}
	if got := string(m[1]); got != minWebView2 {
		t.Errorf("minWebView2 = %s, Wails' MinimumRuntimeVersion = %s (%s)", minWebView2, got, dir)
	}
}

// TestTerminalBuildLeavesWebView2Out (#15 review, finding 9): the installer
// built without the window does not link go-webview2, whose init sets five
// WEBVIEW2_* variables that every child process inherits.
func TestTerminalBuildLeavesWebView2Out(t *testing.T) {
	const loader = "github.com/wailsapp/go-webview2/webviewloader"
	linked := func(tags string) bool {
		for _, p := range strings.Fields(goListWindows(t, tags, "-deps", "../../cmd/jules-setup")) {
			if p == loader {
				return true
			}
		}
		return false
	}
	// Control: the window build links it, so this probe can see it.
	if !linked(WindowBuildTags) {
		t.Fatalf("-tags %s does not link %s: this probe is blind", WindowBuildTags, loader)
	}
	if linked("") {
		t.Errorf("the build without the window links %s", loader)
	}
}

// TestWindowBuildPicksWailsErrorStrategy (t23): with WindowBuildTags, the go
// tool compiles Wails' error strategy (error.go: its box, then stop), not its
// download strategy (download.go: download and install WebView2).
func TestWindowBuildPicksWailsErrorStrategy(t *testing.T) {
	files := func(tags string) map[string]bool {
		out := map[string]bool{}
		for _, f := range strings.Fields(goListWindows(t, tags, "-f", `{{join .GoFiles " "}}`, wv2installerPkg)) {
			out[f] = true
		}
		return out
	}
	// Control: without the strategy tag Wails compiles its download
	// strategy, so this probe tells the two apart.
	if def := files("desktop,production"); !def["download.go"] {
		t.Fatalf("Wails' default strategy is not download.go here: %v", def)
	}
	got := files(WindowBuildTags)
	if !got["error.go"] || got["download.go"] || got["browser.go"] || got["embed.go"] {
		t.Errorf("-tags %s compiles Wails' strategy %v, want error.go alone", WindowBuildTags, got)
	}
}

// TestWindowBuildWithoutStrategyTagStops (t23): wv2strategy_guard.go is
// compiled into a window build that lacks wv2runtime.error, and only there,
// and it does not compile: it uses a name nothing declares.
func TestWindowBuildWithoutStrategyTagStops(t *testing.T) {
	const guard = "wv2strategy_guard.go"
	src, err := os.ReadFile(guard)
	if err != nil {
		t.Fatalf("the guard is gone: %v", err)
	}
	var expr constraint.Expr
	for _, line := range strings.Split(string(src), "\n") {
		if constraint.IsGoBuild(strings.TrimSpace(line)) {
			if expr, err = constraint.Parse(strings.TrimSpace(line)); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if expr == nil {
		t.Fatalf("%s has no //go:build line", guard)
	}
	compiled := func(tags ...string) bool {
		set := map[string]bool{}
		for _, tag := range tags {
			set[tag] = true
		}
		return expr.Eval(func(tag string) bool { return set[tag] })
	}
	window := strings.Split(WindowBuildTags, ",")
	var withoutStrategy []string
	for _, tag := range window {
		if tag != "wv2runtime.error" {
			withoutStrategy = append(withoutStrategy, tag)
		}
	}
	if len(withoutStrategy) != len(window)-1 {
		t.Fatalf("WindowBuildTags %q has no wv2runtime.error", WindowBuildTags)
	}
	if !compiled(append(withoutStrategy, "windows")...) {
		t.Errorf("-tags %s on Windows: the guard (%s) is not compiled, the build would download WebView2", strings.Join(withoutStrategy, ","), expr)
	}
	if compiled(append(window, "windows")...) {
		t.Errorf("-tags %s on Windows: the guard (%s) is compiled and stops the window build", WindowBuildTags, expr)
	}
	if compiled("windows") {
		t.Errorf("a build without the window compiles the guard (%s)", expr)
	}

	// It stops the build: its one use names nothing the package declares.
	fset := token.NewFileSet()
	gf, err := parser.ParseFile(fset, guard, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var used []string
	ast.Inspect(gf, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok {
			for _, v := range vs.Values {
				if id, ok := v.(*ast.Ident); ok {
					used = append(used, id.Name)
				}
			}
		}
		return true
	})
	if len(used) != 1 {
		t.Fatalf("the guard should use one undeclared name, it uses %v", used)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			ast.Inspect(d, func(n ast.Node) bool {
				var names []*ast.Ident
				switch x := n.(type) {
				case *ast.FuncDecl:
					names = []*ast.Ident{x.Name}
				case *ast.ValueSpec:
					names = x.Names
				case *ast.TypeSpec:
					names = []*ast.Ident{x.Name}
				}
				for _, id := range names {
					if id.Name == used[0] {
						t.Errorf("%s declares %s: the guard would compile", e.Name(), used[0])
					}
				}
				return true
			})
		}
	}
}

// TestOnlyRunWailsStartsWails (t23): nothing in the module starts Wails but
// runWails, so every window gets the WebView2 check and her texts first.
// A window started with wails.Run directly would let Wails' preflight speak
// English and, without the strategy tag, install WebView2 before her consent.
func TestOnlyRunWailsStartsWails(t *testing.T) {
	const wailsPkg = "github.com/wailsapp/wails/v2"
	root := filepath.Join("..", "..")
	var refs []string
	read := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		read[rel] = true
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		names := map[string]bool{}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case path == wailsPkg:
				name := "wails"
				if imp.Name != nil {
					name = imp.Name.Name
				}
				names[name] = true
			case path == wailsPkg+"/pkg/application":
				refs = append(refs, fmt.Sprintf("%s imports %s", rel, path))
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Run" {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && names[id.Name] {
				refs = append(refs, fmt.Sprintf("%s:%d", rel, fset.Position(sel.Pos()).Line))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Control: the walk read the window's files.
	for _, want := range []string{"internal/gui/app_windows.go", "internal/gui/wails_windows.go", "cmd/gi-preview/main.go"} {
		if !read[want] {
			t.Fatalf("the scan did not read %s", want)
		}
	}
	if len(refs) != 1 || !strings.HasPrefix(refs[0], "internal/gui/wails_windows.go:") {
		t.Errorf("Wails is started from %v; only runWails (internal/gui/wails_windows.go) may", refs)
	}
}
